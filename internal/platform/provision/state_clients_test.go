package provision

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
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

func TestHTTPError_NeverQuotesTheToken(t *testing.T) {
	token := "eyJhbGciOiJIUzI1NiJ9." + strings.Repeat("a", 480) + ".c2ln"
	srv, _ := apiServer(t, func(r recorded) (int, string) {
		return 401, "rejected header Authorization: " + r.auth + ", sent by issuer-app"
	})
	v := &validatorClient{api: httpAPI{client: srv.Client(), token: token}, base: srv.URL}
	err := v.Ready(context.Background())
	if err == nil {
		t.Fatal("a 401 must be an error")
	}
	if strings.Contains(err.Error(), "eyJ") || !strings.Contains(err.Error(), "Bearer [redacted-token], sent by issuer-app") {
		t.Fatalf("err = %v", err)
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

func claims(t *testing.T, auth string) (user, audience string) {
	t.Helper()
	parts := strings.Split(strings.TrimPrefix(auth, "Bearer "), ".")
	if len(parts) != 3 {
		t.Fatalf("not a bearer token with three parts, but %d", len(parts))
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Sub string `json:"sub"`
		Aud string `json:"aud"`
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	return c.Sub, c.Aud
}

func validatorState(name string, port int) *registry.State {
	return &registry.State{
		Name: "lab",
		Topology: &registry.Topology{Participants: []registry.Participant{{
			Name: name, Kind: registry.ParticipantKindValidator,
			Auth: registry.ParticipantAuth{User: name + "-validator", Audience: "https://" + name + ".example"},
		}}},
		Ports: map[string]int{registry.ParticipantPortKey(registry.PortValidatorAdmin, name): port},
	}
}

func TestStateClients_SignForTheRecordedUserAndAudience(t *testing.T) {
	srv, calls := apiServer(t, func(r recorded) (int, string) {
		if strings.HasSuffix(r.path, "/balance") {
			return 200, `{"effective_unlocked_qty":"1"}`
		}
		return 200, ""
	})
	state := validatorState("alpha", serverPort(t, srv))
	c := NewStateClients(state)
	defer func() { _ = c.Close() }()
	ctx := context.Background()
	v, err := c.Validator("alpha")
	if err != nil {
		t.Fatal(err)
	}
	if err := v.Ready(ctx); err != nil {
		t.Fatal(err)
	}
	w, err := c.Wallet("alpha", "issuer-app")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Balance(ctx); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"alpha-validator", "issuer-app"} {
		if user, audience := claims(t, (*calls)[i].auth); user != want || audience != "https://alpha.example" {
			t.Errorf("call %d is signed for %s with audience %s, want %s", i, user, audience, want)
		}
	}
	state.Topology.Participants[0].Auth = registry.ParticipantAuth{}
	if _, err := c.Validator("alpha"); err == nil || !strings.Contains(err.Error(), `participant "alpha" has no recorded ledger user and audience`) {
		t.Fatalf("without a recorded user: %v", err)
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

func TestWalletClient_RetriesOnlyWhenTheWalletIsNotFound(t *testing.T) {
	code := 404
	srv, _ := apiServer(t, func(recorded) (int, string) { return code, `{"error":"the reason"}` })
	w := &walletClient{api: httpAPI{client: srv.Client(), token: "user-tok"}, base: srv.URL}
	ctx := context.Background()
	for _, tc := range []struct {
		code  int
		retry bool
	}{{404, true}, {400, false}, {403, false}} {
		code = tc.code
		_, read := w.Balance(ctx)
		for call, err := range map[string]error{"balance": read, "tap": w.Tap(ctx, "5", "id")} {
			if err == nil || transient(err) != tc.retry || !strings.Contains(err.Error(), "the reason") {
				t.Errorf("%s with HTTP %d: retried %v, %v", call, tc.code, transient(err), err)
			}
		}
	}
}
