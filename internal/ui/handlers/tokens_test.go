package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/token"
	regclient "github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// tokensSrv mounts MountTokens on a fresh mux and returns an
// httptest.Server. Test wide enough to exercise Go 1.22's pattern
// matching (path values), which raw HandlerFunc invocation skips.
func tokensSrv(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	MountTokens(mux, nil)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func seedForTokens(t *testing.T, name string) {
	t.Helper()
	// Hermetic offline path. These tests seed an instance with no
	// recorded participant_ledger_* port and assert the create/mint/
	// holdings handlers take the offline (registry-only) branch. Pin the
	// endpoint resolver to "" so a port leaking in from a sibling test's
	// registry (or the developer's real ~/.local registry, which may
	// hold a live "demo") can't flip them onto the live-dial branch —
	// which would fail the 201→409 / 422 / registry-source assertions.
	// Mirrors the runTokenCreate seam; safe because handler tests run
	// sequentially (no t.Parallel).
	prevEndpoint := liveLedgerEndpoint
	liveLedgerEndpoint = func(string, string) string { return "" }
	t.Cleanup(func() { liveLedgerEndpoint = prevEndpoint })

	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	s := registry.NewState(name, "0.6.4")
	s.ComposeProject = "canton-" + name
	s.DataDir = t.TempDir()
	s.ProjectDir = t.TempDir()
	s.Status = registry.StatusRunning
	if err := registry.Write(s); err != nil {
		t.Fatalf("seed: %v", err)
	}
}

// TestTokens_CreateThenListAndDetail walks the read+write path end-
// to-end: POST create → GET list contains the new ref → GET
// /{symbol} returns the same body. Pins the cross-handler contract.
func TestTokens_CreateThenListAndDetail(t *testing.T) {
	seedForTokens(t, "demo")
	srv := tokensSrv(t)

	body := strings.NewReader(`{
	  "name": "Retail Token",
	  "symbol": "RTK",
	  "decimals": 6,
	  "initial_supply": "1000000",
	  "issuer": "alice::abc"
	}`)
	resp, err := http.Post(srv.URL+"/api/tokens?instance=demo", "application/json", body)
	if err != nil {
		t.Fatalf("POST create: %v", err)
	}
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST status = %d, want 201", resp.StatusCode)
	}
	_ = resp.Body.Close()

	// GET list
	resp, err = http.Get(srv.URL + "/api/tokens?instance=demo")
	if err != nil {
		t.Fatalf("GET list: %v", err)
	}
	var list struct {
		SchemaVersion int                 `json:"schema_version"`
		Tokens        []registry.TokenRef `json:"tokens"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	_ = resp.Body.Close()
	if len(list.Tokens) != 1 || list.Tokens[0].Symbol != "RTK" {
		t.Errorf("list tokens drift: %+v", list)
	}

	// GET detail
	resp, err = http.Get(srv.URL + "/api/tokens/RTK?instance=demo")
	if err != nil {
		t.Fatalf("GET detail: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("detail status = %d, want 200", resp.StatusCode)
	}
}

// TestTokens_HoldingsRegistryFallbackTagged covers the UI surface:
// with no captured participant ledger port (instance down / pre-port-
// capture), GET /holdings returns the registry pseudo-balance and tags
// both the response and every row with source="registry" so the
// frontend can render the "not on-ledger" disclaimer instead of
// presenting fabricated rows as real holdings.
func TestTokens_HoldingsRegistryFallbackTagged(t *testing.T) {
	seedForTokens(t, "demo") // seedForTokens records NO participant_ledger_* port
	srv := tokensSrv(t)

	create := `{"name":"Retail Token","symbol":"RTK","decimals":6,"initial_supply":"1000000","issuer":"alice::abc"}`
	cr, err := http.Post(srv.URL+"/api/tokens?instance=demo", "application/json", strings.NewReader(create))
	if err != nil {
		t.Fatalf("POST create: %v", err)
	}
	_ = cr.Body.Close()

	resp, err := http.Get(srv.URL + "/api/tokens/RTK/holdings?instance=demo")
	if err != nil {
		t.Fatalf("GET holdings: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("holdings status = %d, want 200", resp.StatusCode)
	}
	var got struct {
		SchemaVersion int    `json:"schema_version"`
		Source        string `json:"source"`
		Holdings      []struct {
			Party  string `json:"party"`
			Amount string `json:"amount"`
			Source string `json:"source"`
		} `json:"holdings"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatalf("decode holdings: %v", err)
	}
	_ = resp.Body.Close()
	if got.Source != "registry" {
		t.Errorf("response source = %q, want %q", got.Source, "registry")
	}
	if len(got.Holdings) != 1 {
		t.Fatalf("holdings = %d, want 1", len(got.Holdings))
	}
	if got.Holdings[0].Source != "registry" {
		t.Errorf("row source = %q, want %q", got.Holdings[0].Source, "registry")
	}
	// The issuer pseudo-balance carries the full initial supply.
	if got.Holdings[0].Party != "alice::abc" || got.Holdings[0].Amount != "1000000" {
		t.Errorf("issuer pseudo-balance drifted: %+v", got.Holdings[0])
	}
}

// A stopped instance still retains its allocated participant ports. Those
// ports must not be mistaken for a live ledger: the UI should receive the
// same registry pseudo-balance fallback as an instance with no captured port.
func TestTokens_HoldingsStoppedRecordedPortFallsBack(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	s := registry.NewState("demo", "0.6.12")
	s.Status = registry.StatusStopped
	s.Ports["participant_ledger_app-user"] = 42002
	s.Tokens = map[string]registry.TokenRef{
		"RTK": {
			Name:          "Retail Token",
			Symbol:        "RTK",
			InitialSupply: "1000000",
			IssuerParty:   "alice::abc",
			InstrumentID:  "RTK",
			Status:        "on-ledger",
		},
	}
	if err := registry.Write(s); err != nil {
		t.Fatalf("seed registry: %v", err)
	}

	srv := tokensSrv(t)
	resp, err := http.Get(srv.URL + "/api/tokens/RTK/holdings?instance=demo")
	if err != nil {
		t.Fatalf("GET holdings: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("holdings status = %d, want 200: %s", resp.StatusCode, body)
	}
	var got struct {
		Source   string `json:"source"`
		Holdings []struct {
			Amount string `json:"amount"`
		} `json:"holdings"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatalf("decode holdings: %v", err)
	}
	if got.Source != "registry" || len(got.Holdings) != 1 || got.Holdings[0].Amount != "1000000" {
		t.Fatalf("stopped-instance fallback drifted: %+v", got)
	}
}

// TestTokens_ResponsesEchoEndpointAndRole pins the endpoint contract on
// the Web UI JSON: the tokens list and holdings payloads carry the
// resolved participant endpoint + act-as role so a surface can show
// which participant a read dialed. Covers both the offline fallback
// (empty endpoint, default role) and the live-endpoint case.
func TestTokens_ResponsesEchoEndpointAndRole(t *testing.T) {
	type meta struct {
		Endpoint string `json:"endpoint"`
		Role     string `json:"role"`
	}
	getMeta := func(t *testing.T, url string) meta {
		t.Helper()
		resp, err := http.Get(url)
		if err != nil {
			t.Fatalf("GET %s: %v", url, err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s status = %d, want 200", url, resp.StatusCode)
		}
		var m meta
		if err := json.NewDecoder(resp.Body).Decode(&m); err != nil {
			t.Fatalf("decode %s: %v", url, err)
		}
		return m
	}

	t.Run("offline fallback echoes default role and empty endpoint", func(t *testing.T) {
		seedForTokens(t, "demo") // pins liveLedgerEndpoint → ""
		create := `{"name":"Retail Token","symbol":"RTK","decimals":6,"initial_supply":"1000000","issuer":"alice::abc"}`
		cr, err := http.Post(tokensSrvURL(t)+"/api/tokens?instance=demo", "application/json", strings.NewReader(create))
		if err != nil {
			t.Fatalf("POST create: %v", err)
		}
		_ = cr.Body.Close()
		srv := tokensSrv(t)

		list := getMeta(t, srv.URL+"/api/tokens?instance=demo")
		if list.Endpoint != "" || list.Role != token.DefaultRole {
			t.Errorf("list meta = %+v, want empty endpoint + role %q", list, token.DefaultRole)
		}
		hold := getMeta(t, srv.URL+"/api/tokens/RTK/holdings?instance=demo")
		if hold.Endpoint != "" || hold.Role != token.DefaultRole {
			t.Errorf("holdings meta = %+v, want empty endpoint + role %q", hold, token.DefaultRole)
		}
	})

	t.Run("live endpoint and explicit role are echoed back", func(t *testing.T) {
		t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
		s := registry.NewState("demo", "0.6.4")
		s.Status = registry.StatusRunning
		if err := registry.Write(s); err != nil {
			t.Fatalf("seed: %v", err)
		}
		prev := liveLedgerEndpoint
		liveLedgerEndpoint = func(_, role string) string { return "localhost:6001" }
		t.Cleanup(func() { liveLedgerEndpoint = prev })
		srv := tokensSrv(t)

		list := getMeta(t, srv.URL+"/api/tokens?instance=demo&role=app-user")
		if list.Endpoint != "localhost:6001" || list.Role != "app-user" {
			t.Errorf("list meta = %+v, want localhost:6001 + app-user", list)
		}
	})
}

// tokensSrvURL is tokensSrv but returns just the base URL, for a POST
// that shares a request with a later GET against a fresh server.
func tokensSrvURL(t *testing.T) string {
	t.Helper()
	return tokensSrv(t).URL
}

// TestTokens_CreateDuplicateIsConflict pins the symbol-collision
// mapping: ErrSymbolInUse → 409. The frontend uses this code to
// surface a focused "pick a different symbol" message.
func TestTokens_CreateDuplicateIsConflict(t *testing.T) {
	seedForTokens(t, "demo")
	srv := tokensSrv(t)
	body := `{"name":"x","symbol":"RTK","decimals":6,"initial_supply":"1","issuer":"alice::abc"}`
	resp, _ := http.Post(srv.URL+"/api/tokens?instance=demo", "application/json", strings.NewReader(body))
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("setup create status = %d, want 201", resp.StatusCode)
	}
	_ = resp.Body.Close()

	resp, err := http.Post(srv.URL+"/api/tokens?instance=demo", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("POST dup: %v", err)
	}
	if resp.StatusCode != http.StatusConflict {
		t.Errorf("dup status = %d, want 409", resp.StatusCode)
	}
}

// TestTokens_MintUnsupportedOnInstrument pins the 422 mapping for
// ErrUnsupportedOnInstrument. The Web UI uses this to render
// "this asset doesn't support mint via the V2 standard — use the
// asset's wallet UI" instead of a generic error.
func TestTokens_MintUnsupportedOnInstrument(t *testing.T) {
	seedForTokens(t, "demo")
	srv := tokensSrv(t)
	// Create offline first so the symbol resolves as a recorded (not
	// on-ledger) instrument.
	create := `{"name":"x","symbol":"RTK","decimals":6,"initial_supply":"1","issuer":"alice::abc"}`
	cr, _ := http.Post(srv.URL+"/api/tokens?instance=demo", "application/json", strings.NewReader(create))
	if cr.StatusCode != http.StatusCreated {
		t.Fatalf("setup create status = %d, want 201", cr.StatusCode)
	}
	_ = cr.Body.Close()

	// seedForTokens forces an empty endpoint. Override only for mint so
	// it reaches the instrument-capability check instead of the new
	// unresolved-endpoint 503 — a recorded RTK still yields
	// ErrUnsupportedOnInstrument when an endpoint is present.
	prev := liveLedgerEndpoint
	liveLedgerEndpoint = func(string, string) string { return "localhost:1" }
	t.Cleanup(func() { liveLedgerEndpoint = prev })

	mint := `{"to":"bob","amount":"5"}`
	resp, err := http.Post(srv.URL+"/api/tokens/RTK/mint?instance=demo", "application/json", strings.NewReader(mint))
	if err != nil {
		t.Fatalf("POST mint: %v", err)
	}
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("mint status = %d, want 422 (unsupported on instrument)", resp.StatusCode)
	}
	out := new(bytes.Buffer)
	_, _ = out.ReadFrom(resp.Body)
	_ = resp.Body.Close()
	if !strings.Contains(out.String(), "UNSUPPORTED_ON_INSTRUMENT") {
		t.Errorf("body should carry UNSUPPORTED_ON_INSTRUMENT code; got %s", out.String())
	}
}

// TestTokens_MissingInstanceIs400 covers the shared
// instanceFromQuery guard.
func TestTokens_MissingInstanceIs400(t *testing.T) {
	srv := tokensSrv(t)
	resp, err := http.Get(srv.URL + "/api/tokens")
	if err != nil {
		t.Fatalf("GET no instance: %v", err)
	}
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", resp.StatusCode)
	}
}

// TestMapTokenError_DefaultIs400WithCause pins main's policy: a
// non-gRPC orchestration error is user-actionable (bad amount,
// unknown party, malformed instrument id), so it surfaces as 400
// with the cause string — `httpjson.WriteError`'s 5xx-only redaction would
// hide context the user needs. gRPC paths (Unavailable, Internal,
// InvalidArgument) are exercised in their dedicated mint tests
// where sanitize400 masks party-id fingerprints on the 400 branch.
func TestMapTokenError_DefaultIs400WithCause(t *testing.T) {
	cause := errors.New("amount must be a non-negative decimal")
	rec := httptest.NewRecorder()
	mapTokenError(rec, cause, "mint")

	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), httpjson.ErrCodeInvalidRequest) {
		t.Errorf("body should carry INVALID_REQUEST code; got %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "non-negative decimal") {
		t.Errorf("body should carry the cause string; got %s", rec.Body.String())
	}
}

// TestMapTokenError_InvalidArgumentSanitizesPartyID pins main's
// sanitize400: a gRPC InvalidArgument whose message embeds a fully-
// qualified party id has the fingerprint masked before reaching the
// client. The readable hint stays so the error remains actionable.
func TestMapTokenError_InvalidArgumentSanitizesPartyID(t *testing.T) {
	st := status.New(codes.InvalidArgument, "party alice::abc123def456 not authorized")
	rec := httptest.NewRecorder()
	mapTokenError(rec, st.Err(), "mint")

	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, "abc123def456") {
		t.Errorf("body leaks party-id fingerprint: %s", body)
	}
	if !strings.Contains(body, "alice::") {
		t.Errorf("body should keep readable hint: %s", body)
	}
}

// TestMapTokenError_NeedsV2Maps412 pins that the V2-needed sentinel
// still produces the dedicated remediation code even after A1's
// default-branch tightening.
func TestMapTokenError_NeedsV2Maps412(t *testing.T) {
	rec := httptest.NewRecorder()
	mapTokenError(rec, token.ErrNeedsV2LocalNet, "balance")
	if rec.Code != http.StatusPreconditionFailed {
		t.Errorf("status = %d, want 412", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "NEEDS_V2_LOCALNET") {
		t.Errorf("body should carry NEEDS_V2_LOCALNET code; got %s", rec.Body.String())
	}
}

// TestHandleTokensCreate_WiresEndpointAndRole pins fix 87.2: the UI's
// POST /api/tokens must thread Endpoint+Role through to RunCreate
// the same way the CLI does (the CLI gets them from flags; the UI
// derives them from the request role + instance port registry).
// Without this the create-on-ledger code path is silently CLI-only.
func TestHandleTokensCreate_WiresEndpointAndRole(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DPM_REGISTRY_DIR", dir)
	t.Setenv("XDG_DATA_HOME", dir)
	const inst = "wire-create"
	st := &registry.State{
		SchemaVersion: 1,
		Name:          inst,
		Status:        registry.StatusRunning,
		Ports:         map[string]int{"participant_ledger_app-provider": 13902},
	}
	if err := registry.Write(st); err != nil {
		t.Fatalf("registry.Write: %v", err)
	}

	var captured token.CreateOptions
	prev := runTokenCreate
	runTokenCreate = func(opts token.CreateOptions) (*token.CreateResult, error) {
		captured = opts
		return &token.CreateResult{TokenRef: registry.TokenRef{Symbol: opts.Symbol}}, nil
	}
	defer func() { runTokenCreate = prev }()

	srv := tokensSrv(t)
	body := bytes.NewBufferString(`{"name":"Test","symbol":"TST","decimals":2,"initial_supply":"0","issuer":"alice"}`)
	resp, err := http.Post(srv.URL+"/api/tokens?instance="+inst, "application/json", body)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("status = %d, want 201", resp.StatusCode)
	}
	if captured.Endpoint == "" {
		t.Errorf("Endpoint not wired through (instance has captured port); got empty")
	}
	if captured.Role == "" {
		t.Errorf("Role not wired through; got empty")
	}
}

// TestMapTokenError_RegistryAPIError pins that an off-ledger token-registry
// 4xx is forwarded to the client with the upstream status (not flattened
// to 500) and the upstream error code (not the raw 4 KiB body).
func TestMapTokenError_RegistryAPIError(t *testing.T) {
	apiErr := &regclient.APIError{
		Method:     "POST",
		Path:       "/transfer-factory",
		StatusCode: http.StatusUnprocessableEntity,
		Body:       `{"code":"INSUFFICIENT_FUNDS","message":"holder alice::abc123 short by 5 amulet"}`,
	}
	rec := httptest.NewRecorder()
	mapTokenError(rec, apiErr, "transfer")

	if rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("status = %d, want 422 (registry status preserved)", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "INSUFFICIENT_FUNDS") {
		t.Errorf("body should carry registry error code; got %s", body)
	}
	if strings.Contains(body, "abc123") {
		t.Errorf("body must not leak full registry body (party-id fingerprint): %s", body)
	}
}

// TestExtractEmittedID pins the parser that surfaces the created
// TransferInstruction id from RunTransfer's emitted events so the UI can
// drive the receiver-side Accept (without it the two-step flow is
// unusable). It must find the id buried among other emit lines, and
// return "" when no instruction was created (Direct/self transfer).
func TestExtractEmittedID(t *testing.T) {
	const id = "00abc-instruction::1220ff"
	cases := []struct {
		name    string
		emitted string
		want    string
	}{
		{
			name: "buried among other events",
			emitted: `transfer: selected {"amount":"7","input_count":1}
transfer: factory {"factory_id":"00f","transfer_kind":"Offer"}
transfer complete: {"transfer_instruction_id":"` + id + `"}
`,
			want: id,
		},
		{
			name:    "single completion line",
			emitted: `transfer complete: {"transfer_instruction_id":"` + id + `"}` + "\n",
			want:    id,
		},
		{
			name: "no instruction created (settled, empty id)",
			emitted: `transfer: selected {"amount":"7"}
transfer complete: {"transfer_instruction_id":""}
`,
			want: "",
		},
		{name: "empty input", emitted: "", want: ""},
		{name: "no json", emitted: "transfer: done\n", want: ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := extractEmittedID(c.emitted); got != c.want {
				t.Errorf("extractEmittedID = %q, want %q", got, c.want)
			}
		})
	}
}

// TestHandleTokenAccept_ThreadsParty pins the parity fix: the accept
// handler must forward ?party= to RunAccept so the receiver is targeted
// on a multi-party participant (the CLI's `transfer accept --party`
// equivalent). Without it the accept misfires to the JWT's first party.
func TestHandleTokenAccept_ThreadsParty(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DPM_REGISTRY_DIR", dir)
	t.Setenv("XDG_DATA_HOME", dir)
	const inst = "wire-accept"
	st := &registry.State{SchemaVersion: 1, Name: inst, Ports: map[string]int{"participant_ledger_app-user": 13902}}
	if err := registry.Write(st); err != nil {
		t.Fatalf("registry.Write: %v", err)
	}

	var captured token.AcceptOptions
	prev := runTokenAccept
	runTokenAccept = func(_ context.Context, opts token.AcceptOptions) error {
		captured = opts
		return nil
	}
	defer func() { runTokenAccept = prev }()

	srv := tokensSrv(t)
	resp, err := http.Post(srv.URL+"/api/tokens/transfers/00abc/accept?instance="+inst+"&party=bob%3A%3A1220", "application/json", nil)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", resp.StatusCode)
	}
	if captured.Party != "bob::1220" {
		t.Errorf("party not threaded: got %q, want bob::1220", captured.Party)
	}
	if captured.TransferInstructionID != "00abc" {
		t.Errorf("instruction id not threaded: got %q", captured.TransferInstructionID)
	}
}

// TestHandleTokenTransfer_ReturnsInstructionID pins that the transfer
// handler surfaces the created TransferInstruction id (so the UI can
// drive Accept) and reports settled=AutoAccept.
func TestHandleTokenTransfer_ReturnsInstructionID(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DPM_REGISTRY_DIR", dir)
	t.Setenv("XDG_DATA_HOME", dir)
	const inst = "wire-transfer"
	st := &registry.State{SchemaVersion: 1, Name: inst, Ports: map[string]int{"participant_ledger_app-user": 13902}}
	if err := registry.Write(st); err != nil {
		t.Fatalf("registry.Write: %v", err)
	}

	var capturedAuto bool
	prev := runTokenTransfer
	runTokenTransfer = func(_ context.Context, out io.Writer, opts token.TransferOptions) error {
		capturedAuto = opts.AutoAccept
		// Emit the same "transfer complete" event RunTransfer would, so the
		// handler's extractEmittedID surfaces the id.
		_, _ = io.WriteString(out, `transfer complete: {"transfer_instruction_id":"00inst-xyz"}`+"\n")
		return nil
	}
	defer func() { runTokenTransfer = prev }()

	srv := tokensSrv(t)
	for _, tc := range []struct {
		name    string
		auto    bool
		settled bool
	}{
		{"offer (no auto-accept)", false, false},
		{"auto-accept", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := bytes.NewBufferString(`{"from":"alice","to":"bob","amount":"5","auto_accept":` + boolStr(tc.auto) + `}`)
			resp, err := http.Post(srv.URL+"/api/tokens/Amulet/transfer?instance="+inst, "application/json", body)
			if err != nil {
				t.Fatalf("POST: %v", err)
			}
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", resp.StatusCode)
			}
			var got struct {
				TransferInstructionID string `json:"transfer_instruction_id"`
				Settled               bool   `json:"settled"`
			}
			if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if got.TransferInstructionID != "00inst-xyz" {
				t.Errorf("instruction id = %q, want 00inst-xyz", got.TransferInstructionID)
			}
			if got.Settled != tc.settled {
				t.Errorf("settled = %v, want %v", got.Settled, tc.settled)
			}
			if capturedAuto != tc.auto {
				t.Errorf("auto_accept not wired: got %v, want %v", capturedAuto, tc.auto)
			}
		})
	}
}

func TestHandleTokenTransferPlan_InvalidAmountReturnsStructuredError(t *testing.T) {
	prevEndpoint := liveLedgerEndpoint
	liveLedgerEndpoint = func(string, string) string {
		panic("invalid preview must not resolve an endpoint")
	}
	t.Cleanup(func() { liveLedgerEndpoint = prevEndpoint })

	srv := tokensSrv(t)
	body := bytes.NewBufferString(`{"from":"alice::fingerprint","to":"bob::fingerprint","amount":"not a number"}`)
	resp, err := http.Post(srv.URL+"/api/tokens/TOK/transfer?instance=demo&plan=1", "application/json", body)
	if err != nil {
		t.Fatalf("POST transfer plan: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
	var got struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.Code != httpjson.ErrCodeInvalidRequest {
		t.Errorf("code = %q, want %q", got.Code, httpjson.ErrCodeInvalidRequest)
	}
	if !strings.Contains(got.Error, "not a valid decimal") {
		t.Errorf("error = %q, want decimal validation error", got.Error)
	}
}

func TestHandleTokenTransferPlan_ValidInputWithoutEndpointReturns503(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DPM_REGISTRY_DIR", dir)
	t.Setenv("XDG_DATA_HOME", dir)

	srv := tokensSrv(t)
	body := bytes.NewBufferString(`{"from":"alice::fingerprint","to":"bob::fingerprint","amount":"1"}`)
	resp, err := http.Post(srv.URL+"/api/tokens/TOK/transfer?instance=demo&plan=1", "application/json", body)
	if err != nil {
		t.Fatalf("POST transfer plan: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", resp.StatusCode)
	}
	var got struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.Code != "PARTICIPANT_PORT_NOT_RECORDED" {
		t.Errorf("code = %q, want PARTICIPANT_PORT_NOT_RECORDED", got.Code)
	}
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}
