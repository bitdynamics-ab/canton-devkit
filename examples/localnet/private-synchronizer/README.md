# A package that is vetted on one synchronizer only

`localnet.yaml` starts the validators `bank` and `exchange` with a dedicated
synchronizer, `settlement`. It uploads the Daml project in `assets` to both.
Both vet it on `settlement`, but only `bank` vets it on the Global
Synchronizer.

`up` builds the project. In this folder, install the Daml compiler for it
first:

```sh
(cd assets && dpm install package)
```

Then start the LocalNet:

```sh
canton-devkit localnet up -f localnet.yaml
```
