package localnet

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	apitypes "github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
)

// Shared env export. Both the CLI (`dpm localnet env`) and the Web UI
// (`GET /api/instances/{name}/app-config`) MUST surface the same
// endpoint + credential + party set, so the builder below is the single
// source of truth they both call. See CONTRIBUTING.md
// "CLI ↔ Web UI parity".

// Splice UIs/APIs are served on LocalNet behind instance-scoped nginx
// virtual hosts of the form <service>.<instance>.localhost (see
// WriteNginxVhostOverlay and instanceVHost). We surface those hosts in
// explicit, self-describing URL vars (CANTON_SCAN_UI_URL,
// CANTON_*_LEDGER_API_URL) rather than leaving operators to derive them
// from the bare UI ports.
//
// *.localhost resolves to 127.0.0.1 in browsers, curl, and Go, but NOT
// in the JVM/Node/Python resolvers (and some Rust HTTP clients) — those
// need an explicit Host header (HTTP) / :authority pseudo-header (gRPC)
// or an /etc/hosts entry.

func BuildEnvExport(name string) (apitypes.EnvExport, error) {
	state, err := registry.Read(name)
	if err != nil {
		return apitypes.EnvExport{}, err
	}
	out := apitypes.EnvExport{
		SchemaVersion: apitypes.SchemaVersion,
		Instance:      name,
		Vars: make(map[string]string,
			len(state.Ports)*2+len(state.Credentials)*3+len(state.Parties)+4),
	}

	out.Vars["CANTON_INSTANCE"] = name
	out.Vars["CANTON_SPLICE_VERSION"] = state.SpliceVersion
	// CANTON_AUTH_FILE points at the per-instance auth.json a user can
	// load with `jq` (<DataDir>/auth.json). writeAuthFile materialises
	// it (best-effort, 0600 — it carries the dev JWTs) when the data dir
	// and credentials are present, so the path resolves for a healthy
	// instance. The var is always emitted (it documents the conventional
	// location) regardless of whether the write succeeded.
	authFile := filepath.Join(state.DataDir, "auth.json")
	writeAuthFile(authFile, capturedCredentials(state))
	out.Vars["CANTON_AUTH_FILE"] = authFile

	for logical, port := range state.Ports {
		out.Vars[PortEnvKey(logical)] = fmt.Sprintf("%d", port)
	}
	// The scan UI is reachable on the SV UI port behind the
	// scan.<instance>.localhost nginx vhost. Surface it under an
	// explicit, self-describing key so a dApp doesn't have to know the
	// vhost trick. Skipped when sv_ui wasn't captured (instance
	// pre-dates port capture, or came up without the SV profile).
	if port, ok := state.Ports["sv_ui"]; ok && port > 0 {
		out.Vars["CANTON_SCAN_UI_URL"] = fmt.Sprintf("http://%s:%d",
			instanceVHost(VHostServiceScan, name), port)
	}

	ps := participants.List(state)
	defaultName := participants.Default(state)
	out.Vars["CANTON_PARTICIPANTS"] = strings.Join(participants.Names(state), ",")
	out.Vars["CANTON_DEFAULT_PARTICIPANT"] = defaultName
	for _, p := range ps {
		port := state.Ports[p.UIPortKey]
		if p.UIPortKey == "" || port <= 0 {
			continue
		}
		jsonURL := fmt.Sprintf("http://%s:%d", instanceVHostRole(VHostServiceJSONLedger, p.Name, name), port)
		grpcURL := fmt.Sprintf("%s:%d", instanceVHostRole(VHostServiceGRPCLedger, p.Name, name), port)
		prefix := CredEnvKeyPrefix(p.Name)
		out.Vars[prefix+"_JSON_LEDGER_API_URL"] = jsonURL
		out.Vars[prefix+"_GRPC_LEDGER_API_URL"] = grpcURL
		if p.Name == defaultName {
			out.Vars["CANTON_JSON_LEDGER_API_URL"] = jsonURL
			out.Vars["CANTON_GRPC_LEDGER_API_URL"] = grpcURL
		}
	}

	for _, p := range ps {
		if p.Auth.JWT == "" {
			continue
		}
		base := CredEnvKeyPrefix(p.Name)
		out.Vars[base+"_JWT"] = p.Auth.JWT
		if p.Auth.User != "" {
			out.Vars[base+"_USER"] = p.Auth.User
		}
		if p.Auth.Audience != "" {
			out.Vars[base+"_AUDIENCE"] = p.Auth.Audience
		}
	}

	// Real party ids, keyed by alias -> CANTON_<ALIAS>_PARTY. The role
	// parties are seeded under an alias equal to the role name
	// ("app-user", "app-provider", "sv") so a dApp can submit on behalf
	// of a role's party (CANTON_APP_USER_PARTY) without a separate scan
	// call; developer-created aliases (`party new bob`) get the same
	// treatment (CANTON_BOB_PARTY). Aliases validate against
	// ^[a-z][a-z0-9-]{0,62}$ (see token.validAlias), so the normalised
	// key is always a valid shell identifier. Skipped when the PartyID
	// hasn't been resolved yet (a key with an empty value is worse than
	// an absent one — see CaptureCantonPorts' "missing means unknown").
	for alias, party := range state.Parties {
		if party.PartyID == "" {
			continue
		}
		out.Vars[CredEnvKeyPrefix(alias)+"_PARTY"] = party.PartyID
	}

	return out, nil
}

// PortEnvKey converts a logical port name ("app_user_ui" or
// "app-provider-ui") into the canonical CANTON_<UPPER>_PORT env-var
// key. Both underscore and hyphen are normalised because the state
// file's Port keys vary across adapter versions.
func PortEnvKey(logical string) string {
	return "CANTON_" + normalizeEnvSegment(logical) + "_PORT"
}

func CredEnvKeyPrefix(role string) string {
	return "CANTON_" + participants.EnvSegment(role)
}

// normalizeEnvSegment upper-cases a logical name and replaces hyphens
// with underscores so a value like "app-user-ui" produces
// APP_USER_UI. Shared by the port and credential key builders so the
// two never drift.
func normalizeEnvSegment(s string) string {
	return strings.ReplaceAll(strings.ToUpper(s), "-", "_")
}

// authFileEntry is one role's credentials as written to auth.json. It
// mirrors registry.Credential but is declared here so the on-disk
// auth-file shape is owned by the env layer that emits CANTON_AUTH_FILE.
type authFileEntry struct {
	Role     string `json:"role"`
	User     string `json:"user"`
	Audience string `json:"audience"`
	JWT      string `json:"jwt"`
}

// writeAuthFile materialises auth.json (a 0600 JSON object keyed by
// role, so a script can `jq -r '."app-provider".jwt' "$CANTON_AUTH_FILE"`)
// next to the instance's data dir, making CANTON_AUTH_FILE resolve.
//
// Best-effort: a no-op when there are no credentials, the parent data
// dir doesn't exist (a stale instance — we never MkdirAll one), or
// marshalling/writing fails. Safe to call on every env export.
//
// The write goes through a temp-file-in-same-dir + explicit Chmod(0600)
// + Rename (mirroring registry.atomicWrite): the rewrite runs on every
// export so a pre-existing world-readable auth.json is re-tightened to
// 0600 (umask-independent), and the atomic rename never leaves partial
// JSON behind on a crash.
func writeAuthFile(path string, creds []registry.Credential) {
	if len(creds) == 0 {
		return
	}
	dir := filepath.Dir(path)
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return // data dir absent — don't create a tree for a stale instance
	}
	entries := make(map[string]authFileEntry, len(creds))
	for _, c := range creds {
		entries[c.Role] = authFileEntry{Role: c.Role, User: c.User, Audience: c.Audience, JWT: c.JWT}
	}
	body, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, ".tmp-auth-*")
	if err != nil {
		return
	}
	tmpPath := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(append(body, '\n')); err != nil {
		_ = tmp.Close()
		return
	}
	// Chmod explicitly (umask-independent) so the temp — and the file it
	// becomes after the rename — is 0600 regardless of the process umask.
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return
	}
	if err := tmp.Close(); err != nil {
		return
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return
	}
	committed = true
}
