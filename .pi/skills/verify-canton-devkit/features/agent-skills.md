# Agent skills

Agent skills let a user browse the bundled `canton-devkit` workflow guides and install them into an agent skills directory without overwriting locally modified files unless force is requested.

## Sub-features

- `skills-list-cli` returns the bundled skill documents in JSON format.
- `skills-list-http` returns the same skill list and schema version from `GET /api/skills`.
- `skills-install-cli` writes `<skill-name>/SKILL.md` files into an isolated target directory.
- `skills-install-http` installs the same files via `POST /api/skills/install` with real CSRF Origin verification.
- `skills-overwrite-guard` preserves locally modified `SKILL.md` files unless `force` is set.

## How to get to it (user POV)

- Run `canton-devkit localnet skills list [--format json]` in a terminal.
- Run `canton-devkit localnet skills install [--target claude|codex] [--dir <path>] [--force]` in a terminal.
- Open `/agent` in the Web UI (backed by `GET /api/skills` and `POST /api/skills/install`).

## Driving it with control-devkit

Preconditions:

- An isolated verification session is running (`control-devkit.sh launch` and `control-devkit.sh doctor` passed).
- `source ./.tmp/verify-canton-devkit/$(cat ./.tmp/verify-canton-devkit/current-run-id)/env.sh` is loaded so `$SCRATCH_DIR` is set.

- **List skills (CLI).** Run `.pi/skills/verify-canton-devkit/scripts/control-devkit.sh cli --evidence agent-skills/list-cli.txt -- localnet skills list --format json`. Exit code is `0`; JSON has `schema_version` and a non-empty `skills` array.
- **List skills (Web UI).** Run `.pi/skills/verify-canton-devkit/scripts/control-devkit.sh http --evidence agent-skills/list-http.txt /api/skills`. Status is `200`; `skills` length and names match the CLI output.
- **Install skills to isolated dir (CLI).** Run `.pi/skills/verify-canton-devkit/scripts/control-devkit.sh cli --evidence agent-skills/install-cli.txt -- localnet skills install --dir "$SCRATCH_DIR/skills-cli"`. Exit code is `0` and `$SCRATCH_DIR/skills-cli/*/SKILL.md` files exist on disk.
- **Install skills to isolated dir (Web UI).** Run `.pi/skills/verify-canton-devkit/scripts/control-devkit.sh http --evidence agent-skills/install-http.txt -X POST -d "{\"target\":\"claude\",\"dir\":\"$SCRATCH_DIR/skills-http\"}" /api/skills/install`. Status is `200`, `count` equals the bundled skill count, `skipped` is empty, and `$SCRATCH_DIR/skills-http/*/SKILL.md` files exist on disk.
- **Verify overwrite protection.** Append `# local edit` to one installed file in `$SCRATCH_DIR/skills-http/*/SKILL.md`, then re-run `POST /api/skills/install` without `force` (`--evidence agent-skills/install-skip.txt`). Status is `200`, `skipped` contains the modified skill, and the `# local edit` marker remains on disk.
- **Verify force overwrite.** Re-run `POST /api/skills/install` with `"force":true` (`--evidence agent-skills/install-force.txt`). Status is `200`, `skipped` is empty, and the `# local edit` marker is replaced by the bundled content.

## Gotchas

- Never omit `--dir` (CLI) or `"dir"` (HTTP) during verification; the default writes into `~/.claude/skills` or `~/.codex/skills` on the host.
- `POST /api/skills/install` rejects unknown JSON fields (`DisallowUnknownFields`) with HTTP `400`.
- Both surfaces read from the same embedded skill catalogue; a count or name mismatch indicates a parity regression.
