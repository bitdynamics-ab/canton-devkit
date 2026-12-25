# Instance lifecycle

Instance lifecycle lets a user spin up a named Canton LocalNet stack, inspect its status and wiring (`env` / `creds`), pause or stop it, and tear it down cleanly from both the CLI and Web UI.

## Sub-features

- `lifecycle-list-empty` reports an empty instance list in a fresh isolated registry.
- `lifecycle-up` creates and starts a named LocalNet instance with preflight checks and readiness wait.
- `lifecycle-inspect` returns status, endpoints, party IDs, and JWTs via `status`, `env`, `creds`, and `GET /api/instances/{name}`.
- `lifecycle-pause-resume` pauses and resumes containers without losing ledger state.
- `lifecycle-down-remove` tears down all profile-gated containers using `-p`-only compose teardown and removes instance state.

## How to get to it (user POV)

- Run `canton-devkit localnet list|up|status|env|creds|pause|resume|stop|start|down|remove` in a terminal.
- Open `/` (Dashboard) or `/instances` in the Web UI (backed by `/api/instances` and `/api/instances/{name}/*`).

## Driving it with control-devkit

Preconditions:

- An isolated verification session is running (`control-devkit.sh launch` and `control-devkit.sh doctor` passed).
- Docker daemon is running with Compose v2, at least 8 GB free RAM, and at least 20 GB free disk (`localnet doctor` exits `0`).
- Choose a unique instance name for the run, for example `INST="verify-${VERIFY_RUN_ID##*-}"` (lowercase DNS label).

- **Baseline empty list (CLI + Web UI).** Run `.pi/skills/verify-canton-devkit/scripts/control-devkit.sh cli --evidence instance-lifecycle/list-empty-cli.txt -- localnet list --format json` and `.pi/skills/verify-canton-devkit/scripts/control-devkit.sh http --evidence instance-lifecycle/list-empty-http.txt /api/instances`. Both return `0` / `200` with an empty instances list.
- **Create and start instance.** Run `.pi/skills/verify-canton-devkit/scripts/control-devkit.sh cli --evidence instance-lifecycle/up.txt -- localnet up "$INST"`. Exit code is `0` after readiness wait (~90s) and `state.json` is written under `$CANTON_DEVKIT_REGISTRY/$INST/state.json`.
- **Inspect via CLI and Web UI.** Run `.pi/skills/verify-canton-devkit/scripts/control-devkit.sh cli --evidence instance-lifecycle/status.txt -- localnet status "$INST" --format json`, `.pi/skills/verify-canton-devkit/scripts/control-devkit.sh cli --evidence instance-lifecycle/env.txt -- localnet env "$INST"`, and `.pi/skills/verify-canton-devkit/scripts/control-devkit.sh http --evidence instance-lifecycle/detail-http.txt "/api/instances/$INST"`. Both surfaces show status `running`, populated ports (`participant_ledger_app-provider`, etc.), and party/JWT wiring.
- **Pause and resume.** Run `.pi/skills/verify-canton-devkit/scripts/control-devkit.sh http --evidence instance-lifecycle/pause-http.txt -X POST "/api/instances/$INST/pause"` followed by `-X POST "/api/instances/$INST/resume"`. Both return `204` and `GET /api/instances/$INST` reflects the state transitions.
- **Tear down and remove.** Run `.pi/skills/verify-canton-devkit/scripts/control-devkit.sh cli --evidence instance-lifecycle/down.txt -- localnet down "$INST"` and `.pi/skills/verify-canton-devkit/scripts/control-devkit.sh cli --evidence instance-lifecycle/remove.txt -- localnet remove "$INST"`. Exit codes are `0`, `docker ps -a --filter "label=com.docker.compose.project=..."` shows zero containers for the instance, and `GET /api/instances` is empty again.

## Gotchas

- `localnet remove` has no `--yes` flag. A running instance needs `down` first or `--force` when stdin is not a terminal.
- `localnet up` requires ~8 GB free Docker RAM, ~20 GB free disk, and image pulls on first run (~90s boot). If `localnet doctor` fails preflight, report this feature as blocked with the doctor output rather than weakening checks.
- Instance names must be valid DNS labels (lowercase `a-z`, `0-9`, hyphens, 1-63 chars, no leading/trailing hyphen).
- Teardown must leave zero containers behind for the instance's compose project; verify with `docker ps -a` alongside the CLI exit code.
