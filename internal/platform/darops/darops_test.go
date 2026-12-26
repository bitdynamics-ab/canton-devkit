package darops

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func stateWith(roles ...string) *registry.State {
	st := &registry.State{
		Ports:       map[string]int{},
		Credentials: map[string]registry.Credential{},
	}
	for i, r := range roles {
		st.Ports["participant_admin_"+r] = 2900 + i
		st.Credentials[r] = registry.Credential{Role: r, JWT: "jwt-" + r}
	}
	return st
}

func TestResolveParticipant_HappyPath(t *testing.T) {
	st := stateWith("app-user")
	cfg, err := ResolveParticipant(st, "app-user", "", true)
	if err != nil {
		t.Fatalf("ResolveParticipant: %v", err)
	}
	if cfg.Host != "localhost:2900" {
		t.Errorf("Host = %q, want localhost:2900", cfg.Host)
	}
	if cfg.Token != "jwt-app-user" {
		t.Errorf("Token = %q, want jwt-app-user", cfg.Token)
	}
	if !cfg.Insecure {
		t.Errorf("Insecure = false, want true")
	}
}

func TestResolveParticipant_TokenOverride(t *testing.T) {
	st := stateWith("sv")
	cfg, err := ResolveParticipant(st, "sv", "explicit-token", false)
	if err != nil {
		t.Fatalf("ResolveParticipant: %v", err)
	}
	if cfg.Token != "explicit-token" {
		t.Errorf("Token = %q, want explicit-token (override should win)", cfg.Token)
	}
	if cfg.Insecure {
		t.Errorf("Insecure = true, want false")
	}
}

func TestResolveParticipant_PortNotRecorded(t *testing.T) {
	st := stateWith("app-user")
	_, err := ResolveParticipant(st, "app-provider", "", true)
	var portErr *ErrPortNotRecorded
	if !errors.As(err, &portErr) {
		t.Fatalf("want *ErrPortNotRecorded, got %v", err)
	}
	if portErr.Participant != "app-provider" {
		t.Errorf("ErrPortNotRecorded.Participant = %q, want app-provider", portErr.Participant)
	}
}

func TestResolveParticipant_NoCredential(t *testing.T) {
	st := stateWith("app-user")
	delete(st.Credentials, "app-user")
	_, err := ResolveParticipant(st, "app-user", "", true)
	var credErr *ErrNoCredential
	if !errors.As(err, &credErr) {
		t.Fatalf("want *ErrNoCredential, got %v", err)
	}
}

func TestResolveParticipant_InvalidRole(t *testing.T) {
	st := stateWith("app-user")
	_, err := ResolveParticipant(st, "bogus", "", true)
	var unknown *participants.UnknownError
	if !errors.As(err, &unknown) {
		t.Fatalf("ResolveParticipant with bogus role: want *participants.UnknownError, got %v", err)
	}
	if !strings.Contains(err.Error(), "app-provider, app-user, sv") {
		t.Errorf("error %q does not list the instance's participants", err)
	}
}

func TestResolveParticipant_DefaultsToTheInstanceDefault(t *testing.T) {
	st := stateWith("app-provider")
	cfg, err := ResolveParticipant(st, "", "", true)
	if err != nil {
		t.Fatalf("ResolveParticipant: %v", err)
	}
	if cfg.Token != "jwt-app-provider" {
		t.Errorf("Token = %q, want jwt-app-provider", cfg.Token)
	}
}

func TestReadVetting(t *testing.T) {
	const main = "abc123"
	st := stateWith("app-user", "app-provider", "sv")
	for i, role := range []string{"app-user", "app-provider"} {
		st.Ports["participant_ledger_"+role] = 3900 + i
	}
	reads := 0
	read := func(_ context.Context, endpoint, token string) (map[string]bool, error) {
		reads++
		if endpoint == "localhost:3901" {
			return nil, errors.New("unavailable")
		}
		if endpoint != "localhost:3900" || token != "jwt-app-user" {
			t.Errorf("read %s with %q", endpoint, token)
		}
		return map[string]bool{main: true}, nil
	}
	vetting := ReadVetting(context.Background(), read, st)

	want := []types.DARVettingRow{
		{Role: "app-provider", Participant: "app-provider", Error: "read vetting: unavailable"},
		{Role: "app-user", Participant: "app-user", Vetted: true},
		{Role: "sv", Participant: "sv", Error: "port not recorded"},
	}
	if got := vetting.Rows(main); !slices.Equal(got, want) {
		t.Errorf("rows = %+v, want %+v", got, want)
	}
	if got := vetting.Rows("listed-but-unvetted")[1]; got.Vetted || got.Error != "" {
		t.Errorf("unvetted package = %+v", got)
	}
	if reads != 2 {
		t.Errorf("read %d times for two DARs on two reachable participants, want 2", reads)
	}
}
