# hookd — Webhook Script Trigger (Spec)

## 1. Overview

**hookd** is a single-binary Go application that acts as a local webhook daemon. It exposes named HTTP endpoints, validates a per-hook token, enqueues execution jobs, and runs real shell scripts on disk asynchronously. It provides a Docker-style CLI for managing hooks, inspecting jobs, and viewing logs.

The project is intentionally small and operationally simple: plain HTTP, foreground daemon process, file-based logs, and a local SQLite index for metadata.

## 2. Goals

- Receive webhook HTTP calls and trigger shell scripts safely and predictably.
- Support multiple hooks, each with its own endpoint name, token, script, and optional timeout.
- Run scripts asynchronously through a queue with configurable worker concurrency.
- Persist logs to files and keep job/hook metadata queryable across restarts.
- Provide a clean, colored, Docker-style CLI UX.

## 3. Non-goals (v1)

- No built-in HTTPS/TLS (use a reverse proxy such as Caddy/nginx).
- No built-in daemonization/fork mode (`serve` runs in foreground; use systemd/supervisor/Docker).
- No durable pending queue across hard crashes (job history/logs are durable; queued-but-not-started jobs may be lost on hard crash).
- No per-hook concurrency limits, dedupe, or rate limiting (global worker pool only).
- No web UI.
- No remote daemon API / Unix-socket control plane (CLI manages local data dir directly).
- No script sandboxing (scripts run with the same permissions as the `hookd` process).

## 4. Terminology

- **Hook**: a named webhook configuration (name, token, script path, timeout, timestamps).
- **Endpoint**: the HTTP path for a hook: `POST /hooks/<name>`.
- **Job**: one queued execution of a hook, with status, timing, exit code, and a log file.
- **Data dir**: local directory holding hook config, scripts, logs, and metadata DB.

## 5. CLI (Docker-style)

Binary name: `hookd`

### 5.1 Commands

```text
hookd serve [--listen 127.0.0.1:6767] [--workers 1] [--data-dir <path>]

hookd hook create <name> [--token <token>] [--timeout <duration>] [--data-dir <path>]
hookd hook list [--data-dir <path>]
hookd hook inspect <name> [--data-dir <path>]
hookd hook rm <name> [--data-dir <path>]
hookd hook edit <name> [--data-dir <path>]        # opens script in $EDITOR, fallback: nano
hookd hook rotate-token <name> [--data-dir <path>]

hookd job list [--hook <name>] [--limit N] [--data-dir <path>]
hookd job inspect <job-id> [--data-dir <path>]

hookd logs [<hook-name>] [--job <id>] [-f|--follow] [--tail N] [--data-dir <path>]

hookd config show [--data-dir <path>]
hookd config set <key> <value> [--data-dir <path>]   # keys: listen, port, workers
```

Notes:
- `--data-dir` defaults to `$HOOKD_DATA_DIR` or XDG data dir (see §8).
- Command output is human-friendly and colored when writing to a TTY; supports plain output when not a TTY.
- Errors go to stderr with non-zero exit codes.

### 5.2 Command behavior

- `hookd hook create <name>`
  - Validates name (slug-safe: `[a-zA-Z0-9][a-zA-Z0-9._-]*`).
  - Creates hook directory and a real script file `run.sh` with a `#!/bin/sh` template.
  - Generates a secure random token (unless `--token` provided).
  - Stores hook metadata.
  - Prints hook name, endpoint path, script path, and token **once**.

- `hookd hook edit <name>`
  - Opens the hook's real script file in `$EDITOR`; falls back to `nano` if `$EDITOR` is unset.
  - Fails with a clear error if no editor is available.

- `hookd hook rotate-token <name>`
  - Generates and stores a new token; prints the new token once.

- `hookd hook rm <name>`
  - Removes hook metadata/config. (Implementation may keep or remove script/logs; default: remove hook script dir but keep job logs/history for audit, with a clear message.)

- `hookd serve`
  - Loads app config (`config.json`) from data dir (defaults if missing).
  - Loads hooks from data dir.
  - Starts HTTP server (plain HTTP).
  - Starts worker pool.
  - Runs in foreground; handles `SIGINT`/`SIGTERM` for graceful shutdown:
    - stop accepting new HTTP requests,
    - drain running jobs,
    - flush/close logs and DB.

## 6. HTTP API

### 6.1 Trigger endpoint

- **Method:** `POST`
- **Path:** `/hooks/<name>`
- **Auth header:** `Authorization: Bearer <token>`
- **Content-Type:** any (JSON envelope supported; otherwise treated as raw payload)

Other methods on trigger path return `405 Method Not Allowed`.

### 6.2 Auth

- Token is per-hook.
- Comparison is constant-time.
- Missing/invalid token => `401 Unauthorized` JSON error.
- Auth failures are logged (hook name/path/source IP when available) without logging the token value.

### 6.3 Request body / script args contract

The request body is passed to the script according to this rule:

1. **JSON envelope (args mode):** if the body is a JSON object that contains an `"args"` field and `"args"` is an array of strings:
   - script positional args = `args` values (in order)
   - stdin:
     - if `"payload"` field exists: pipe `payload` to stdin
       - string payload: raw string bytes
       - object/array/number/bool/null: JSON-serialized bytes
     - if `"payload"` field is absent: empty stdin
   - the original envelope is still logged/recorded as request metadata only as needed (not as token); avoid logging large bodies by default.

2. **Default (raw payload mode):** otherwise
   - script positional args = none
   - stdin = full raw request body bytes (as-is)

Examples:

```bash
# No args, plain webhook payload piped to stdin
curl -X POST http://127.0.0.1:6767/hooks/deploy \
  -H 'Authorization: Bearer <token>' \
  -H 'Content-Type: application/json' \
  -d '{"action":"push","repo":"demo"}'

# Args + payload
curl -X POST http://127.0.0.1:6767/hooks/deploy \
  -H 'Authorization: Bearer <token>' \
  -H 'Content-Type: application/json' \
  -d '{"args":["prod","v1"],"payload":{"action":"push"}}'

# Args only (empty stdin)
curl -X POST http://127.0.0.1:6767/hooks/deploy \
  -H 'Authorization: Bearer <token>' \
  -H 'Content-Type: application/json' \
  -d '{"args":["prod","v1"]}'
```

### 6.4 Responses

Success (accepted/enqueued):

```json
{
  "job_id": "01J... ",
  "hook": "deploy",
  "status": "queued"
}
```

- HTTP status: `202 Accepted`

Errors (JSON):

- `400 Bad Request` — invalid request (e.g. malformed envelope when explicitly using envelope mode rules as applicable)
- `401 Unauthorized` — missing/invalid token
- `404 Not Found` — unknown hook
- `405 Method Not Allowed` — non-POST
- `413 Payload Too Large` — body exceeds max size
- `503 Service Unavailable` — server shutting down / queue not accepting jobs

Default max request body size: **10 MiB** (configurable constant in code; can be promoted to config later).

## 7. Execution Model

### 7.1 Queue and workers

- Global in-memory queue.
- Global worker pool size configurable via `hookd serve --workers N` (default: `1`).
- Jobs are executed FIFO by default.
- Concurrency means max N jobs running at the same time across all hooks.

### 7.2 Job lifecycle

Statuses:
- `queued`
- `running`
- `succeeded`
- `failed` (non-zero exit / start error)
- `timeout` (killed due to timeout)
- `canceled` (optional/internal; used only if needed during shutdown handling)

Normal flow:
1. Request authenticated and hook resolved.
2. Job record created (`queued`) and log file created.
3. Job pushed to queue.
4. Worker picks job, marks `running`, executes script.
5. On completion, worker records exit code/timing/status and finalizes log.

### 7.3 Script execution

- Scripts are **real files on disk** managed by hookd.
- Default script path: `<data_dir>/hooks/<name>/run.sh`.
- Execution command: `sh <script_path> [args...]` (args passed as argv, no shell interpolation).
- Working directory: hook directory (`<data_dir>/hooks/<name>/`) by default.
- Stdin: per §6.3.
- Stdout/stderr: captured and written to the per-job log file (and may be streamed by `logs --follow`).

Environment variables provided to script:

- `HOOK_NAME`
- `JOB_ID`
- `HOOK_METHOD`
- `HOOK_REMOTE_ADDR`
- `HOOK_QUERY`
- `HOOK_CONTENT_TYPE`
- `HOOKD_DATA_DIR`

### 7.4 Timeout

- Optional per-hook timeout (`--timeout`, e.g. `30s`, `5m`).
- Default: no timeout.
- On timeout: kill the script process group, mark job as `timeout`, record event in job log.

### 7.5 Shutdown behavior

- On `SIGINT`/`SIGTERM`:
  - HTTP server stops accepting new requests.
  - Queue stops accepting new jobs.
  - Workers finish currently running jobs (graceful drain).
  - Process exits after drain (or after a reasonable internal shutdown deadline if implemented).

## 8. Storage & File Layout

Base data dir (default):
- `$HOOKD_DATA_DIR` if set
- else `$XDG_DATA_HOME/hookd` if set
- else `~/.local/share/hookd`

Suggested layout:

```text
<data_dir>/
  config.json                      # app config (listen, workers)
  hookd.db                         # SQLite metadata/index (hooks, jobs)
  logs/
    daemon.log                     # daemon log file (append)
    jobs/
      <job-id>.log                 # per-job stdout/stderr + execution markers
  hooks/
    <name>/
      run.sh                       # real script file (managed)
      meta.json                    # optional local hook metadata copy (if used)
```

Notes:
- **Logs are stored as files on disk** (daemon log + per-job log files). This is a core requirement.
- SQLite is used for metadata/index only (hook records, job records/status/timestamps/log path), not for log content.
- Data dir permissions should be restrictive (`0700` dir, `0600` sensitive files where practical) because tokens/config are stored locally.

## 9. Data Model (metadata)

### 9.1 Hook (metadata)

- `name` (string, unique)
- `token` (string, stored locally; used for validation)
- `script_path` (string)
- `timeout_seconds` (integer, nullable/0 = none)
- `created_at` (timestamp)
- `updated_at` (timestamp)

### 9.2 Job (metadata)

- `id` (string, unique, sortable preferred e.g. ULID)
- `hook_name` (string)
- `status` (enum)
- `exit_code` (integer, nullable)
- `error` (string, nullable)
- `log_path` (string)
- `created_at` (queued time)
- `started_at` (nullable)
- `finished_at` (nullable)
- `duration_ms` (nullable)
- `remote_addr` (nullable)
- `args_json` (nullable, for audit/debug; optional)

## 10. Logging

### 10.1 Daemon log (file)

Stored at `<data_dir>/logs/daemon.log`.

Contains events such as:
- server start/stop
- listen address / worker count
- request received (hook, method, remote addr)
- auth failure / not found / method not allowed
- job enqueued / started / finished / timeout / failed
- shutdown/drain events

No secrets (tokens) are written to logs.

### 10.2 Per-job log (file)

Stored at `<data_dir>/logs/jobs/<job-id>.log`.

Contains:
- execution header (job id, hook, start time, args count/args as configured, working dir)
- captured stdout
- captured stderr
- footer (exit code, status, duration, end time)

`hookd logs` reads these files (and daemon log) and supports tail/follow behavior similar to Docker logs.

## 11. Security & Safety

- Per-hook bearer token required for trigger.
- Constant-time token comparison.
- Do not log tokens or Authorization headers.
- No shell interpolation of request args; args passed as argv to `sh` process.
- Max request body size enforced (default 10 MiB).
- Recommend running behind reverse proxy for TLS and public exposure.
- Scripts execute with daemon user privileges (documented non-goal: sandboxing).

## 12. UX / Output (Docker-like)

- Colored status labels (e.g. queued/running/succeeded/failed/timeout).
- Tabular `list` output for hooks/jobs.
- Human-readable `inspect` output (key/value or YAML-like).
- `create` prints the token once with a clear warning to save it.
- Friendly errors (unknown hook, editor missing, port in use, invalid name).

## 13. Suggested Implementation Structure

```text
cmd/hookd/            # main entrypoint
internal/cli/         # command parsing/dispatch, output formatting
internal/config/      # paths, defaults, name validation
internal/store/       # sqlite metadata store (hooks/jobs)
internal/server/      # HTTP handlers, auth, request parsing
internal/queue/       # job queue + worker pool
internal/runner/      # script execution, env/stdin/args, timeout/process-group
internal/logging/     # daemon/job file logging helpers
internal/model/       # shared types (Hook, Job, Status)
docs/spec.md
```

Recommended Go choices:
- Go 1.22+.
- Standard library first (`net/http`, `os/exec`, `context`, `log/slog` or simple logger).
- Pure-Go SQLite driver (e.g. `modernc.org/sqlite`) to avoid CGO.
- Minimal dependencies; small hand-rolled CLI or a lightweight CLI library.

## 14. Acceptance Criteria (v1)

1. `hookd hook create demo` creates a real `run.sh` on disk and prints a token once.
2. `hookd hook edit demo` opens the script in `$EDITOR` or `nano`.
3. `hookd serve --listen 127.0.0.1:6767 --workers 1` starts and listens.
4. A valid `POST /hooks/demo` with bearer token returns `202` and a `job_id`.
5. The script receives args/stdin per the envelope rule and runs as a real shell script.
6. Invalid token returns `401` and does not execute the script.
7. Daemon logs and per-job logs are written to files under the data dir.
8. `hookd job list`, `hookd job inspect`, and `hookd logs` show persisted job information.
9. Worker concurrency respects `--workers`.
10. Graceful shutdown on SIGINT/SIGTERM stops new work and drains running jobs.
