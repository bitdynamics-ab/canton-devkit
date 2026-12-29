# A Daml project and an extra DAR

`localnet.yaml` starts two validators and a dedicated synchronizer. It uploads
two packages:

- this Daml project (`project: .`), to `validator-1`
- `deps/token-standard.dar`, to both validators

`up` builds the project, but not a package that the file lists as a `dar`.
Install the Daml compiler and build that one first:

```sh
dpm install package
(cd deps/token-standard && dpm build -o ../token-standard.dar)
```

Then start the LocalNet from this folder:

```sh
canton-devkit localnet up -f localnet.yaml
```
