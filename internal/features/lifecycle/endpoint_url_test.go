package lifecycle

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func endpointTestPorts() map[string]int {
	ports := map[string]int{
		"app_user_ui":     4485,
		"app_provider_ui": 4486,
		"sv_ui":           4487,
		"swagger_ui":      9090,
		"postgres":        5432,
		PortCantonMetrics: 6001,
		PortSpliceMetrics: 6002,
	}
	for key, port := range cantonParticipantPorts(builtinParticipants()) {
		ports[key] = port
	}
	return ports
}

func TestEndpointsFromPorts_InstanceScopedHosts(t *testing.T) {
	ports := endpointTestPorts()
	want := map[string]string{
		"app_user_ui":                     "http://wallet.app-user.demo.localhost:4485",
		"app_provider_ui":                 "http://wallet.app-provider.demo.localhost:4486",
		"sv_ui":                           "http://wallet.sv.demo.localhost:4487",
		"swagger_ui":                      "http://swagger.demo.localhost:9090",
		"participant_json_app-user":       "http://json-ledger-api.app-user.demo.localhost:4485",
		"participant_json_app-provider":   "http://json-ledger-api.app-provider.demo.localhost:4486",
		"participant_json_sv":             "http://json-ledger-api.sv.demo.localhost:4487",
		"participant_ledger_app-user":     "grpc://grpc-ledger-api.app-user.demo.localhost:4485",
		"participant_ledger_app-provider": "grpc://grpc-ledger-api.app-provider.demo.localhost:4486",
		"participant_ledger_sv":           "grpc://grpc-ledger-api.sv.demo.localhost:4487",
		"postgres":                        "postgresql://localhost:5432",
		"participant_admin_app-user":      "tcp://localhost:2902",
		"participant_admin_app-provider":  "tcp://localhost:3902",
		"participant_admin_sv":            "tcp://localhost:4902",
		PortCantonMetrics:                 "tcp://localhost:6001",
		PortSpliceMetrics:                 "tcp://localhost:6002",
	}
	got := endpointsFromPorts("demo", ports, builtinParticipants())
	if len(got) != len(want) {
		t.Errorf("got %d endpoints, want %d", len(got), len(want))
	}
	for _, e := range got {
		if e.URL != want[e.Key] {
			t.Errorf("%s URL = %q, want %q", e.Key, e.URL, want[e.Key])
		}
		if !strings.HasPrefix(e.URL, e.Scheme+"://") {
			t.Errorf("%s scheme = %q, URL = %q", e.Key, e.Scheme, e.URL)
		}
		if e.Port != ports[e.Key] {
			t.Errorf("%s port = %d, want published port %d", e.Key, e.Port, ports[e.Key])
		}
	}
}

func TestEndpointsFromPorts_LedgerWithoutGatewayPortUsesPublishedPort(t *testing.T) {
	got := endpointsFromPorts("demo", map[string]int{"participant_ledger_sv": 4901}, builtinParticipants())
	if len(got) != 1 || got[0].URL != "tcp://localhost:4901" {
		t.Errorf("endpoints = %+v, want tcp://localhost:4901", got)
	}
}

func TestRenderWelcome_InstanceScopedHosts(t *testing.T) {
	s := registry.NewState("demo", "0.6.4")
	s.Ports = endpointTestPorts()
	var out bytes.Buffer
	renderWelcome(&out, "demo", "0.6.4", s, time.Second)
	for _, want := range []string{
		"http://wallet.sv.demo.localhost:4487",
		"http://swagger.demo.localhost:9090",
		"postgresql://localhost:5432",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("welcome screen missing %q\n%s", want, out.String())
		}
	}
}
