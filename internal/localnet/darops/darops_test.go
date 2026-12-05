package darops

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/canton/admin"
	adminproto "github.com/bitdynamics-ab/canton-devkit/internal/canton/admin/proto"
	"github.com/bitdynamics-ab/canton-devkit/internal/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	"google.golang.org/grpc"
)

// stubLister is an in-memory PackageLister. Each role's dial returns a
// stubLister preloaded with that participant's ListDars response (or
// an error), so the vetting probe is exercised with no network.
type stubLister struct {
	dars    []*adminproto.DarDescription
	listErr error
	calls   int
}

func (s *stubLister) ListDars(_ context.Context, _ *adminproto.ListDarsRequest, _ ...grpc.CallOption) (*adminproto.ListDarsResponse, error) {
	s.calls++
	if s.listErr != nil {
		return nil, s.listErr
	}
	return &adminproto.ListDarsResponse{Dars: s.dars}, nil
}

func noopClose() error { return nil }

// stateWith builds a registry.State carrying admin ports + JWTs for
// the given roles, in order from base port 2900. Roles not listed are
// absent (port-not-recorded).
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
	st := stateWith("app-user") // no app-provider port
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
	delete(st.Credentials, "app-user") // port present, JWT missing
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

func listDialer(f func(cfg admin.Config) (*stubLister, error)) AdminDialer {
	return func(_ context.Context, cfg admin.Config) (PackageAdmin, func() error, error) {
		l, err := f(cfg)
		if err != nil {
			return nil, noopClose, err
		}
		return struct {
			DARUploader
			PackageLister
		}{PackageLister: l}, noopClose, nil
	}
}

func listDarsMatrix(t *testing.T, st *registry.State, main string, dial AdminDialer) []types.DARVettingRow {
	t.Helper()
	m, err := VettingMatrix(context.Background(), Dialers{Admin: dial, Ledger: failingLedger}, MatrixRequest{State: st, MainIDs: []string{main}})
	if err != nil {
		t.Fatalf("VettingMatrix: %v", err)
	}
	return m[main]
}

func TestVettingMatrixFallsBackToListDarsPerParticipant(t *testing.T) {
	const main = "abc123"
	st := stateWith("app-user", "app-provider")
	rows := listDarsMatrix(t, st, main, listDialer(func(cfg admin.Config) (*stubLister, error) {
		switch cfg.Host {
		case "localhost:2900":
			return &stubLister{dars: []*adminproto.DarDescription{{Main: main}}}, nil
		case "localhost:2901":
			return &stubLister{dars: []*adminproto.DarDescription{{Main: "other"}}}, nil
		}
		t.Fatalf("unexpected dial host %q", cfg.Host)
		return nil, nil
	}))
	if len(rows) != 3 || rows[0].Role != "app-provider" || rows[1].Role != "app-user" || rows[2].Role != "sv" {
		t.Fatalf("rows = %+v", rows)
	}
	if rows[0].Vetted || !rows[1].Vetted || rows[0].Synchronizer != "" {
		t.Errorf("vetted = %+v", rows[:2])
	}
	if rows[2].Vetted || rows[2].Error != "port not recorded" {
		t.Errorf("sv = %+v", rows[2])
	}
}

func TestVettingMatrixRecordsListDarsFailuresPerRow(t *testing.T) {
	const main = "abc123"
	st := stateWith("app-user", "app-provider", "sv")
	rows := listDarsMatrix(t, st, main, listDialer(func(cfg admin.Config) (*stubLister, error) {
		switch cfg.Host {
		case "localhost:2901":
			return nil, errors.New("connection refused")
		case "localhost:2902":
			return &stubLister{listErr: errors.New("unavailable")}, nil
		}
		return &stubLister{dars: []*adminproto.DarDescription{{Main: main}}}, nil
	}))
	if !strings.HasPrefix(rows[0].Error, "dial: ") || !rows[1].Vetted || !strings.HasPrefix(rows[2].Error, "list: ") || rows[2].Vetted {
		t.Errorf("rows = %+v", rows)
	}
}
