# Contributing to canton-devkit

Thanks for your interest in contributing! This document describes the conventions the project follows and what we look for in a pull request.

For anything non-trivial, please [open an issue](https://github.com/bitdynamics-ab/canton-devkit/issues) first to discuss the change. For bugs, use the [bug report template](https://github.com/bitdynamics-ab/canton-devkit/issues/new?template=bug_report.yml).

## Project Overview

canton-devkit is a CLI tool for managing Canton LocalNet developer environments. It provides a single workflow for starting, stopping, inspecting, and cleaning up Canton LocalNet instances.

The same binary runs standalone as `canton-devkit` and as a DPM component as `dpm`, so `dpm localnet <cmd>` and `canton-devkit localnet <cmd>` are the same command. This document uses both.

- **Language:** Go 1.26
- **CLI Framework:** Cobra
- **Module path:** `github.com/bitdynamics-ab/canton-devkit`

## Getting Started

```sh
git clone https://github.com/bitdynamics-ab/canton-devkit.git
cd canton-devkit
make build            # → ./bin/canton-devkit
make test             # run Go tests
make lint             # golangci-lint
make lint-boundaries  # Dune import and writer rules
make surface          # update SURFACE.txt (CLI, profiles, HTTP routes)
make frontend         # build the Web UI bundle (optional)
```

### Setup Web UI dev environment

To iterate on the `frontend/` UI, use the Vite dev server on port 5173.
Open **http://localhost:5173** (not `:7777`). Choose one of the two
setups below depending on whether you need live LocalNet data.

#### a. Real backend and real data

Run the Go API server and Vite side by side. Vite proxies `/api` and
`/events` to the backend on `:7777`. See `frontend/vite.config.ts`.
The proxy keeps `changeOrigin: false` so the browser `Origin` stays
aligned with `Host` and the CSRF gate accepts the request.

**Terminal 1:** backend API and SSE, from the repo root.

```sh
go run ./cmd/canton-devkit localnet ui --port 7777
```

**Terminal 2:** Vite dev server with hot reload.

```sh
cd frontend
npm install     # first run only; run `nvm use` to match .nvmrc
npm run dev
```

Live API data requires a running LocalNet (`dpm localnet up`).

If a custom frontend setup still trips
`Origin/Referer host does not match server`, restart the backend with
`--insecure-skip-origin-check` (prints a warning; Host allowlisting
still applies):

```sh
go run ./cmd/canton-devkit localnet ui --port 7777 --insecure-skip-origin-check
```

#### b. Mock data

For UI-only work without Go or LocalNet:

```sh
cd frontend
npm install     # first run only; run `nvm use` to match .nvmrc
npm run dev:mock
```

The Vite dev server serves mock API responses from
`frontend/mock/fixtures/` via middleware. No backend on `:7777` is
required. Mutations are in-memory only (reset on server restart).

To refresh fixtures from a live instance:

```sh
# With real backend + LocalNet running (setup a):
npm run mock:seed -- --instance <name> [--as demo]
```

#### Notes

- You do **not** need `make frontend` for either setup; that target only
  builds the production bundle embedded into the Go binary. The
  placeholder-bundle warning printed at `localnet ui` startup is
  expected in setup **a** since the browser loads the Vite dev server.

## Architecture

The codebase follows the [Dune method](https://github.com/Dahhrk/dark-factory/blob/main/docs/dune-method.md): a contributor (human or agent) arrives with a narrow task and a few nearby files, so the locally obvious change must also be the globally correct one. Conventions live in structure and CI, not in review comments.

### Layout

```
internal/platform/      shared, feature-agnostic packages (registry, docker, splice, canton, api/types, telemetry, term, skills, exitcode, outputformat, httpjson, idempotency, instancename, invocation, darops, stream, containers, sidecars, vhost, envkey, preflight, uiports, httpsec, feature, darfile, progress, buildinfo, localnetconfig, localnetconfig/render, participants, validatorflag)
internal/features/<f>/  one owned folder per feature: engine, CLI command, HTTP handler, types, tests
internal/app/           wiring generated from every feature.go; the only package that imports features
internal/cli/           CLI surface; internal/cli/localnet/localnet.go adds the commands internal/app returns
internal/ui/            Web UI server; internal/ui/router.go mounts the routes internal/app returns
```

`internal/features/lifecycle/` owns instance state: the engine, the lifecycle verbs (`up`, `down`, `status`, ...) and the `/api/instances` routes.

### Feature folder

Start a feature with `make feature NAME=<f>` (`ARGS="--deps Fn1,Fn2"` adds `deps.go`). It creates and wires the folder below, ready to build, test, and lint:

- `internal/features/<f>/`, package `<f>`, one package.
- `feature.go` is reserved: `func Feature() feature.Feature` returns the `internal/platform/feature` contract. It lists each top-level command with its `localnet --help` section, rank, and summary, the `Mount` for its routes, the compose profiles it owns (`localnet up --profile` accepts every feature's), the progress operations it reports, and any work that runs while `localnet ui` serves. Rank orders the help within a section, so pick one no other command in that section uses.
- `go generate ./internal/app` runs `scripts/dune/wire`, which reads every `feature.go` and rewrites `internal/app/features_gen.go`. Commit that file; a test fails when it is stale. Wiring a feature edits no other file.
- Usage counters need no telemetry edit. Commands and `localnet token` subcommands are read from the command tree. A feature with a Web UI screen lists it under `Screens` in `feature.go`: the counter name, its navigation pages, and the API routes that mean the screen is in use. The longest matching route wins, so a new route under `/api/instances` counts as `instances` until a screen claims it.
- `cli.go`: `func Command() *cobra.Command` returns the feature's top-level command.
- A second top-level command gets its own `func <Name>Command() *cobra.Command` in `cli.go` and its own entry in `feature.go`, as `snapshot.RestoreCommand(deps)` does. When no command carries the feature's name, every top-level command is a `<Name>Command()`, as `ledger.ContractsCommand()` and `ledger.TxCommand()` are.
- `http.go`: `func Mount(mux *http.ServeMux)` registers the feature's routes. Add a parameter only for a dependency the feature needs.
- A feature that reports progress declares its `progress.Operation` and `progress.Step` values in its own folder, as `snapshot/operations.go` does, and lists the operations in `feature.go`. A test fails until `frontend/src/api.ts` has the same names and labels.
- Engine and domain logic go in plainly named files in the same package. Tests sit next to the code they test, in package `<f>`, named after it (`cli_test.go` tests `Command`).
- Export only what the wiring calls.
- Exit codes, `--format` validation, instance-name arguments, and JSON responses come from `internal/platform/exitcode`, `internal/platform/outputformat`, `internal/platform/instancename`, and `internal/platform/httpjson`.
- A message that tells the user to run a command starts it with `invocation.Name()`, so it says `dpm` or `canton-devkit` as they launched it. A test fails on a hardcoded name.
- A feature never imports `internal/app`, `internal/cli`, `internal/ui`, or anything under `internal/features/`, including its own path. Only `internal/app` imports features. `make lint-boundaries` fails on each.
- Lifecycle behavior the feature needs arrives as `type Deps struct` of function fields in `deps.go`, and `feature.go` takes it as `func Feature(deps Deps)`, as `observability` does. The generator fills each field from `lifecycle.<Name>` and fails when no lifecycle function has that name and type. Deps hold only lifecycle functions, named after them; a dependency from anywhere else is an architecture change. Lifecycle itself has no Deps.
- Move with `go run ./scripts/dune/move` and a spec under `scripts/dune/moves/`. `scripts/dune/moves/skills.txt` is the example.

### Rules

1. **The conventional path takes fewer decisions than a shortcut.** Run `make feature NAME=<f>`. Do not invent a new layout.
2. **Forbidden dependencies fail mechanically.** Platform never imports features, CLI, or UI. A feature never imports another feature; move the shared piece to platform instead. `make lint-boundaries` enforces this.
3. **Every durable value has one writer.** Instance state (`registry.State`) is written only by the lifecycle engine in `internal/features/lifecycle`. Other features write their fields through a named function on the owner, never by calling `registry.Write` or `registry.Delete` themselves, and never locate its files with `registry.PathFor` or `registry.DataDirFor`.
4. **New work adds files, not branches in shared roots.** A new feature is a new folder. Do not grow switch statements, god files, or central lists that every feature edits. `go run ./scripts/dune/check` (part of `make test`) fails on a progress step or operation in platform that fewer than two features use, a `registry.State` field that only the registry touches, a list that retypes another package's exported constants, shared code that types out three or more command, route or feature names, and a runtime string converted to a name that telemetry counts.
5. **Declare a name once and derive every other use.** Read commands from the command tree, and everything else from what each `feature.go` declares. If a test exists only to keep two Go lists equal, delete one list.
6. **Exceptions are architecture changes.** An exception is an explicit entry in `.golangci.boundaries.yml` with a linked issue, reviewed as its own PR. Never a comment, a `//nolint`, or a one-off workaround inside a feature.

If you catch yourself giving the same review comment twice, encode it as a lint rule, type, test, or generator instead.

### Other contracts

- **Entry point:** `cmd/canton-devkit/main.go`
- **Endpoint URLs:** Every web UI and ledger API URL we show or export (`localnet env`, `localnet status`, the `up` welcome screen, the Web UI) uses an instance-scoped host, `<service>[.<role>].<instance>.localhost`, never bare `localhost`. The names stay unambiguous when several LocalNets run. If a host has no route, add it under `assets/nginx/`; do not change the URL. Postgres, the participant admin API, metrics, Grafana, and Prometheus have no gateway route and stay on `localhost`.
- **DPM contract:** The CLI must dispatch correctly from an argv slice with no reliance on `argv[0]` or environment variables. The `TestRunIsArgvOnly` test guards this contract and must not be broken.

## Code Change Rules

### Fail safe by default

When a check, filter, permission, or cleanup meets a case it does not recognise, or fails, it must take the safe path: run the check, deny the access, keep the data, report the error.

- List the exceptions that get the risky treatment, never the cases that get the safe one.
- Do not hide errors from a safety step (`|| true`, `2>/dev/null`, an ignored `err`).
- Add a test for an unrecognised input and one for a failure.
- If the safe path costs too much, say so in the PR and let the reviewer decide.
- Protect private data where it enters: accept only fixed values, and do not rely on a list to filter it later. A telemetry `Record` function for a fixed name takes a named string type, as `RecordScreen` does, so passing a string variable does not compile. Never pass telemetry a value the user typed, such as an argument, a flag value or an instance name.

### CLI ↔ Web UI parity

**Any user-facing feature must land on BOTH the CLI and the Web UI surface when it applies to both.** This is a core project convention. Single-surface features are a long-term debt: an operator who learns the feature in one place can't find it in the other, and the surfaces drift in subtle ways (different validation, different error shapes, different timeouts).

When adding or changing a feature, ask:

1. **Is this a per-instance operation a user might want from either surface?** (start / stop / restart / scrub / log tail / health probe / per-container action / pre-flight check / reconcile / etc.) → wire both.
2. **Is it a pure-backend internal detail?** (registry locking, atomic-write semantics, hub topic naming) → backend only.
3. **Is it a pure-UI affordance?** (modal animations, layout, color palette) → frontend only.

If unsure, default to "both."

When the work spans both:

- **Share the data shape** via `internal/platform/api/types/` so the CLI's `--json` flag and the Web UI's REST/SSE payload emit the same Go struct. Drift between the two shapes is what `internal/platform/api/types/schema_pin_test.go` exists to catch.
- **Share the business logic** by putting it in the feature's engine and calling it from both the CLI command and the HTTP handler. Code that more than one feature needs goes to platform (see "Architecture"). Do not duplicate the logic in a feature's `cli*.go` and `http*.go` files.
- **Mirror the verbs.** If the UI gets `POST /api/instances/{name}/containers/{c}/restart`, the CLI should get `dpm localnet container restart <inst> <c>`. The CLI name is a wrapper around the same handler logic; both pass through the same shared function.
- **Mirror the guards.** If the Web UI refuses to start an instance because Docker is unreachable, `dpm localnet up` must refuse it with the same preflight code. If one surface warns about low memory, the other warns too. Don't let one surface be lenient where the other is strict.

**When you can't reach parity in the same PR**, file a follow-up issue and link it from the PR. Never close out a feature as "done" while one surface is silently missing it.

### CLI & HTTP surface naming

Public command names, flags, HTTP route paths, and wire schemas become compatibility commitments once released.

- **Confirm new public surfaces before implementing.** Before building or porting new CLI commands, flags, HTTP routes, config schemas, or breaking wire changes, align on the exact names and contracts first. Treat an unshipped branch or PoC as an implementation reference, not a UX spec.
- **Name surfaces after what the user wants or what will happen to them, not how DevKit does it.** Do not expose internal package names or steps. Canton terms such as `validator`, `synchronizer` and `vet` are fine. If a command or flag can delete data, its name or help text says so.
- **Reuse an existing command or flag when the meaning is the same.** Use the established flags (`-f`/`--file`, `--format`, `--progress`, `--name`) instead of command-specific synonyms. Do not give an existing flag a second meaning. When you add a new one, say in the PR why no existing one fits.
- **Justify new subcommands against flags on existing commands.** Prefer a flag on an existing command unless the operation has distinct semantics (such as running without Docker or without a live instance).
- **Keep `SURFACE.txt` current.** Run `make surface` after any change to CLI commands, flags, compose profiles, or HTTP routes and commit `SURFACE.txt`. Its diff shows every public surface change in review, and `make test` fails when it is stale.

### Docker Compose teardown must be `-p`-only

Teardown (`down`, `clean`, and Web UI **Stop**) uses `ComposeRunner.Stop` or `ForceStop`, which pass only `-p <project>`. Never pass `-f`, `--env-file`, or `--profile` to `docker compose down` or `stop`.

Every Splice service sits behind a compose profile. With `-f` present, compose [filters by profile](https://docs.docker.com/compose/how-tos/profiles/#stop-application-and-services-with-specific-profiles) and acts on zero services. The command exits 0 and leaves every container running.

- `TestStopTeardownIsProjectLabelOnly` pins the teardown path.
- `restart`, `pause`, `unpause`, and `ps` need the `-f` model, so they replay the saved profiles through `composeProfiles(state)`. `compose_profiles_test.go` pins this.
- A command that names a service, such as `docker compose -p <project> stop <service>`, is exempt. Naming a service bypasses profile filtering.

### Testing Requirements

- **All bug fixes must include regression tests**
- **All new code must be tested**
- Run tests before submitting: `make test`
- Testing pattern: inject `bytes.Buffer` into the `App` struct for stdout and stderr. Tests must have no process-global side effects.
- **Coverage goal:** Test coverage should not decrease. Check with:
  ```bash
  go test -covermode=atomic -coverprofile=coverage.out ./...
  go tool cover -func=coverage.out
  ```

  Coverage is not yet enforced in CI, but is a goal to work toward. All lines of code touched by changes should be covered by tests.

### End-to-end tests

`e2e/` drives the built binary against a real LocalNet and checks results through Docker, the ledger API, and HTTP. It never imports `internal/`.

- One journey runs through both the CLI and the Web UI API, so a surface that drifts fails.
- Journeys use the newest stable release in the Splice catalogue. Set `DEVKIT_E2E_SPLICE_VERSION` to use another one.
- A command or route in `SURFACE.txt` counts as covered only when a passing journey calls `Verified` on it after checking its effect. The workflow summary lists what is not covered.

```sh
make ui
DEVKIT_E2E_BIN="$PWD/bin/canton-devkit" DEVKIT_E2E_SURFACE="$PWD/SURFACE.txt" \
  go test ./e2e/lifecycle -run 'TestLifecycleCLI$' -v -timeout 60m
```

### Linting & Formatting

- Run before submitting: `make lint` and `make lint-boundaries`
- Uses golangci-lint v2.12.2 (must match CI version)
- Enabled linters and formatters live in `.golangci.yml`. Boundary rules live in `.golangci.boundaries.yml`.
- Pre-commit hook available: install with `uvx pre-commit install`

### Build

- Build the binary: `make build`
- Version is injected at build time via `-ldflags "-X main.version=$(VERSION)"`
- Output goes to `bin/`

### Code Style

- Follow standard Go conventions
- Keep packages short, helpers unexported
- Cobra command builders return `*cobra.Command`
- `App` struct uses dependency injection for `io.Writer` (testability)

### Comments

Do not add comments by default. No narration or why-comments.

Allowed only:

- Legal / license headers
- Public API doc comments that define a contract
- Issue/RFC links that state a constraint code cannot express
- Behavior forced by an external dependency, platform, vendor, or protocol we cannot reshape

Encode other constraints in types, names, tests, or CI.

Rationale: [Lauren Tan (@poteto) on comments](https://x.com/poteto/status/2110758788525621282).

## CI Pipeline

- Build CI jobs (`test`, `mockup-syntax`, `lint`, `lint-boundaries`, `frontend`) run on `[self-hosted, Linux]` runners on every PR and push to `main`, and are skipped when only the non-code paths in `scripts/ci/code-changed.sh` changed. Commit checks run on `ubuntu-latest` on every PR.
- Cross-platform validation lives in `.github/workflows/release.yml`.
- End-to-end journeys (`.github/workflows/e2e.yml`) run on `ubuntu-24.04`: each one needs a clean Docker host with about 9 GiB of free memory, and journeys run in parallel. They run nightly, on demand, and on PRs that change `e2e/`, `packaging/`, or `internal/` (except tests, `testdata/`, and Markdown). Add the `run-e2e` label to run them on any other PR.
- All GitHub Actions must be SHA-pinned (no floating tags like `@v4`)

## Commit Messages

- Commit messages must explain **why** the change is needed
- Keep messages clear and informative

## Commit signatures

- Sign with a GPG or SSH key registered to the commit author under
  GitHub → Settings → SSH and GPG keys (**Signing keys**, not only Authentication).
- Enable signing locally (`git config commit.gpgsign true`, and for SSH:
  `gpg.format ssh` + `user.signingkey` pointing at your public key).

```sh
# After your signing key is registered on GitHub:
git rebase --exec 'git commit --amend --no-edit -S' origin/main
git push --force-with-lease
```

## PR Checklist

Before submitting:

1. Tests pass (`make test`)
2. Lint passes (`make lint` and `make lint-boundaries`)
3. Relevant documentation added/updated
4. PR title is clear and understandable
5. **CLI ↔ Web UI parity:** if the change touches a user-facing feature, both surfaces are updated (or a follow-up issue is filed and linked from the PR). See "CLI ↔ Web UI parity" rule above.
6. **Surface manifest:** if CLI commands, flags, compose profiles, or HTTP routes changed, `make surface` was run and `SURFACE.txt` is up to date.
