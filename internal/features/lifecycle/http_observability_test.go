package lifecycle

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func TestObservabilityRequestResolveTargets(t *testing.T) {
	tt := true
	ff := false
	cases := []struct {
		name     string
		req      observabilityToggleRequest
		wantProm bool
		wantGraf bool
		wantOk   bool
	}{
		{"empty", observabilityToggleRequest{}, false, false, false},
		{"prometheus only true", observabilityToggleRequest{Prometheus: &tt}, true, false, true},
		{"grafana only true", observabilityToggleRequest{Grafana: &tt}, false, true, true},
		{"both per-component", observabilityToggleRequest{Prometheus: &tt, Grafana: &tt}, true, true, true},
		{"legacy enabled true", observabilityToggleRequest{Enabled: &tt}, true, true, true},
		{"legacy enabled false", observabilityToggleRequest{Enabled: &ff}, false, false, true},
		{"per-component overrides legacy", observabilityToggleRequest{Enabled: &tt, Prometheus: &ff}, false, true, true},
		{"only one component flipped via legacy", observabilityToggleRequest{Enabled: &ff, Grafana: &tt}, false, true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, g, ok := tc.req.resolveTargets()
			if p != tc.wantProm || g != tc.wantGraf || ok != tc.wantOk {
				t.Errorf("resolveTargets() = (%v,%v,%v); want (%v,%v,%v)",
					p, g, ok, tc.wantProm, tc.wantGraf, tc.wantOk)
			}
		})
	}
}

func TestFailedObservabilityServiceNamesComponent(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"grafana-only failure", errors.New("enable grafana: docker compose up: exit status 1"), "grafana"},
		{"disable grafana failure", errors.New("disable grafana: docker compose stop: exit status 1"), "grafana"},
		{"prometheus failure", errors.New("enable prometheus: docker compose up: exit status 1"), "prometheus"},
		{"prometheus failure whose output names grafana", errors.New("enable prometheus: docker compose up: exit status 1\noutput:\nservice \"grafana\" depends on undefined network"), "prometheus"},
		{"non-component error falls back", errors.New("persist observability toggle: disk full"), "prometheus"},
		{"nil error falls back", nil, "prometheus"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := failedObservabilityService(tc.err); got != tc.want {
				t.Errorf("failedObservabilityService(%v) = %q; want %q", tc.err, got, tc.want)
			}
		})
	}

	grafErr := errors.New("enable grafana: docker compose up: exit status 1")
	hint := "docker logs proj-" + failedObservabilityService(grafErr)
	if !strings.Contains(hint, "-grafana") {
		t.Errorf("grafana-only remediation hint = %q; want it to name -grafana", hint)
	}
}

func TestAllowedProfilesIncludesPerComponent(t *testing.T) {
	for _, p := range []string{
		PrometheusProfileName,
		GrafanaProfileName,
	} {
		if !allowedProfiles[p] {
			t.Errorf("profile %q must be accepted by the HTTP surface", p)
		}
	}
}

func TestObservabilityToggle_HeldLockReturns409Busy(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seeded := registry.NewState("held", "0.6.4")
	seeded.Status = registry.StatusRunning
	if err := registry.Write(seeded); err != nil {
		t.Fatalf("seed: %v", err)
	}
	release, err := registry.Lock("held")
	if err != nil {
		t.Fatalf("lock: %v", err)
	}
	defer release()
	srv := stopStartMux(t)

	resp, err := http.Post(srv.URL+"/api/instances/held/observability", "application/json", strings.NewReader(`{"enabled":true}`))
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var body httpjson.ErrorBody
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.StatusCode != http.StatusConflict || body.Code != "INSTANCE_BUSY" {
		t.Fatalf("status=%d code=%q, want 409 INSTANCE_BUSY", resp.StatusCode, body.Code)
	}
}
