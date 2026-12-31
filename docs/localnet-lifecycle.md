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
- If the last operation on an instance failed or was interrupted, its
  containers can still be running. `up` stops them, tells you so, and
  starts the instance again with its data.
- `localnet remove` (alias: `clean`, below) is the only command that
  removes **data volumes and registry state** — it is not part of the
  reversible set.

**Most common choices:**

- Stepping away for a few minutes → `pause` / `resume`.
- Done for the day, want a fast start tomorrow → `stop` / `start`.
- Freeing the machine or resetting the containers → `down` / `up`.
- Throwing the instance away entirely → `remove`.

## Start from a config file (`--file`)

A LocalNet config file declares the validators and synchronizers of a
LocalNet, and its parties, users, balances and packages. `up -f` starts the
network, creates what the file declares, and checks the result.
[LocalNet config files](localnet-config.md) takes you through a first file and
lists every key.

```bash
canton-devkit localnet config init            # writes localnet.yaml
canton-devkit localnet up lab -f localnet.yaml
```

- `-f default` and `-f multi-sync` use the built-in files. If a file or
  folder with that name exists, `up` uses that instead.
- Without a name argument or `--name`, the instance takes the `name` in the
  file.
- `up` creates only what is missing, so you can run it again. A party that
  holds less than its declared balance is topped up.
- Packages are built and read before any container starts. Building a Daml
  project needs `dpm` or `daml` on the `PATH`, and only happens when its DAR
  is missing or older than the sources.
- After a change to Daml code, raise the `version` in its `daml.yaml`, and in
  the `daml.yaml` of each package that depends on it. A LocalNet cannot use
  two different packages with the same name and version, so `up` refuses the
  changed one.
- If something cannot be created, `up` exits with 4 and the containers keep
  running. Fix the cause and run `up` again to create the rest. Until then
  the instance does not count as running.
- A user that already exists keeps its primary party. `up` prints a warning
  if the file declares another one.
- The instance keeps a copy of the file. Later runs of `up` and `start` use
  the copy, so you don't have to pass the file again.
- To change the file, stop the instance and run `up -f` again. Changes that
  need a restart or a new ledger, such as another validator, are listed and
  refused. To apply them, run `localnet remove`, which deletes the ledger
  data, and create the instance again.
- The file sets the ports with `basePort`, so `--port-base` is refused.
- A file with a `remote` block is refused, because `up` starts a LocalNet on
  this machine only.
- A snapshot of such an instance restores only into an instance with the same
  name that was created from the same file.

### Check a LocalNet against its file

`up` ends with this check. To run it again on a running instance:

```bash
canton-devkit localnet config verify lab
```

It reads the running network and compares it with every connection, party,
user, balance, package and vetting entry in the file.

| Result | Meaning                                                            | Exit code |
| ------ | ------------------------------------------------------------------ | --------- |
| `pass` | It is in place                                                     | 0         |
| `warn` | It changed through normal use: a party holds less than its declared balance, a package is vetted where the file does not list it, or a user kept another primary party | 0 |
| `fail` | Something declared is missing, a connection has another priority, or something could not be checked in time | 5 |

The check takes at most a minute, or two minutes at the end of `up`. It needs
an instance that is running, at least in part.

Use `--format json` in scripts. The API runs the same check with
`POST /api/instances/{name}/config/verify`.

### Create an instance through the API

`POST /api/instances` takes the text of the file as `config_yaml`. Set
`config_base_dir` to the absolute path of the folder that relative paths in
the file start from.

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
| `up` | `resolve_version`, `acquire_lock`, `preflight`, `build_packages`\*, `fetch_splice`, `persist_state`, `start_services`, `wait_healthy`, `capture_jwts`, `apply_config`\*, `verify_config`\* |
| `down` | `preflight`, `stop_services` |
| `snapshot` | `preflight`, `quiesce`, `dump_database`, `write_archive` |
| `restore` | `preflight`, `validate_archive`, `restore_database` |

\* Only for an instance that was created from a config file.

A successful run ends with `done`. The exit code is the same in every
mode. Flag and name errors found before the operation starts are still
printed as plain text on stderr.

The Web UI receives the same events for these operations on
`/api/instances/{name}/events`. The Backup and restore card shows the
current snapshot or restore step and, when a step fails, its cause.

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
