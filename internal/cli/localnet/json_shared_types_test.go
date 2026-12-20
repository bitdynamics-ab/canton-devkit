package localnet

import (
	"bytes"
	"encoding/json"
	"testing"

	apitypes "github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func seedSharedTypesInstance(t *testing.T, name string) {
	t.Helper()
	s := registry.NewState(name, "0.8.1")
	s.ComposeProject = "canton-" + name
	s.DockerNetwork = name
	s.ContainerPrefix = name + "-"
	s.ProjectDir = t.TempDir()
	s.DataDir = registry.DataDirFor(name)
	s.Status = registry.StatusStopped
	s.Ports = map[string]int{
		"app_user_ui":                 4485,
		"participant_ledger_app-user": 2901,
		"participant_json_app-user":   2975,
	}
	s.Credentials = map[string]registry.Credential{
		"app-user": {Role: "app-user", User: "ledger-api-user", Audience: "https://canton.network.global", JWT: "eyJ.test.sig"},
	}
	if err := registry.Write(s); err != nil {
		t.Fatalf("seed registry: %v", err)
	}
}

func TestCLIJSON_UsesSharedTypes(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedSharedTypesInstance(t, "shapes")

	cases := []struct {
		name string
		args []string
		into func() any
	}{
		{"versions", []string{"versions", "--offline", "--format", "json"}, func() any { return &apitypes.SpliceVersionsResponse{} }},
		{"list", []string{"list", "--format", "json"}, func() any { return &apitypes.ListResponse{} }},
		{"status", []string{"status", "shapes", "--no-live", "--format", "json"}, func() any { return &apitypes.Instance{} }},
		{"env", []string{"env", "shapes", "--format", "json"}, func() any { return &apitypes.EnvExport{} }},
		{"creds", []string{"creds", "shapes", "--format", "json"}, func() any { return &[]apitypes.Credential{} }},
		{"skills list", []string{"skills", "list", "--format", "json"}, func() any { return &apitypes.SkillsListResponse{} }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := Build(false)
			var out, errw bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&errw)
			cmd.SetArgs(tc.args)
			if err := cmd.Execute(); err != nil {
				t.Fatalf("%s: %v\nstderr: %s", tc.name, err, errw.String())
			}
			dec := json.NewDecoder(&out)
			dec.DisallowUnknownFields()
			if err := dec.Decode(tc.into()); err != nil {
				t.Fatalf("%s --format json does not decode into its shared type: %v", tc.name, err)
			}
		})
	}
}
