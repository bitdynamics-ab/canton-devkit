# Agent instructions

Follow [`CONTRIBUTING.md`](CONTRIBUTING.md). It is the source of truth for project conventions, including the no-comments policy.

## Agent workflow

- Work on a feature branch off `main`; do not commit to `main`.
- Match this repo's commit checks CI: human author/committer (no AI-tool identities or AI `Co-authored-by` trailers). Prefer every commit GitHub-**Verified**. Do not leave Cursor-signed commits on a human author (`Unverified` / `unknown_key`); the human author should re-sign with their GitHub signing key before merge (see CONTRIBUTING "Commit signatures").
- When committing as a human identity from a Cloud Agent, use `git -c commit.gpgsign=false` and do not add `Co-authored-by` trailers, so a Cursor signing key is not attached to that author.
- Encode CI check behavior in scripts/workflows. Do not expand CONTRIBUTING or AGENTS to narrate soft-fail / advisory mechanics unless asked.
- Before review, run `/no-comments` on the diff.
- Prefer the smallest change that satisfies CONTRIBUTING; do not expand scope.
