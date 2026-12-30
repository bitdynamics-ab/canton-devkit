package darops

import (
	"context"
	"strconv"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/admin"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	adminproto "github.com/digital-asset/dazl-client/v8/go/api/com/digitalasset/canton/admin/participant/v30"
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

type VettingReader func(ctx context.Context, endpoint, token string) (map[string]bool, error)

func ReadVettedPackages(ctx context.Context, endpoint, token string) (map[string]bool, error) {
	client, err := ledger.Dial(ctx, ledger.DialOptions{
		Endpoint: endpoint, Token: ledger.StaticToken(token), PlainText: true,
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = client.Close() }()
	return client.VettedPackages(ctx)
}

type Vetting []participantVetting

type participantVetting struct {
	participant string
	packages    map[string]bool
	err         string
}

func ReadVetting(ctx context.Context, read VettingReader, state *registry.State) Vetting {
	var out Vetting
	for _, p := range participants.List(state) {
		row := participantVetting{participant: p.Name}
		port, token := p.Ports[registry.PortLedger], p.Auth.JWT
		var err error
		switch {
		case port == 0:
			row.err = "port not recorded"
		case token == "":
			row.err = "no JWT"
		default:
			if row.packages, err = read(ctx, "localhost:"+strconv.Itoa(port), token); err != nil {
				row.err = "read vetting: " + err.Error()
			}
		}
		out = append(out, row)
	}
	return out
}

func (v Vetting) Rows(mainID string) []types.DARVettingRow {
	rows := make([]types.DARVettingRow, 0, len(v))
	for _, p := range v {
		rows = append(rows, types.DARVettingRow{
			Role: p.participant, Validator: p.participant, Vetted: p.packages[mainID], Error: p.err,
		})
	}
	return rows
}
