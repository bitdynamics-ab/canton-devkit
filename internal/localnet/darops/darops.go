// Package darops holds the neutral DAR-management business logic
// shared by both the CLI (`internal/cli/localnet/dar`) and the Web UI
// handlers (`internal/ui/handlers/dar.go`). Centralising the role →
// port/JWT lookup, the per-participant vetting probe, and the upload
// fan-out here keeps the two surfaces' guards and wire shapes from
// drifting. The shared wire structs live in internal/api/types.
package darops

import (
	"context"
	"errors"
	"strconv"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/canton/admin"
	adminproto "github.com/bitdynamics-ab/canton-devkit/internal/canton/admin/proto"
	"github.com/bitdynamics-ab/canton-devkit/internal/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	"google.golang.org/grpc"
)

type ErrPortNotRecorded struct {
	Participant string
}

func (e *ErrPortNotRecorded) Error() string {
	return "participant_admin port not recorded for participant " + e.Participant +
		" — restart the instance to capture Canton API ports"
}

type ErrNoCredential struct {
	Participant string
}

func (e *ErrNoCredential) Error() string {
	return "no JWT recorded for participant " + e.Participant
}

func ResolveParticipant(state *registry.State, name, token string, insecure bool) (admin.Config, error) {
	p, err := participants.Resolve(state, name)
	if err != nil {
		return admin.Config{}, err
	}
	port := p.Ports[registry.PortAdmin]
	if port == 0 {
		return admin.Config{}, &ErrPortNotRecorded{Participant: p.Name}
	}
	if token == "" {
		if p.Auth.JWT == "" {
			return admin.Config{}, &ErrNoCredential{Participant: p.Name}
		}
		token = p.Auth.JWT
	}
	return admin.Config{
		Host:     "localhost:" + strconv.Itoa(port),
		Token:    token,
		Insecure: insecure,
	}, nil
}

// PackageLister is the subset of the Canton admin PackageService that
// the vetting probe needs. adminproto.PackageServiceClient (and hence
// *admin.Client.Package) satisfies it; tests inject a stub so the
// vetting logic is exercised without a network. The signature matches
// the generated client exactly so the real client is assignable.
type PackageLister interface {
	ListDars(ctx context.Context, in *adminproto.ListDarsRequest, opts ...grpc.CallOption) (*adminproto.ListDarsResponse, error)
}

// Compile-time check that the real generated client satisfies the
// narrow interface — DialAdmin returns client.Package and would only
// fail at runtime otherwise.
var _ PackageLister = adminproto.PackageServiceClient(nil)

// Dialer opens a PackageLister for a resolved admin.Config. Production
// callers pass DialAdmin (real gRPC); tests pass a stub dialer.
type Dialer func(ctx context.Context, cfg admin.Config) (PackageLister, func() error, error)

// DialAdmin is the production Dialer: it dials the Canton admin API
// and returns the client's PackageService plus its Close func.
func DialAdmin(ctx context.Context, cfg admin.Config) (PackageLister, func() error, error) {
	client, err := admin.Connect(ctx, cfg)
	if err != nil {
		return nil, func() error { return nil }, err
	}
	return client.Package, client.Close, nil
}

// isVetted reports whether mainID appears in the participant's
// ListDars response. There is no native "is this DAR vetted?" RPC; a
// DAR uploaded with vet_all_packages=true is present in ListDars iff
// it's vetted (the participant prunes unvetted DARs), so membership
// is a faithful dev-flow signal.
func isVetted(dars []*adminproto.DarDescription, mainID string) bool {
	for _, d := range dars {
		if d.GetMain() == mainID {
			return true
		}
	}
	return false
}

func ListVetting(ctx context.Context, dial Dialer, state *registry.State, mainID string) []types.DARVettingRow {
	names := participants.Names(state)
	rows := make([]types.DARVettingRow, 0, len(names))
	for _, role := range names {
		row := types.DARVettingRow{Role: role, Participant: role}
		cfg, err := ResolveParticipant(state, role, "", true)
		if err != nil {
			row.Error = shortResolveError(err)
			rows = append(rows, row)
			continue
		}
		lister, closeFn, err := dial(ctx, cfg)
		if err != nil {
			row.Error = "dial: " + err.Error()
			rows = append(rows, row)
			continue
		}
		resp, lerr := lister.ListDars(ctx, &adminproto.ListDarsRequest{})
		_ = closeFn()
		if lerr != nil {
			row.Error = "list: " + lerr.Error()
			rows = append(rows, row)
			continue
		}
		row.Vetted = isVetted(resp.GetDars(), mainID)
		rows = append(rows, row)
	}
	return rows
}

// shortResolveError maps the typed resolve errors to the terse
// per-row strings the vetting UI expects ("port not recorded" / "no
// JWT"), falling back to the full message for anything else.
func shortResolveError(err error) string {
	var portErr *ErrPortNotRecorded
	if errors.As(err, &portErr) {
		return "port not recorded"
	}
	var credErr *ErrNoCredential
	if errors.As(err, &credErr) {
		return "no JWT"
	}
	return err.Error()
}
