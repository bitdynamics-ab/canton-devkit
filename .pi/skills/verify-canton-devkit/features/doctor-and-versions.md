# Doctor and Splice versions

Doctor and Splice versions let an operator check host readiness for Canton LocalNet (Docker, Compose v2, disk, memory, ports) and inspect the curated Splice release catalogue from both the CLI and Web UI.

## Sub-features

- `doctor-cli` runs host preflight checks in JSON format and returns exit code `0` on pass or `2` on any failing check.
- `doctor-http` returns the same `PreflightReport` schema from `GET /api/doctor`.
- `doctor-invalid-version` rejects an uncurated Splice version with exit code `1` (CLI) and HTTP `400` (Web UI).
- `versions-cli-offline` lists the curated Splice catalogue without network calls.
- `versions-http` returns the curated Splice catalogue and `latest_alias` from `GET /api/splice/versions`.

## How to get to it (user POV)

- Run `canton-devkit localnet doctor [--format json] [--version <tag>] [--port-base <N>]` in a terminal.
- Open `/doctor` in the Web UI (backed by `GET /api/doctor`).
- Run `canton-devkit localnet versions [--offline] [--format json]` in a terminal.
- Open the Create LocalNet version picker in the Web UI (backed by `GET /api/splice/versions`).

## Driving it with control-devkit

Preconditions:

- An isolated verification session is running (`control-devkit.sh launch` and `control-devkit.sh doctor` passed).
- `jq` is installed on `PATH`.

- **CLI doctor report.** Run `.pi/skills/verify-canton-devkit/scripts/control-devkit.sh cli --evidence doctor-and-versions/doctor-cli.txt -- localnet doctor --format json`. Exit code is `0` (when host passes all checks) or `2` (when a host check fails); stdout is valid JSON containing `schema_version`, `ok` (boolean), and non-empty `sections`.
- **Web UI doctor report.** Run `.pi/skills/verify-canton-devkit/scripts/control-devkit.sh http --evidence doctor-and-versions/doctor-http.txt /api/doctor`. Status is `200`, `schema_version`, `ok`, and section count match the CLI output.
- **Invalid version guard (CLI).** Run `.pi/skills/verify-canton-devkit/scripts/control-devkit.sh cli --evidence doctor-and-versions/doctor-bad-version-cli.txt -- localnet doctor --version 9.9.9-nonexistent --format json`. Exit code is `1` and stderr names the unknown version.
- **Invalid version guard (Web UI).** Run `.pi/skills/verify-canton-devkit/scripts/control-devkit.sh http --evidence doctor-and-versions/doctor-bad-version-http.txt "/api/doctor?version=9.9.9-nonexistent"`. Status is `400` and the JSON error body references `GET /api/splice/versions`.
- **CLI versions catalogue (offline).** Run `.pi/skills/verify-canton-devkit/scripts/control-devkit.sh cli --evidence doctor-and-versions/versions-cli.txt -- localnet versions --offline --format json`. Exit code is `0` and stdout is JSON with `latest_alias` and a non-empty `versions` array of objects containing `tag`, `status`, and `commit`.
- **Web UI versions catalogue.** Run `.pi/skills/verify-canton-devkit/scripts/control-devkit.sh http --evidence doctor-and-versions/versions-http.txt /api/splice/versions`. Status is `200` and JSON contains `schema_version`, a non-empty `latest_alias`, and a non-empty `versions` array matching the curated tags.

## Gotchas

- `localnet doctor` exits `2` when any host check fails (for example, Docker daemon stopped or under 8 GB RAM); `GET /api/doctor` always returns HTTP `200` with `"ok": false` because a failing host is diagnostic data, not an HTTP error.
- `localnet versions` without `--offline` queries GitHub's unauthenticated API (60 req/hr limit) and degrades to catalogue-only with a stderr warning when offline or rate-limited. Use `--offline` for deterministic CLI checks.
- `GET /api/doctor?port_base=abc` must return HTTP `400`, not silently coerce to `0`.
