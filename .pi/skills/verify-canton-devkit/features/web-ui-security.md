# Web UI security and handshake

Web UI security and handshake ensure the local server binds only to loopback, exposes a compatible schema version, enforces CSRF Origin checks on mutations, blocks DNS-rebinding Host headers on all methods, and returns structured JSON errors for unknown API routes.

## Sub-features

- `ui-health-handshake` serves `GET /healthz` (`ok`) and `GET /api/version` (`name`, `schema_version`).
- `ui-security-headers` attaches `X-Content-Type-Options: nosniff` and `Server: dpm` on responses.
- `ui-csrf-reject` rejects state-changing requests missing or mismatching `Origin` with HTTP `403`.
- `ui-host-reject` rejects non-loopback `Host` headers even on `GET` requests with HTTP `403`.
- `ui-api-404` returns JSON `{"error":"not found"}` with HTTP `404` for unknown `/api/*` paths instead of the SPA HTML.
- `ui-sse-origin` rejects `GET /events` when a mismatched `Origin` is present; requests without `Origin` are accepted.

## How to get to it (user POV)

- Start `canton-devkit localnet ui` and load `http://127.0.0.1:<port>/` in a browser.
- Query `/healthz`, `/api/version`, `/api/*`, and `/events` from the frontend or HTTP client.

## Driving it with control-devkit

Preconditions:

- An isolated verification session is running (`control-devkit.sh launch` and `control-devkit.sh doctor` passed).
- The server was NOT started with `--insecure-skip-origin-check` or `--allow-non-loopback`.

- **Health and version handshake.** Run `.pi/skills/verify-canton-devkit/scripts/control-devkit.sh http --evidence web-ui-security/version.txt /api/version`. Status is `200`, headers include `X-Content-Type-Options: nosniff` and `Server: dpm`, and body has `name == "canton-devkit"` and `schema_version` equal to `SCHEMA_VERSION` in `frontend/src/api.ts`.
- **CSRF rejection (missing Origin).** Run `.pi/skills/verify-canton-devkit/scripts/control-devkit.sh http --evidence web-ui-security/csrf-missing.txt -X POST --origin none -d '{"target":"claude"}' /api/skills/install`. Status is `403` and body begins with `forbidden:`.
- **CSRF rejection (cross-origin).** Run `.pi/skills/verify-canton-devkit/scripts/control-devkit.sh http --evidence web-ui-security/csrf-cross.txt -X POST --origin http://evil.example -d '{"target":"claude"}' /api/skills/install`. Status is `403` and body begins with `forbidden:`.
- **DNS-rebinding Host rejection.** Run `.pi/skills/verify-canton-devkit/scripts/control-devkit.sh http --evidence web-ui-security/host-reject.txt --host evil.example:7777 /api/version`. Status is `403` and body begins with `forbidden:`.
- **SSE cross-origin rejection.** Run `.pi/skills/verify-canton-devkit/scripts/control-devkit.sh http --evidence web-ui-security/sse-cross.txt --origin http://evil.example /events`. Status is `403` and body begins with `forbidden:`.
- **Structured API 404.** Run `.pi/skills/verify-canton-devkit/scripts/control-devkit.sh http --evidence web-ui-security/api-404.txt /api/nonexistent-route`. Status is `404`, `Content-Type` is `application/json`, and body is `{"error":"not found"}`.
- **SPA root check.** Run `.pi/skills/verify-canton-devkit/scripts/control-devkit.sh http --evidence web-ui-security/spa-root.txt /`. Status is `200` and `Content-Type` is `text/html`. If `launch --ui-bundle` was used, the HTML must NOT contain `DEVKIT_FRONTEND_PLACEHOLDER`.

## Gotchas

- `make build` embeds the tracked placeholder `internal/ui/dist/index.html`; pass `--ui-bundle` to `control-devkit.sh launch` when verifying the production Vite bundle.
- After running `make ui` / `launch --ui-bundle`, `git status` shows `internal/ui/dist/index.html` modified. Restore it before committing Go-only changes so hashed asset references are not committed over the tracked placeholder.
- `GET /events` is an open SSE stream; bound any `curl` call to `/events` with `--max-time 2` so it does not hang.
