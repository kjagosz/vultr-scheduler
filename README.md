# Vultr Active Hours Scheduler

A small self-hosted web app and scheduler to automatically start your Vultr instances during defined active windows and stop/destroy them outside those hours. It can optionally take snapshots when going to sleep and restore from the latest snapshot when waking up. Includes a simple web UI, JSON import/export, health and Prometheus metrics.

- Language: Go 1.22+
- Storage: BoltDB (local file `scheduler.db`)
- API: Vultr (via `github.com/vultr/govultr/v3`)
- UI: Single HTML page (Bootstrap 5)


## Features

- Define per-instance schedules with:
  - One or more time windows with day selection
  - Time zone per schedule
  - Sleep action outside windows: `destroy`, `stop`, or `stop+snapshot`
- Auto-wake instances at the start of windows. If the instance was previously destroyed and `stop+snapshot` or `destroy` was used, it will restore from the latest matching snapshot.
- Manual actions: force Wake or Sleep now from the UI
- Enable/disable schedules with a toggle
- Import/export full configuration as JSON
- Live status refresh (instance state, runtime progress, last snapshot time, next transition ETA)
- Prometheus metrics and basic health endpoint
- Optional notifications via `ntfy`
- Optional lightweight auth (Basic Auth and/or UI token)


## Quick start

### Prerequisites
- A Vultr API key with appropriate permissions
- Go 1.22+ (or Docker)

### Run with Go
```bash
export VULTR_API_KEY=...                 # required
export NTFY_URL=https://ntfy.sh/yourtopic # optional
export BASIC_USER=admin                   # optional (any non-empty enables Basic Auth)
export BASIC_PASS=secret                  # optional

# Build and run
go build -o vultr-active-hours-scheduler
./vultr-active-hours-scheduler
```
- App listens on `:8080`
- Open http://localhost:8080

Data is stored in `scheduler.db` in the current working directory.

### Run with Docker
Use the provided Dockerfile and compose file.

```bash
# Build image
docker build -t vultr-scheduler:latest .

# Run container (example)
docker run -d --name vultr-scheduler \
  -e VULTR_API_KEY=$VULTR_API_KEY \
  -e NTFY_URL=$NTFY_URL \
  -p 8080:8080 \
  -v $(pwd)/data:/app \
  -v $(pwd)/templates:/app/templates:ro \
  vultr-scheduler:latest
```

Or via docker-compose:
```bash
docker compose up -d --build
```
Notes:
- The `./data:/app` volume persists `scheduler.db` (created in the app workdir).
- The `./templates:/app/templates:ro` volume allows overriding the UI template if desired.


## Configuration

Environment variables:
- `VULTR_API_KEY` (required): your Vultr API key
- `NTFY_URL` (optional): ntfy topic URL (e.g. `https://ntfy.sh/yourtopic`) to receive notifications (`info`/`warn`/`error`)
- `BASIC_USER`, `BASIC_PASS` (optional): if `BASIC_USER` is set, Basic Auth is required
- `SCHEDULER_DB` (optional): path to BoltDB file; defaults to `scheduler.db` if unset
- `ADDR` (optional): HTTP listen address, default `:8080`

CLI flags (override env vars):
- `--api-key` (string): same as `VULTR_API_KEY`
- `--ntfy-url` (string): same as `NTFY_URL`
- `--basic-user`, `--basic-pass` (string)
- `--ui-token` (string)
- `--templates-dir` (string)
- `--db` (string): same as `SCHEDULER_DB`
- `--addr` (string): same as `ADDR`

Ports and files:
- HTTP: default `:8080` (configurable)
- Database: defaults to `scheduler.db` in working directory (configurable via `SCHEDULER_DB`/`--db`)


## UI Overview

Open `/` to manage schedules. The table shows:
- Instance label and defined windows (days and HH:MM ranges)
- Time zone
- Action outside window (`destroy`, `stop`, `stop+snapshot`)
- Instance state (from Vultr) and runtime status (internal state like snapshotting…)
- Last snapshot time and how long ago
- Next transition ETA
- Toggle to enable/disable the schedule
- Ops buttons: Details, Wake, Sleep, Delete

There are also buttons to Export JSON and Import JSON.


## Schedules and semantics

Each schedule controls one instance (by `InstanceID`), with:
- `TimeZone`: e.g. `Europe/Warsaw`, `UTC`, etc.
- `Windows`: one or more allowed active windows. Format:
  - `Days`: one of:
    - `*` for all days
    - CSV like `1,2,6` (0=Sun … 6=Sat)
    - Ranges like `1-5` (Mon–Fri) or wraparound like `5-1` (Fri–Mon)
  - `Start` and `End`: `HH:MM` (24h). `End` is exclusive. Crossing midnight windows are supported (e.g. `22:00` → `02:00`).
- `Action` outside windows:
  - `destroy`: destroy the instance; on next wake, create a new instance from latest snapshot with the same plan/region/label/hostname
  - `stop`: power off the instance; on wake, simply start it
  - `stop+snapshot`: stop the instance and create a snapshot; on next wake, restore latest snapshot (destroy/create if absent)
- `Enabled`: whether the scheduler acts on this schedule

Validation:
- Times must be strict `HH:MM`, 00–23:00–59.
- Overlapping windows per weekday are rejected.
- Day expressions are validated and can wrap across week end.

Runtime behavior (high level):
- Inside any active window: ensure the instance is running (start or restore+start if needed).
- Outside all active windows: perform the chosen sleep action.
- The scheduler loop runs continuously; UI shows live state and next transition time.

Snapshots:
- Snapshots are labeled using a prefix derived from `InstanceID`.
- `LastSnapshotAt` is tracked and shown in UI. During import the app can backfill this from existing snapshots.


## JSON import/export

Endpoints:
- Export current config: `GET /config/export` → JSON
- Import config: `POST /config/import` with `Content-Type: application/json`

UI provides buttons for both actions, but you can also use curl:
```bash
# Export
curl -sS http://localhost:8080/config/export -o schedules.json

# Import
curl -sS -X POST http://localhost:8080/config/import \
  -H 'Content-Type: application/json' \
  --data-binary @schedules.json
```

Schedule JSON shape (one item example):
```json
{
  "instance_id": "12345678-....",
  "label": "My VM",
  "region": "ams",
  "plan": "vc2-1c-1gb",
  "hostname": "my-vm",
  "time_zone": "Europe/Warsaw",
  "enabled": true,
  "snap_prefix": "snap-123...", 
  "windows": [
    {"days": "1-5", "start": "08:00", "end": "18:00"}
  ],
  "action": "stop+snapshot"
}
```
Fields like `runtime_status`, `instance_status`, `last_error`, and snapshot timestamps are managed by the app.


## HTTP endpoints

- `GET /` — Web UI
- `POST /save` — Create/update a schedule (form POST from UI)
- `POST /toggle` — Toggle `enabled`
- `POST /delete` — Delete a schedule
- `POST /actions/force-now` — Force immediate `wake` or `sleep` (form field `action`)
- `GET /api/status` — Lightweight JSON with runtime/next transition for UI polling
- `GET /config/export` — Export JSON configuration
- `POST /config/import` — Import JSON configuration
- `GET /healthz` — Health check (`ok`)
- `GET /metrics` — Prometheus metrics

Authentication guard:
- If `BASIC_USER` is set, Basic Auth is required with `BASIC_PASS`.


## Prometheus metrics

Exposed at `/metrics`:
- `vultr_scheduler_actions_total{action="wake|sleep|snapshot|..."}` — counter
- `vultr_scheduler_snapshot_duration_seconds` — histogram
- `vultr_scheduler_errors_total{where="component"}` — counter


## Notifications (ntfy)

If `NTFY_URL` is set, the app will POST messages to that topic with headers:
- `Title: Vultr Scheduler: <Level>`
- `Priority: 3/4/5` depending on level (`info`/`warn`/`error`)


## Persistence and backups

- The BoltDB file `scheduler.db` stores schedules and runtime data; back it up if needed.
- When running in Docker, mount a persistent volume to `/app` (or at least for the db file path).


## Security notes

- Put the app behind a reverse proxy with TLS in production.
- Enable either Basic Auth (or both) in non-private networks.
- Be careful with Import: it overwrites/updates schedules as provided.


## Development

```bash
go fmt ./...
go vet ./...
go build
```

The UI template lives at `templates/index.html`.


## License

MIT
