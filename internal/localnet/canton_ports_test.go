package localnet

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
)

// TestParseComposePortLine — the docker-compose CLI emits a few
// shapes for `port` output across versions and dual-stack hosts.
// Pin every variant we've seen in the wild plus a few negatives
// so a regression in compose's output format surfaces here
// instead of as a silently-empty registry write.
func TestParseComposePortLine(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want int
		err  bool
	}{
		{"ipv4 happy", "0.0.0.0:53020\n", 53020, false},
		{"ipv6 happy", "[::]:53020\n", 53020, false},
		{"loopback ipv4", "127.0.0.1:54011\n", 54011, false},
		{"loopback ipv6", "[::1]:54011\n", 54011, false},
		// Dual-stack: compose emits two lines, one IPv4, one IPv6.
		// Either is correct; we just need the port.
		{"dual stack — ipv4 first", "0.0.0.0:53020\n[::]:53020\n", 53020, false},
		{"dual stack — ipv6 first", "[::]:53020\n0.0.0.0:53020\n", 53020, false},
		// Whitespace tolerance.
		{"trailing whitespace", "  0.0.0.0:53020  \n", 53020, false},
		// Empty / missing port → error.
		{"empty", "", 0, true},
		{"whitespace only", "  \n\n", 0, true},
		{"missing colon", "0.0.0.0\n", 0, true},
		{"non-numeric port", "0.0.0.0:abc\n", 0, true},
		{"port out of range — zero", "0.0.0.0:0\n", 0, true},
		{"port out of range — too high", "0.0.0.0:99999\n", 0, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseComposePortLine(tc.in)
			if tc.err {
				if err == nil {
					t.Errorf("want error for %q, got %d", tc.in, got)
				}
				return
			}
			if err != nil {
				t.Errorf("unexpected error for %q: %v", tc.in, err)
				return
			}
			if got != tc.want {
				t.Errorf("parseComposePortLine(%q) = %d, want %d", tc.in, got, tc.want)
			}
		})
	}
}

// TestCaptureCantonPorts_MissingPortsOmitted — the contract is
// "best-effort": a port that fails to query is OMITTED from the
// returned map, not stamped as 0. Tests use the composePortCmd
// seam to simulate per-port success / failure mix.
func TestCaptureCantonPorts_MissingPortsOmitted(t *testing.T) {
	// Save + restore the seam — package-level var.
	orig := composePortCmd
	t.Cleanup(func() { composePortCmd = orig })

	// Return a valid mapping only for the three Admin API ports.
	// The Ledger and JSON sets should be absent from the result.
	composePortCmd = func(_ context.Context, _ string, _ string, internal int) ([]byte, error) {
		switch internal {
		case 2902:
			return []byte("0.0.0.0:55001\n"), nil
		case 3902:
			return []byte("0.0.0.0:55002\n"), nil
		case 4902:
			return []byte("0.0.0.0:55003\n"), nil
		default:
			return nil, fmt.Errorf("no published port")
		}
	}

	got := CaptureCantonPorts(context.Background(), "test-project", builtinParticipants())
	want := map[string]int{
		"participant_admin_app-user":     55001,
		"participant_admin_app-provider": 55002,
		"participant_admin_sv":           55003,
	}
	if len(got) != len(want) {
		t.Fatalf("captured %d ports, want %d. got=%v", len(got), len(want), got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("got[%q] = %d, want %d", k, got[k], v)
		}
	}
	// Negative: ledger keys must NOT appear (the contract).
	for _, key := range []string{
		"participant_ledger_app-user", "participant_ledger_app-provider",
		"participant_ledger_sv", "participant_json_app-user",
		"participant_json_app-provider", "participant_json_sv",
	} {
		if _, has := got[key]; has {
			t.Errorf("got[%q] should be absent (compose-port failed)", key)
		}
	}
}

// TestCaptureCantonPorts_AllNine — happy path: every port resolves,
// every canonical key shows up in the result.
func TestCaptureCantonPorts_AllNine(t *testing.T) {
	orig := composePortCmd
	t.Cleanup(func() { composePortCmd = orig })

	composePortCmd = func(_ context.Context, _ string, _ string, internal int) ([]byte, error) {
		// Use the internal as the host port for easy assertion.
		return []byte(fmt.Sprintf("0.0.0.0:%d\n", 50000+internal)), nil
	}

	got := CaptureCantonPorts(context.Background(), "p", builtinParticipants())
	internalPorts := map[string]int{
		"participant_ledger_app-user":     2901,
		"participant_ledger_app-provider": 3901,
		"participant_ledger_sv":           4901,
		"participant_admin_app-user":      2902,
		"participant_admin_app-provider":  3902,
		"participant_admin_sv":            4902,
		"participant_json_app-user":       2975,
		"participant_json_app-provider":   3975,
		"participant_json_sv":             4975,
	}
	if len(got) != len(internalPorts) {
		t.Fatalf("got %d ports, want %d", len(got), len(internalPorts))
	}
	for key, internal := range internalPorts {
		want := 50000 + internal
		if got[key] != want {
			t.Errorf("got[%q] = %d, want %d", key, got[key], want)
		}
	}
}

func builtinParticipants() []registry.Participant {
	return registry.BuiltinTopology("0.10.4", nil, nil, nil).Participants
}

func TestCaptureCantonPorts_FollowsTheTopology(t *testing.T) {
	orig := composePortCmd
	t.Cleanup(func() { composePortCmd = orig })
	var queried []int
	composePortCmd = func(_ context.Context, _ string, service string, internal int) ([]byte, error) {
		if service != "canton" {
			t.Errorf("service = %q, want canton", service)
		}
		queried = append(queried, internal)
		return []byte(fmt.Sprintf("127.0.0.1:%d\n", 60000+internal)), nil
	}
	ps := []registry.Participant{{
		Name:          "alpha",
		InternalPorts: map[string]int{registry.PortLedger: 5101, registry.PortAdmin: 5102, registry.PortJSON: 5175, registry.PortValidatorAdmin: 5103},
	}}

	got := CaptureCantonPorts(context.Background(), "p", ps)

	want := map[string]int{
		"participant_ledger_alpha": 65101,
		"participant_admin_alpha":  65102,
		"participant_json_alpha":   65175,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("CaptureCantonPorts = %v, want %v", got, want)
	}
	if slices.Contains(queried, 5103) {
		t.Error("validator admin port is not published on the canton container and must not be queried")
	}
}

func TestCaptureValidatorPorts_AsksTheSpliceService(t *testing.T) {
	orig := composePortCmd
	t.Cleanup(func() { composePortCmd = orig })
	var services []string
	composePortCmd = func(_ context.Context, _ string, service string, internal int) ([]byte, error) {
		services = append(services, service)
		if internal == 3903 {
			return []byte("127.0.0.1:61903\n"), nil
		}
		return nil, fmt.Errorf("no published port")
	}
	ps := append(builtinParticipants(), registry.Participant{Name: "alpha", InternalPorts: map[string]int{registry.PortLedger: 20101}})
	got := CaptureValidatorPorts(context.Background(), "p", ps)
	if !reflect.DeepEqual(got, map[string]int{"validator_admin_app-provider": 61903}) {
		t.Fatalf("got %v", got)
	}
	if len(services) != 3 || slices.ContainsFunc(services, func(s string) bool { return s != "splice" }) {
		t.Fatalf("asked %v", services)
	}
}
