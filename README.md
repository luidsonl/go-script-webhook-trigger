# hookd

`hookd` is a small Go webhook daemon that triggers real shell scripts on disk.

It listens for HTTP `POST` webhook calls, validates a per-hook bearer token, enqueues jobs, executes scripts asynchronously, and stores logs as files.

## Features

- Single binary with Docker-style CLI commands
- Multiple hooks: `POST /hooks/<name>`
- Per-hook token auth (`Authorization: Bearer <token>`)
- Real managed shell scripts (`run.sh`) editable with `$EDITOR` (fallback: `nano`)
- Async queue with configurable global worker count
- Daemon + per-job logs stored as files
- SQLite metadata/index for hooks/jobs (not for log content)
- JSON app config (`listen`, `workers`)

## Install

### Option 1 — Download binary (recommended)

Download the latest binary for your OS/arch from GitHub Releases, then install it:

```bash
# example: linux amd64
curl -L -o hookd https://github.com/luidsonl/go-script-webhook-trigger/releases/latest/download/hookd_linux_amd64
chmod +x hookd
mkdir -p "$HOME/.local/bin"
install -m 0755 hookd "$HOME/.local/bin/hookd"
```

Make sure `$HOME/.local/bin` is in your `PATH`.

```bash
hookd
```

Available release assets follow this pattern:
- `hookd_linux_amd64` / `hookd_linux_arm64`
- `hookd_darwin_amd64` / `hookd_darwin_arm64`

### Option 2 — Build from source

Requirements: Go 1.22+.

```bash
go build -o hookd ./cmd/hookd
mkdir -p "$HOME/.local/bin"
install -m 0755 hookd "$HOME/.local/bin/hookd"
```

## Quick start

```bash
# 1) Create a hook (prints token once)
hookd hook create demo --data-dir ./data

# 2) Edit the script (opens $EDITOR, fallback nano)
hookd hook edit demo --data-dir ./data

# 3) Start the daemon
hookd serve --data-dir ./data --listen 0.0.0.0:6767 --workers 1

# 4) Trigger it
curl -i -X POST http://127.0.0.1:6767/hooks/demo \
  -H 'Authorization: Bearer <TOKEN>' \
  -H 'Content-Type: application/json' \
  -d '{"args":["prod","v1"],"payload":{"ok":true}}'
```

Response (`202 Accepted`):

```json
{"job_id":"...","hook":"demo","status":"queued"}
```

## CLI

```text
hookd serve [--listen 0.0.0.0:6767] [--workers 1] [--data-dir <path>] [-d|--detach]
hookd stop [--data-dir <path>]
hookd status [--data-dir <path>]

hookd hook create <name> [--token <token>] [--timeout <duration>] [--data-dir <path>]
hookd hook list [--data-dir <path>]
hookd hook inspect <name> [--data-dir <path>]
hookd hook rm <name> [--data-dir <path>]
hookd hook edit <name> [--data-dir <path>]
hookd hook rotate-token <name> [--data-dir <path>]

hookd job list [--hook <name>] [--limit N] [--data-dir <path>]
hookd job inspect <job-id> [--data-dir <path>]

hookd logs [<hook-name>] [--job <id>] [-f|--follow] [--tail N] [--data-dir <path>]

hookd config show [--data-dir <path>]
hookd config set <key> <value> [--data-dir <path>]   # keys: listen, port, workers
```

## Webhook request format

### Plain payload (no script args)
The full request body is passed to the script on stdin.

```bash
curl -X POST http://127.0.0.1:6767/hooks/demo \
  -H 'Authorization: Bearer <TOKEN>' \
  -d '{"hello":"world"}'
```

### Args + payload envelope
If the JSON body contains an `args` array, `args` are passed as script arguments.
If `payload` is present, it is passed to stdin (`payload` strings are passed as raw text; objects/arrays are JSON-serialized).

```bash
curl -X POST http://127.0.0.1:6767/hooks/demo \
  -H 'Authorization: Bearer <TOKEN>' \
  -H 'Content-Type: application/json' \
  -d '{"args":["prod","v1"],"payload":{"hello":"world"}}'
```

## Script environment

Scripts run as:

```bash
sh <data_dir>/hooks/<name>/run.sh [args...]
```

Environment variables:
- `HOOK_NAME`
- `JOB_ID`
- `HOOK_METHOD`
- `HOOK_REMOTE_ADDR`
- `HOOK_QUERY`
- `HOOK_CONTENT_TYPE`
- `HOOKD_DATA_DIR`

## Config and data layout

Default data dir:
- `$HOOKD_DATA_DIR` if set
- otherwise `$XDG_DATA_HOME/hookd`
- otherwise `~/.local/share/hookd`

Layout:

```text
<data_dir>/
  config.json
  hookd.db
  logs/
    daemon.log
    jobs/
      <job-id>.log
  hooks/
    <name>/
      run.sh
```

App config (`config.json`):

```json
{
  "listen": "0.0.0.0:6767",
  "workers": 1
}
```

Manage config:

```bash
hookd config show --data-dir ./data
hookd config set port 6767 --data-dir ./data
hookd config set workers 2 --data-dir ./data
```

## systemd (example)

`hookd serve` runs in foreground and handles SIGTERM/SIGINT, so it works with systemd.

```ini
[Unit]
Description=hookd webhook runner
After=network.target

[Service]
Type=simple
User=hookd
Group=hookd
Environment=HOOKD_DATA_DIR=/var/lib/hookd
ExecStart=/usr/local/bin/hookd serve --listen 0.0.0.0:6767 --workers 1
Restart=on-failure
RestartSec=2

[Install]
WantedBy=multi-user.target
```

## Development

```bash
go test ./...
go test -race ./...
```

See also:
- `docs/spec.md`
- `docs/testing.md`
