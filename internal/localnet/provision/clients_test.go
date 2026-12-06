package provision

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type recorded struct {
	method, path, auth string
	body               map[string]any
}

func apiServer(t *testing.T, respond func(r recorded) (int, string)) (*httptest.Server, *[]recorded) {
	t.Helper()
	var got []recorded
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := recorded{method: r.Method, path: r.URL.EscapedPath(), auth: r.Header.Get("Authorization")}
		if raw, _ := io.ReadAll(r.Body); len(raw) > 0 {
			if err := json.Unmarshal(raw, &rec.body); err != nil {
				t.Errorf("request body is not JSON: %s", raw)
			}
		}
		got = append(got, rec)
		code, body := respond(rec)
		w.WriteHeader(code)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv, &got
}

func serverPort(t *testing.T, srv *httptest.Server) int {
	t.Helper()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	return port
}

func TestValidatorClient(t *testing.T) {
	srv, calls := apiServer(t, func(r recorded) (int, string) {
		switch {
		case r.path == "/api/validator/readyz":
			return 200, ""
		case r.method == "GET" && r.path == "/api/validator/v0/admin/users":
			return 200, `{"usernames":["alpha","issuer-app"]}`
		case r.body["name"] == "taken":
			return 409, `{"error":"exists"}`
		case r.body["name"] == "broken":
			return 400, `{"error":"bad party"}`
		}
		return 200, `{"party_id":"x"}`
	})
	v := &validatorClient{api: httpAPI{client: srv.Client(), token: "tok"}, base: srv.URL + "/api/validator"}
	ctx := context.Background()
	if err := v.Ready(ctx); err != nil {
		t.Fatal(err)
	}
	users, err := v.WalletUsers(ctx)
	if err != nil || strings.Join(users, ",") != "alpha,issuer-app" {
		t.Fatalf("WalletUsers = %v, %v", users, err)
	}
	if err := v.Onboard(ctx, "new", "p::ns"); err != nil {
		t.Fatal(err)
	}
	if err := v.Onboard(ctx, "taken", "p::ns"); err != nil {
		t.Fatalf("409 must count as onboarded: %v", err)
	}
	err = v.Onboard(ctx, "broken", "p::ns")
	var h *HTTPError
	if !errors.As(err, &h) || h.Status != 400 || !strings.Contains(err.Error(), "bad party") || transient(err) {
		t.Fatalf("400 = %v", err)
	}
	onboard := (*calls)[2]
	if onboard.method != "POST" || onboard.body["name"] != "new" || onboard.body["party_id"] != "p::ns" || onboard.auth != "Bearer tok" {
		t.Fatalf("onboard request %+v", onboard)
	}
}

func TestGrantActAsAnyParty_UsesTheJSONLedgerAPI(t *testing.T) {
	srv, calls := apiServer(t, func(recorded) (int, string) { return 200, `{"newlyGrantedRights":[]}` })
	l := &ledgerClient{api: httpAPI{client: srv.Client(), token: "tok"}, jsonPort: serverPort(t, srv), node: "alpha"}
	if err := l.GrantActAsAnyParty(context.Background(), "ops@x"); err != nil {
		t.Fatal(err)
	}
	c := (*calls)[0]
	if c.path != "/v2/users/ops@x/rights" || c.body["userId"] != "ops@x" {
		t.Fatalf("request %+v", c)
	}
	rights, _ := json.Marshal(c.body["rights"])
	if string(rights) != `[{"kind":{"CanActAsAnyParty":{"value":{}}}}]` {
		t.Fatalf("rights %s", rights)
	}
	if err := (&ledgerClient{node: "beta"}).GrantActAsAnyParty(context.Background(), "u"); err == nil || !strings.Contains(err.Error(), "JSON Ledger API port of beta") {
		t.Fatalf("missing port: %v", err)
	}
}

func TestUserRights_ReadsEveryKindFromTheJSONLedgerAPI(t *testing.T) {
	srv, calls := apiServer(t, func(recorded) (int, string) {
		return 200, `{"rights":[{"kind":{"CanReadAs":{"value":{"party":"b::ns"}}}},{"kind":{"CanActAsAnyParty":{"value":{}}}},{"kind":{"CanActAs":{"value":{"party":"a::ns"}}}}]}`
	})
	l := &ledgerClient{api: httpAPI{client: srv.Client(), token: "tok"}, jsonPort: serverPort(t, srv), node: "alpha"}
	got, err := l.UserRights(context.Background(), "ops@x")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"CanActAs a::ns", "CanActAsAnyParty", "CanReadAs b::ns"}; !slices.Equal(got, want) {
		t.Fatalf("rights %v, want %v", got, want)
	}
	if c := (*calls)[0]; c.method != "GET" || c.path != "/v2/users/ops@x/rights" || c.auth != "Bearer tok" {
		t.Fatalf("request %+v", c)
	}
	if _, err := (&ledgerClient{node: "beta"}).UserRights(context.Background(), "u"); err == nil || !strings.Contains(err.Error(), "JSON Ledger API port of beta") {
		t.Fatalf("missing port: %v", err)
	}
}

func TestStateClients_RequireCapturedPorts(t *testing.T) {
	state := &registry.State{
		Name: "lab",
		Topology: &registry.Topology{Participants: []registry.Participant{{
			Name: "alpha", Kind: registry.ParticipantKindValidator,
			Auth: registry.ParticipantAuth{User: "ledger-api-user", Audience: "aud"},
		}}},
		Ports: map[string]int{},
	}
	c := NewStateClients(state)
	defer func() { _ = c.Close() }()
	if _, err := c.Validator("alpha"); err == nil || !strings.Contains(err.Error(), "validator API port of alpha") {
		t.Fatalf("Validator: %v", err)
	}
	if _, err := c.Ledger(context.Background(), "alpha"); err == nil || !strings.Contains(err.Error(), "Ledger API port of alpha") {
		t.Fatalf("Ledger: %v", err)
	}
	if _, err := c.Ledger(context.Background(), "gamma"); err == nil || !strings.Contains(err.Error(), `unknown participant "gamma"`) {
		t.Fatalf("unknown: %v", err)
	}
	state.Ports[registry.ParticipantPortKey(registry.PortValidatorAdmin, "alpha")] = 4903
	state.Ports[registry.ParticipantPortKey(registry.PortLedger, "alpha")] = 4901
	v, err := c.Validator("alpha")
	if err != nil || v.(*validatorClient).base != "http://localhost:4903/api/validator" {
		t.Fatalf("Validator = %v, %v", v, err)
	}
	if _, err := c.Ledger(context.Background(), "alpha"); err != nil {
		t.Fatalf("Ledger: %v", err)
	}
}

func TestTransient(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{status.Error(codes.Unavailable, "x"), true},
		{fmt.Errorf("wrapped: %w", status.Error(codes.DeadlineExceeded, "x")), true},
		{status.Error(codes.InvalidArgument, "x"), false},
		{status.Error(codes.PermissionDenied, "x"), false},
		{&HTTPError{Status: 429}, true},
		{&HTTPError{Status: 502}, true},
		{&HTTPError{Status: 403}, false},
		{fmt.Errorf("dial: %w", syscall.ECONNREFUSED), true},
		{pending("not yet"), true},
		{errors.New("boom"), false},
	} {
		if got := transient(tc.err); got != tc.want {
			t.Errorf("transient(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}

func TestRetry_StopsWhenTheContextEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	err := fastRetry.Do(ctx, func(context.Context) error {
		calls++
		cancel()
		return status.Error(codes.Unavailable, "down")
	})
	if calls != 1 || status.Code(err) != codes.Unavailable {
		t.Fatalf("calls %d, err %v", calls, err)
	}
}

func TestWalletClient_CountsHoldingFeesAsHeld(t *testing.T) {
	srv, calls := apiServer(t, func(r recorded) (int, string) {
		if r.path == "/api/validator/v0/wallet/balance" {
			return 200, `{"round":12,"effective_unlocked_qty":"999.9961948","effective_locked_qty":"0","total_holding_fees":"0.0038052"}`
		}
		return 200, `{"contract_id":"c"}`
	})
	w := &walletClient{api: httpAPI{client: srv.Client(), token: "user-tok"}, base: srv.URL + "/api/validator/v0/wallet"}
	ctx := context.Background()
	got, err := w.Balance(ctx)
	if err != nil || got != "1000.0000000000" {
		t.Fatalf("Balance = %q, %v", got, err)
	}
	if err := w.Tap(ctx, "5.0000000000", "devkit-fund-x"); err != nil {
		t.Fatal(err)
	}
	tap := (*calls)[1]
	if tap.method != "POST" || tap.path != "/api/validator/v0/wallet/tap" || tap.auth != "Bearer user-tok" || tap.body["amount"] != "5.0000000000" || tap.body["command_id"] != "devkit-fund-x" {
		t.Fatalf("tap %+v", tap)
	}
}
