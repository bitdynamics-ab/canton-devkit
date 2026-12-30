# LocalNet config files

A LocalNet config file describes a LocalNet in YAML: its validators and
synchronizers, and the parties, balances, users and packages on them. Commit
the file next to your Daml code, and everyone on the team starts the same
LocalNet with one command.

This needs a DevKit release newer than v0.19.3, and a running Docker. See
[Getting started](getting-started.md) for both. If you use DevKit through
`dpm`, type `dpm localnet` instead of `canton-devkit localnet`.

## Start a LocalNet from a file

### 1. Write the file

Save this as `localnet.yaml`. It is also in the repository, as
[`examples/localnet/server/localnet.yaml`](../examples/localnet/server/localnet.yaml):

```yaml
version: 1
name: dev
spliceVersion: 0.11.0
basePort: 20000
dedicatedSynchronizers:
  settlement:
validators:
  - name: bank
    synchronizers:
      - name: settlement
    parties:
      - hint: alice
        amulets: "1000"
    users:
      - id: alice-app
        primaryParty: alice
  - name: exchange
    synchronizers:
      - name: settlement
    parties:
      - hint: bob
```

This gives you two validators, `bank` and `exchange`. Both are on the Global
Synchronizer, as every validator is, and on a second synchronizer called
`settlement`. Alice starts with 1000 Amulet, and the user `alice-app` can act
as her.

To begin with a smaller file, run `canton-devkit localnet config init`. Add
`--profile multi-sync` for the validators `app-provider` and `app-user` with a
second synchronizer.

### 2. Check it

```bash
canton-devkit localnet config validate localnet.yaml
```

This needs no Docker. A mistake is reported with its line and column:

```
localnet.yaml:13:9: error: validators[0].parties[0].amulet: unknown key (did you mean "amulets"?)
```

`canton-devkit localnet config plan localnet.yaml` shows what the file would
create, with the ports and the memory that Docker needs.

### 3. Start it

```bash
canton-devkit localnet up -f localnet.yaml
```

The first start also downloads the Splice images. `up` starts the network,
creates what the file declares, and checks the result:

```
LocalNet config: 3 created, 1 updated.
Checking the LocalNet against its config...
LocalNet config check: 9 passed, 0 warnings, 0 failed.
```

### 4. Use it

`localnet validators dev` lists the ports of each validator, and
`localnet env dev` prints the addresses and tokens for your app:

```bash
eval "$(canton-devkit localnet env dev)"
curl -H "Authorization: Bearer $CANTON_BANK_JWT" \
  "$CANTON_BANK_JSON_LEDGER_API_URL/v2/state/connected-synchronizers"
```

The answer lists `global` and `settlement`. These two commands, like the others
in this guide, are for a POSIX shell: macOS, Linux, or WSL and Git Bash on
Windows. In PowerShell, use `localnet env dev --format json` to look up the
values.

DevKit's own commands take the validator with `--validator`:

```bash
canton-devkit localnet contracts ls --name dev --validator exchange
```

Without it, they use `app-provider` if the file has it, and otherwise the first
validator in the file.

To compare the LocalNet with its
file again later, run `canton-devkit localnet config verify dev`. The
[lifecycle guide](localnet-lifecycle.md#check-a-localnet-against-its-file)
explains its results and exit codes.

### 5. Change it

Edit the file, stop the LocalNet, and start it from the file again. The ledger
data is kept:

```bash
canton-devkit localnet config plan localnet.yaml   # shows what changes
canton-devkit localnet down dev
canton-devkit localnet up -f localnet.yaml
```

| Class in `plan` | Examples | What `up` does |
| --- | --- | --- |
| `provision` | A new party, user or package, or a higher balance | Creates it |
| `restart` | A new validator or synchronizer, or another priority | Refuses |
| `recreate` | Another Splice version or `basePort`, or a validator, synchronizer, party, user or package removed from the file | Refuses |

Rights that you remove from a user in the file stay on the ledger. To make a
change that `up` refuses, run `canton-devkit localnet remove dev` and
create the LocalNet again. **This deletes the ledger data.**

## Examples

| Example | Shows | Needs |
| --- | --- | --- |
| [two-validators](../examples/localnet/two-validators/localnet.yaml) | Two validators, balances and a wallet user | Docker |
| [server](../examples/localnet/server/localnet.yaml) | The file on this page, with fixed ports | Docker |
| [private-synchronizer](../examples/localnet/private-synchronizer/README.md) | A Daml project that only one validator vets on the Global Synchronizer | Docker, `dpm` |
| [project-and-dar](../examples/localnet/project-and-dar/README.md) | Your own Daml project together with another DAR | Docker, `dpm` |

The last two need the Daml compiler, and `project-and-dar` also a DAR that you
build first. Their READMEs have the commands.

## Keys of the file

Only `version` is required. DevKit refuses keys that it does not know. For
completion and checks in your editor, put this line at the top of the file:

```yaml
# yaml-language-server: $schema=https://raw.githubusercontent.com/bitdynamics-ab/canton-devkit/main/schema/localnet.v1.schema.json
```

### Top level

| Key | Value | When left out |
| --- | --- | --- |
| `version` | `1`, the version of the format | An error |
| `name` | Name of the instance. A name on the command line wins. | Name it in the command: `up dev -f localnet.yaml` |
| `spliceVersion` | A Splice release, such as `0.11.0` | 0.11.0 for a new LocalNet. An existing one keeps its version. |
| `basePort` | 1024 to 60000. Fixes the [ports](#ports). | DevKit picks free ports |
| `validators` | See [Validators](#validators) | `app-provider` and `app-user` |
| `dedicatedSynchronizers` | See [Synchronizers](#synchronizers) | Only the Global Synchronizer |
| `sv` | `synchronizers`: the dedicated synchronizers that the Super Validator joins too | `sv` is only on the Global Synchronizer |
| `packages` | See [Packages](#packages) | None. Through `dpm`, the Daml project you are in. |
| `auth` | `mode: unsafe-hs256`, the only mode so far | `unsafe-hs256` |
| `remote` | A server to run on. `up` does not support it yet and refuses the file. See [Run a LocalNet on a server](localnet-on-a-server.md). | This machine |

### Validators

A list of 1 to 10 validators, or a number: `validators: 3` creates
`validator-1` to `validator-3`. `app-provider` and `app-user` are the ones that
come with Splice LocalNet, with their web UIs. Any other name gives you a new
validator without a web UI.

| Key | Value |
| --- | --- |
| `name` | Required. At most 12 lowercase letters, digits and hyphens, starting with a letter. Some names are reserved, such as `sv`. |
| `synchronizers` | The dedicated synchronizers to join, each with its `name` and an optional `priority` from 0 (default) to 1000. Canton prefers the synchronizer with the highest priority. The Global Synchronizer always has 0. Do not list it. |
| `parties` | `hint` is required. `amulets` is the least Amulet the party should hold. |
| `users` | See below |

| Key of a user | Value |
| --- | --- |
| `id` | Required. The Ledger API user ID. |
| `primaryParty` | Hint of the user's party. The user can act as it and gets a wallet for it. |
| `rights` | More rights. For the primary party: `CanActAs`, `CanReadAs`, `CanExecuteAs`. For the whole validator: `ParticipantAdmin`, `IdentityProviderAdmin`, `CanActAsAnyParty`, `CanReadAsAnyParty`, `CanExecuteAsAnyParty`. |
| `parties` | Other parties that the user has rights on, each with `hint` and `rights` |

### Synchronizers

Up to 4 dedicated synchronizers, by name. DevKit runs a sequencer and a
mediator for each:

```yaml
dedicatedSynchronizers:
  settlement:
  repo:
    alias: repo-market
```

Canton knows a synchronizer by its `alias`, which is its name unless you set
one. `app-synchronizer` is special: it is the second synchronizer of Splice
LocalNet itself, and needs the validator `app-provider`.

### Packages

```yaml
packages:
  - dar: deps/token-standard.dar
  - project: ./assets
    uploadTo: [bank, exchange]
    vet:
      global: [bank]
```

| Key | Value |
| --- | --- |
| `dar` | Path of a DAR file. Set either `dar` or `project`. |
| `project` | Folder with a `daml.yaml` or `multi-package.yaml`. `up` builds it when its DAR is missing or older than the sources. |
| `name` | Name of the package in plans and checks |
| `uploadTo` | The validators to upload it to. By default, all in the file. |
| `vet` | For each synchronizer, the validators that vet the package there. By default, every validator that has the package vets it on all its synchronizers. |

`vet` only changes the synchronizers it lists. In the example, only `bank` vets
`assets` on the Global Synchronizer, and both vet it on `settlement`.

Relative paths start from the folder of the file, then from the current folder.
`packages: project` uses the Daml project you are in. `packages: []` uses none,
also through `dpm`.

### Ports

With `basePort`, the ports are the same on every machine and in every run:

| Validator | Ledger API | Admin API | JSON API |
| --- | --- | --- | --- |
| `sv` | `basePort` + 11 | + 12 | + 15 |
| `app-provider` | `basePort` + 21 | + 22 | + 25 |
| `app-user` | `basePort` + 31 | + 32 | + 35 |
| Other validators, *n* = 1, 2, … | `basePort` + 100 × *n* + 1 | + 100 × *n* + 2 | + 100 × *n* + 75 |

*n* follows the order in the file. `config plan` prints the ports of your file.

These ports serve web pages, and the Ledger and JSON APIs under the addresses
that `localnet env` prints:

| Port | Serves |
| --- | --- |
| `basePort` | `app-user` |
| `basePort` + 1 | `app-provider` |
| `basePort` + 2 | `sv` and all other validators |
| `basePort` + 3 | Swagger UI |
| `basePort` + 4 | Postgres, not a web page |

## Supported Splice versions

DevKit's end-to-end tests start LocalNets from config files on 0.10.6 and
0.11.0. Other releases from 0.9 on can work, and `validate` warns about those
that were not tested. DevKit refuses a file with 0.8 or older.

A synchronizer from `dedicatedSynchronizers` uses Canton's BFT sequencer on
0.11, and the reference sequencer on 0.9 and 0.10.
