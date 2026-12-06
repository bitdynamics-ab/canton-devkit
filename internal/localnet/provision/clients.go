package provision

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/splice"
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
	UpdateVettedPackages(ctx context.Context, u ledger.VettingUpdate) (*adminv2.UpdateVettedPackagesResponse, error)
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

type StateClients struct {
	state *registry.State
	http  *http.Client
	open  []*ledger.Client
}

func NewStateClients(state *registry.State) *StateClients {
	return &StateClients{state: state, http: &http.Client{Timeout: time.Minute}}
}

func (c *StateClients) Close() error {
	var errs []error
	for _, l := range c.open {
		errs = append(errs, l.Close())
	}
	c.open = nil
	return errors.Join(errs...)
}

func (c *StateClients) participant(node string) (registry.Participant, string, error) {
	p, err := participants.Resolve(c.state, node)
	if err != nil {
		return p, "", err
	}
	token, err := participants.Token(c.state, p)
	if err != nil {
		return p, "", fmt.Errorf("sign a token for %s: %w", node, err)
	}
	return p, token, nil
}

func localURL(port int, path string) string {
	return "http://localhost:" + strconv.Itoa(port) + path
}

func (c *StateClients) Ledger(ctx context.Context, node string) (Ledger, error) {
	p, token, err := c.participant(node)
	if err != nil {
		return nil, err
	}
	port := p.Ports[registry.PortLedger]
	if port == 0 {
		return nil, fmt.Errorf("the Ledger API port of %s was not captured", node)
	}
	client, err := ledger.Dial(ctx, ledger.DialOptions{
		Endpoint:  "localhost:" + strconv.Itoa(port),
		Token:     ledger.StaticToken(token),
		PlainText: true,
	})
	if err != nil {
		return nil, fmt.Errorf("dial the Ledger API of %s: %w", node, err)
	}
	c.open = append(c.open, client)
	return &ledgerClient{Client: client, api: httpAPI{client: c.http, token: token}, jsonPort: p.Ports[registry.PortJSON], node: node}, nil
}

func (c *StateClients) Validator(node string) (Validator, error) {
	p, token, err := c.participant(node)
	if err != nil {
		return nil, err
	}
	port := p.Ports[registry.PortValidatorAdmin]
	if port == 0 {
		return nil, fmt.Errorf("the validator API port of %s was not captured", node)
	}
	return &validatorClient{api: httpAPI{client: c.http, token: token}, base: localURL(port, "/api/validator")}, nil
}

func (c *StateClients) Wallet(node, user string) (Wallet, error) {
	p, err := participants.Resolve(c.state, node)
	if err != nil {
		return nil, err
	}
	in, err := participants.CredentialInputs(c.state, p)
	if err != nil {
		return nil, err
	}
	token, err := splice.SignToken(splice.CredentialInputs{Participant: node, User: user, Audience: in.Audience})
	if err != nil {
		return nil, err
	}
	port := p.Ports[registry.PortValidatorAdmin]
	if port == 0 {
		return nil, fmt.Errorf("the validator API port of %s was not captured", node)
	}
	return &walletClient{api: httpAPI{client: c.http, token: token}, base: localURL(port, "/api/validator/v0/wallet")}, nil
}

type httpAPI struct {
	client *http.Client
	token  string
}

func (a httpAPI) do(ctx context.Context, method, target string, in, out any) error {
	raw, err := a.raw(ctx, method, target, in)
	if err != nil || out == nil || len(raw) == 0 {
		return err
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("%s %s: decode the response: %w", method, target, err)
	}
	return nil
}

func (a httpAPI) raw(ctx context.Context, method, target string, in any) ([]byte, error) {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+a.token)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		return nil, &HTTPError{Method: method, URL: target, Status: resp.StatusCode, Body: strings.TrimSpace(string(raw[:min(len(raw), 512)]))}
	}
	return raw, nil
}

type ledgerClient struct {
	*ledger.Client
	api      httpAPI
	jsonPort int
	node     string
}

func (l *ledgerClient) GrantActAsAnyParty(ctx context.Context, user string) error {
	if l.jsonPort == 0 {
		return fmt.Errorf("the JSON Ledger API port of %s was not captured", l.node)
	}
	body := map[string]any{
		"userId":             user,
		"identityProviderId": "",
		"rights":             []any{map[string]any{"kind": map[string]any{"CanActAsAnyParty": map[string]any{"value": map[string]any{}}}}},
	}
	return l.api.do(ctx, http.MethodPost, localURL(l.jsonPort, "/v2/users/"+url.PathEscape(user)+"/rights"), body, nil)
}

func (l *ledgerClient) UserRights(ctx context.Context, user string) ([]string, error) {
	if l.jsonPort == 0 {
		return nil, fmt.Errorf("the JSON Ledger API port of %s was not captured", l.node)
	}
	var out struct {
		Rights []struct {
			Kind map[string]struct {
				Value struct {
					Party string `json:"party"`
				} `json:"value"`
			} `json:"kind"`
		} `json:"rights"`
	}
	if err := l.api.do(ctx, http.MethodGet, localURL(l.jsonPort, "/v2/users/"+url.PathEscape(user)+"/rights"), nil, &out); err != nil {
		return nil, err
	}
	var rights []string
	for _, r := range out.Rights {
		for kind, v := range r.Kind {
			rights = append(rights, strings.TrimSpace(kind+" "+v.Value.Party))
		}
	}
	slices.Sort(rights)
	return rights, nil
}

type validatorClient struct {
	api  httpAPI
	base string
}

func (v *validatorClient) Ready(ctx context.Context) error {
	return v.api.do(ctx, http.MethodGet, v.base+"/readyz", nil, nil)
}

func (v *validatorClient) WalletUsers(ctx context.Context) ([]string, error) {
	var out struct {
		Usernames []string `json:"usernames"`
	}
	if err := v.api.do(ctx, http.MethodGet, v.base+"/v0/admin/users", nil, &out); err != nil {
		return nil, err
	}
	return out.Usernames, nil
}

func (v *validatorClient) Onboard(ctx context.Context, user, party string) error {
	err := v.api.do(ctx, http.MethodPost, v.base+"/v0/admin/users", map[string]any{"name": user, "party_id": party}, nil)
	var h *HTTPError
	if errors.As(err, &h) && h.Status == http.StatusConflict {
		return nil
	}
	return err
}

func (v *validatorClient) OpenRounds(ctx context.Context) ([]MiningRound, error) {
	raw, err := v.api.raw(ctx, http.MethodGet, v.base+"/v0/scan-proxy/open-and-issuing-mining-rounds", nil)
	if err != nil {
		return nil, err
	}
	rounds, err := parseRounds(raw)
	if err != nil {
		return nil, fmt.Errorf("decode the open mining rounds: %w", err)
	}
	return rounds, nil
}

type walletClient struct {
	api  httpAPI
	base string
}

func (w *walletClient) Balance(ctx context.Context) (string, error) {
	var out struct {
		Unlocked    string `json:"effective_unlocked_qty"`
		HoldingFees string `json:"total_holding_fees"`
	}
	if err := w.api.do(ctx, http.MethodGet, w.base+"/balance", nil, &out); err != nil {
		return "", err
	}
	unlocked, ok := new(big.Rat).SetString(out.Unlocked)
	if !ok {
		return "", fmt.Errorf("balance %q is not a decimal", out.Unlocked)
	}
	fees, ok := new(big.Rat).SetString(cmp.Or(out.HoldingFees, "0"))
	if !ok {
		return "", fmt.Errorf("holding fees %q are not a decimal", out.HoldingFees)
	}
	return unlocked.Add(unlocked, fees).FloatString(amuletDecimals), nil
}

func (w *walletClient) Tap(ctx context.Context, amountUSD, commandID string) error {
	return w.api.do(ctx, http.MethodPost, w.base+"/tap", map[string]string{"amount": amountUSD, "command_id": commandID}, nil)
}
