package token

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
)

func TestTokenIdentity_ListsRolesAndEchoesCurrent(t *testing.T) {
	seedForTokens(t, "demo")
	srv := tokensSrv(t)

	cases := []struct {
		name        string
		query       string
		wantCurrent string
	}{
		{"default role", "", "app-provider"},
		{"explicit app-user", "&role=app-user", "app-user"},
		{"explicit app-provider", "&role=app-provider", "app-provider"},
		{"explicit sv", "&role=sv", "sv"},
		{"validator param", "&validator=sv", "sv"},
		{"agreeing params", "&validator=app-user&role=app-user", "app-user"},
	}
	wantRoles := Identities("demo")
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := http.Get(srv.URL + "/api/tokens/identity?instance=demo" + tc.query)
			if err != nil {
				t.Fatalf("GET identity: %v", err)
			}
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", resp.StatusCode)
			}
			var got struct {
				SchemaVersion  int      `json:"schema_version"`
				Instance       string   `json:"instance"`
				AvailableRoles []string `json:"available_roles"`
				CurrentRole    string   `json:"current_role"`
			}
			if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
				t.Fatalf("decode: %v", err)
			}
			_ = resp.Body.Close()

			if got.SchemaVersion == 0 {
				t.Errorf("schema_version not set")
			}
			if got.Instance != "demo" {
				t.Errorf("instance = %q, want demo", got.Instance)
			}
			if got.CurrentRole != tc.wantCurrent {
				t.Errorf("current_role = %q, want %q", got.CurrentRole, tc.wantCurrent)
			}
			if len(got.AvailableRoles) != len(wantRoles) {
				t.Fatalf("available_roles = %v, want %v", got.AvailableRoles, wantRoles)
			}
			for i, r := range wantRoles {
				if got.AvailableRoles[i] != r {
					t.Errorf("available_roles[%d] = %q, want %q (order matters)", i, got.AvailableRoles[i], r)
				}
			}
			if got.AvailableRoles[0] != "app-provider" {
				t.Errorf("available_roles must lead with app-provider; got %q", got.AvailableRoles[0])
			}
		})
	}
}

func TestTokenIdentity_MissingInstanceIs400(t *testing.T) {
	srv := tokensSrv(t)
	resp, err := http.Get(srv.URL + "/api/tokens/identity")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", resp.StatusCode)
	}
	_ = resp.Body.Close()
}

func TestTokenReadPaths_ThreadRole(t *testing.T) {
	seedForTokens(t, "demo")
	setLedgerPort(t, "demo", DefaultRole, 3901)
	setLedgerPort(t, "demo", "app-user", 2901)

	var dialed LedgerConn
	prev := dialLedgerFn
	dialLedgerFn = func(_ context.Context, conn LedgerConn) (LedgerClient, func(), error) {
		dialed = conn
		return nil, func() {}, errors.New("dial intercepted")
	}
	t.Cleanup(func() { dialLedgerFn = prev })

	srv := tokensSrv(t)
	for _, path := range []string{
		"/api/tokens",
		"/api/tokens/matrix",
		"/api/tokens/RTK/summary",
		"/api/tokens/RTK/activity",
	} {
		dialed = LedgerConn{}
		resp, err := http.Get(srv.URL + path + "?instance=demo&role=app-user")
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		_ = resp.Body.Close()
		if dialed.Role != "app-user" || dialed.Endpoint != "localhost:2901" {
			t.Errorf("%s dialed %s as %s, want app-user on localhost:2901", path, dialed.Endpoint, dialed.Role)
		}
	}
}
