# End-to-End Testing

Unit tests (`go test ./...`) cover DevKit's Go logic. End-to-end tests run
the built binary against real tools: Docker, a LocalNet, and the `dpm` CLI.

They live in `e2e/` as Go tests called *journeys*. A journey uses only the
built binary, HTTP, Docker and the ledger API, and never imports `internal/`.
It checks each result outside DevKit: container state in Docker, contracts on
the ledger, and a request to every published URL.

| Journey | Package | Needs | Covers |
|---|---|---|---|
| `TestLifecycleCLI`, `TestLifecycleWeb` | `./e2e/lifecycle` | Docker | the LocalNet lifecycle, through the CLI and the Web UI API |
| `TestObservabilityShared` | `./e2e/observability` | Docker | the shared Prometheus and Grafana stack |
| `TestDAR` | `./e2e/dar` | Docker, `dpm` | building, uploading, vetting, inspecting, watching and removing DARs, through the CLI and the Web UI API |
| `TestToken` | `./e2e/token` | Docker | creating a token, then minting, transferring, allocating and burning it, and moving Amulet, with parties on the same and on different validators, through the CLI and the Web UI API |
| `TestConfigFile` | `./e2e/config` | Docker, `dpm` | starting a LocalNet from a config file through `dpm`, changing the file, checking the result with `config verify`, and the built-in `multi-sync` file through the Web UI API |
| `TestDPMProject` | `./e2e/dpm` | `dpm` | DevKit installed as a DPM component in a Daml project |

Journeys that start a LocalNet use the newest stable Splice release in the
catalogue. Set `DEVKIT_E2E_SPLICE_VERSION` to use another one.

## Running locally

Build the binary with the Web UI, then point the tests at it:

```sh
make ui
export DEVKIT_E2E_BIN="$PWD/bin/canton-devkit"
export DEVKIT_E2E_SURFACE="$PWD/SURFACE.txt"
export DEVKIT_E2E_COMPONENT="$PWD/packaging/component.yaml.tmpl"
```

A LocalNet journey needs Docker with at least 9 GB of free memory, and takes
5 to 20 minutes:

```sh
go test ./e2e/lifecycle -run 'TestLifecycleCLI$' -v -timeout 60m
```

The DPM journey needs [`dpm`](getting-started.md) on `PATH`, but not Docker:

```sh
go test ./e2e/dpm -run 'TestDPMProject$' -v
```

Without `DEVKIT_E2E_BIN`, `go test ./...` skips every journey. When it is
set, a missing tool fails the journey.

## Writing a journey

- Drive DevKit through the harness in `e2e/harness`: `CLI`, `StartWeb`, or
  `DPM`.
- Check the effect outside DevKit, then call `Verified` on the result with
  what was checked. A command or route in `SURFACE.txt` counts as covered only
  when a passing journey did this.
- Run a flow that exists on both surfaces through both the CLI and the Web UI
  API.
- Add the test to the list in `e2e/matrix/main.go`.

## Continuous integration

[`.github/workflows/e2e.yml`](../.github/workflows/e2e.yml) runs each journey
on its own GitHub-hosted runner:

- nightly, on demand, and before each release, on the newest patch of the two
  newest Splice release lines
- on PRs that change `e2e/`, `packaging/`, or `internal/` (except tests, `testdata/`, and Markdown)
- on any PR with the `run-e2e` label

PRs use only the newest stable release. `e2e/matrix` reads the releases from
the catalogue, so a new release line replaces the oldest one without a change
to the workflow.

The summary of each run lists the commands and routes in `SURFACE.txt` that a
passing journey verified, and those that none did.

[`.github/workflows/e2e-test-dpm-installation.yml`](../.github/workflows/e2e-test-dpm-installation.yml)
separately checks each week that the published DPM package installs.
