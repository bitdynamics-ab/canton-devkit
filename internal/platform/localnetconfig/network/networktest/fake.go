package networktest

import (
	"context"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig/network"
)

var Retry = network.RetryPolicy{Initial: time.Millisecond, Max: 2 * time.Millisecond, Budget: 200 * time.Millisecond, Call: time.Second}

type Network map[string]*Node

func (n Network) Node(_ context.Context, name string) (network.Node, error) {
	if node, ok := n[name]; ok {
		return node, nil
	}
	return nil, fmt.Errorf("no validator %s", name)
}

func (n Network) Close() error { return nil }

type User struct {
	Primary string
	Rights  []network.Right
}

type Node struct {
	Name          string
	Synchronizers map[string]string
	Priority      map[string]int
	Parties       map[string][]string
	Users         map[string]*User
	Wallets       map[string]*big.Rat
	Price         string
	Packages      map[string]bool
	Vetted        map[string]map[string]bool
	PackagesOf    func(dar []byte) []string

	Fail  map[string][]error
	Calls map[string]int

	TapsShowAfter int
	hidden        map[string]*big.Rat
	reads         int
}

func New(name string, synchronizers ...string) *Node {
	n := &Node{
		Name: name, Synchronizers: map[string]string{}, Priority: map[string]int{}, Parties: map[string][]string{}, Users: map[string]*User{},
		Wallets: map[string]*big.Rat{}, Price: "0.005", Packages: map[string]bool{}, Vetted: map[string]map[string]bool{},
		Fail: map[string][]error{}, Calls: map[string]int{}, hidden: map[string]*big.Rat{},
	}
	for _, s := range synchronizers {
		n.Synchronizers[s], n.Priority[s] = s+"::id", 0
	}
	return n
}

func (n *Node) called(method string) error {
	n.Calls[method]++
	if len(n.Fail[method]) == 0 {
		return nil
	}
	err := n.Fail[method][0]
	n.Fail[method] = n.Fail[method][1:]
	return err
}

func (n *Node) id() network.Identity {
	return network.Identity{Participant: "participant::" + n.Name, Namespace: n.Name, Synchronizers: maps.Clone(n.Synchronizers)}
}

func (n *Node) Identity(context.Context) (network.Identity, error) {
	return n.id(), n.called("Identity")
}

func (n *Node) Priorities(context.Context) (map[string]int, error) {
	return maps.Clone(n.Priority), n.called("Priorities")
}

func (n *Node) PartySynchronizers(_ context.Context, party string) ([]string, error) {
	return n.Parties[party], n.called("PartySynchronizers")
}

func (n *Node) AllocateParty(_ context.Context, hint, synchronizerID string) error {
	if err := n.called("AllocateParty"); err != nil {
		return err
	}
	party := n.id().PartyID(hint)
	n.Parties[party] = append(n.Parties[party], synchronizerID)
	return nil
}

func (n *Node) PrimaryParty(_ context.Context, user string) (string, bool, error) {
	if err := n.called("PrimaryParty"); err != nil {
		return "", false, err
	}
	u, ok := n.Users[user]
	if !ok {
		return "", false, nil
	}
	return u.Primary, true, nil
}

func (n *Node) CreateUser(_ context.Context, user, primaryParty string) error {
	if err := n.called("CreateUser"); err != nil {
		return err
	}
	n.Users[user] = &User{Primary: primaryParty}
	return nil
}

func (n *Node) Rights(_ context.Context, user string) ([]network.Right, error) {
	if err := n.called("Rights"); err != nil {
		return nil, err
	}
	return slices.Clone(n.Users[user].Rights), nil
}

func (n *Node) GrantRights(_ context.Context, user string, rights []network.Right) error {
	if err := n.called("GrantRights"); err != nil {
		return err
	}
	n.Users[user].Rights = append(n.Users[user].Rights, rights...)
	return nil
}

func (n *Node) WalletUsers(context.Context) ([]string, error) {
	return slices.Collect(maps.Keys(n.Wallets)), n.called("WalletUsers")
}

func (n *Node) OnboardWallet(_ context.Context, user, party string) error {
	if err := n.called("OnboardWallet"); err != nil {
		return err
	}
	n.Wallets[user] = new(big.Rat)
	if n.Users[user] == nil {
		n.Users[user] = &User{Primary: party}
	}
	return nil
}

func (n *Node) Balance(_ context.Context, user string) (*big.Rat, error) {
	if err := n.called("Balance"); err != nil {
		return nil, err
	}
	balance, ok := n.Wallets[user]
	if !ok {
		return nil, network.Pending("no wallet for %s", user)
	}
	if credit := n.hidden[user]; credit != nil {
		if n.reads++; n.reads > n.TapsShowAfter {
			balance = new(big.Rat).Add(balance, credit)
			n.Wallets[user], n.reads = balance, 0
			delete(n.hidden, user)
		}
	}
	return balance, nil
}

func (n *Node) Tap(_ context.Context, user, usd, _ string) error {
	if err := n.called("Tap"); err != nil {
		return err
	}
	amount, _ := new(big.Rat).SetString(usd)
	price, _ := new(big.Rat).SetString(n.Price)
	n.hidden[user] = amount.Quo(amount, price)
	return nil
}

func (n *Node) AmuletPrice(context.Context) (*big.Rat, error) {
	price, _ := new(big.Rat).SetString(n.Price)
	return price, n.called("AmuletPrice")
}

func (n *Node) HasPackage(_ context.Context, packageID string) (bool, error) {
	return n.Packages[packageID], n.called("HasPackage")
}

func (n *Node) UploadDAR(_ context.Context, dar []byte) error {
	if err := n.called("UploadDAR"); err != nil {
		return err
	}
	for _, id := range n.PackagesOf(dar) {
		n.Packages[id] = true
	}
	return nil
}

func (n *Node) VettedPackages(_ context.Context, synchronizerID string) (map[string]bool, error) {
	return maps.Clone(n.Vetted[synchronizerID]), n.called("VettedPackages")
}

func (n *Node) VetPackages(_ context.Context, synchronizerID string, packageIDs []string) error {
	if err := n.called("VetPackages"); err != nil {
		return err
	}
	if n.Vetted[synchronizerID] == nil {
		n.Vetted[synchronizerID] = map[string]bool{}
	}
	for _, id := range packageIDs {
		if !n.Packages[id] {
			return fmt.Errorf("package %s is not uploaded", id)
		}
		n.Vetted[synchronizerID][id] = true
	}
	return nil
}
