package token

import (
	"encoding/json"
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
		{"participant param", "&participant=sv", "sv"},
		{"agreeing params", "&participant=app-user&role=app-user", "app-user"},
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

	var gotRole string
	prev := liveLedgerEndpoint
	liveLedgerEndpoint = func(_, role string) string {
		gotRole = role
		return ""
	}
	t.Cleanup(func() { liveLedgerEndpoint = prev })

	srv := tokensSrv(t)

	paths := []string{
		"/api/tokens?instance=demo&role=app-provider",
		"/api/tokens/matrix?instance=demo&role=app-provider",
		"/api/tokens/RTK/summary?instance=demo&role=app-provider",
		"/api/tokens/RTK/activity?instance=demo&role=app-provider",
	}
	for _, p := range paths {
		gotRole = ""
		resp, err := http.Get(srv.URL + p)
		if err != nil {
			t.Fatalf("GET %s: %v", p, err)
		}
		_ = resp.Body.Close()
		if gotRole != "app-provider" {
			t.Errorf("%s: role threaded to endpoint resolver = %q, want app-provider", p, gotRole)
		}
	}
}
