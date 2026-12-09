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

func tokensSrv(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	Mount(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func seedForTokens(t *testing.T, name string) {
	t.Helper()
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

	resp, err = http.Get(srv.URL + "/api/tokens/RTK?instance=demo")
	if err != nil {
		t.Fatalf("GET detail: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("detail status = %d, want 200", resp.StatusCode)
	}
}

func TestTokens_HoldingsRegistryFallbackTagged(t *testing.T) {
	seedForTokens(t, "demo")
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
	if got.Holdings[0].Party != "alice::abc" || got.Holdings[0].Amount != "1000000" {
		t.Errorf("issuer pseudo-balance drifted: %+v", got.Holdings[0])
	}
}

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
		seedForTokens(t, "demo")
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

func tokensSrvURL(t *testing.T) string {
	t.Helper()
	return tokensSrv(t).URL
}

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

func TestTokens_MintUnsupportedOnInstrument(t *testing.T) {
	seedForTokens(t, "demo")
	srv := tokensSrv(t)
	create := `{"name":"x","symbol":"RTK","decimals":6,"initial_supply":"1","issuer":"alice::abc"}`
	cr, _ := http.Post(srv.URL+"/api/tokens?instance=demo", "application/json", strings.NewReader(create))
	if cr.StatusCode != http.StatusCreated {
		t.Fatalf("setup create status = %d, want 201", cr.StatusCode)
	}
	_ = cr.Body.Close()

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

func TestHandleTokensCreate_WiresEndpointAndRole(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CANTON_DEVKIT_REGISTRY", dir)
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

func TestHandleTokenAccept_ThreadsParty(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CANTON_DEVKIT_REGISTRY", dir)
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

func TestHandleTokenTransfer_ReturnsInstructionID(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CANTON_DEVKIT_REGISTRY", dir)
	const inst = "wire-transfer"
	st := &registry.State{SchemaVersion: 1, Name: inst, Ports: map[string]int{"participant_ledger_app-user": 13902}}
	if err := registry.Write(st); err != nil {
		t.Fatalf("registry.Write: %v", err)
	}

	var capturedAuto bool
	prev := runTokenTransfer
	runTokenTransfer = func(_ context.Context, out io.Writer, opts token.TransferOptions) error {
		capturedAuto = opts.AutoAccept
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
	t.Setenv("CANTON_DEVKIT_REGISTRY", dir)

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

func TestSanitize400_MasksPartyFingerprint(t *testing.T) {
	cases := []struct{ in, wantContains, wantNotContains string }{
		{"party alice::1220abcdef0123456789 not found", "alice::…", "1220abcdef0123456789"},
		{"amount must be > 0", "amount must be > 0", ""},
	}
	for _, c := range cases {
		got := sanitize400(c.in)
		if c.wantContains != "" && !contains(got, c.wantContains) {
			t.Errorf("sanitize400(%q) = %q, want it to contain %q", c.in, got, c.wantContains)
		}
		if c.wantNotContains != "" && contains(got, c.wantNotContains) {
			t.Errorf("sanitize400(%q) = %q, leaked %q", c.in, got, c.wantNotContains)
		}
	}
}

func contains(h, n string) bool {
	for i := 0; i+len(n) <= len(h); i++ {
		if h[i:i+len(n)] == n {
			return true
		}
	}
	return false
}
