# Tokens and ledger inspection

Tokens and ledger inspection let a developer create Token Standard V2 instruments, mint and transfer holdings, check balances, and query active contracts and transactions against a running LocalNet without manually passing `--endpoint` or switching away from the `app-provider` default role.

## Sub-features

- `token-create` creates an on-ledger token instrument on a running instance using auto-resolved `app-provider` ledger endpoint.
- `token-mint` mints holdings as `app-provider` and reports the resolved `host:port` and role.
- `token-transfer-balance` transfers holdings and verifies updated balances on both CLI and Web UI.
- `ledger-contracts-tx` lists active contracts and transactions via `contracts ls`, `tx ls`, and Web UI Explorer endpoints.

## How to get to it (user POV)

- Run `canton-devkit localnet token create|mint|transfer|burn|balance|balances --instance <name>` in a terminal.
- Run `canton-devkit localnet contracts ls --name <name>` and `canton-devkit localnet tx ls --name <name>` in a terminal.
- Open `/tokens` and `/explorer` in the Web UI (backed by `/api/tokens*`, `/api/instances/{name}/contracts`, and `/api/instances/{name}/transactions`).

## Driving it with control-devkit

Preconditions:

- An isolated verification session is running (`control-devkit.sh launch` and `control-devkit.sh doctor` passed).
- A Splice 0.6.11+ LocalNet instance `$INST` is running in `$CANTON_DEVKIT_REGISTRY` (see [instance-lifecycle.md](./instance-lifecycle.md)).

- **Create token instrument (CLI, no `--endpoint`).** Run `.pi/skills/verify-canton-devkit/scripts/control-devkit.sh cli --evidence tokens-and-ledger/token-create.txt -- localnet token create --instance "$INST" --non-interactive --name "Verify USD" --symbol VUSD --format json`. Exit code is `0`; output names the auto-resolved `app-provider` ledger endpoint and created instrument `VUSD`.
- **Mint holdings (CLI, `app-provider` default).** Run `.pi/skills/verify-canton-devkit/scripts/control-devkit.sh cli --evidence tokens-and-ledger/token-mint.txt -- localnet token mint --instance "$INST" --instrument VUSD --to app-provider --amount 100`. Exit code is `0` and output reports the resolved `app-provider` endpoint.
- **Confirm balances (CLI + Web UI).** Run `.pi/skills/verify-canton-devkit/scripts/control-devkit.sh cli --evidence tokens-and-ledger/balances-cli.txt -- localnet token balances --instance "$INST" --format json` and `.pi/skills/verify-canton-devkit/scripts/control-devkit.sh http --evidence tokens-and-ledger/matrix-http.txt "/api/tokens/matrix?instance=$INST"`. Both show `VUSD` with `100` balance for `app-provider`.
- **Inspect contracts and transactions (CLI + Web UI).** Run `.pi/skills/verify-canton-devkit/scripts/control-devkit.sh cli --evidence tokens-and-ledger/contracts-cli.txt -- localnet contracts ls --name "$INST" --format json`, `.pi/skills/verify-canton-devkit/scripts/control-devkit.sh http --evidence tokens-and-ledger/contracts-http.txt "/api/instances/$INST/contracts"`, and `.pi/skills/verify-canton-devkit/scripts/control-devkit.sh http --evidence tokens-and-ledger/tx-http.txt "/api/instances/$INST/transactions"`. All return `0` / `200` with non-empty ledger records.

## Gotchas

- Token commands select the instance with `--instance`; `contracts` and `tx` use `--name`.
- `token mint` has no `--format` flag; assert on its text output.
- Creating new on-ledger Token Standard V2 instruments requires Splice 0.6.11 or newer (`v2_capable: true` in `GET /api/splice/versions`).
- Operator-initiated token commands (`create`, `mint`, `burn`, transfer sender) must default to `app-provider` and auto-resolve the participant ledger endpoint from `--instance`; requiring `--endpoint` for a running instance or defaulting to `app-user` is a regression.
- Auto-resolution must print (CLI) or return (JSON/Web UI) the resolved `host:port` and role rather than silently connecting.
