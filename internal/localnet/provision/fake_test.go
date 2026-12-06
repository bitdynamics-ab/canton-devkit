package provision

import (
	"context"
	"fmt"
	"math/big"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/canton/ledger"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

var fastRetry = RetryPolicy{Initial: time.Millisecond, Max: 2 * time.Millisecond, Budget: time.Second, Call: time.Second}

type fakeParticipant struct {
	mu         sync.Mutex
	name       string
	syncs      map[string]string
	hosted     map[string][]string
	users      map[string]*adminv2.User
	rights     map[string][]*adminv2.Right
	anyParty   map[string]bool
	wallets    []string
	onboarded  map[string]string
	failures   map[string][]error
	calls      map[string]int
	connectAt  int
	price      string
	tapPrices  []string
	balances   map[string]*big.Rat
	taps       []string
	lag        int
	reads      int
	known      map[string]bool
	uploads    []*adminv2.UploadDarFileRequest
	vetted     map[string]map[string]bool
	vetUpdates []ledger.VettingUpdate
	vetLag     int
	recent     []string
}

func newFakeParticipant(name string, aliases ...string) *fakeParticipant {
	f := &fakeParticipant{
		name:      name,
		syncs:     map[string]string{},
		hosted:    map[string][]string{},
		users:     map[string]*adminv2.User{},
		rights:    map[string][]*adminv2.Right{},
		anyParty:  map[string]bool{},
		onboarded: map[string]string{},
		failures:  map[string][]error{},
		calls:     map[string]int{},
		price:     "0.005",
		balances:  map[string]*big.Rat{},
		known:     map[string]bool{},
		vetted:    map[string]map[string]bool{},
	}
	for _, a := range aliases {
		f.syncs[a] = a + "::sync"
	}
	return f
}

func (f *fakeParticipant) hit(method string) error {
	f.calls[method]++
	if errs := f.failures[method]; len(errs) > 0 {
		f.failures[method] = errs[1:]
		return errs[0]
	}
	return nil
}

func (f *fakeParticipant) partyID(hint string) string { return hint + "::" + f.name + "-ns" }

func (f *fakeParticipant) GetParticipantId(context.Context) (*adminv2.GetParticipantIdResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.hit("GetParticipantId"); err != nil {
		return nil, err
	}
	return &adminv2.GetParticipantIdResponse{ParticipantId: "participant::" + f.name + "-ns"}, nil
}

func (f *fakeParticipant) ConnectedSynchronizersAll(context.Context) ([]ledger.ConnectedSynchronizer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.hit("ConnectedSynchronizersAll"); err != nil {
		return nil, err
	}
	var out []ledger.ConnectedSynchronizer
	for alias, id := range f.syncs {
		if alias != "global" && f.calls["ConnectedSynchronizersAll"] <= f.connectAt {
			continue
		}
		out = append(out, ledger.ConnectedSynchronizer{Alias: alias, ID: id})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Alias < out[j].Alias })
	return out, nil
}

func (f *fakeParticipant) ConnectedSynchronizersFor(_ context.Context, party string) ([]ledger.ConnectedSynchronizer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.hit("ConnectedSynchronizersFor"); err != nil {
		return nil, err
	}
	var out []ledger.ConnectedSynchronizer
	for _, id := range f.hosted[party] {
		out = append(out, ledger.ConnectedSynchronizer{ID: id})
	}
	return out, nil
}

func (f *fakeParticipant) GetParties(_ context.Context, ids []string) ([]*adminv2.PartyDetails, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.hit("GetParties"); err != nil {
		return nil, err
	}
	var out []*adminv2.PartyDetails
	for _, id := range ids {
		if len(f.hosted[id]) > 0 {
			out = append(out, &adminv2.PartyDetails{Party: id, IsLocal: true})
		}
	}
	return out, nil
}

func (f *fakeParticipant) AllocateParty(_ context.Context, req *adminv2.AllocatePartyRequest) (*adminv2.AllocatePartyResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.hit("AllocateParty"); err != nil {
		return nil, err
	}
	if req.GetSynchronizerId() == "" {
		return nil, status.Error(codes.InvalidArgument, "PARTY_ALLOCATION_CANNOT_DETERMINE_SYNCHRONIZER")
	}
	id := f.partyID(req.GetPartyIdHint())
	if slices.Contains(f.hosted[id], req.GetSynchronizerId()) {
		return nil, status.Error(codes.AlreadyExists, "PARTY_ALREADY_EXISTS")
	}
	f.hosted[id] = append(f.hosted[id], req.GetSynchronizerId())
	return &adminv2.AllocatePartyResponse{PartyDetails: &adminv2.PartyDetails{Party: id, IsLocal: true}}, nil
}

func (f *fakeParticipant) GetUser(_ context.Context, id string) (*adminv2.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.hit("GetUser"); err != nil {
		return nil, err
	}
	u, ok := f.users[id]
	if !ok {
		return nil, fmt.Errorf("ledger.GetUser: %w", status.Error(codes.NotFound, "USER_NOT_FOUND"))
	}
	return u, nil
}

func (f *fakeParticipant) CreateUser(_ context.Context, user *adminv2.User, rights []*adminv2.Right) (*adminv2.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.hit("CreateUser"); err != nil {
		return nil, err
	}
	f.users[user.GetId()] = user
	f.rights[user.GetId()] = append(f.rights[user.GetId()], rights...)
	return user, nil
}

func (f *fakeParticipant) GrantUserRights(_ context.Context, id string, rights []*adminv2.Right) ([]*adminv2.Right, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.hit("GrantUserRights"); err != nil {
		return nil, err
	}
	var granted []*adminv2.Right
	for _, r := range rights {
		if !slices.ContainsFunc(f.rights[id], func(h *adminv2.Right) bool { return proto.Equal(h, r) }) {
			f.rights[id] = append(f.rights[id], r)
			granted = append(granted, r)
		}
	}
	return granted, nil
}

func (f *fakeParticipant) GrantActAsAnyParty(_ context.Context, user string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.hit("GrantActAsAnyParty"); err != nil {
		return err
	}
	f.anyParty[user] = true
	return nil
}

func (f *fakeParticipant) UserRights(_ context.Context, user string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.hit("UserRights"); err != nil {
		return nil, err
	}
	var out []string
	for _, r := range f.rights[user] {
		out = append(out, RightString(r))
	}
	if f.anyParty[user] {
		out = append(out, "CanActAsAnyParty")
	}
	slices.Sort(out)
	return out, nil
}

func (f *fakeParticipant) Ready(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hit("Ready")
}

func (f *fakeParticipant) WalletUsers(context.Context) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.hit("WalletUsers"); err != nil {
		return nil, err
	}
	return slices.Clone(f.wallets), nil
}

func (f *fakeParticipant) Onboard(_ context.Context, user, party string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.hit("Onboard"); err != nil {
		return err
	}
	f.onboarded[user] = party
	f.wallets = append(f.wallets, user)
	return nil
}

func (f *fakeParticipant) OpenRounds(context.Context) ([]MiningRound, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.hit("OpenRounds"); err != nil {
		return nil, err
	}
	now := time.Now()
	return []MiningRound{
		{Number: 7, AmuletPrice: "1", OpensAt: now.Add(-time.Hour)},
		{Number: 8, AmuletPrice: f.price, OpensAt: now.Add(-time.Minute)},
		{Number: 9, AmuletPrice: "2", OpensAt: now.Add(time.Hour)},
	}, nil
}

func (f *fakeParticipant) GetPackageStatus(_ context.Context, id string) (*lapiv2.GetPackageStatusResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.hit("GetPackageStatus"); err != nil {
		return nil, err
	}
	if f.known[id] {
		return &lapiv2.GetPackageStatusResponse{PackageStatus: lapiv2.PackageStatus_PACKAGE_STATUS_REGISTERED}, nil
	}
	return &lapiv2.GetPackageStatusResponse{}, nil
}

func (f *fakeParticipant) UploadDarFile(_ context.Context, req *adminv2.UploadDarFileRequest) (*adminv2.UploadDarFileResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.hit("UploadDarFile"); err != nil {
		return nil, err
	}
	f.uploads = append(f.uploads, req)
	for _, id := range strings.Split(string(req.GetDarFile()), ",") {
		f.known[id] = true
	}
	return &adminv2.UploadDarFileResponse{}, nil
}

func (f *fakeParticipant) ListVettedPackages(_ context.Context, filter ledger.VettedPackagesFilter) ([]*lapiv2.VettedPackages, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.hit("ListVettedPackages"); err != nil {
		return nil, err
	}
	hidden := map[string]bool{}
	if f.vetLag > 0 {
		f.vetLag--
		for _, id := range f.recent {
			hidden[id] = true
		}
	}
	var out []*lapiv2.VettedPackages
	for _, sync := range filter.SynchronizerIDs {
		row := &lapiv2.VettedPackages{ParticipantId: "participant::" + f.name + "-ns", SynchronizerId: sync}
		for _, id := range filter.PackageIDs {
			if f.vetted[sync][id] && !hidden[id] {
				row.Packages = append(row.Packages, &lapiv2.VettedPackage{PackageId: id})
			}
		}
		out = append(out, row)
	}
	return out, nil
}

func (f *fakeParticipant) UpdateVettedPackages(_ context.Context, u ledger.VettingUpdate) (*adminv2.UpdateVettedPackagesResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.hit("UpdateVettedPackages"); err != nil {
		return nil, err
	}
	f.vetUpdates = append(f.vetUpdates, u)
	for _, id := range u.Vet {
		if !f.known[id] {
			return nil, status.Error(codes.InvalidArgument, "PACKAGE_MISSING "+id)
		}
	}
	if f.vetted[u.SynchronizerID] == nil {
		f.vetted[u.SynchronizerID] = map[string]bool{}
	}
	for _, id := range u.Vet {
		f.vetted[u.SynchronizerID][id] = true
	}
	f.recent = slices.Clone(u.Vet)
	return &adminv2.UpdateVettedPackagesResponse{}, nil
}

type fakeWallet struct {
	f    *fakeParticipant
	user string
}

func (w fakeWallet) Balance(context.Context) (string, error) {
	w.f.mu.Lock()
	defer w.f.mu.Unlock()
	if err := w.f.hit("Balance"); err != nil {
		return "", err
	}
	w.f.reads++
	b := w.f.balances[w.user]
	if b == nil {
		b = new(big.Rat)
	}
	if w.f.lag > 0 {
		w.f.lag--
		if prev := w.f.balances[w.user+"@before"]; prev != nil {
			b = prev
		}
	}
	return b.FloatString(10), nil
}

func (w fakeWallet) Tap(_ context.Context, usd, id string) error {
	w.f.mu.Lock()
	defer w.f.mu.Unlock()
	if err := w.f.hit("Tap"); err != nil {
		return err
	}
	if slices.Contains(w.f.taps, w.user+" "+id) {
		return nil
	}
	w.f.taps = append(w.f.taps, w.user+" "+id)
	amount, _ := new(big.Rat).SetString(usd)
	charged := w.f.price
	if len(w.f.tapPrices) > 0 {
		charged, w.f.tapPrices = w.f.tapPrices[0], w.f.tapPrices[1:]
	}
	price, _ := new(big.Rat).SetString(charged)
	prev := w.f.balances[w.user]
	if prev == nil {
		prev = new(big.Rat)
	}
	w.f.balances[w.user+"@before"] = prev
	w.f.balances[w.user] = new(big.Rat).Add(prev, new(big.Rat).Quo(amount, price))
	return nil
}

type fakeClients map[string]*fakeParticipant

func (c fakeClients) Ledger(_ context.Context, node string) (Ledger, error) {
	if f, ok := c[node]; ok {
		return f, nil
	}
	return nil, fmt.Errorf("no participant %s", node)
}

func (c fakeClients) Validator(node string) (Validator, error) {
	if f, ok := c[node]; ok {
		return f, nil
	}
	return nil, fmt.Errorf("no validator %s", node)
}

func (c fakeClients) Wallet(node, user string) (Wallet, error) {
	if f, ok := c[node]; ok {
		return fakeWallet{f: f, user: user}, nil
	}
	return nil, fmt.Errorf("no wallet %s", node)
}

func labPlan() *types.TopologyPlan {
	return &types.TopologyPlan{
		Instance: "lab",
		Nodes: []types.TopologyNode{
			{Name: "alpha", Synchronizers: []types.TopologyConnection{{Synchronizer: "global"}, {Synchronizer: "settlement", Priority: 5}}},
			{Name: "beta", Synchronizers: []types.TopologyConnection{{Synchronizer: "global"}}},
		},
		Synchronizers: []types.TopologySynchronizer{{Name: "global", Alias: "global"}, {Name: "settlement", Alias: "settle"}},
		Parties: []types.TopologyPartyPlan{
			{Node: "alpha", Hint: "issuer", Synchronizers: []string{"global", "settlement"}},
			{Node: "beta", Hint: "alice", Synchronizers: []string{"global"}},
		},
		Users: []types.TopologyUserPlan{
			{Node: "alpha", ID: "issuer-app", PrimaryParty: "issuer", Rights: []string{"CanActAs", "CanReadAs"}, Parties: []types.TopologyUserPartyPlan{{Hint: "treasury", Rights: []string{"CanReadAs"}}}},
			{Node: "beta", ID: "ops", Rights: []string{"ParticipantAdmin", "CanActAsAnyParty"}},
		},
	}
}

func labClients() fakeClients {
	return fakeClients{
		"alpha": newFakeParticipant("alpha", "global", "settle"),
		"beta":  newFakeParticipant("beta", "global"),
	}
}
