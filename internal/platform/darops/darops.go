package darops

import (
	"context"
	"errors"
	"strconv"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/admin"
	adminproto "github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/admin/proto"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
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

type PackageLister interface {
	ListDars(ctx context.Context, in *adminproto.ListDarsRequest, opts ...grpc.CallOption) (*adminproto.ListDarsResponse, error)
}

var _ PackageLister = adminproto.PackageServiceClient(nil)

type Dialer func(ctx context.Context, cfg admin.Config) (PackageLister, func() error, error)

func DialAdmin(ctx context.Context, cfg admin.Config) (PackageLister, func() error, error) {
	client, err := admin.Connect(ctx, cfg)
	if err != nil {
		return nil, func() error { return nil }, err
	}
	return client.Package, client.Close, nil
}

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
