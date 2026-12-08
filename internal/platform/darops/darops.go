package darops

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/admin"
	adminproto "github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/admin/proto"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"google.golang.org/grpc"
)

var Roles = []string{"app-user", "app-provider", "sv"}

var validRole = func() map[string]bool {
	m := make(map[string]bool, len(Roles))
	for _, r := range Roles {
		m[r] = true
	}
	return m
}()

func IsRole(role string) bool {
	return validRole[role]
}

func ValidateRole(role string) error {
	if !IsRole(role) {
		return fmt.Errorf("invalid role %q: must be one of app-user, app-provider, sv", role)
	}
	return nil
}

type ErrPortNotRecorded struct {
	Role string
}

func (e *ErrPortNotRecorded) Error() string {
	return "participant_admin port not recorded for role " + e.Role +
		" — restart the instance to capture Canton API ports"
}

type ErrNoCredential struct {
	Role string
}

func (e *ErrNoCredential) Error() string {
	return "no JWT recorded for role " + e.Role
}

func ResolveParticipant(state *registry.State, role, token string, insecure bool) (admin.Config, error) {
	if err := ValidateRole(role); err != nil {
		return admin.Config{}, err
	}
	portKey := "participant_admin_" + role
	port, ok := state.Ports[portKey]
	if !ok || port == 0 {
		return admin.Config{}, &ErrPortNotRecorded{Role: role}
	}
	if token == "" {
		cred, ok := state.Credentials[role]
		if !ok {
			return admin.Config{}, &ErrNoCredential{Role: role}
		}
		token = cred.JWT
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
	rows := make([]types.DARVettingRow, 0, len(Roles))
	for _, role := range Roles {
		row := types.DARVettingRow{Role: role}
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
