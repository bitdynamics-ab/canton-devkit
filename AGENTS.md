# Agent instructions

Follow [`CONTRIBUTING.md`](CONTRIBUTING.md). It is the source of truth for project conventions, including the no-comments policy.

## Agent workflow

- Work on a feature branch off `main`; do not commit to `main`.
- Match this repo's commit checks CI; authors should sign commits with their GitHub signing key before merge (see CONTRIBUTING "Commit signatures").
- Encode CI check behavior in scripts/workflows. Do not expand CONTRIBUTING or AGENTS to narrate soft-fail / advisory mechanics unless asked.
- Before review, run `/no-comments` on the diff.
- Prefer the smallest change that satisfies CONTRIBUTING; do not expand scope.

## Comments

Avoid code comments. Prefer types, names, tests, and structure so the code states intent without narration.

- Do not add why-comments, how-comments, or section banners.
- Do not leave a comment that explains a workaround or hack — fix the root cause in the same change.
- Do not document temporary debt in comments; fix it or open a tracked issue and link the issue from the PR.
- Shell / CI scripts: Usage lines only when needed; no purpose essays above the shebang body.
- Allowed exceptions match CONTRIBUTING "Comments" (license headers, public API contracts, issue/RFC links for constraints code cannot express, behavior forced by an external dependency we cannot reshape).

Rationale: [Lauren Tan (@poteto) on comments](https://x.com/poteto/status/2110758788525621282).
