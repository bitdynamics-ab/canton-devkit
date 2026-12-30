package network

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
	adminproto "github.com/digital-asset/dazl-client/v8/go/api/com/digitalasset/canton/admin/participant/v30"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type call struct{ method, path, token, body string }

func serve(t *testing.T, answer func(call) (int, string)) (*localNode, *[]call) {
	t.Helper()
	var calls []call
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		c := call{r.Method, r.URL.EscapedPath(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), string(body)}
		calls = append(calls, c)
		code, text := answer(c)
		w.WriteHeader(code)
		_, _ = io.WriteString(w, text)
	}))
	t.Cleanup(srv.Close)
	return &localNode{
		name:        "bank",
		json:        api{web: srv.Client(), base: srv.URL, token: "admin-token"},
		validator:   api{web: srv.Client(), base: srv.URL + "/api/validator", token: "admin-token"},
		credentials: splice.CredentialInputs{Participant: "bank", User: "ledger-api-user", Audience: "https://canton.network.global"},
	}, &calls
}

func TestLocalNode_RightsUseTheJSONAPI(t *testing.T) {
	ctx := context.Background()
	stored := `{"rights":[]}`
	n, calls := serve(t, func(c call) (int, string) {
		if c.method == http.MethodPost {
			stored = c.body
			return 200, `{}`
		}
		return 200, stored
	})
	want := []Right{{Kind: "CanActAs", Party: "alice::1"}, {Kind: "CanActAsAnyParty"}}
	if err := n.GrantRights(ctx, "a|b", want); err != nil {
		t.Fatal(err)
	}
	if c := (*calls)[0]; c.path != "/v2/users/a%7Cb/rights" || c.token != "admin-token" || c.body != `{"userId":"a|b","identityProviderId":"","rights":[{"kind":{"CanActAs":{"value":{"party":"alice::1"}}}},{"kind":{"CanActAsAnyParty":{"value":{}}}}]}` {
		t.Errorf("call = %+v", c)
	}
	if got, err := n.Rights(ctx, "a|b"); err != nil || !slices.Equal(got, want) {
		t.Errorf("rights = %v, %v", got, err)
	}
}

func TestLocalNode_Wallet(t *testing.T) {
	ctx := context.Background()
	code, text := 200, `{"effective_unlocked_qty":"999.5","total_holding_fees":"0.5"}`
	n, calls := serve(t, func(call) (int, string) { return code, text })
	if got, err := n.Balance(ctx, "alice"); err != nil || got.FloatString(1) != "1000.0" {
		t.Errorf("balance = %v, %v", got, err)
	}
	if token := (*calls)[0].token; token == "admin-token" || token == "" {
		t.Error("the wallet was not read as its own user")
	}
	text = `{"effective_unlocked_qty":"many","total_holding_fees":"0"}`
	if _, err := n.Balance(ctx, "alice"); err == nil || transient(err) {
		t.Errorf("a balance that is not a number: %v", err)
	}
	code, text = 404, `no wallet`
	if err := n.Tap(ctx, "alice", "5", "c1"); !transient(err) {
		t.Errorf("a wallet that has not started: %v", err)
	}
	code = 409
	if err := n.OnboardWallet(ctx, "alice", "alice::1"); err != nil {
		t.Errorf("a wallet that exists: %v", err)
	}
}

func TestAPI_ErrorsHideTheToken(t *testing.T) {
	n, _ := serve(t, func(c call) (int, string) { return 400, "bad token " + c.token })
	_, err := n.WalletUsers(context.Background())
	if err == nil || strings.Contains(err.Error(), "admin-token") || !strings.Contains(err.Error(), "HTTP 400: bad token [redacted]") {
		t.Errorf("err = %v", err)
	}
}

func TestAPI_AnEmptyTokenLeavesTheErrorReadable(t *testing.T) {
	n, _ := serve(t, func(call) (int, string) { return 400, "bad request" })
	n.validator.token = ""
	if _, err := n.WalletUsers(context.Background()); err == nil || !strings.HasSuffix(err.Error(), "HTTP 400: bad request") {
		t.Errorf("err = %v", err)
	}
}

func TestLatestPrice(t *testing.T) {
	now := time.Now()
	round := func(price string, opens time.Duration) miningRound {
		var r miningRound
		data := fmt.Sprintf(`{"contract":{"payload":{"amuletPrice":%q,"opensAt":%q}}}`, price, now.Add(opens).Format(time.RFC3339Nano))
		if err := json.Unmarshal([]byte(data), &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	got, err := latestPrice([]miningRound{round("1", -time.Hour), round("0.005", -time.Minute), round("2", time.Hour)}, now)
	if err != nil || got.FloatString(3) != "0.005" {
		t.Errorf("price = %v, %v", got, err)
	}
	if _, err := latestPrice([]miningRound{round("2", time.Hour)}, now); !transient(err) {
		t.Errorf("no open round: %v", err)
	}
	if _, err := latestPrice([]miningRound{round("0", -time.Hour)}, now); err == nil || transient(err) {
		t.Errorf("a price of zero: %v", err)
	}
}

func TestTransient(t *testing.T) {
	for _, err := range []error{Pending("not yet"), status.Error(codes.Unavailable, ""), &HTTPError{Status: 503}, &net.OpError{Err: errors.New("refused")}, fmt.Errorf("x: %w", context.DeadlineExceeded), io.EOF} {
		if !transient(err) {
			t.Errorf("%v is not retried", err)
		}
	}
	for _, err := range []error{errors.New("unknown"), status.Error(codes.PermissionDenied, ""), &HTTPError{Status: 500}, &HTTPError{Status: 401}} {
		if transient(err) {
			t.Errorf("%v is retried", err)
		}
	}
}

func TestIdentityOf(t *testing.T) {
	for participant, want := range map[string]string{"participant::1220ab": "alice::1220ab", "sv::1220cd": "alice::1220cd"} {
		if id, err := identityOf(participant); err != nil || id.PartyID("alice") != want {
			t.Errorf("%s: alice = %s, %v", participant, id.PartyID("alice"), err)
		}
	}
	for _, participant := range []string{"", "participant", "participant::"} {
		if _, err := identityOf(participant); err == nil {
			t.Errorf("%q was accepted", participant)
		}
	}
}

type registeredSynchronizers struct {
	adminproto.UnimplementedSynchronizerConnectivityServiceServer
	results []*adminproto.ListRegisteredSynchronizersResponse_Result
}

func (r registeredSynchronizers) ListRegisteredSynchronizers(context.Context, *adminproto.ListRegisteredSynchronizersRequest) (*adminproto.ListRegisteredSynchronizersResponse, error) {
	return &adminproto.ListRegisteredSynchronizersResponse{Results: r.results}, nil
}

func TestLocalNode_PrioritiesOfConnectedSynchronizers(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	registered := func(alias string, priority int32, connected bool) *adminproto.ListRegisteredSynchronizersResponse_Result {
		return &adminproto.ListRegisteredSynchronizersResponse_Result{
			Config: &adminproto.SynchronizerConnectionConfig{SynchronizerAlias: alias, Priority: priority}, Connected: connected,
		}
	}
	server := grpc.NewServer()
	adminproto.RegisterSynchronizerConnectivityServiceServer(server, registeredSynchronizers{results: []*adminproto.ListRegisteredSynchronizersResponse_Result{
		registered("global", 0, true), registered("settlement", 10, true), registered("settlement", 3, false), registered("old", 7, false),
	}})
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	state := registry.NewState("lab", "0.11.0")
	state.Topology = &registry.Topology{Participants: []registry.Participant{{
		Name:          "bank",
		InternalPorts: map[string]int{registry.PortLedger: 101, registry.PortAdmin: 102, registry.PortJSON: 175, registry.PortValidatorAdmin: 103},
		Auth:          registry.ParticipantAuth{User: "ledger-api-user", Audience: "https://canton.network.global"},
	}}}
	adminPort, asked := errors.New("not published"), 0
	local := &Local{state: state, nodes: map[string]*localNode{}, port: func(_ context.Context, _, _ string, internal int) (int, error) {
		if internal != 102 {
			return 1, nil
		}
		asked++
		return listener.Addr().(*net.TCPAddr).Port, adminPort
	}}
	t.Cleanup(func() { _ = local.Close() })
	node, err := local.Node(context.Background(), "bank")
	if err != nil || asked != 0 {
		t.Fatalf("opening a validator: %v, asked for the admin port %d times", err, asked)
	}
	if _, err := node.Priorities(context.Background()); err == nil || err.Error() != "find the admin port of bank: not published" {
		t.Errorf("without an admin port: %v", err)
	}
	adminPort = nil
	want := map[string]int{"global": 0, "settlement": 10}
	for range 2 {
		if got, err := node.Priorities(context.Background()); err != nil || !maps.Equal(got, want) {
			t.Errorf("priorities = %v, %v", got, err)
		}
	}
	if asked != 2 {
		t.Errorf("asked for the admin port %d times, want once per failure and once to connect", asked)
	}
}
