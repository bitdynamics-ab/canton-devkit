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
#    overrides it; the captured port is
#    CANTON_PARTICIPANT_LEDGER_APP_USER_PORT in `env` output).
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
- When the last operation on an instance failed or was interrupted, its
  containers can still be running. `up` stops them, says so, and starts
  the instance again with its data volumes.
- When you run `up` with a different set of profiles, it removes the
  containers of the services you left out. Their data volumes stay until
  `localnet remove`.
- `localnet remove` (alias: `clean`, below) removes **data volumes and
  registry state**, along with the images Docker Compose built for the
  instance — it is not part of the reversible set.
- `localnet up --recreate` also deletes the **data volumes**, ledger data
  included, and then creates the instance again from its LocalNet config.
  **Delete data and start over** in the Config tab of the Web UI does the
  same.

**Most common choices:**

- Stepping away for a few minutes → `pause` / `resume`.
- Done for the day, want a fast start tomorrow → `stop` / `start`.
- Freeing the machine or resetting the containers → `down` / `up`.
- Throwing the instance away entirely → `remove`.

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
| `up` | `resolve_version`, `acquire_lock`, `preflight`, `fetch_splice`, `persist_state`, `start_services`, `wait_healthy`, `capture_jwts` |
| `down` | `preflight`, `stop_services` |
| `snapshot` | `preflight`, `quiesce`, `dump_database`, `write_archive` |
| `restore` | `preflight`, `validate_archive`, `restore_database` |

A successful run ends with `done`. The exit code is the same in every
mode. Flag and name errors found before the operation starts are still
printed as plain text on stderr.

The Web UI receives the same events for these operations on
`/api/instances/{name}/events`. The Backup and restore card shows the
current snapshot or restore step and, when a step fails, its cause.

## Snapshot and restore

`localnet snapshot` writes a running instance's database and registry
record to one archive. `localnet restore` loads the archive into an
instance that exists and is not running, replacing its state:

```bash
canton-devkit localnet snapshot ci --to ./ci.tgz
canton-devkit localnet down ci
canton-devkit localnet restore ci --from ./ci.tgz
canton-devkit localnet up ci
```

The archive's header, `snapshot.json`, records the participants and
synchronizers with their IDs, the profiles, the topology fingerprint and
the image digests. If a participant does not report its ID, the snapshot
is still written, without the IDs, and a warning says so.

The archive of an instance created from a LocalNet config also holds the
file and the plan that was applied last, and the header lists the main
package ID of each DAR that was provisioned. The DARs and Daml projects
themselves are not in it. `restore` replaces the file and the plan of the
instance with the ones in the archive; when the archive has none, the
instance no longer has a file either. `snapshot` refuses when the saved plan
of the instance or its copy of the file is gone;
`localnet config apply ci --file localnet.yaml` writes the copy again.

`restore` refuses an archive that needs another Splice version than the
instance has, or whose topology fingerprint differs, for example a
snapshot of an instance made with `localnet up --file multi-sync` restored
into a plain one. `--force` overrides both. The fingerprint covers the
Splice version, the profiles, the validators and the synchronizers. A
snapshot whose LocalNet config differs only in something else, such as its
parties, is restored without `--force` and replaces the file. An archive
written by an older DevKit carries no fingerprint; `restore` works it out
from the profiles in the archive.

The load first deletes every database the instance has, so nothing stays of
a validator or synchronizer that the snapshot does not have. Take a snapshot
of the instance first if you still need its ledger.

You can restore into an instance with another name. Party hints contain
the name of the instance they were created on. The snapshot records that
name as its identity, and the restored instance keeps it, so its party
IDs and participant IDs are the ones in the snapshot. A snapshot of the
restored instance records the same identity. The instance keeps its own
host ports and compose files, so it can run beside the one the snapshot was
taken from and still works after you remove that one. If the LocalNet
config in the snapshot has a `basePort`, the next `up` uses those ports
instead: stop the instance the snapshot was taken from first.

After such a restore, one that `--force` allowed, or one that follows a
failed load, the containers the instance still has may not fit the
restored database. Until `localnet up` has started the services on it,
`localnet start` goes through `up`, and `localnet restart` and
`localnet container restart` refuse and name the `up` command to run.

Before `restore` changes anything, it reads the whole archive once, and
refuses one that was cut short or whose checksum does not match.

When a restore fails while it loads the database, for example because the
disk is full, the instance has a partly loaded database. `up`, `start` and
`restart` refuse until you run the restore again and it succeeds, or remove
the instance. A restore that is refused before the load changes nothing.

`restore` loads the database with a Postgres container of its own, which it
also removes when you stop it with Ctrl-C. If the `restore` process is
killed, that container stays until you run the restore again or remove the
instance.

In the Web UI, use the instance's **Snapshots** tab. It asks before it
deletes the databases of the instance and replaces its LocalNet config.
Once the whole archive is sent, closing the page no longer stops the
restore. After a restore, the card says whether the LocalNet config was
replaced or removed.

## Uninstall / clean up

```bash
# stop + remove a single instance's containers, volumes, built images, and state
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
