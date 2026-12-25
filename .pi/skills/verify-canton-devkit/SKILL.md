---
name: verify-canton-devkit
description: "Verify canton-devkit CLI and Web UI behavior end-to-end against an isolated binary, loopback Web UI server, and disposable registry. Use after modifying CLI commands, REST/SSE handlers, Web UI screens, or LocalNet lifecycle logic to prove user-facing behavior with captured evidence."
---

# Verify canton-devkit

`canton-devkit` exposes two user-facing surfaces that must stay in parity:

1. **CLI:** `./bin/canton-devkit localnet <cmd>` (interchangeable with `dpm localnet <cmd>`).
2. **Web UI + REST/SSE API:** `./bin/canton-devkit localnet ui` serving the embedded Vite/React SPA (`/`), REST endpoints (`/api/*`), liveness probes (`/healthz`, `/api/version`), and SSE stream (`/events`) on loopback (`127.0.0.1`).

Use the helper script `.pi/skills/verify-canton-devkit/scripts/control-devkit.sh` to launch an isolated session, run health checks, drive both surfaces, capture proof artifacts, and tear down cleanly. Read [features/README.md](./features/README.md) before driving a feature.

## Isolation

Concurrent verification runs are safe when isolated:

- `CANTON_DEVKIT_REGISTRY` is set to `./.tmp/verify-canton-devkit/<run-id>/registry` so verification never reads or mutates `~/.canton-devkit/localnet/`.
- `CANTON_DEVKIT_TELEMETRY_DIR` is set to `./.tmp/verify-canton-devkit/<run-id>/telemetry`.
- `localnet ui --port 0 --host 127.0.0.1` binds an OS-assigned free loopback port, avoiding collisions with a user's port `7777` server.
- Live Docker LocalNet journeys use unique instance names (`verify-<run-id>`) and auto-allocated ports, and must be torn down before cleanup completes. Never drive or stop an instance outside `$CANTON_DEVKIT_REGISTRY`.

## Launch

Build the binary and start an isolated Web UI server on an ephemeral loopback port:

```bash
.pi/skills/verify-canton-devkit/scripts/control-devkit.sh launch
```

Options:

- `--ui-bundle`: runs `make ui` (`make frontend && make build`) so the binary embeds the real Vite/React SPA instead of the Go-only placeholder `internal/ui/dist/index.html`. Required when verifying frontend assets. Note: `make frontend` overwrites the tracked placeholder `internal/ui/dist/index.html`; restore it with `git checkout -- internal/ui/dist/index.html` before committing Go-only changes.
- `--no-build`: reuses the existing `./bin/canton-devkit` binary.
- `--run-id <id>`: pins the run identifier instead of generating `<utc-timestamp>-<pid>`.

Readiness requires all three signals (handled automatically by `launch`):

1. The server prints `Web UI listening` with its resolved `http://127.0.0.1:<port>/`.
2. `GET /healthz` returns `200 OK` with body `ok`.
3. `GET /api/version` returns `200 OK` with `name` set to `canton-devkit` and a numeric `schema_version`.

## Doctor

Run this read-only check before driving features or whenever behavior looks unexpected:

```bash
.pi/skills/verify-canton-devkit/scripts/control-devkit.sh doctor
```

It confirms:

- The exact `UI_PID` started by this run is alive.
- `./bin/canton-devkit` exists and matches the build commit recorded at launch.
- `GET /healthz` and `GET /api/version` answer on the bound `UI_URL` with the `schema_version` the frontend expects (`SCHEMA_VERSION` in `frontend/src/api.ts`).
- `CANTON_DEVKIT_REGISTRY` points inside `./.tmp/verify-canton-devkit/` (not `~/.canton-devkit/localnet/`).
- The evidence directory exists, and reports whether `BUNDLE_MODE` is `placeholder` or `real`.

## Drive

Drive CLI commands and Web UI HTTP/SSE endpoints through `control-devkit.sh`:

```bash
# CLI command (runs with isolated CANTON_DEVKIT_REGISTRY and NO_COLOR=1)
.pi/skills/verify-canton-devkit/scripts/control-devkit.sh cli \
  --evidence <feature>/<name>.txt -- localnet doctor --format json

# Web UI REST call (GET)
.pi/skills/verify-canton-devkit/scripts/control-devkit.sh http \
  --evidence <feature>/<name>.http.txt /api/doctor

# Web UI REST call (POST — automatically sets Origin: $UI_URL to exercise real CSRF check)
.pi/skills/verify-canton-devkit/scripts/control-devkit.sh http \
  --evidence <feature>/<name>.http.txt \
  -X POST -d '{"target":"claude","dir":"..."}' /api/skills/install
```

Never start `localnet ui` with `--insecure-skip-origin-check` during verification. To test CSRF rejection, pass `--origin none` or `--origin http://evil.example` to `control-devkit.sh http`. To test DNS-rebinding protection, pass `--host evil.example:7777`.

Consult [features/README.md](./features/README.md) and the matching feature file for exact commands, preconditions, and assertions.

## Evidence

Proof artifacts are written under:

```text
./artifacts/verify-canton-devkit/<run-id>/<feature>/
```

Evidence is git-ignored. `env` and `creds` output contains LocalNet JWTs, so do not paste it into pull requests or issues.

Proof standards:

- Exercise real user entry points on both CLI and Web UI surfaces when a feature spans both. Never rely on internal test seams or `--insecure-skip-origin-check`.
- Capture both the action and the resulting state: CLI proofs record exact command, exit code, stdout, and stderr; HTTP proofs record method, URL, headers, status code, and body.
- Verify side effects alongside visible output (files created on disk, registry `state.json`, Docker containers stopped/removed, or a second read-only view confirming stored state).
- If a precondition is unmet (for example, Docker lacks 8 GB RAM for a full LocalNet boot), report the journey as failed or blocked with the exact command and unmet precondition. Never weaken assertions to make a run pass.

## Cleanup

Tear down the session after every run, including failed runs:

```bash
.pi/skills/verify-canton-devkit/scripts/control-devkit.sh cleanup
```

Cleanup:

- Runs `localnet remove --force` for each instance in this run's isolated `CANTON_DEVKIT_REGISTRY`. If removal fails, cleanup exits non-zero and keeps the scratch directory; fix the cause and rerun it.
- Sends `SIGTERM` (then `SIGKILL` after 5s) only to the exact `UI_PID` launched by this run. Never kills by process name.
- Removes `./.tmp/verify-canton-devkit/<run-id>/`.
- Preserves `./artifacts/verify-canton-devkit/<run-id>/` intact so proof artifacts survive teardown.

## Helpers

- [scripts/control-devkit.sh](./scripts/control-devkit.sh): executable harness implementing `launch`, `doctor`, `cli`, `http`, and `cleanup`. Run `scripts/control-devkit.sh --help` for full usage.
