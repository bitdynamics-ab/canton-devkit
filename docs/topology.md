# Topology files

A topology file describes a LocalNet in YAML. It sets which validators
run, which extra synchronizers they connect to, and which parties, users,
Amulet balances and Daml packages DevKit sets up on them.
`canton-devkit localnet up -f` starts the instance from the file,
provisions what it declares, and checks the running instance against it.

This page describes the file. For the commands that use it (`topology
plan`, `up -f`, `topology verify`, `topology apply`, `topology export`),
see
[Create from a topology file](localnet-lifecycle.md#create-from-a-topology-file-up---topology)
and the sections after it.

## Start a file

```bash
canton-devkit localnet topology init
canton-devkit localnet topology validate localnet.yaml
canton-devkit localnet topology plan localnet.yaml
```

`init` writes `localnet.yaml` with Splice LocalNet's two validators,
`app-provider` and `app-user`; `--profile multi-sync` also connects them
to the app synchronizer. Its first line points editors that read
`yaml-language-server` comments at the JSON Schema, and
`canton-devkit localnet topology schema` prints the same schema.
`validate` reports each problem with its line and column. `plan` shows
the nodes, ports, databases and memory the file needs.

## Examples

| Example | Shows |
|---|---|
| [`examples/topology/two-validators`](../examples/topology/two-validators/localnet.yaml) | two generated validators, parties funded with Amulet, a wallet user |
| [`examples/topology/private-synchronizer`](../examples/topology/private-synchronizer/localnet.yaml) | a dedicated synchronizer, users with rights, a Daml project vetted per synchronizer |
| [`examples/topology/project-and-dar`](../examples/topology/project-and-dar/README.md) | a Daml project and a DAR uploaded to chosen validators and vetted per synchronizer, keys spelt with hyphens |
| [`examples/remote`](../examples/remote/localnet.yaml) | a file for a remote host; see the [remote host walkthrough](remote-vps-walkthrough.md) |

```bash
canton-devkit localnet up -f examples/topology/private-synchronizer/localnet.yaml
```

A `project` package is built with `dpm`, so put `dpm` on `PATH` first.

## Splice versions

Topology files work with Splice 0.9 and 0.10. Splice 0.10.2, 0.10.3 and
0.10.4 have passed DevKit's topology acceptance run; `validate` and
`plan` warn about any other 0.9 or 0.10 release. See
[Versions qualified for topology files](versions.md#versions-qualified-for-topology-files).

`up` starts a version that is not in DevKit's catalogue only with
`--allow-uncurated`. `canton-devkit localnet versions` lists the
catalogue as `supported` and newer upstream releases as `available`.

## Keys

Relative paths in a file are relative to the file's directory.

### `version`, `name`, `spliceVersion`, `basePort`

| Key | Value |
|---|---|
| `version` | `1`; required. The string `"1.0"` is read as `1`. |
| `name` | The instance name `up -f` uses when you give no name: lowercase letters, digits and hyphens, at most 63 characters. |
| `spliceVersion` | The Splice release, `MAJOR.MINOR.PATCH`. `splice` is the same key; set one of the two. Without it, DevKit uses the newest qualified version in its catalogue. |
| `basePort` | 1024 to 60000. The instance's host ports are derived from it. Without it, DevKit allocates free host ports, as `up` does without `--port-base`. |

### `validators`

`validators` takes one of three forms:

- Left out: Splice LocalNet's two validators, `app-provider` and
  `app-user`.
- A number from 1 to 10: validators named `validator-1` to
  `validator-N`.
- A list of 1 to 10 validators.

A validator named `app-provider` or `app-user` is Splice LocalNet's own.
For any other name, DevKit generates a participant and a validator app,
with their own databases and ports. Generated validators have no web
UIs; their wallets work through the validator's API.

| Key | Value |
|---|---|
| `name` | Required. Starts with a lowercase letter; lowercase letters, digits and hyphens, at most 12 characters; not `sv`. |
| `synchronizers` | The dedicated synchronizers this validator also connects to, as a list of `name` and an optional `priority` from 0 to 1000 (default 0). Every validator is connected to the Global synchronizer. |
| `parties` | Parties to allocate on this validator. |
| `users` | Ledger API users to create on this validator. |

A party is a `hint`, the party id hint, and is allocated on every
synchronizer its validator is connected to. With `amulets`, a decimal
above 0 and at most 1,000,000,000, DevKit taps Amulet until the party
holds at least that amount. Tapping needs a wallet: DevKit uses the
wallet of the validator's user whose `primaryParty` is that party, and
otherwise onboards a wallet user named after the hint. `displayName` is
ignored.

| User key | Value |
|---|---|
| `id` | Required. The Ledger API user id; not `ledger-api-user` and not the validator's name. |
| `primaryParty` | A party hint on the same validator. The user gets `CanActAs` for it, and DevKit onboards the user's wallet for it. |
| `rights` | `ParticipantAdmin`, `IdentityProviderAdmin`, `CanReadAsAnyParty`, `CanExecuteAsAnyParty` and `CanActAsAnyParty` apply to the participant. `CanActAs`, `CanReadAs` and `CanExecuteAs` apply to the primary party, so they need `primaryParty`. |
| `parties` | More parties for the user, each a `hint` with `rights` from `CanActAs`, `CanReadAs` and `CanExecuteAs` (default `CanActAs`). |

### `dedicatedSynchronizers`

`dedicatedSynchronizers` (or `dedicated-synchronizers`; set one of the
two) maps up to four synchronizer names to their settings. A name starts
with a lowercase letter, has at most 20 lowercase letters, digits and
hyphens, and is not `global` or `app`. The only setting is `alias`, which
defaults to the name. Leave the value empty to keep the default:

```yaml
dedicatedSynchronizers:
  settlement:
```

`app-synchronizer` is Splice LocalNet's own second synchronizer, the
one the `multi-sync` profile starts. For any other name, DevKit runs a
sequencer and a mediator for the synchronizer and connects the
validators that list it.

### `sv`

`sv.synchronizers` lists the dedicated synchronizers the super validator
connects to as well, in the same form as a validator's `synchronizers`.

### `packages`

`packages` is a list of packages, or the word `project`:

- `packages: project` uses the Daml project DevKit runs from.
- Without `packages`, a file declares no packages, unless DevKit runs
  through `dpm` from a Daml project: then it uses that project, as
  `packages: project` does.
- `packages: []` declares no packages, also under `dpm`.

The Daml project DevKit runs from is found the way `dpm` finds it.
Under `dpm localnet`, it starts from the package `dpm` runs in (the
directory in `DAML_PACKAGE`); otherwise from the current directory, and
then the nearest `daml.yaml` at or above it. When a `multi-package.yaml`
above that package lists it, as `dpm build --all` finds it, the whole
multi-package project is used. Its DARs are uploaded to every validator
and vetted on every synchronizer each validator connects to, under the
name in the project's `daml.yaml`.

```bash
cd my-daml-app
dpm localnet topology plan topology/localnet.yaml
dpm localnet up -f topology/localnet.yaml
```

An instance keeps the project it was created from: `start`, and a later
`up -f` or `topology apply` run without `dpm`, use the same project.

Each entry of the list is a DAR file or a Daml project:

| Key | Value |
|---|---|
| `dar` | A DAR file. |
| `project` | A directory with `daml.yaml` or `multi-package.yaml`. DevKit builds it with `dpm build`, or `daml build` when only `daml` is on `PATH`, when a DAR is missing or older than its sources. |
| `name` | The name in plans and check IDs. Defaults to the DAR's file name without `.dar`, or the project directory's name. |
| `uploadTo` | The validators to upload the DARs to. Defaults to every validator. |
| `vet` | Per synchronizer, the validators that vet the package there. |

A synchronizer that `vet` leaves out defaults to every upload target
connected to it. In
[`examples/topology/private-synchronizer`](../examples/topology/private-synchronizer/localnet.yaml),
`vet: {global: [bank]}` vets the package on the Global synchronizer on
`bank` only, and on `settlement` on both `bank` and `exchange`.

If a DAR cannot be built or uploaded, `up` fails at its provision step
with exit 4.

### `remote`

`remote` names the host the file is meant for: `host` and `user` are
required, `port` defaults to 22, and `identityFile` is the private key
ssh uses. `up` refuses such a file unless you pass `--ignore-remote` on
that host. See the [remote host walkthrough](remote-vps-walkthrough.md).

### `auth`

DevKit runs Splice LocalNet's HS256 authentication, so `auth.mode`
accepts only `unsafe-hs256`, and `auth.keycloak` is ignored.
