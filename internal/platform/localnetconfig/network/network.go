package network

import (
	"context"
	"math/big"
)

type Network interface {
	Node(ctx context.Context, name string) (Node, error)
}

type Node interface {
	Identity(ctx context.Context) (Identity, error)
	Priorities(ctx context.Context) (map[string]int, error)
	PartySynchronizers(ctx context.Context, party string) ([]string, error)
	AllocateParty(ctx context.Context, hint, synchronizerID string) error

	PrimaryParty(ctx context.Context, user string) (party string, exists bool, err error)
	CreateUser(ctx context.Context, user, primaryParty string) error
	Rights(ctx context.Context, user string) ([]Right, error)
	GrantRights(ctx context.Context, user string, rights []Right) error

	WalletUsers(ctx context.Context) ([]string, error)
	OnboardWallet(ctx context.Context, user, party string) error
	Balance(ctx context.Context, user string) (*big.Rat, error)
	Tap(ctx context.Context, user, usd, commandID string) error
	AmuletPrice(ctx context.Context) (*big.Rat, error)

	HasPackage(ctx context.Context, packageID string) (bool, error)
	UploadDAR(ctx context.Context, dar []byte) error
	VettedPackages(ctx context.Context, synchronizerID string) (map[string]bool, error)
	VetPackages(ctx context.Context, synchronizerID string, packageIDs []string) error
}

type Identity struct {
	Participant   string
	Namespace     string
	Synchronizers map[string]string
}

func (i Identity) PartyID(hint string) string { return hint + "::" + i.Namespace }

type Right struct {
	Kind  string
	Party string
}

func (r Right) String() string {
	if r.Party == "" {
		return r.Kind
	}
	return r.Kind + " " + r.Party
}
