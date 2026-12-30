# Testing Guide (Development)

This document describes how to test `hookd` modules during development. It is aligned with the design in `docs/spec.md`.

## Goals

- Keep feedback fast with unit tests per package.
- Use real script files in tests (the app executes real `.sh` files).
- Cover concurrency/queue behavior with race detection.
- Have a small set of integration tests for the full webhook -> queue -> runner -> logs path.

## Test Layers

## 1. Unit tests (per module)

Run all unit tests:

```bash
go test ./...
```

Run a specific package/test:

```bash
go test ./internal/runner -run TestTimeout -v
```

### `internal/config`
Test pure logic:
- hook name validation (`[a-zA-Z0-9][a-zA-Z0-9._-]*`)
- default data dir resolution (`HOOKD_DATA_DIR`, XDG fallback)
- listen address / worker count validation
- timeout parsing (e.g. `30s`, `5m`, empty = none)

### `internal/store` (SQLite metadata/index)
Use `t.TempDir()` for an isolated DB/data dir.

Test:
- create/get/list/delete hook metadata
- token rotation updates stored token
- create/update/list/get job records
- status transitions (`queued -> running -> succeeded/failed/timeout`)
- ordering/limits for `job list`
- persistence across reopening the store

Notes:
- SQLite stores metadata/index only; log content is file-based.

### `internal/queue`
Test without HTTP or real scripts (use fake job handlers).

Test:
- FIFO ordering
- worker concurrency limit (`workers=1` serial, `workers>1` parallel)
- no jobs start after shutdown begins
- graceful drain (running jobs finish, queued handling follows spec)
- queue accepts/rejects appropriately during shutdown

Useful tools:
- `context.Context`
- channels / `sync.WaitGroup`
- deterministic timing (`time.After` sparingly; prefer synchronization)

### `internal/runner`
Use real temp script files under `t.TempDir()`.

Test:
- executes `sh <script> [args...]`
- args passed as argv (no shell interpolation)
- raw payload mode: full body piped to stdin, no args
- envelope mode: `args` passed, `payload` piped to stdin (string/raw or JSON-serialized)
- env vars present (`HOOK_NAME`, `JOB_ID`, `HOOK_METHOD`, `HOOK_REMOTE_ADDR`, `HOOK_QUERY`, `HOOK_CONTENT_TYPE`, `HOOKD_DATA_DIR`)
- stdout/stderr captured
- non-zero exit => failed status/exit code
- timeout kills process group and marks timeout
- working directory is hook directory

Example script pattern (created in test):

```sh
#!/bin/sh
printf '%s\n' "$HOOK_NAME" "$1"
cat
```

### `internal/logging`
Use temp log files/dirs.

Test:
- daemon log file append behavior (`logs/daemon.log`)
- per-job log file creation (`logs/jobs/<job-id>.log`)
- log header/footer (job id, hook, timestamps, exit/status)
- stdout/stderr sections written
- no secrets/tokens written

### `internal/server` (HTTP)
Use `net/http/httptest` with a temp data dir and real store/queue (or test doubles where appropriate).

Test:
- `POST /hooks/<name>` valid token => `202` + JSON job payload
- invalid/missing token => `401` (and no job executed)
- unknown hook => `404`
- non-POST => `405`
- oversized body => `413`
- invalid envelope cases => `400` (as defined by implementation/spec)
- request body handling:
  - plain JSON webhook payload (no `args`) -> stdin passthrough
  - envelope with `args` + `payload`
  - envelope with `args` only (empty stdin)
- server shutting down => `503` (if queue not accepting)

## 2. Integration tests (high value)

Add a small number of end-to-end tests that wire real components together in a temp data dir.

Recommended flow:
1. Create temp data dir (`t.TempDir()`).
2. Initialize store and hook record.
3. Write a real `run.sh` that records args/stdin/env to files.
4. Start queue/workers and HTTP handler (`httptest.NewServer`).
5. Send `POST /hooks/<name>` with `Authorization: Bearer <token>`.
6. Wait for job completion.
7. Assert:
   - HTTP response is `202` with `job_id`
   - job metadata exists in SQLite with expected status/exit code
   - per-job log file exists and contains output
   - script side effects show correct args/stdin/env

Also test:
- invalid token does not create/run a job
- `--workers=1` serializes jobs (timing/order assertions with barriers)
- graceful shutdown drains running job

## 3. CLI tests

Keep `cmd/hookd` thin and test command logic in `internal/cli`.

Test with:
- temp `--data-dir`
- buffered stdout/stderr
- injected editor command for `hook edit` (e.g. set `$EDITOR` to a test helper script)

Cases:
- `hook create` creates script file + metadata and prints token once
- `hook list/inspect/rm/rotate-token` behavior
- `job list/inspect` reads metadata/index
- `logs` reads daemon/job log files (`--tail`, `--job`, hook filter)
- error handling (missing hook, missing editor, invalid args)

## 4. Race/coverage checks

Concurrency is core (queue/workers), so run race tests regularly:

```bash
go test -race ./...
```

Coverage (quick view):

```bash
go test -cover ./...
```

Optional detailed coverage:

```bash
go test -coverprofile=cover.out ./...
go tool cover -func=cover.out
```

## 5. Manual smoke test (local)

Example manual flow during development:

```bash
# create hook
go run ./cmd/hookd hook create demo --data-dir /tmp/hookd-dev

# edit script (or edit the file directly)
go run ./cmd/hookd hook edit demo --data-dir /tmp/hookd-dev

# run daemon
go run ./cmd/hookd serve --data-dir /tmp/hookd-dev --listen 127.0.0.1:6767 --workers 1

# trigger (replace <token>)
curl -i -X POST http://127.0.0.1:6767/hooks/demo \
  -H 'Authorization: Bearer <token>' \
  -H 'Content-Type: application/json' \
  -d '{"args":["prod"],"payload":{"ok":true}}'

# inspect jobs/logs
go run ./cmd/hookd job list --data-dir /tmp/hookd-dev
go run ./cmd/hookd logs demo --data-dir /tmp/hookd-dev --tail 100
```

## 6. Test Conventions

- Prefer table-driven tests for validation/parsing/request cases.
- Use `t.TempDir()` for isolation; do not write to real user data dirs.
- Avoid sleeps when possible; use channels/contexts for synchronization.
- Keep tests deterministic (fixed timestamps via injected clock where useful).
- Do not assert secrets/tokens in logs.
- Use real files for script-execution tests (do not mock filesystem for runner behavior).
