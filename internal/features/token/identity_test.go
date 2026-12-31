package token

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/spf13/cobra"
)

func seedCustomDefault(t *testing.T) {
	t.Helper()
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	s := registry.NewState("bank", "0.10.4")
	s.Status = registry.StatusRunning
	s.Topology = &registry.Topology{
		DefaultParticipant: "bank-a",
		Participants: []registry.Participant{
			{Name: "bank-a", Ports: map[string]int{registry.PortLedger: 5201}},
			{Name: "bank-b", Ports: map[string]int{registry.PortLedger: 5301}},
		},
	}
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
}

func TestResolveRole(t *testing.T) {
	seedCustomDefault(t)
	for _, tc := range []struct{ name, instance, role, want, wantErr string }{
		{"default of the instance", "bank", "", "bank-a", ""},
		{"named", "bank", "bank-b", "bank-b", ""},
		{"not on the instance", "bank", "app-provider", "", `unknown validator "app-provider" on instance "bank" (validators: bank-a, bank-b)`},
		{"unregistered instance", "ghost", "", DefaultRole, ""},
		{"unregistered instance and a name", "ghost", "app-user", "app-user", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveRole(tc.instance, tc.role)
			if msg := errText(err); got != tc.want || msg != tc.wantErr {
				t.Errorf("resolveRole = %q, %q; want %q, %q", got, msg, tc.want, tc.wantErr)
			}
		})
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestResolveRole_ReportsUnreadableState(t *testing.T) {
	seedCustomDefault(t)
	if err := os.WriteFile(registry.PathFor("bank"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := resolveRole("bank", ""); err == nil {
		t.Errorf("resolveRole = %q, want an error", got)
	}
	rec := httptest.NewRecorder()
	if got, ok := requireRole(rec, "bank", ""); ok || rec.Code != http.StatusInternalServerError {
		t.Errorf("requireRole = %q, %v with status %d", got, ok, rec.Code)
	}
}

func TestResolveEndpoint_FollowsTheDefaultValidatorOfTheInstance(t *testing.T) {
	seedCustomDefault(t)
	var stderr bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetErr(&stderr)
	got, err := resolveEndpoint(cmd, registryDeps(), "bank", "", "")
	if err != nil || got.Endpoint != "localhost:5201" || got.Role != "bank-a" {
		t.Errorf("resolveEndpoint = %+v, %v\n%s", got, err, stderr.String())
	}
}

func TestEndpointOrRecorded_OnlyAFailedLiveCheckFallsBack(t *testing.T) {
	seedCustomDefault(t)
	down := liveDeps(func(string) (*registry.State, error) { return nil, errors.New("docker is down") })
	var stderr bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetErr(&stderr)
	got, err := endpointOrRecorded(cmd, down, "bank", "", "")
	if err != nil || got.Endpoint != "" || got.Role != "bank-a" || !strings.Contains(stderr.String(), "docker is down; showing what DevKit recorded") {
		t.Errorf("failed live check: %+v, %v\n%s", got, err, stderr.String())
	}
	if _, err := endpointOrRecorded(cmd, registryDeps(), "bank", "app-provider", ""); err == nil || !strings.Contains(err.Error(), "bank-a, bank-b") {
		t.Errorf("unknown validator: %v", err)
	}
}

func TestTokenRoutes_FollowTheValidatorsOfTheInstance(t *testing.T) {
	seedCustomDefault(t)
	mux := http.NewServeMux()
	Mount(mux, registryDeps())
	srv := httptest.NewServer(mux)
	defer srv.Close()
	get := func(path string) (int, string) {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}
	if code, body := get("/api/tokens/identity?instance=bank"); code != http.StatusOK || !strings.Contains(body, `"current_role": "bank-a"`) {
		t.Errorf("identity = %d %s", code, body)
	}
	if code, body := get("/api/tokens/identity?instance=bank&validator=app-provider"); code != http.StatusBadRequest || !strings.Contains(body, "bank-a, bank-b") {
		t.Errorf("identity of an unknown validator = %d %s", code, body)
	}
}
