# DevNet participant ACS → LocalNet

[BIT-439](https://linear.app/bitdynamics/issue/BIT-439) asks whether a MainNet deployment can be restored into LocalNet. This PoC tests a smaller question: can a disposable LocalNet participant read a copy of one DevNet test party's active contracts at a fixed ledger offset? It does not use `localnet snapshot` or `restore`, which back up and restore LocalNet databases.

## Prepare

- Use a Canton 3.4.11 console and participants that support its `repair.export_acs` and `repair.import_acs` commands. Start with matching Canton releases and synchronizer protocol versions. Check both versions before the run; a newer release may expose a different console API.
- Use only a synthetic DevNet party you operate. Every contract with that party as a stakeholder on the selected synchronizer may be exported, including contracts shared with other parties. Use a fixture with one known active contract and no real user data. Do not use MainNet data.
- Forward the DevNet participant Admin API to a private loopback port using your approved access path. Use the Admin and Ledger API ports of a disposable LocalNet participant, not the validator app ports. Keep Admin APIs private. If your endpoints require authentication or TLS, configure that in a private console config with the same `devnet` and `localnet` reference names. Do not put credentials in this directory.
- Upload the exact DARs needed by the fixture to LocalNet before disconnecting it. Use LocalNet topology and keys only. The import does not rewrite party IDs or grant party hosting or Ledger API rights.

## Run

From the repository root, set the actual ports, aliases, DevNet party ID, and positive DevNet ledger offset. Get the offset from `devnet.ledger_api.state.end()` in an authorized console after the fixture is active. The port numbers and aliases below are examples; find the actual aliases with each participant's `synchronizers.list_registered()`.

```sh
export ACS_DEVNET_ADMIN_PORT=12902 ACS_DEVNET_LEDGER_PORT=12901
export ACS_LOCALNET_ADMIN_PORT=2902 ACS_LOCALNET_LEDGER_PORT=2901
export ACS_SOURCE_ALIAS=devnet ACS_TARGET_ALIAS=global
export ACS_PARTY='<test-party-id>' ACS_SOURCE_OFFSET='<ledger-offset>'
export ACS_OUTPUT_DIR="$(mktemp -d /tmp/bit439-acs.XXXXXX)"

poc=examples/devnet-acs-snapshot
ACS_MODE=export canton --manual-start -c "$poc/console.conf" run "$poc/snapshot.canton"
```

The export reads DevNet without offboarding the party. It records the target synchronizer ID in the snapshot and prints the compressed size and export time. An empty export fails. Snapshots contain contract payloads: keep the output directory private, do not commit it, and remove it after the experiment.

Stop LocalNet apps that use the participant so they cannot submit commands or reconnect it. From the console, run `localnet.synchronizers.disconnect_all()` and confirm `localnet.synchronizers.list_connected()` is empty. Leave the participant process and its Admin API running. Make sure it is registered only with the intended LocalNet synchronizer. Then rerun with the same source offset:

```sh
ACS_MODE=import-disposable-localnet canton --manual-start -c "$poc/console.conf" run "$poc/snapshot.canton"
```

This exports a new file and imports it with Canton’s default contract ID validation. It does not reconnect LocalNet. If import fails, preserve the error and discard the test participant before retrying; do not assume repair failure left the database unchanged.

## Verify and record

1. Before import, confirm that the fixture contract ID is active on DevNet at the chosen offset and absent on LocalNet. After a successful import, reconnect LocalNet **only** to its local synchronizer and query its Ledger API ACS as the original party, using a user with `readAs` for that party. If local hosting or rights cannot be established, record that as a blocker; do not copy DevNet keys or topology to get around it.
2. Compare the contract ID and template with the source fixture. Confirm that the destination response names the LocalNet synchronizer. Check that the source fixture is still active. An import accepted by the Admin API, without a successful destination read, is a partial result.
3. Record both Canton/Splice versions, protocol versions, snapshot size, and timings. If it fails, note whether the blocker was export, package or contract ID validation, or destination visibility. Share counts and errors with sensitive data removed, not the ACS artifact.

## What this does not prove

An ACS file contains active contract data, not participant identity or keys, transaction history, synchronizer state, topology, or Splice app databases. Changing the synchronizer association does not make contracts exercisable or make source Splice contracts usable with the LocalNet DSO. A successful read would support a scoped ACS fixture for development, not a MainNet deployment restore. This PoC has not yet been run against live DevNet and LocalNet endpoints.
