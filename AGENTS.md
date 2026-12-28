# Agent instructions

Follow [`CONTRIBUTING.md`](CONTRIBUTING.md). It is the source of truth for project conventions, including the no-comments policy.

## Agent workflow

- Work on a feature branch off `main`; do not commit to `main`.
- Match this repo's commit checks CI; authors should sign commits with their GitHub signing key before merge (see CONTRIBUTING "Commit signatures").
- Encode CI and code behavior in scripts, workflows, and tests. Keep `CONTRIBUTING.md` and `AGENTS.md` to rules and guidelines only; never narrate what code or CI workflows do, and remove existing narration when you touch a doc.
- Before implementing or porting new CLI commands, flags, HTTP routes, or schema changes, confirm the public surface (names, flags, routes, breaking changes) first; do not treat an unshipped branch as the UX spec.
- When a change alters CLI commands, flags, compose profiles, or HTTP routes, run `make surface` and commit `SURFACE.txt`.
- When a change adds a filter, skip, permission, or deletion, state what happens to unrecognised input and on failure before implementing. Recommend the fail-safe option, even if the request implies the other one (see CONTRIBUTING "Fail safe by default").
- Before review, run `/no-comments` on every file you touched (not only the changed lines), removing unnecessary pre-existing comments too.
- Prefer the smallest change that satisfies CONTRIBUTING; do not expand scope.
- DevKit Extension work follows the [approved proposal](https://github.com/canton-foundation/canton-dev-fund/blob/main/rfps/protocol-infrastructure-scalability-resilience/2026-09-BitDynamics-devkit-multi-synchronizer-proposal.md). Read the section and acceptance criteria for the feature first, and raise any conflict before implementing. The original DevKit proposal is delivered; do not track deviations from it.

## Architecture

The codebase follows the Dune rules in CONTRIBUTING "Architecture". Before writing code:

- Start a new feature with `make feature NAME=<f>`, which creates and wires its folder. Do not add branches to shared files.
- Never import one feature from another, or a feature/CLI/UI package from platform. Move shared code to platform.
- Never call `registry.Write` outside the lifecycle engine.
- Run `make lint-boundaries`. Do not add violations, `//nolint`, or config exemptions to get past it; an exemption is its own PR with a linked issue.

## Comments

Avoid code comments. Prefer types, names, tests, and structure so the code states intent without narration.

- Do not add why-comments, how-comments, or section banners.
- Do not leave a comment that explains a workaround or hack. Fix the root cause in the same change.
- Do not document temporary debt in comments; fix it or open a tracked issue and link the issue from the PR.
- Shell / CI scripts: Usage lines only when needed; no purpose essays above the shebang body.
- Allowed exceptions match CONTRIBUTING "Comments" (license headers, public API contracts, issue/RFC links for constraints code cannot express, behavior forced by an external dependency we cannot reshape).

Rationale: [Lauren Tan (@poteto) on comments](https://x.com/poteto/status/2110758788525621282).
