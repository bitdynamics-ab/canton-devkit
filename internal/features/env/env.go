package env

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	apitypes "github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/envkey"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/vhost"
)

func buildEnvExport(name string) (apitypes.EnvExport, error) {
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
	authFile := filepath.Join(state.DataDir, "auth.json")
	writeAuthFile(authFile, state.Credentials)
	out.Vars["CANTON_AUTH_FILE"] = authFile

	for logical, port := range state.Ports {
		out.Vars[portEnvKey(logical)] = fmt.Sprintf("%d", port)
	}
	if port, ok := state.Ports["sv_ui"]; ok && port > 0 {
		out.Vars["CANTON_SCAN_UI_URL"] = fmt.Sprintf("http://%s:%d",
			vhost.Host(vhost.ServiceScan, name), port)
	}

	ledgerRolePortKeys := map[string]string{
		"app-user":     "app_user_ui",
		"app-provider": "app_provider_ui",
		"sv":           "sv_ui",
	}
	for role, portKey := range ledgerRolePortKeys {
		jsonHost, jsonPort := vhost.RoleHost(vhost.ServiceJSONLedger, role, name), state.Ports[portKey]
		grpcHost, grpcPort := vhost.RoleHost(vhost.ServiceGRPCLedger, role, name), state.Ports[portKey]
		if !slices.Contains(vhost.LedgerRoles, role) {
			jsonHost, jsonPort = "localhost", state.Ports["participant_json_"+role]
			grpcHost, grpcPort = "localhost", state.Ports["participant_ledger_"+role]
		}
		prefix := credEnvKeyPrefix(role)
		if jsonPort > 0 {
			out.Vars[prefix+"_JSON_LEDGER_API_URL"] = fmt.Sprintf("http://%s:%d", jsonHost, jsonPort)
		}
		if grpcPort > 0 {
			out.Vars[prefix+"_GRPC_LEDGER_API_URL"] = fmt.Sprintf("%s:%d", grpcHost, grpcPort)
		}
	}
	if port, ok := state.Ports["app_provider_ui"]; ok && port > 0 {
		out.Vars["CANTON_JSON_LEDGER_API_URL"] = fmt.Sprintf("http://%s:%d",
			vhost.RoleHost(vhost.ServiceJSONLedger, "app-provider", name), port)
		out.Vars["CANTON_GRPC_LEDGER_API_URL"] = fmt.Sprintf("%s:%d",
			vhost.RoleHost(vhost.ServiceGRPCLedger, "app-provider", name), port)
	}

	for role, cred := range state.Credentials {
		base := credEnvKeyPrefix(role)
		out.Vars[base+"_JWT"] = cred.JWT
		if cred.User != "" {
			out.Vars[base+"_USER"] = cred.User
		}
		if cred.Audience != "" {
			out.Vars[base+"_AUDIENCE"] = cred.Audience
		}
	}

	for alias, party := range state.Parties {
		if party.PartyID == "" {
			continue
		}
		out.Vars[credEnvKeyPrefix(alias)+"_PARTY"] = party.PartyID
	}

	return out, nil
}

func portEnvKey(logical string) string {
	return "CANTON_" + envkey.Segment(logical) + "_PORT"
}

func credEnvKeyPrefix(role string) string {
	return "CANTON_" + envkey.Segment(role)
}

type authFileEntry struct {
	Role     string `json:"role"`
	User     string `json:"user"`
	Audience string `json:"audience"`
	JWT      string `json:"jwt"`
}

func writeAuthFile(path string, creds map[string]registry.Credential) {
	if len(creds) == 0 {
		return
	}
	dir := filepath.Dir(path)
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return
	}
	entries := make(map[string]authFileEntry, len(creds))
	for role, c := range creds {
		entries[role] = authFileEntry{Role: c.Role, User: c.User, Audience: c.Audience, JWT: c.JWT}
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
