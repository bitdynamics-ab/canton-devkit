# Canton LocalNet lifecycle

**Canton LocalNet** is a multi-validator local Canton Network for
development and integration testing (sequencers, mediators, participants,
and Splice apps in Docker). It is not a production deployment path.

**Canton DevKit** is a single-binary tool that runs and operates that
upstream Splice LocalNet stack. It gives you a CLI
(`canton-devkit localnet <command>`, or `dpm localnet <command>` under DPM)
and an embedded Web UI for the same operations — without hand-assembling
Compose files.

This guide walks the full lifecycle: bring an instance up, inspect it,
run several at once, and clean up. See
[Installation & Getting Started](getting-started.md) first if you
haven't installed DevKit yet. Hackathon teams: the
[HackCanton Season 3 starter](hackcanton-s3.md) is install, one working
example, and common breaks. For short answers (definition, start steps,
DevKit vs cn-quickstart), see the [FAQ](faq.md).

## Zero to running LocalNet

```bash
# 1. Check the host (no changes made)
canton-devkit localnet doctor

# 2. Start a named LocalNet (downloads Splice on first run; waits for readiness)
canton-devkit localnet up --name demo

# 3. Inspect it — endpoints, health, credentials
canton-devkit localnet status --name demo

# 4. Export endpoints for your app/tests
eval "$(canton-devkit localnet env --name demo)"

# 5. Upload a DAR
canton-devkit localnet dar upload ./my-app.dar --instance demo

# 6. Watch live contracts. DevKit auto-discovers the participant
#    endpoint and JWT from the registry (--endpoint host:port only
#    overrides it; the captured port is shown under
#    "participant_ledger_app-user" in `status` output).
canton-devkit localnet contracts watch --name demo

# 7. Tear it down
canton-devkit localnet down --name demo
```

Replace `canton-devkit` with `dpm` if you installed via the DPM
component. `up` waits for the stack to become healthy (Splice
onboarding can take several minutes on a cold start) and prints the
service endpoints and credential locations when ready.

## Running two LocalNets at once

```bash
canton-devkit localnet up --name alpha
canton-devkit localnet up --name beta
canton-devkit localnet list           # both instances + their state
```

Each named instance gets its own deterministic compose project,
network, and host ports, so they don't collide.

### Explicit, deterministic ports (`--port-base`)

By default DevKit **auto-allocates** host ports — the simplest path, and
it never conflicts because the kernel hands out free ports. When you need
a **fixed, predictable** port map instead — reproducible CI layouts, or
multiple instances at known offsets — pin a base:

```bash
canton-devkit localnet up --name alpha --port-base 20000   # services at 20000+N
canton-devkit localnet up --name beta  --port-base 30000   # services at 30000+N
```

Each service lands on `base + N`, identically across runs and machines.
Every derived port must be free or `up` fails fast (no silent fallback) —
so the layout you asked for is the layout you get. Pre-flight a base
before bringing anything up:

```bash
canton-devkit localnet doctor --port-base 20000   # are 20000..20000+services free?
```

The same control is available in the Web UI's **New instance** dialog
under *Advanced → Fixed port base*.

## A second synchronizer (`--profile multi-sync`)

Splice 0.8 and later ship a `multi-sync` Compose profile that adds an
`app-synchronizer` next to the Global Synchronizer. DevKit enables it with
the profile flag, or with **Add an app-synchronizer** in the Web UI's
**New instance** dialog:

```bash
canton-devkit localnet up --name multi --version 0.10.2 --profile multi-sync
```

`up` starts every service except the profile's two one-shot containers
(`multi-sync-startup`, `multi-sync-ready`), waits for those services to
be healthy, then runs the one-shots. They bootstrap the app-synchronizer and connect
`app-provider` and `app-user` to it; `sv` stays on the Global
Synchronizer only. The extra step shows as `bootstrap_synchronizers` in
`--progress json` output and in the Web UI. `status` lists the
instance's synchronizers in its header line.

`localnet start` and `localnet restart` run the bootstrap again once the
services are healthy, and leave an already bootstrapped synchronizer as it
is. With `--no-wait`, and from the Web UI's **Start** button, which does
not wait, the bootstrap step is skipped.

If the bootstrap fails, `up` exits with the error code
`SYNCHRONIZER_BOOTSTRAP_FAILED` and the last lines of the one-shot's log.
Read the full log with:

```bash
canton-devkit localnet logs multi --service multi-sync-startup --tail all
```

To allocate a party on the app-synchronizer instead of the Global
Synchronizer, pass its alias (or synchronizer id) to `party new`. Repeat
`--synchronizer` to host the same party on both. The Web UI's **Parties**
dialog offers the same choice when the participant is connected to both:

```bash
canton-devkit localnet token party new bob --instance multi --synchronizer app-synchronizer
```

```bash
canton-devkit localnet token party new carol --instance multi --synchronizer global --synchronizer app-synchronizer
```

By default `dar upload` vets a DAR on every synchronizer each selected
participant is connected to, and `dar build-upload` and `dar watch` do the
same for their participant: the upload vets it on the first, and DevKit
vets the same package on each of the others. Pass `--synchronizer`
(repeatable) to vet on fewer; the Web UI's DAR upload bar has the same
choice. `dar remove` needs `--synchronizer` on a participant connected to
both, so it only unvets where you name; add `--dry-run` to see what it
would unvet first:

```bash
canton-devkit localnet dar upload ./my-app.dar --instance multi --synchronizer app-synchronizer
```

```bash
canton-devkit localnet dar remove <main-package-id> --instance multi --synchronizer app-synchronizer
```

`dar list --vetting` shows where each DAR is vetted, one cell per
participant@synchronizer; `--synchronizer` keeps only the synchronizers
you name, as the synchronizer filter above the Web UI's DAR table does.
`dar vet` vets a DAR that is already uploaded on more synchronizers, and
`--dry-run` lists the packages it would add, dependencies included,
without changing anything. The Web UI's DAR screen shows the same cells
and toggles each one; **Preview** on a cell lists the packages the toggle
would add or remove on that participant@synchronizer without changing
anything, and **Apply** makes the change. `dar vet`, `dar remove` and the
Web UI make the change through the participant's Ledger API, so they
report the same packages:

```bash
canton-devkit localnet dar list --instance multi --vetting
```

```bash
canton-devkit localnet dar vet <main-package-id> --instance multi --synchronizer app-synchronizer --dry-run
```

Splice versions before 0.8 have no `multi-sync` profile; `up` refuses the
flag on them before any container starts.

## Pause, stop, or tear down

DevKit gives you three ways to make an instance stop doing work, each
trading resource savings against restart cost. All three have symmetric
"undo" commands and identical Web UI buttons on the instance detail card.

| Command | What it does | Containers | Volumes/state | Resume with | Restart cost |
| --- | --- | --- | --- | --- | --- |
| `localnet pause` | Freezes containers in place (`docker compose pause`) | Kept, paused | Kept | `localnet resume` (alias `unpause`) | Instant — processes thaw |
| `localnet stop` | Gracefully stops containers (`docker compose stop`) | Kept, stopped | Kept | `localnet start` | Fast — containers restart |
| `localnet down` | Stops **and removes** containers (`docker compose down`) | Removed | Kept | `localnet up` | Slow — recreates the stack |

Notes:

- **Pause** holds RAM (containers still resident) but frees CPU — best
  for a short break where you want to jump straight back in.
- **Stop** releases both CPU and the container runtime while keeping the
  containers on disk, so `start` skips image pulls and stack recreation.
- **Down** frees everything except your data volumes; `up` rebuilds the
  stack from the recorded version and profiles. `localnet start` on an
  instance whose containers are already gone transparently falls back to
  a full `up` for you.
- `localnet remove` (alias: `clean`, below) is the only command that
  removes **data volumes and registry state** — it is not part of the
  reversible set.

**Most common choices:**

- Stepping away for a few minutes → `pause` / `resume`.
- Done for the day, want a fast start tomorrow → `stop` / `start`.
- Freeing the machine or resetting the containers → `down` / `up`.
- Throwing the instance away entirely → `remove`.

## Check a running instance (`localnet check`)

`localnet doctor` checks the host before `up`. `localnet check` checks a
running instance end to end:

```bash
canton-devkit localnet check ci
canton-devkit localnet check ci --format json
canton-devkit localnet check ci --wait 10m      # retry every 5s until it passes
canton-devkit localnet check ci --only participant.app-provider,containers
```

| Check ID | Passes when |
| --- | --- |
| `host.docker` | The Docker daemon answers. |
| `registry.state` | The instance record reads and the instance is running. A generated file changed since `up` is a warning. |
| `containers.present` | Every service in the instance's compose model has a container. |
| `containers.healthy` | Every container is running and healthy, or is a one-shot that exited 0. |
| `ports.published` | Every captured host port accepts a TCP connection. |
| `participant.<name>.ledger` | `GET /v2/version` on the participant's JSON Ledger API answers with the instance's token. |
| `participant.<name>.auth` | `GET /v2/authenticated-user` accepts the token. |
| `participant.<name>.synchronizers` | `GET /v2/state/connected-synchronizers` lists every synchronizer the participant should be on. |
| `validator.<name>.readyz` | The validator app's `/api/validator/readyz` answers. |
| `ui.<key>` | The wallet UI answers HTTP. A UI that does not answer is a warning. |
| `declared.*` | Only for an instance created from a topology file: the checks [`topology verify`](#verify-against-the-topology-file-topology-verify) runs. |

A check whose prerequisite failed is skipped: when the instance is
stopped, only `host.docker` and `registry.state` run. `--only` and
`--skip` take IDs, prefixes such as `participant.app-provider`, or
patterns ending in `*`, and can be repeated or comma-separated.

The table lists each check with `✓`, `✗`, `!` or `–`, then the detail and
the suggested command for each failure and warning. The JSON report
carries `overall` (`healthy`, `degraded` or `unhealthy`), a `summary`
count and one entry per check with its `id`, `status`, `message`,
`detail` and `remediation`.

| Exit code | Meaning |
| --- | --- |
| 0 | Every check passed. Warnings are allowed unless `--strict` is set. |
| 5 | At least one check failed. |
| 3 | `--wait` ran out with a check still failing. |
| 1 | Unknown instance or check ID. |
| 4 | The checks could not run. |

The Web UI shows the same report in the Health card on the instance
Overview, from `GET /api/instances/{name}/check` (`?only=` and `?skip=`
work as in the CLI).

## Create from a topology file (`up --topology`)

```bash
canton-devkit localnet topology plan examples/topology/private-synchronizer/localnet.yaml
canton-devkit localnet up -f examples/topology/private-synchronizer/localnet.yaml
```

[Topology files](topology.md) describes the file and its examples.
Without a name argument or `--name`, `up -f` names the instance after the
file's `name`. A file with a `remote` block is valid and plans as usual,
with a warning, but `up` refuses it with exit 1 and error code
`REMOTE_TOPOLOGY_UNSUPPORTED`: `up` runs a LocalNet on this machine only.
The `remote` block marks a file for the
[remote host walkthrough](remote-vps-walkthrough.md). On the remote host
itself, `up --ignore-remote` starts the file there with a warning; in the
Web UI, tick **Start it on this machine** in the Create LocalNet dialog
(`ignore_remote` in `POST /api/instances`). The instance keeps that
choice: `start`, a later `up` and `topology apply` use the file without
the flag, and `topology plan` stops warning about the remote block when it
compares the file with that instance.

Once the instance is up and its declared items are provisioned, `up`
saves the plan it applied as `plan.json` in the instance's topology
directory. A later `up` or `topology plan` for that instance compares the
file with this saved plan, so both report the same changes and the same
ports; a file without `spliceVersion` is planned with the instance's
Splice version. When `plan.json` cannot be saved, `up` exits 4 with
error code `TOPOLOGY_SAVE_FAILED`. When an instance that had a saved plan
loses it, `up` refuses with exit 1 instead of guessing what changed:
restore the instance from a snapshot, or remove it and create it again.

## Verify against the topology file (`topology verify`)

For an instance created with `up --topology <file>`, `topology verify`
checks the running instance against what the file declares:

```bash
canton-devkit localnet topology verify private-sync
canton-devkit localnet topology verify private-sync --format json --strict-vetting
canton-devkit localnet topology status private-sync
```

| Check ID | Passes when |
| --- | --- |
| `declared.validator.<validator>` | The validator app is ready and its participant answers. |
| `declared.connection.<validator>.<synchronizer>` | The participant is connected to the synchronizer. |
| `declared.party.<validator>.<hint>` | The party is hosted on the participant, on every synchronizer the topology connects the validator to. |
| `declared.user.<validator>.<user>` | The user exists with at least its declared rights. Another primary party is a warning, because provisioning keeps an existing user's primary party. |
| `declared.wallet.<validator>.<user>` | The validator lists the user as a wallet user. |
| `declared.balance.<validator>.<hint>` | The party holds at least its declared `amulets`. Less is a warning; `--strict-balances` makes it a failure. |
| `declared.package.<package>.<validator>` | Every DAR of the package is uploaded to the participant. |
| `declared.vetting.<package>.<validator>.<synchronizer>` | For a declared vetting cell, every package in the DARs is vetted on that synchronizer now. For a synchronizer the topology does not declare, vetting there is a warning; `--strict-vetting` makes it a failure. |

`registry.state` runs first, so on a stopped instance the declared checks
are skipped and the report says to start it. The exit codes are those of
`localnet check`; an instance created without a topology file exits 1.
`localnet check` runs the same `declared.*` checks with the others.

Each run saves its report as `verify.json` in the instance's topology
directory. `topology status` shows the topology as `up` planned it (the
validators and their ports, synchronizers, parties, users, packages and
vetting) and the result of the last verify; `--format json` prints both.

`up` runs the same checks for a topology instance as its last step, `verify`, with
`--strict-balances` on. When a declared item is missing, `up` prints the
report and exits 5 with error code `VERIFY_FAILED`, and leaves the
instance running so you can look at it and run `topology verify` again.
`--skip-verify` leaves the step out, and so does `--skip-provision` when
the topology declares parties, users or packages.

`localnet start` does not verify unless you pass `--verify`. When the
containers were removed, `start` runs `up` from the instance's saved copy
of the topology file, which provisions the declared items again;
`start --verify` then runs the same checks as `topology verify`, without
`--strict-balances`, and exits 5 when one fails. `--verify` needs an
instance created from a topology file and cannot be combined with
`--no-wait`.

In the Web UI, **Create LocalNet → From a topology file** starts from a
built-in topology, a file you open or YAML you paste, shows the plan or
the file's problems as you type, and creates the instance as
`up --topology` does. The project folder is the absolute path that
relative package paths resolve against. On the **Topology** tab of an
instance created from a topology file, a running instance is verified
and each connection, party, user, package and vetting cell is marked
with its result. Its two **Fail on** options are `--strict-balances` and
`--strict-vetting`.

The Web UI reads the topology and the last verify from
`GET /api/instances/{name}/topology` and runs the checks with
`POST /api/instances/{name}/topology/verify`, whose optional body is
`{"strict_balances": true, "strict_vetting": true}`.

## Change a topology instance (`topology apply`)

`topology plan --name <instance>` shows what a changed file would change,
and each change has a class that decides how it is applied:

| Class | Examples | Applied by |
| --- | --- | --- |
| `none` | A dropped right, or another primary party for an existing user; the existing grants stay | Nothing to apply |
| `provision` | A new party, user, right, package, upload target or vetting cell; more amulets for a party | `topology apply` while the instance runs, or `up` while it is stopped |
| `restart` | A new validator, synchronizer or connection; another connection priority | `up -f <file> --apply-restart`, which keeps the ledger data |
| `recreate` | A removed validator, synchronizer, connection, party, user, package or vetting cell; fewer amulets; another `spliceVersion`, `basePort` or synchronizer alias | `up -f <file> --recreate`, which deletes the ledger data |

```bash
canton-devkit localnet topology plan --name private-sync examples/topology/private-synchronizer/localnet.yaml
canton-devkit localnet topology apply private-sync -f examples/topology/private-synchronizer/localnet.yaml
canton-devkit localnet up private-sync -f examples/topology/private-synchronizer/localnet.yaml --apply-restart
canton-devkit localnet up private-sync -f examples/topology/private-synchronizer/localnet.yaml --recreate
```

`topology apply` needs a running instance created from a topology file.
It provisions the changes, saves the file and its plan as the instance's
new baseline, and verifies the instance as `topology verify
--strict-balances` does. Without `-f` it applies the saved copy again.
It refuses `restart` and `recreate` changes with exit 1 and prints the
`up` command that applies them. Exit codes: 0 applied and verified, 1
refused or invalid, 4 provisioning failed, 5 applied but a declared check
is not met.

`--phase` runs one provisioning phase of the applied topology again, for
example `funding` after the parties spent their amulets: `parties`,
`users`, `wallets`, `funding`, `packages` or `vetting` (`vetting` runs
`packages` first). It is refused when the file changes the topology;
apply the changes without `--phase` first.

```bash
canton-devkit localnet topology apply private-sync --phase funding
```

`up --apply-restart` stops a running instance's containers, keeps its
volumes, and starts it again from the file. `up --recreate` removes the
containers and volumes first, so the instance starts with an empty
ledger. The two flags exclude each other and need a topology: the file
given with `-f`, or the saved copy of an instance created from one.

`topology export` writes the instance's topology file: the saved copy
for an instance created from a topology file, or, for any other
instance, the built-in topology it runs (`default` or `multi-sync`) with
its name and `spliceVersion`. To manage a plain instance with a topology
file from now on, export it, change it, and apply it with
`up -f <file> --apply-restart`.

```bash
canton-devkit localnet topology export private-sync --out private-sync.yaml
```

A `localnet snapshot` of an instance created from a topology file
carries the file and its saved plan; `localnet restore` puts them back,
so `start` or `up` after a restore runs the instance from the same file
and compares a changed file with the same baseline.

In the Web UI, the **Topology** tab of every instance has a **Topology
file** card. **Download YAML** saves the exported file. **Change the
topology…** opens it for editing and lists the changes against the
instance as you type. The button that applies them follows their class:
**Apply** for `provision` changes on a running instance, or **Apply and
restart** and **Recreate**, each after you confirm what happens to the
containers and the ledger data. When the file of an instance created
from a topology has no changes, **Provisioning** picks one phase to run
again. The card shows the
equivalent CLI command.

The Web UI exports the file with
`GET /api/instances/{name}/topology/export` and applies it with
`POST /api/instances/{name}/topology/apply`, whose body is
`{"yaml": "...", "base_dir": "/abs/path", "phase": "funding",
"apply_restart": true, "recreate": true}`, every field optional. Without
`apply_restart` or `recreate` the instance must be running. The call
answers `202` with the progress stream's `events_url`.

## Reach an instance on another machine (`tunnel-plan`)

A LocalNet publishes its ports on the loopback address of the machine it
runs on. To use one that runs on a server, run `tunnel-plan` on that
server and run the command it prints on your machine:

```bash
canton-devkit localnet tunnel-plan private-sync --ssh deploy@203.0.113.10
```

The command is `ssh -N -o ExitOnForwardFailure=yes` with one
`-L 127.0.0.1:<port>:127.0.0.1:<port>` per published port, so while it
runs, the ports that `status` and `env` print on the server are the same
on your machine. The wallet and Splice UI gateways
(`app_user_ui`, `app_provider_ui`, `sv_ui`) must keep their port
numbers, because the wallet redirects carry them. ssh stops when a local
port is taken.

The SSH login comes from `--ssh` (with `--ssh-port` and
`--identity-file`), or from the `remote` block of the instance's topology
file. Without either, the command ends in `<user>@<host>`.
`--format json` lists each forward with its class (`gateway`, `ui`,
`ledger`, `json-ledger`, `admin`, `validator-admin`, `metrics`,
`database` or `other`) and whether it must keep its port. The ports of
a stopped instance can change when it starts again.

In the Web UI, **Copy SSH tunnel** in the Endpoints panel copies the same
command from `GET /api/instances/{name}/tunnel-plan`, which takes
`ssh`, `ssh_port` and `identity_file` as query parameters.

The [remote host walkthrough](remote-vps-walkthrough.md) goes through a
whole run: preparing a Linux server, starting a topology there and
calling the JSON Ledger API through the tunnel.

## Progress output for scripts and CI (`--progress`)

`up`, `down`, `snapshot`, and `restore` accept `--progress`:

| Mode | Output |
| --- | --- |
| `text` (default) | The usual human-readable output. |
| `json` | One JSON event per line on stdout. Text the command would have printed arrives as `output` events, with `"stream": "stderr"` for error text. |
| `github` | GitHub Actions workflow commands: one `::group::` per step, `::error` when a step fails, `::warning` for warnings, and `::add-mask::` for the JWTs `up` captures, so they are masked in the job log. |

```bash
canton-devkit localnet up --name ci --progress json
canton-devkit localnet snapshot ci --to ./ci.tgz --progress json
```

Every `json` event carries `schema_version`, `seq` (1, 2, 3, … per run),
`time`, `operation`, `instance`, and `kind`. The kinds are:

| `kind` | Extra fields |
| --- | --- |
| `step.started`, `step.progress`, `step.finished` | `step`, `detail`, `percent` (progress only), `elapsed_ms` (finished only) |
| `step.failed` | `step`, `summary`, `cause`, `error_code`, `elapsed_ms` |
| `warn` | `message` |
| `output` | `stream`, `text` (colour codes removed) |
| `result` | `result`: for `up`, the instance as `status --no-live --format json` prints it; for `snapshot`, the archive's `snapshot.json` header |
| `done` | `detail` |

The steps for each operation:

| Operation | Steps |
| --- | --- |
| `up` | `load_topology`, `resolve_version`, `acquire_lock`, `plan`, `preflight`, `fetch_splice`, `persist_state`, `start_services`, `wait_healthy`, `bootstrap_synchronizers`, `capture_jwts`, `provision`, `verify`. `load_topology`, `plan`, `provision` and `verify` run only for an instance created from a topology file; `bootstrap_synchronizers` only with `--profile multi-sync` or a topology with dedicated synchronizers. |
| `down` | `preflight`, `stop_services` |
| `snapshot` | `preflight`, `quiesce`, `dump_database`, `write_archive` |
| `restore` | `preflight`, `validate_archive`, `restore_database` |

A successful run ends with `done`. The exit code is the same in every
mode. Flag and name errors found before the operation starts are still
printed as plain text on stderr.

The Web UI receives the same events for these operations on
`/api/instances/{name}/events`. The Backup and restore card shows the
current snapshot or restore step and, when a step fails, its cause.

## Uninstall / clean up

```bash
# stop + remove a single instance's containers, volumes, and state
canton-devkit localnet remove demo

# remove every DevKit-managed instance
canton-devkit localnet remove --all

# remove the standalone binary
sudo rm /usr/local/bin/canton-devkit
```

`remove` (alias: `clean`) asks before it touches a running instance:

```
demo is running. Removing it stops the instance and deletes its containers,
volumes, ledger data, and registry state. This cannot be undone.
Stop and remove demo? [y/N]:
```

Answer `y` to stop and remove it in one step; anything else leaves the
instance alone. Pass `--force` to skip the prompt — required when stdin
is not a terminal, such as in CI. Use `--dry-run` to preview.

## Related questions

- [What is Canton LocalNet?](faq.md#what-is-canton-localnet)
- [How do I start a Canton LocalNet with DevKit?](faq.md#how-do-i-start-a-canton-localnet-with-devkit)
- [How does DevKit relate to cn-quickstart / official LocalNet?](faq.md#how-does-devkit-relate-to-cn-quickstart--official-localnet)

See the full [FAQ](faq.md) and [troubleshooting](troubleshooting.md).
