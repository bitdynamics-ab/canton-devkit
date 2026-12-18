package participants

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	apitypes "github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
)

func participantsSrv(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	Mount(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestParticipantsList_ReportsTheTopology(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedParticipantsInstance(t, "demo")
	srv := participantsSrv(t)

	resp, err := http.Get(srv.URL + "/api/instances/demo/participants")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	var got apitypes.ParticipantsResponse
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.SchemaVersion != apitypes.SchemaVersion || got.Instance != "demo" || got.DefaultParticipant != "app-provider" {
		t.Errorf("envelope = %+v", got)
	}
	var names []string
	for _, p := range got.Participants {
		names = append(names, p.Name)
	}
	if strings.Join(names, ",") != "app-provider,app-user,sv" {
		t.Fatalf("participants = %v, want topology order", names)
	}
	provider, user, sv := got.Participants[0], got.Participants[1], got.Participants[2]
	if !provider.Default || user.Default || sv.Default {
		t.Errorf("default flags = %v %v %v", provider.Default, user.Default, sv.Default)
	}
	if provider.Ports["ledger"] != 3901 || provider.Ports["admin"] != 3902 || provider.Ports["json"] != 3975 {
		t.Errorf("app-provider ports = %v", provider.Ports)
	}
	if len(user.Ports) != 0 {
		t.Errorf("app-user ports = %v, want none recorded", user.Ports)
	}
	if provider.UIPortKey != "app_provider_ui" || provider.UIPort != 4445 || !provider.HasWalletUI || !provider.HasANS {
		t.Errorf("app-provider UI = %+v", provider)
	}
	if sv.Kind != "sv" || sv.UIPort != 4480 || !sv.HasWalletUI || sv.HasANS {
		t.Errorf("sv = %+v", sv)
	}
	if !provider.Builtin || !sv.Builtin {
		t.Errorf("built-in participants not flagged")
	}
}

func TestParticipantsList_Errors(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	srv := participantsSrv(t)
	for path, want := range map[string]int{
		"/api/instances/ghost/participants":    http.StatusNotFound,
		"/api/instances/Bad_Name/participants": http.StatusBadRequest,
	} {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("%s status = %d, want %d", path, resp.StatusCode, want)
		}
	}
}
