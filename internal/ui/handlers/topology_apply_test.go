package handlers

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	apitypes "github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/ui/stream"
)

func applyServer(t *testing.T) (*httptest.Server, chan any) {
	t.Helper()
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	jobsReset()
	ran := make(chan any, 1)
	oldApply, oldUp := runTopologyApplyFn, runUp
	t.Cleanup(func() { runTopologyApplyFn, runUp = oldApply, oldUp })
	runTopologyApplyFn = func(_ context.Context, _ localnet.Progress, o *localnet.TopologyApplyOptions) int {
		ran <- o
		return localnet.ExitSuccess
	}
	runUp = func(_ context.Context, _ localnet.Progress, o *localnet.UpOptions) int {
		ran <- o
		return localnet.ExitSuccess
	}
	hub := stream.New()
	t.Cleanup(hub.Close)
	mux := http.NewServeMux()
	MountInstanceTopology(mux, hub)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, ran
}

func seedTopologyInstance(t *testing.T, name string, status registry.Status) {
	t.Helper()
	seedInstance(t, name, "0.10.4", map[string]int{}, status)
	s, err := registry.Read(name)
	if err != nil {
		t.Fatal(err)
	}
	s.Topology = &registry.Topology{Profile: registry.TopologyProfileCustom, Digest: "sha256:abc", Applied: "sha256:abc"}
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
}

func postApply(t *testing.T, srv *httptest.Server, name, body string) (int, string) {
	t.Helper()
	resp, err := http.Post(srv.URL+"/api/instances/"+name+"/topology/apply", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(data)
}

func waitRan(t *testing.T, ran chan any) any {
	t.Helper()
	select {
	case o := <-ran:
		return o
	case <-time.After(5 * time.Second):
		t.Fatal("the job never ran")
		return nil
	}
}

func TestTopologyApply_RunsApplyOrUpByChangeClass(t *testing.T) {
	srv, ran := applyServer(t)
	seedTopologyInstance(t, "lab", registry.StatusRunning)

	status, body := postApply(t, srv, "lab", `{"yaml":"version: 1\n","base_dir":"/work/lab","phase":"funding"}`)
	if status != http.StatusAccepted || !strings.Contains(body, "/api/instances/lab/events") {
		t.Fatalf("apply: %d %s", status, body)
	}
	apply, ok := waitRan(t, ran).(*localnet.TopologyApplyOptions)
	if !ok || apply.Name != "lab" || apply.Phase != "funding" || string(apply.Topology.YAML) != "version: 1\n" || apply.Topology.Dirs[0] != "/work/lab" {
		t.Fatalf("apply opts %+v", apply)
	}
	for jobs.Active("lab") {
		time.Sleep(10 * time.Millisecond)
	}

	if status, body := postApply(t, srv, "lab", `{"yaml":"version: 1\n","apply_restart":true}`); status != http.StatusAccepted {
		t.Fatalf("apply_restart: %d %s", status, body)
	}
	up, ok := waitRan(t, ran).(*localnet.UpOptions)
	if !ok || !up.ApplyRestart || up.Recreate || up.Topology == nil {
		t.Fatalf("up opts %+v", up)
	}
}

func TestTopologyApply_Refusals(t *testing.T) {
	srv, _ := applyServer(t)
	seedTopologyInstance(t, "stopped", registry.StatusStopped)
	seedInstance(t, "plain", "0.10.4", map[string]int{}, registry.StatusRunning)
	for _, tc := range []struct {
		name, body string
		want       int
		says       string
	}{
		{"stopped", `{}`, http.StatusConflict, "start it before applying"},
		{"plain", `{}`, http.StatusConflict, "not created from a topology file"},
		{"gone", `{}`, http.StatusNotFound, "not registered"},
		{"stopped", `{"apply_restart":true,"recreate":true}`, http.StatusBadRequest, "exclude each other"},
		{"stopped", `{"recreate":true,"phase":"funding"}`, http.StatusBadRequest, "cannot be combined"},
		{"stopped", `{"yaml":"version: 1\n","base_dir":"lab"}`, http.StatusBadRequest, "absolute path"},
		{"stopped", `{"bogus":1}`, http.StatusBadRequest, "invalid request body"},
	} {
		if status, body := postApply(t, srv, tc.name, tc.body); status != tc.want || !strings.Contains(body, tc.says) {
			t.Errorf("%s %s: %d %s", tc.name, tc.body, status, body)
		}
	}
}

func TestTopologyExport_ServesTheFile(t *testing.T) {
	old := exportTopologyFn
	t.Cleanup(func() { exportTopologyFn = old })
	exportTopologyFn = func(name string) (apitypes.TopologyExportResponse, error) {
		if err := failureFor(name); err != nil {
			return apitypes.TopologyExportResponse{}, err
		}
		return apitypes.TopologyExportResponse{SchemaVersion: apitypes.SchemaVersion, Instance: name, Basis: "saved", YAML: "version: 1\n"}, nil
	}
	srv := instanceTopologyServer(t)
	resp, err := http.Get(srv.URL + "/api/instances/lab/topology/export")
	if err != nil {
		t.Fatal(err)
	}
	var got apitypes.TopologyExportResponse
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil || resp.StatusCode != http.StatusOK || got.YAML != "version: 1\n" || got.Basis != "saved" {
		t.Fatalf("export: %d %+v %v", resp.StatusCode, got, err)
	}
	resp, _ = http.Get(srv.URL + "/api/instances/gone/topology/export")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing instance: %d", resp.StatusCode)
	}
	resp, _ = http.Post(srv.URL+"/api/instances/lab/topology/apply", "application/json", strings.NewReader(`{}`))
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("apply without a progress stream: %d", resp.StatusCode)
	}
}
