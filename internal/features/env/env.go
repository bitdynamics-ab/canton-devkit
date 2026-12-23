package env

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	apitypes "github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/envkey"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/participants"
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
	writeAuthFile(authFile, participants.Credentials(state))
	out.Vars["CANTON_AUTH_FILE"] = authFile

	for logical, port := range state.Ports {
		out.Vars[portEnvKey(logical)] = fmt.Sprintf("%d", port)
	}
	if port, ok := state.Ports["sv_ui"]; ok && port > 0 {
		out.Vars["CANTON_SCAN_UI_URL"] = fmt.Sprintf("http://%s:%d",
			vhost.Host(vhost.ServiceScan, name), port)
	}

	ps := participants.List(state)
	defaultName := participants.Default(state)
	out.Vars["CANTON_PARTICIPANTS"] = strings.Join(participants.Names(state), ",")
	out.Vars["CANTON_DEFAULT_PARTICIPANT"] = defaultName
	for _, p := range ps {
		jsonHost, jsonPort := vhost.RoleHost(vhost.ServiceJSONLedger, p.Name, name), state.Ports[p.UIPortKey]
		grpcHost, grpcPort := vhost.RoleHost(vhost.ServiceGRPCLedger, p.Name, name), state.Ports[p.UIPortKey]
		if p.UIPortKey == "" {
			jsonHost, jsonPort = "localhost", p.Ports[registry.PortJSON]
			grpcHost, grpcPort = "localhost", p.Ports[registry.PortLedger]
		}
		if jsonPort <= 0 || grpcPort <= 0 {
			continue
		}
		jsonURL := fmt.Sprintf("http://%s:%d", jsonHost, jsonPort)
		grpcURL := fmt.Sprintf("%s:%d", grpcHost, grpcPort)
		prefix := credEnvKeyPrefix(p.Name)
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
		base := credEnvKeyPrefix(p.Name)
		out.Vars[base+"_JWT"] = p.Auth.JWT
		if p.Auth.User != "" {
			out.Vars[base+"_USER"] = p.Auth.User
		}
		if p.Auth.Audience != "" {
			out.Vars[base+"_AUDIENCE"] = p.Auth.Audience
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

func writeAuthFile(path string, creds []registry.Credential) {
	if len(creds) == 0 {
		return
	}
	dir := filepath.Dir(path)
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return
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
