package lifecycle

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func composeRows(state string) string {
	var rows strings.Builder
	for _, service := range []string{"canton", "splice", "postgres", "nginx"} {
		fmt.Fprintf(&rows, "demo-%s\t%s\t\timage\t[]\t%s\t0\n", service, state, service)
	}
	return rows.String()
}

func TestRuntimeObservation(t *testing.T) {
	const done = "demo-job\texited\t\timage\t[]\tjob\t0\n"
	s := registry.NewState("demo", "0.6.4")
	s.OneShotServices = []string{"job"}
	mixedStop := strings.Replace(composeRows("exited"), "\t0\n", "\t143\n", 1)
	mixedStop = strings.Replace(mixedStop, "\t0\n", "\t137\n", 1)
	for _, tc := range []struct {
		name  string
		saved registry.Status
		rows  string
		want  registry.Status
		live  string
	}{
		{"external start", registry.StatusStopped, composeRows("running") + done, registry.StatusRunning, "yes"},
		{"external pause", registry.StatusRunning, composeRows("paused") + done, registry.StatusPaused, "yes"},
		{"external stop", registry.StatusRunning, composeRows("exited"), registry.StatusStopped, "no"},
		{"signal exits", registry.StatusRunning, mixedStop + done, registry.StatusStopped, "no"},
		{"failed job on stop", registry.StatusRunning, mixedStop + strings.Replace(done, "\t0", "\t137", 1), registry.StatusPartial, "no"},
		{"crash on stop", registry.StatusRunning, strings.Replace(mixedStop, "\t0\n", "\t1\n", 1), registry.StatusPartial, "no"},
		{"removed", registry.StatusPaused, "", registry.StatusStopped, "no"},
		{"missing core", registry.StatusRunning, done, registry.StatusFailed, "no"},
		{"failed job", registry.StatusRunning, composeRows("running") + strings.Replace(done, "\t0", "\t1", 1), registry.StatusPartial, "yes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s.Status = tc.saved
			v, err := parseRuntime(s, tc.rows)
			if err != nil || v.status != tc.want || v.live != tc.live {
				t.Fatalf("view = %+v, error = %v", v, err)
			}
		})
	}
	for _, bad := range []string{"bad row", strings.Replace(done, "\t0", "\tinvalid", 1), strings.Repeat("x", 70000)} {
		if _, err := parseRuntime(s, composeRows("running")+bad); err == nil {
			t.Fatal("accepted incomplete observation")
		}
	}
}

func TestReadOnlyRuntimeAcrossSurfaces(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedListInstance(t, "demo", registry.StatusRunning, nil)
	prev := statusProberFn
	t.Cleanup(func() { statusProberFn = prev })
	rows := composeRows("paused")
	statusProberFn = func(ctx context.Context, s *registry.State) (runtimeView, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("missing probe deadline")
		}
		return parseRuntime(s, rows)
	}
	ctx := context.Background()
	var out, stderr bytes.Buffer
	if code := RunList(ctx, &out, &stderr, &ListOptions{Format: "json"}); code != 0 {
		t.Fatal(stderr.String())
	}
	list := httptest.NewRecorder()
	handleList(list, httptest.NewRequest(http.MethodGet, "/api/instances", nil))
	for _, data := range [][]byte{out.Bytes(), list.Body.Bytes()} {
		var resp types.ListResponse
		if err := json.Unmarshal(data, &resp); err != nil || len(resp.Instances) != 1 || resp.Instances[0].Status != "paused" || resp.Instances[0].StartedAgo != "" || resp.Warning != "" {
			t.Fatalf("list: %s", data)
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/api/instances/demo", nil)
	req.SetPathValue("name", "demo")
	detail := httptest.NewRecorder()
	handleDetail(detail, req)
	var inst types.Instance
	if err := json.Unmarshal(detail.Body.Bytes(), &inst); err != nil || inst.Status != "paused" || len(inst.Services) != 4 || inst.Uptime != "" {
		t.Fatalf("detail: %s", detail.Body.String())
	}
	saved, err := registry.Read("demo")
	if err != nil || saved.Status != registry.StatusRunning {
		t.Fatalf("saved = %+v, error = %v", saved, err)
	}
	saved.Status = registry.StatusStopping
	if v, err := inspectRuntime(ctx, saved); err != nil || v.status != registry.StatusStopping {
		t.Fatalf("transition: %+v, %v", v, err)
	}
	rows = "invalid"
	out.Reset()
	if code := RunList(ctx, &out, &stderr, &ListOptions{Format: "json"}); code != 0 {
		t.Fatal(stderr.String())
	}
	var fallback types.ListResponse
	if err := json.Unmarshal(out.Bytes(), &fallback); err != nil || len(fallback.Instances) != 1 || fallback.Instances[0].Status != "running" || !strings.Contains(fallback.Warning, "demo") {
		t.Fatalf("fallback: %s", out.String())
	}
}

func TestRuntimeView_AConfigThatIsNotFullyAppliedIsPartial(t *testing.T) {
	newRegistry(t)
	mustUp(t, bankConfig)
	stubRuntimeRows(t, composeRows("running")+"lab-multi-sync-startup\texited\t\timg\t[]\tmulti-sync-startup\t0\n")
	for pending, want := range map[bool]registry.Status{true: registry.StatusPartial, false: registry.StatusRunning} {
		s := readLab(t)
		s.Status, s.Topology.ConfigPending = registry.StatusFailed, pending
		if err := registry.Write(s); err != nil {
			t.Fatal(err)
		}
		inst, err := CollectStatus(context.Background(), "lab", true)
		if err != nil || inst.LiveProbeFailed || inst.Status != string(want) {
			t.Errorf("pending %v: status = %s, probe failed = %v, %v", pending, inst.Status, inst.LiveProbeFailed, err)
		}
		if live, err := LiveState(context.Background(), "lab"); err != nil || live.Status != want {
			t.Errorf("pending %v: live state = %+v, %v", pending, live, err)
		}
	}
}
