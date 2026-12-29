package lifecycle

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func TestCaptureCantonPorts_MissingPortsOmitted(t *testing.T) {
	orig := composePortCmd
	t.Cleanup(func() { composePortCmd = orig })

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

func TestCaptureCantonPorts_AllNine(t *testing.T) {
	orig := composePortCmd
	t.Cleanup(func() { composePortCmd = orig })

	composePortCmd = func(_ context.Context, _ string, _ string, internal int) ([]byte, error) {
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
