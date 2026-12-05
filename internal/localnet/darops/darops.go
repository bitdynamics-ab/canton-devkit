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

var _ PackageLister = adminproto.PackageServiceClient(nil)

func isVetted(dars []*adminproto.DarDescription, mainID string) bool {
	for _, d := range dars {
		if d.GetMain() == mainID {
			return true
		}
	}
	return false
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
