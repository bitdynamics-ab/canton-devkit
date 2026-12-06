package handlers

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	apitypes "github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
)

func getTunnelPlan(t *testing.T, srv *httptest.Server, path string) (int, string) {
	t.Helper()
	resp, err := http.Get(srv.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func TestTunnelPlan_ServesTheForwardsAndTheCommand(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "lab", "0.10.4", map[string]int{"app_user_ui": 63301, "postgres": 63305}, registry.StatusRunning)
	seedInstance(t, "fresh", "0.10.4", map[string]int{}, registry.StatusStopped)
	mux := http.NewServeMux()
	MountTunnelPlan(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	code, body := getTunnelPlan(t, srv, "/api/instances/lab/tunnel-plan?ssh=deploy@vps&ssh_port=2222")
	if code != http.StatusOK {
		t.Fatalf("%d %s", code, body)
	}
	var plan apitypes.TunnelPlanResponse
	if err := json.Unmarshal([]byte(body), &plan); err != nil {
		t.Fatal(err)
	}
	if plan.Target != "deploy@vps" || len(plan.Forwards) != 2 || plan.Forwards[0].Key != "app_user_ui" || !plan.Forwards[0].Required {
		t.Fatalf("plan %+v", plan)
	}
	if want := "ssh -N -o ExitOnForwardFailure=yes -L 127.0.0.1:63301:127.0.0.1:63301 -L 127.0.0.1:63305:127.0.0.1:63305 -p 2222 deploy@vps"; plan.Command != want {
		t.Fatalf("command %q", plan.Command)
	}

	for _, tc := range []struct {
		path string
		code int
		want string
	}{
		{"/api/instances/missing/tunnel-plan", http.StatusNotFound, "not registered"},
		{"/api/instances/fresh/tunnel-plan", http.StatusConflict, "no published ports"},
		{"/api/instances/lab/tunnel-plan?ssh=-oProxyCommand=x", http.StatusBadRequest, "is not [user@]host"},
		{"/api/instances/lab/tunnel-plan?ssh_port=x", http.StatusBadRequest, "ssh_port is not a number"},
		{"/api/instances/Bad_Name/tunnel-plan", http.StatusBadRequest, "invalid instance name"},
	} {
		code, body := getTunnelPlan(t, srv, tc.path)
		if code != tc.code || !strings.Contains(body, tc.want) {
			t.Errorf("%s: %d %s", tc.path, code, body)
		}
	}
}
