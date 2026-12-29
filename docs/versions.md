# Splice version catalogue

DevKit pins to a **catalogue** of tested Splice versions embedded in the
binary so `localnet up` never composes-up an untested upstream tag.

## What DevKit fetches, and from where

> **Upstream repo:** [`canton-network/splice`](https://github.com/canton-network/splice)
> **Subtree extracted:** `cluster/compose/localnet/`
> **Fetch URL:** `https://github.com/canton-network/splice/archive/<commit-sha>.tar.gz`

That subtree is the canonical Splice LocalNet definition — `compose.yaml`,
`compose.env`, `resource-constraints.yaml`, `conf/`, `docker/`, `env/`.
DevKit downloads only that subtree on cache-miss and verifies it against
the catalogue's `content_sha`; the rest of the Splice source tree is
discarded.

### Not to be confused with `cn-quickstart`

[`digital-asset/cn-quickstart`](https://github.com/digital-asset/cn-quickstart)
is a separate repo that *builds on top of* the same Splice LocalNet to
provide an App-Provider quickstart with a backend service, frontend,
Daml workflows, etc. — see its README for context. DevKit deliberately
fetches the bare LocalNet base from `canton-network/splice` rather than
the App-Provider layer from cn-quickstart, because the lifecycle
commands (`up` / `down` / `status` / `creds` / `logs`) only need the
minimal infrastructure surface. App-Provider workflows are out of scope for DevKit;
users who want them can run cn-quickstart's `make start` on top of a
DevKit-managed LocalNet.

### A note on the upstream URL

GitHub may surface this repo as `hyperledger-labs/splice` in older
documentation (e.g. cn-quickstart's README still uses that name).
That URL redirects to `canton-network/splice` — GitHub's API resolves
both to the same canonical `full_name`, and tag SHAs match. DevKit uses
the canonical name in code and docs.

## Anatomy of a catalogue entry

```json
{
  "tag": "0.10.0",
  "commit": "4dc85cc2eb9b3451f5c38d992fa30ada958e80e8",
  "content_sha": "d1e8c0a709c8f5d9254d08c56ccd073ee3a163dc807529138ba1a4fac3ccfdbb",
  "size": 228432553,
  "major": "0.10",
  "min_memory_bytes": 8000000000,
  "recommended_memory_bytes": 12000000000
}
```

| Field | Source of truth | Why it's pinned |
|---|---|---|
| `tag` | Upstream git tag (or branch label for pre-releases) | User-facing identifier; what `--version` accepts. |
| `commit` | `git ls-remote --tags` at catalogue time (or branch HEAD for pre-releases) | Immutable, content-addressable. DevKit fetches via `archive/<commit>.tar.gz` so a force-pushed tag can't quietly change what `localnet up` installs. |
| `content_sha` | `scripts/compute-tree-sha.sh` | SHA-256 over the extracted `cluster/compose/localnet/` subtree (sorted by path). Stable across upstream gzip-envelope rewrites; this is the authoritative integrity check at fetch time. |
| `size` | byte count of the source-tarball | Informational; used to print a hint before download and to size the in-flight body cap. |
| `major` | first two segments of `tag` (or set manually for branch tags) | Routes to the per-major Splice adapter for that release line. |
| `min_memory_bytes` | override only (see `versions.go`) | Optional. Minimum Docker daemon memory the version needs to start cleanly; the pre-flight memory gate refuses to `up` below it. Omit when the line matches the code default (8 GB). When set, later tags in the same major inherit the largest override; otherwise the code default applies. |
| `recommended_memory_bytes` | override only (see `versions.go`) | Optional. The value at which the version runs without resource warnings; surfaced as the "raise Docker memory to ≥ N" remediation hint when the minimum passes but this threshold is not met. Omit when the line matches the code default (12 GB). Same-major inheritance matches `min_memory_bytes`. |
| `channel` *(optional)* | catalogue maintainer | `""` / `"stable"` → production-ready; `"alpha"` → opt-in pre-release. `up` prints a one-line warning when an alpha entry is selected. |
| `image_repo` *(optional)* | catalogue maintainer | Overrides the default Docker image repository. Defaults to `ghcr.io/digital-asset/decentralized-canton-sync/docker`. The adapter forwards this as the `IMAGE_REPO` compose env. |
| `image_tag` *(optional)* | catalogue maintainer | Overrides the Docker image tag. Empty falls back to `tag`, which is right for stable releases. The adapter forwards it as the `IMAGE_TAG` compose env. |

## Supported release lines

DevKit supports the newest three Splice release lines, for example 0.9, 0.10 and 0.11. The supported lines are the ones in the catalogue. When `scripts/add-splice-version.sh` adds the first release of a new line, it removes every release of the oldest one.

| Release | `localnet up` |
|---|---|
| In the catalogue | Starts. |
| Supported line, not in the catalogue | Needs `--allow-uncurated`. |
| Older line, for example 0.8 | Needs `--allow-uncurated`, warns, and uses the settings of the oldest line DevKit knows. |
| Newer line that DevKit does not know | Needs `--allow-uncurated`, warns, and uses the settings of the newest line DevKit knows. |

A LocalNet that already exists on an older line does not need the flag. `up`, `down`, `restart` and `remove` continue to work. The first `up` after DevKit drops the line needs network access to look up the release.

The `token-standard-v2` snapshot is no longer in the catalogue, and it is not a Splice release, so DevKit cannot start it. You can still stop and remove a LocalNet that uses it. Token Standard V2 is part of every supported release.

## Discovering versions

```sh
dpm localnet versions             # supported + available upstream
dpm localnet versions --offline   # supported only (no network)
dpm localnet versions --format=json
```

`--format=json` prints the same object as the Web UI's `GET /api/splice/versions`: `schema_version`, `latest_alias`, `upstream_fetched`, an optional `upstream_warning`, and a `versions` array, newest first. Each entry has `tag`, `status`, `channel`, `major`, `commit`, `upstream_commit`, `image_repo`, `v2_capable` and `note`. The CLI lists alpha-channel entries; the Web UI version picker leaves them out.

Status flags per row:

| Status | Meaning |
|---|---|
| `latest` | Supported, and the catalogue's `latest_alias`. |
| `supported` | Catalogued; upstream pin matches. Safe to use. |
| `drifted` | Catalogued; upstream tag has been force-moved to a different commit. **Security signal** — re-review the catalogue entry before trusting. |
| `available` | Upstream has the tag; not yet in the catalogue. A maintainer can add it via the helper below. |
| `catalogued-only` | In the catalogue, but the online tag listing does not contain the same label. For stable entries this usually means the upstream tag was deleted and should be investigated before removal. |

## Adding a new version (maintainer flow)

```sh
scripts/add-splice-version.sh 0.11.1
```

The script:
1. Resolves `0.11.1` → commit SHA via the GitHub REST API
   (peeling annotated tags). Set `GITHUB_TOKEN` or `GH_TOKEN` to
   raise the anonymous API rate limit when adding several tags.
2. Downloads the archive at that commit.
3. Extracts the `cluster/compose/localnet/` subtree.
4. Computes `ContentSHA` via `scripts/compute-tree-sha.sh`.
5. Inserts a new entry into `versions.json` (sorted by tag) and points
   `latest_alias`, the default `--version latest`, at the newest stable
   release. Removes the releases of every line older than the newest three.
6. Prints the diff. **Does not commit.**

A maintainer then:
- Reviews the diff.
- Sets `min_memory_bytes` and `recommended_memory_bytes` only when
  the release line needs floors different from the code defaults
  (8 GB min / 12 GB recommended), using that release's
  `cluster/compose/localnet/resource-constraints.yaml`. One override
  on the major line is enough; later tags inherit it.
- Confirms the newest entry boots, because new LocalNets use it by
  default. A test fails when `latest_alias` is not the newest stable
  release, so a release that does not work must stay out of the
  catalogue.
- Commits + pushes.

The weekly `.github/workflows/refresh-versions.yml` workflow discovers
upstream semver tags that are newer than the highest already-catalogued
semver and whose major has a DevKit adapter, runs the same script with `GITHUB_TOKEN`, and opens a PR on
`chore/refresh-splice-versions` for review.

## Two-layer resolution

DevKit exposes the catalogue as the *default* tier of a two-layer
version model — the curated path stays audited, and an explicit
opt-in unlocks arbitrary upstream tags for prerelease testing.

| Layer | Trigger | Source | ContentSHA | Notes |
|-------|---------|--------|------------|-------|
| 1 — Curated | `--version <tag>` for any tag in `versions.json` (or `--version latest`) | Embedded catalogue | Pinned at catalogue time, verified post-extract | Default. Audited. Offline. |
| 2 — Upstream | `--version <tag> --allow-uncurated` for any tag not in the catalogue | `api.github.com/repos/canton-network/splice/git/refs/tags/<tag>` | Computed on first extract, recorded for future runs | Requires explicit opt-in. Network on first call. Cached at `~/.canton-devkit/cache/resolved-versions.json`. |

Layer 2 trades audit for flexibility: it lets a user spin up a
`0.11.0-alpha.1` LocalNet without waiting for a catalogue PR, but
DevKit can't promise the bits were tested against this release.
Orchestrators print a one-line "Using uncurated Splice tag" warning
on the layer-2 path so the user is never surprised.

Because layer 2 covers the prerelease use case, the catalogue is
strictly a curated-by-humans surface — entries are only added by a
maintainer, never by automation.

## Why not just point at the latest tag?

Three reasons the catalogue is curated:

1. **Reproducibility.** A user running `localnet up --version 0.11.0`
   today must get exactly the bits that were tested when the entry
   was added. Tag-only resolution would let `0.11.0` quietly point at
   different code if the upstream tag is moved.

2. **Surface area control.** Splice ships pre-release tags
   (`next-cilr`, etc.) and partial-release tags that aren't intended
   for downstream consumption. DevKit doesn't aim to support every
   commit that happens to land in the repo.

3. **Adapter routing.** DevKit ships per-major adapters for each Splice
   major version. A new major version (e.g. `0.12.x`)
   needs a corresponding adapter before it can be added to the catalogue.
   Until then, `--allow-uncurated` starts it with the newest adapter and
   warns that the LocalNet may not start. The script
   leaves `major` blank for non-N.N.N tags so a maintainer notices.

## Why the content SHA, not the tarball hash

Pinning the gzip-tarball SHA would be brittle: GitHub regenerates
source-tarballs lazily and the gzip metadata can drift, so the same
source tree can yield different tarball hashes over time. The catalogue
therefore pins the commit SHA in the URL plus a ContentSHA over the
extracted tree — a complete integrity check that is stable across gzip
envelope rewrites.
