package token

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func TestTokens_DemoProvisionsLiveToken(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CANTON_DEVKIT_REGISTRY", dir)
	const inst = "demo-wire"
	st := &registry.State{
		SchemaVersion: 1,
		Name:          inst,
		Status:        registry.StatusPartial,
		Ports:         map[string]int{"participant_ledger_app-provider": 13902},
	}
	if err := registry.Write(st); err != nil {
		t.Fatalf("registry.Write: %v", err)
	}

	stubDemoV2Capable(t, true)
	var captured CreateOptions
	stubDemoSeams(t,
		func(_ context.Context, o PartyOptions) (*registry.PartyRef, error) {
			return &registry.PartyRef{Alias: o.Alias, PartyID: o.Alias + "::pid"}, nil
		},
		func(_ io.Writer, o CreateOptions) (*CreateResult, error) {
			captured = o
			return &CreateResult{TokenRef: registry.TokenRef{Symbol: o.Symbol}}, nil
		},
		func(context.Context, io.Writer, MintOptions) error { return nil },
		nil,
	)
	deps := registryDeps()
	deps.LiveState = func(_ context.Context, name string) (*registry.State, error) {
		s, err := registry.Read(name)
		if err != nil {
			return nil, err
		}
		s.Status = registry.StatusRunning
		return s, nil
	}
	mux := http.NewServeMux()
	Mount(mux, deps)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	resp, err := http.Post(srv.URL+"/api/tokens/demo?instance="+inst, "application/json",
		bytes.NewBufferString(`{"symbol":"DEMO"}`))
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("status = %d, want 201", resp.StatusCode)
	}
	if captured.Instance != inst {
		t.Errorf("opts not threaded through: %+v", captured)
	}
	if captured.Endpoint != "localhost:13902" {
		t.Errorf("endpoint not resolved from the captured participant port")
	}
	var out DemoResult
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.Token.Symbol != "DEMO" || out.Holder == nil || !out.Seeded {
		t.Errorf("result body wrong: %+v", out)
	}
}

func TestTokens_DemoNeedsV2Is412(t *testing.T) {
	seedForTokens(t, "demo")
	srv := tokensSrv(t)
	resp, err := http.Post(srv.URL+"/api/tokens/demo?instance=demo", "application/json",
		strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusPreconditionFailed {
		t.Fatalf("status = %d, want 412", resp.StatusCode)
	}
	body := new(bytes.Buffer)
	_, _ = body.ReadFrom(resp.Body)
	if !strings.Contains(body.String(), "NEEDS_V2_LOCALNET") {
		t.Errorf("body should carry NEEDS_V2_LOCALNET code; got %s", body.String())
	}
}
