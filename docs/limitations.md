# Known limitations

Things DevKit does not (yet) do well, with the rationale and
workarounds where applicable. This list is updated as limitations are
resolved.

## Instance naming

- **`--name` must be a DNS label.** Names are validated against RFC 1123:
  1-63 chars of lowercase `[a-z0-9-]`, must start and end with `[a-z0-9]`.
  Uppercase, underscores, and leading/trailing hyphens are rejected.
  DNS-label form was chosen so the same name is safe to embed as a
  hostname in a future `{service}.{instance}.localhost` routing model
  without a second translation step. Name validation is centralized so
  every surface enforces the same rule.
  *Migration:* instances created with an older release that still
  allowed uppercase or underscore names (e.g. `MyStack`, `my_stack`)
  must be torn down with that older binary and re-created under a
  DNS-label name.

## API schema version 2

DevKit's JSON output and Web UI API are at `schema_version` 2. The change from 1:

- `localnet versions --format=json` prints an object (`schema_version`, `latest_alias`, `versions`, …) with snake_case fields, instead of a bare array with `Tag`, `Status` and `CataloguedCommit` keys. Scripts that read the old array need updating.
- Progress events for `up`, `down`, `snapshot` and `restore`, in the Web UI's server-sent events and in `--progress json`, carry `schema_version`, `seq`, `time`, `operation` and `instance` on every event.

The Web UI compares its own `schema_version` with the server's on load and shows a schema-version mismatch screen if they differ, for example a browser tab still running an older DevKit's UI. Reload the tab after upgrading.

## Registry schema 2

Each instance's record lives in `~/.canton-devkit/localnet/<name>/state.json`. This DevKit writes schema 2, which adds the instance's topology (participants, synchronizers and a fingerprint), its host binding, the DevKit version that started it, the files DevKit generated for it and the duration of each step of the last `up`.

- A schema 1 record is upgraded in memory when DevKit reads it, and saved as schema 2 the next time DevKit saves the record. Before that first save, the original file is copied to `state.v1.json` in the same directory.
- An older DevKit's `status`, `down` and other commands that read the record refuse a schema 2 record and ask you to upgrade. **An older DevKit's `localnet up` does not check:** it treats the instance as new, starts it with that DevKit's default Splice version and replaces `state.json`. Do not run an older DevKit's `up` on an instance this DevKit has used.
- To go back to an older DevKit, copy `state.v1.json` over `state.json` first; anything that changed after the upgrade is not in the copy.
- `state.v1.json` is written only once. If an older DevKit rewrites the record as schema 1 and you upgrade again, the backup still holds the first upgrade's copy, not the newer one.
- This DevKit's `up` refuses a record it cannot read, such as one written by a newer DevKit, instead of replacing it.
- A snapshot taken on this DevKit carries snapshot schema 4, or 5 when the instance was created from a LocalNet config, and a schema 2 record, so an older DevKit refuses to restore it before touching the database. This DevKit still restores snapshots taken on older DevKits.
- Containers now carry the labels `io.canton-devkit.instance`, `io.canton-devkit.schema` and `io.canton-devkit.fingerprint`. Because the labels are new, the first `up` after upgrading recreates any containers the instance still has. The ledger data in the Postgres volume is kept.

## Container image pinning

- **Splice container images are pulled by mutable ghcr tags, not
  digests.** The catalogue pins the source TREE (commit SHA +
  post-extract ContentSHA), but Splice's compose references every image
  through a single shared `IMAGE_TAG` variable
  (`image: "${IMAGE_REPO}canton:${IMAGE_TAG}"`,
  `${IMAGE_REPO}splice-app:${IMAGE_TAG}`, the web UIs, …). Because one
  variable addresses ~6 distinct images, per-image `@sha256:` digests
  cannot be injected via the compose env — a single digest can't pin
  six different images.

  Instead DevKit VERIFIES post-up: after services are healthy it records
  each running image's content digest (image ID) in `state.json`
  (`image_digests`) and, on a later `up` of the SAME version,
  WARNs if a digest changed — i.e. a mutable ghcr tag was republished
  under you (`restart` reuses the existing containers, so no re-check
  happens there). This is a warning,
  not a gate (a digest can legitimately change if you manually re-pull),
  and it's best-effort (a capture failure just skips the check). True
  digest-pinning at pull time would need upstream Splice to expose
  per-image digest variables in its compose.

## Compose env reconstruction

- **`composeContext` rebuilds env from registry state.**
  `down` / `restart` / `pause` / `clean` need the env that was passed
  to `up`; DevKit reconstructs it from `state.json` so a fresh shell
  can still operate the instance. (`logs` and `creds` read the
  registry/containers directly and need no env reconstruction.)
  Any new env var a future Splice release adds
  that is not captured in state will silently break operations from a
  fresh shell.

## Integration testing

- **Integration coverage for `localnet up` against real Splice runs
  nightly, not on every PR.** Unit tests cover parsers and
  orchestration on every PR, but the end-to-end bring-up flow runs
  only nightly (and on PRs labeled `run-integration`) via
  `.github/workflows/integration.yml`, so drift in the upstream
  Splice compose contract can land up to a day before CI notices.

## Memory requirements

- **Splice's full stack wants ~12 GB of Docker memory.**
  `cluster/compose/localnet/resource-constraints.yaml` (from
  [canton-network/splice](https://github.com/canton-network/splice))
  sums to canton 4 GB + splice 3 GB +
  postgres 2 GB + console 2 GB + 7 UI services @ 256-512 MB (plus
  nginx/swagger-ui) ≈ 13 GB of limits — DevKit's coded recommendation
  is 12 GB. In practice a single instance runs on 7-8 GB because most of those
  limits are headroom. But:

  - **Two concurrent instances exceed 8 GB Docker** → splice in one of
    them gets OOM-restarted by docker, never reaches healthy, and
    `WaitForHealthy` times out at 25 min.
  - **GitHub `ubuntu-latest` runners have 16 GB RAM on public repos
    but only 8 GB on private repos** — on private-repo runners `up`
    starts but Splice's onboarding may not complete; use a larger
    runner class or a self-hosted runner there.
  - **Docker Desktop defaults to 50% of host memory** (8 GB on a
    16 GB Mac). Bump via Settings → Resources before running
    multi-instance scenarios.

  The preflight check uses code defaults of 4 GB minimum and 6 GB
  recommended. Catalogue entries may override those per release line
  (today 8 GB min / 12 GB recommended for the 0.6+ lines); tags with
  no override of their own inherit the largest same-major override,
  otherwise the code defaults. Below the recommended threshold
  preflight WARNs but does not refuse.

  On timeout, `WaitForHealthy` now dumps the last `docker compose ps`
  snapshot in its error so the stuck service + state are visible
  without re-running anything.

## Snapshot restore

- **`restore` requires the target instance to already exist (was `up`
  at least once).** A restore loads a `pg_dumpall` stream into the
  instance's EXISTING Postgres volume via a throwaway loader container.
  That volume is only a Docker-Compose-owned volume after an `up`
  created it. Restoring into a never-`up` instance would force the
  loader's `docker run -v <vol>:...` to CREATE the volume out of band —
  producing a volume Compose does not own. `docker compose down
  --volumes` (used by `localnet down` and `localnet remove --force`)
  only removes volumes Compose itself created, so such an orphan volume
  survives teardown and is silently adopted (with a "volume … already
  exists but was not created by Docker Compose" warning) on the next
  `up`. To keep the "never create a volume outside Compose" invariant,
  restore now refuses when the instance is not registered and tells the
  user to run `localnet up <name>` first. This also applies to
  cross-name restore: the target name must have been `up` too.
  *Workaround:* run `localnet up <name>` (or `up <newname>` for a
  cross-name restore) before `localnet restore`.

- **The restore precondition is enforced via the registry, not a Docker
  volume-ownership check (known gap).** The guard checks that a registry
  record exists for the target instance, which is a PROXY for "the
  Compose-owned volume exists". `up` writes `state.json` early (at
  "creating" time, before the volume is guaranteed to exist), so a
  crashed/half-finished `up` can leave a registry entry with no volume —
  in which case restore would still proceed and the loader would
  re-create the volume out of band, reintroducing the orphan. The
  robust check is to verify the volume carries Compose's ownership
  labels (`com.docker.compose.project=canton-<name>` and
  `com.docker.compose.volume=postgres`) via a label-filtered
  `docker volume ls` — a bare `docker volume inspect <name>` is NOT
  sufficient because a detached `docker run -v` volume exists under the
  same name yet lacks those labels. That label-based volume-ownership
  check is intentionally deferred for now; the registry gate covers the
  common case. Tracked as a follow-up.

## Platform parity

- **Homebrew formula targets macOS arm64 and Linux x86_64 only.**
  Matches the release matrix. macOS Intel, Linux ARM, and Windows are
  intentionally out of scope.
- **Windows users**: use the standalone zip from GitHub Releases
  rather than DPM until the Windows `.exe` path through DPM is
  verified.

## Observability: transitional dual stack

DevKit runs a host-level shared Prometheus + Grafana stack — one
stack serves every running LocalNet via file-based service discovery,
refcounted by target file. See
[Observability](observability.md#stack-topology--host-shared-with-a-transitional-per-instance-overlay)
for the topology.

- **`up --observability-mode` selects the sidecar stack.** `auto`
  (default) serves metrics from the shared stack and skips the
  per-instance Prometheus + Grafana overlay when the shared stack is
  reachable — avoiding roughly **~600 MiB** of duplicated overhead per
  environment. `shared` forces shared-only; `per-instance` forces the
  overlay. The choice is persisted, so a re-up preserves it.
- **Why the per-instance fallback is kept.** The per-instance scrape
  uses in-network service DNS (`canton:10013`) rather than
  `host.docker.internal`, so it works on any platform regardless of the
  Linux `host-gateway` mapping; `auto` falls back to it when the shared
  stack can't be started.
- **Native-Linux validation.** `scripts/e2e-observability.sh` (self-hosted
  Linux CI) brings up a shared-mode instance and asserts the shared
  Prometheus scrapes it via `host.docker.internal`. `auto` also
  health-probes the shared Prometheus and falls back to the per-instance
  overlay when it is up but not serving. Making `shared` the default (and
  dropping the overlay entirely) follows that e2e going green; until then
  `per-instance` is the platform-independent escape hatch.
