package provision

import (
	"context"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
)

type Ledger interface {
	GetParticipantId(ctx context.Context) (*adminv2.GetParticipantIdResponse, error)
	ConnectedSynchronizersAll(ctx context.Context) ([]ledger.ConnectedSynchronizer, error)
	ConnectedSynchronizersFor(ctx context.Context, party string) ([]ledger.ConnectedSynchronizer, error)
	GetParties(ctx context.Context, parties []string) ([]*adminv2.PartyDetails, error)
	AllocateParty(ctx context.Context, req *adminv2.AllocatePartyRequest) (*adminv2.AllocatePartyResponse, error)
	GetUser(ctx context.Context, id string) (*adminv2.User, error)
	CreateUser(ctx context.Context, user *adminv2.User, rights []*adminv2.Right) (*adminv2.User, error)
	GrantUserRights(ctx context.Context, id string, rights []*adminv2.Right) ([]*adminv2.Right, error)
	GrantActAsAnyParty(ctx context.Context, user string) error
	UserRights(ctx context.Context, user string) ([]string, error)
	GetPackageStatus(ctx context.Context, packageID string) (*lapiv2.GetPackageStatusResponse, error)
	UploadDarFile(ctx context.Context, req *adminv2.UploadDarFileRequest) (*adminv2.UploadDarFileResponse, error)
	ListVettedPackages(ctx context.Context, filter ledger.VettedPackagesFilter) ([]*lapiv2.VettedPackages, error)
	VetPackages(ctx context.Context, synchronizerID string, packageIDs []string) error
}

type Validator interface {
	Ready(ctx context.Context) error
	WalletUsers(ctx context.Context) ([]string, error)
	Onboard(ctx context.Context, user, party string) error
	OpenRounds(ctx context.Context) ([]MiningRound, error)
}

type Wallet interface {
	Balance(ctx context.Context) (string, error)
	Tap(ctx context.Context, amountUSD, commandID string) error
}

type Clients interface {
	Ledger(ctx context.Context, node string) (Ledger, error)
	Validator(node string) (Validator, error)
	Wallet(node, user string) (Wallet, error)
}
