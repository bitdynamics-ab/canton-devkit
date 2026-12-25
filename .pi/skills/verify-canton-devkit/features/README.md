# canton-devkit verification map

This directory is the maintained source for verifying the user-facing behavior of `canton-devkit`. Read this index before driving the app, then follow the matching feature file as the recipe.

## Baseline preconditions

- Build `./bin/canton-devkit` and launch an isolated Web UI server via `.pi/skills/verify-canton-devkit/scripts/control-devkit.sh launch`.
- Run `.pi/skills/verify-canton-devkit/scripts/control-devkit.sh doctor` and require all checks to report `OK`.
- Confirm `CANTON_DEVKIT_REGISTRY` points inside `./.tmp/verify-canton-devkit/<run-id>/registry` so user state in `~/.canton-devkit/localnet/` is never read or mutated.
- Never drive an instance or Web UI process that was not started by this verification run.

## Driving conventions

- Start every recipe from the baseline state unless its preconditions state otherwise.
- Run CLI actions through `.pi/skills/verify-canton-devkit/scripts/control-devkit.sh cli --evidence <path> -- <args>`.
- Run Web UI REST actions through `.pi/skills/verify-canton-devkit/scripts/control-devkit.sh http --evidence <path> ...`.
- Keep quoted flags, JSON bodies, and paths literal.
- Exercise both CLI and Web UI surfaces whenever a feature spans both.
- Always run `control-devkit.sh cleanup` after a run (even on failure). Cleanup deletes scratch state under `./.tmp/verify-canton-devkit/<run-id>/` and preserves proof artifacts under `./artifacts/verify-canton-devkit/<run-id>/`.

## Proof and skip reporting

- Capture both the action and the resulting state, not only a summary line.
- CLI proof records the exact command, exit code, stdout, and stderr.
- HTTP proof records the method, URL, origin/host overrides, HTTP status code, response headers, and response body.
- Mutation proof includes a second read-only check confirming the side effect (files on disk, registry state, or a follow-up GET/list command).
- Report an unreachable path with the attempted command and the unmet precondition.
- Never report a skipped entry point as verified through a different path.

## Feature entry contract

Each feature file starts with an H1 title and one paragraph describing the user-visible behavior. It then uses exactly four H2 sections in this order:

1. `Sub-features` lists short IDs with one line for each behavior.
2. `How to get to it (user POV)` lists every user entry point.
3. `Driving it with control-devkit` starts with `Preconditions:` and uses labeled bullets that pair each user action with an exact command and observable result.
4. `Gotchas` lists traps that can waste or invalidate a verification run.

## Features

- [Doctor and Splice versions](./doctor-and-versions.md) covers host readiness checks, preflight parity, Splice version catalogue listing, and invalid-input handling across CLI and Web UI.
- [Agent skills](./agent-skills.md) covers listing bundled workflow skills, installing them to an isolated directory, overwrite protection, and force-reinstall across CLI and Web UI.
- [Web UI security and handshake](./web-ui-security.md) covers loopback liveness, schema-version handshake, CSRF Origin enforcement, DNS-rebinding Host enforcement, structured API 404s, and SSE readiness.
- [Instance lifecycle](./instance-lifecycle.md) covers creating, inspecting, wiring (`env`/`creds`), pausing/stopping, and tearing down an isolated LocalNet instance across CLI and Web UI.
- [Tokens and ledger inspection](./tokens-and-ledger.md) covers Token Standard V2 / CIP-0056 creation, minting, transfer, balance checks, and contract/transaction inspection with `app-provider` default role and automatic endpoint resolution.
