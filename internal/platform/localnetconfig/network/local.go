package network

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/admin"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/containers"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
	adminproto "github.com/digital-asset/dazl-client/v8/go/api/com/digitalasset/canton/admin/participant/v30"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type Local struct {
	state *registry.State
	port  func(ctx context.Context, project, service string, internal int) (int, error)
	nodes map[string]*localNode
}

func Open(state *registry.State) *Local {
	return &Local{state: state, port: containers.PublishedPort, nodes: map[string]*localNode{}}
}

func (l *Local) Close() error {
	var errs []error
	for _, n := range l.nodes {
		errs = append(errs, n.ledger.Close(), n.admin.Close())
	}
	return errors.Join(errs...)
}

func (l *Local) Node(ctx context.Context, name string) (Node, error) {
	if n, ok := l.nodes[name]; ok {
		return n, nil
	}
	p, err := participants.Resolve(l.state, name)
	if err != nil {
		return nil, err
	}
	ports := map[string]int{}
	for api, service := range map[string]string{registry.PortLedger: "canton", registry.PortJSON: "canton", registry.PortValidatorAdmin: "splice"} {
		if ports[api], err = l.port(ctx, l.state.ComposeProject, service, p.InternalPorts[api]); err != nil {
			return nil, fmt.Errorf("find the %s port of %s: %w", api, name, err)
		}
	}
	credentials, err := participants.CredentialInputs(l.state, p)
	if err != nil {
		return nil, err
	}
	token, err := splice.SignToken(credentials)
	if err != nil {
		return nil, fmt.Errorf("sign a token for %s: %w", name, err)
	}
	client, err := ledger.Dial(ctx, ledger.DialOptions{
		Endpoint:  "localhost:" + strconv.Itoa(ports[registry.PortLedger]),
		Token:     ledger.StaticToken(token),
		PlainText: true,
	})
	if err != nil {
		return nil, err
	}
	web := &http.Client{}
	n := &localNode{
		name:   name,
		ledger: client,
		openAdmin: func(ctx context.Context) (*admin.Client, error) {
			port, err := l.port(ctx, l.state.ComposeProject, "canton", p.InternalPorts[registry.PortAdmin])
			if err != nil {
				return nil, fmt.Errorf("find the admin port of %s: %w", name, err)
			}
			return admin.Connect(ctx, admin.Config{Host: "localhost:" + strconv.Itoa(port), Token: token, Insecure: true})
		},
		json:        api{web: web, base: localURL(ports[registry.PortJSON]), token: token},
		validator:   api{web: web, base: localURL(ports[registry.PortValidatorAdmin]) + "/api/validator", token: token},
		credentials: credentials,
	}
	l.nodes[name] = n
	return n, nil
}

func localURL(port int) string { return "http://localhost:" + strconv.Itoa(port) }

type localNode struct {
	name        string
	ledger      *ledger.Client
	admin       *admin.Client
	openAdmin   func(context.Context) (*admin.Client, error)
	json        api
	validator   api
	credentials splice.CredentialInputs
}

func (n *localNode) Identity(ctx context.Context) (Identity, error) {
	self, err := n.ledger.GetParticipantId(ctx)
	if err != nil {
		return Identity{}, err
	}
	id, err := identityOf(self.GetParticipantId())
	if err != nil {
		return Identity{}, err
	}
	connected, err := n.ledger.ParticipantSynchronizers(ctx)
	if err != nil {
		return Identity{}, err
	}
	for _, s := range connected.GetConnectedSynchronizers() {
		id.Synchronizers[s.GetSynchronizerAlias()] = s.GetSynchronizerId()
	}
	return id, nil
}

func (n *localNode) Priorities(ctx context.Context) (map[string]int, error) {
	if n.admin == nil {
		client, err := n.openAdmin(ctx)
		if err != nil {
			return nil, err
		}
		n.admin = client
	}
	registered, err := n.admin.Synchronizers.ListRegisteredSynchronizers(ctx, &adminproto.ListRegisteredSynchronizersRequest{})
	if err != nil {
		return nil, err
	}
	priorities := map[string]int{}
	for _, s := range registered.GetResults() {
		if s.GetConnected() {
			priorities[s.GetConfig().GetSynchronizerAlias()] = int(s.GetConfig().GetPriority())
		}
	}
	return priorities, nil
}

func identityOf(participant string) (Identity, error) {
	_, namespace, _ := strings.Cut(participant, "::")
	if namespace == "" {
		return Identity{}, fmt.Errorf("unexpected participant id %q", participant)
	}
	return Identity{Participant: participant, Namespace: namespace, Synchronizers: map[string]string{}}, nil
}

func (n *localNode) PartySynchronizers(ctx context.Context, party string) ([]string, error) {
	known, err := n.ledger.GetParties(ctx, []string{party})
	if err != nil {
		return nil, err
	}
	hosted := false
	for _, d := range known {
		hosted = hosted || d.GetParty() == party && d.GetIsLocal()
	}
	if !hosted {
		return nil, nil
	}
	connected, err := n.ledger.ConnectedSynchronizers(ctx, party)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, s := range connected.GetConnectedSynchronizers() {
		ids = append(ids, s.GetSynchronizerId())
	}
	return ids, nil
}

func (n *localNode) AllocateParty(ctx context.Context, hint, synchronizerID string) error {
	_, err := n.ledger.AllocateParty(ctx, &adminv2.AllocatePartyRequest{PartyIdHint: hint, SynchronizerId: synchronizerID})
	return unlessExists(err)
}

func unlessExists(err error) error {
	if status.Code(err) == codes.AlreadyExists {
		return nil
	}
	return err
}

func (n *localNode) PrimaryParty(ctx context.Context, user string) (string, bool, error) {
	u, err := n.ledger.GetUser(ctx, user)
	if status.Code(err) == codes.NotFound {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return u.GetPrimaryParty(), true, nil
}

func (n *localNode) CreateUser(ctx context.Context, user, primaryParty string) error {
	return unlessExists(n.ledger.CreateUser(ctx, &adminv2.User{Id: user, PrimaryParty: primaryParty}))
}

type jsonRights struct {
	UserID             string      `json:"userId,omitempty"`
	IdentityProviderID string      `json:"identityProviderId"`
	Rights             []jsonRight `json:"rights"`
}

type jsonRight struct {
	Kind map[string]jsonRightValue `json:"kind"`
}

type jsonRightValue struct {
	Value struct {
		Party string `json:"party,omitempty"`
	} `json:"value"`
}

func rightsPath(user string) string { return "/v2/users/" + url.PathEscape(user) + "/rights" }

func (n *localNode) Rights(ctx context.Context, user string) ([]Right, error) {
	var resp jsonRights
	if err := n.json.do(ctx, http.MethodGet, rightsPath(user), nil, &resp); err != nil {
		return nil, err
	}
	var out []Right
	for _, r := range resp.Rights {
		for kind, v := range r.Kind {
			out = append(out, Right{Kind: kind, Party: v.Value.Party})
		}
	}
	return out, nil
}

func (n *localNode) GrantRights(ctx context.Context, user string, rights []Right) error {
	req := jsonRights{UserID: user}
	for _, r := range rights {
		var v jsonRightValue
		v.Value.Party = r.Party
		req.Rights = append(req.Rights, jsonRight{Kind: map[string]jsonRightValue{r.Kind: v}})
	}
	return n.json.do(ctx, http.MethodPost, rightsPath(user), req, nil)
}

func (n *localNode) WalletUsers(ctx context.Context) ([]string, error) {
	var resp struct {
		Usernames []string `json:"usernames"`
	}
	err := n.validator.do(ctx, http.MethodGet, "/v0/admin/users", nil, &resp)
	return resp.Usernames, err
}

func (n *localNode) OnboardWallet(ctx context.Context, user, party string) error {
	return unlessConflict(n.validator.do(ctx, http.MethodPost, "/v0/admin/users", map[string]string{"name": user, "party_id": party}, nil))
}

func unlessConflict(err error) error {
	if httpStatus(err) == http.StatusConflict {
		return nil
	}
	return err
}

func httpStatus(err error) int {
	var refused *HTTPError
	if errors.As(err, &refused) {
		return refused.Status
	}
	return 0
}

func (n *localNode) wallet(ctx context.Context, user, method, path string, in, out any) error {
	credentials := n.credentials
	credentials.User = user
	token, err := splice.SignToken(credentials)
	if err != nil {
		return fmt.Errorf("sign a token for %s: %w", user, err)
	}
	wallet := n.validator
	wallet.token = token
	err = wallet.do(ctx, method, "/v0/wallet"+path, in, out)
	if httpStatus(err) == http.StatusNotFound {
		return Pending("the wallet of %s has not started yet: %s", user, err)
	}
	return err
}

func (n *localNode) Balance(ctx context.Context, user string) (*big.Rat, error) {
	var resp struct {
		Unlocked    string `json:"effective_unlocked_qty"`
		HoldingFees string `json:"total_holding_fees"`
	}
	if err := n.wallet(ctx, user, http.MethodGet, "/balance", nil, &resp); err != nil {
		return nil, err
	}
	unlocked, err := decimal("balance", resp.Unlocked)
	if err != nil {
		return nil, err
	}
	fees, err := decimal("holding fees", resp.HoldingFees)
	if err != nil {
		return nil, err
	}
	return unlocked.Add(unlocked, fees), nil
}

func decimal(what, s string) (*big.Rat, error) {
	v, ok := new(big.Rat).SetString(s)
	if !ok {
		return nil, fmt.Errorf("%s %q is not a decimal", what, s)
	}
	return v, nil
}

func (n *localNode) Tap(ctx context.Context, user, usd, commandID string) error {
	return n.wallet(ctx, user, http.MethodPost, "/tap", map[string]string{"amount": usd, "command_id": commandID}, nil)
}

type miningRound struct {
	Contract struct {
		Payload struct {
			AmuletPrice string    `json:"amuletPrice"`
			OpensAt     time.Time `json:"opensAt"`
		} `json:"payload"`
	} `json:"contract"`
}

func (n *localNode) AmuletPrice(ctx context.Context) (*big.Rat, error) {
	var resp struct {
		Open []miningRound `json:"open_mining_rounds"`
	}
	if err := n.validator.do(ctx, http.MethodGet, "/v0/scan-proxy/open-and-issuing-mining-rounds", nil, &resp); err != nil {
		return nil, err
	}
	return latestPrice(resp.Open, time.Now())
}

func latestPrice(rounds []miningRound, now time.Time) (*big.Rat, error) {
	var latest *miningRound
	for i, r := range rounds {
		opens := r.Contract.Payload.OpensAt
		if !opens.After(now) && (latest == nil || opens.After(latest.Contract.Payload.OpensAt)) {
			latest = &rounds[i]
		}
	}
	if latest == nil {
		return nil, Pending("no mining round is open yet")
	}
	price, err := decimal("amulet price", latest.Contract.Payload.AmuletPrice)
	if err == nil && price.Sign() <= 0 {
		return nil, fmt.Errorf("the amulet price is %s", latest.Contract.Payload.AmuletPrice)
	}
	return price, err
}

func (n *localNode) HasPackage(ctx context.Context, packageID string) (bool, error) {
	resp, err := n.ledger.GetPackageStatus(ctx, packageID)
	return resp.GetPackageStatus() == lapiv2.PackageStatus_PACKAGE_STATUS_REGISTERED, err
}

func (n *localNode) UploadDAR(ctx context.Context, dar []byte) error {
	_, err := n.ledger.UploadDarFile(ctx, &adminv2.UploadDarFileRequest{
		DarFile:       dar,
		VettingChange: adminv2.UploadDarFileRequest_VETTING_CHANGE_DONT_VET_ANY_PACKAGES,
	})
	return err
}

func (n *localNode) VettedPackages(ctx context.Context, synchronizerID string) (map[string]bool, error) {
	return n.ledger.VettedPackages(ctx, synchronizerID)
}

func (n *localNode) VetPackages(ctx context.Context, synchronizerID string, packageIDs []string) error {
	return n.ledger.VetPackages(ctx, synchronizerID, packageIDs)
}
