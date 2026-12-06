# A Daml project and a DAR

[`localnet.yaml`](localnet.yaml) declares two generated validators,
`validator-1` and `validator-2`. Both connect to the Global synchronizer
and to a dedicated synchronizer, `private-sync-1`. The file declares
three parties: `alice`, funded with 1,000 Amulet, and `bob` on
`validator-1`, and `charlie` on `validator-2`. It also declares two
packages:

- The Daml project in this directory, `project: .`, is uploaded to
  `validator-1` and vetted there on both synchronizers.
- `deps/token-standard.dar` is uploaded to both validators and vetted on
  both synchronizers.

The file spells two keys with hyphens, `splice` and
`dedicated-synchronizers`, as DevKit also accepts.

`deps/token-standard` is the source of `deps/token-standard.dar`, a
`Holding` template that stands in for a token-standard DAR. Build it
before you start the instance, or put another DAR at that path.

## Run it

You need `dpm` on `PATH`: DevKit builds the project in this directory
with it, and you build `deps/token-standard.dar` with it.

```bash
cd examples/topology/project-and-dar
```

```bash
(cd deps/token-standard && dpm build -o ../token-standard.dar)
```

```bash
canton-devkit localnet topology plan localnet.yaml
```

```bash
canton-devkit localnet up -f localnet.yaml
```

```bash
canton-devkit localnet topology verify localnet-1
```

`plan` shows the nodes, host ports, databases and memory the instance
needs. `up` creates the instance `localnet-1`, the file's `name`, with
host ports derived from 6000, the file's `basePort`. It then provisions
the parties and packages and checks them, as `topology verify` does.
`topology verify` exits 0 when every declared item is in place.

## See a check fail

Unvet the project's DAR on `validator-1` on `private-sync-1`, then verify
again. The first command needs `jq`.

```bash
main=$(canton-devkit localnet dar info .daml/dist/assets-1.0.0.dar --format json | jq -r .main_package_id)
```

```bash
canton-devkit localnet dar remove "$main" --instance localnet-1 --participant validator-1 --synchronizer private-sync-1
```

```bash
canton-devkit localnet topology verify localnet-1
```

`topology verify` exits 5, and the failed check is
`declared.vetting.project-and-dar.validator-1.private-sync-1`. Run the
vetting phase again to put the package back:

```bash
canton-devkit localnet topology apply localnet-1 --phase vetting
```

## Remove it

`remove` asks before it tears down a running instance.

```bash
canton-devkit localnet remove localnet-1
```
