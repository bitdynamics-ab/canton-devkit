package token

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/spf13/cobra"
)

func seedStalePartial(t *testing.T) {
	t.Helper()
	seedForTokens(t, "demo")
	s, err := registry.Read("demo")
	if err != nil {
		t.Fatal(err)
	}
	s.Status = registry.StatusPartial
	s.Ports["participant_ledger_"+DefaultRole] = 1
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
}

func recoveredDeps() Deps {
	return liveDeps(func(name string) (*registry.State, error) {
		s, err := registry.Read(name)
		if err == nil {
			s.Status = registry.StatusRunning
		}
		return s, err
	})
}

func dockerDownDeps() Deps {
	return liveDeps(func(string) (*registry.State, error) { return nil, errors.New("docker unavailable") })
}

var tokenWrites = []struct{ name, path, body string }{
	{"create", "/api/tokens", `{"name":"x","symbol":"RTK","decimals":6,"initial_supply":"1","issuer":"alice::1220"}`},
	{"demo", "/api/tokens/demo", `{}`},
	{"mint", "/api/tokens/RTK/mint", `{"to":"bob::1220","amount":"5"}`},
	{"transfer", "/api/tokens/RTK/transfer", `{"from":"alice::1220","to":"bob::1220","amount":"5"}`},
	{"transfer plan", "/api/tokens/RTK/transfer?plan=1", `{"from":"alice::1220","to":"bob::1220","amount":"5"}`},
	{"accept", "/api/tokens/transfers/cid/accept", ``},
	{"burn", "/api/tokens/RTK/burn", `{"from":"alice::1220","amount":"5"}`},
	{"faucet", "/api/tokens/RTK/faucet", `{"to":"bob::1220","amount":"5"}`},
	{"allocate", "/api/tokens/RTK/allocate", `{"from":"alice::1220","to":"bob::1220","amount":"5"}`},
	{"withdraw", "/api/tokens/allocations/cid/withdraw", ``},
	{"cancel", "/api/tokens/allocations/cid/cancel", ``},
	{"party new", "/api/parties", `{"alias":"carol"}`},
}

func postToken(t *testing.T, base, path, body string) (int, string, string) {
	t.Helper()
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	resp, err := http.Post(base+path+sep+"instance=demo", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var got struct{ Code, Error string }
	_ = json.NewDecoder(resp.Body).Decode(&got)
	return resp.StatusCode, got.Code, got.Error
}

func TestTokenWritesIgnoreStaleSavedStatus(t *testing.T) {
	for _, tc := range tokenWrites {
		t.Run(tc.name, func(t *testing.T) {
			seedStalePartial(t)
			status, code, msg := postToken(t, tokensSrvWith(t, recoveredDeps()).URL, tc.path, tc.body)
			if code == "NEEDS_V2_LOCALNET" || code == "PARTICIPANT_PORT_NOT_RECORDED" || strings.Contains(msg, ErrLiveCheckFailed.Error()) {
				t.Fatalf("refused a running instance: HTTP %d %s %s", status, code, msg)
			}
			if tc.name == "create" && status == http.StatusCreated {
				t.Fatal("recorded the token locally instead of creating it on the running ledger")
			}
		})
	}
}

func TestTokenWritesStopWhenDockerCannotBeChecked(t *testing.T) {
	for _, tc := range tokenWrites {
		t.Run(tc.name, func(t *testing.T) {
			seedStalePartial(t)
			status, _, msg := postToken(t, tokensSrvWith(t, dockerDownDeps()).URL, tc.path, tc.body)
			if status != http.StatusServiceUnavailable || msg != ErrLiveCheckFailed.Error() {
				t.Fatalf("HTTP %d %q, want 503 %q", status, msg, ErrLiveCheckFailed)
			}
			s, err := registry.Read("demo")
			if err != nil || len(s.Tokens) != 0 || len(s.Parties) != 0 {
				t.Fatalf("state changed: tokens=%v parties=%v err=%v", s.Tokens, s.Parties, err)
			}
		})
	}
}

func TestTokenCommandsCheckDocker(t *testing.T) {
	for _, tc := range []struct {
		name  string
		build func(Deps) *cobra.Command
		args  []string
	}{
		{"create", buildCreate, []string{"--non-interactive", "--name", "x", "--symbol", "RTK", "--initial-supply", "1", "--issuer", "alice::1220"}},
		{"demo", buildDemo, nil},
		{"mint", buildMint, []string{"--instrument", "RTK", "--to", "bob::1220", "--amount", "5"}},
		{"transfer", buildTransfer, []string{"--instrument", "RTK", "--from", "alice::1220", "--to", "bob::1220", "--amount", "5"}},
		{"accept", buildTransferAccept, []string{"--id", "cid"}},
		{"burn", buildBurn, []string{"--yes", "--instrument", "RTK", "--from", "alice::1220", "--amount", "5"}},
		{"faucet", buildFaucet, []string{"bob::1220", "5", "--instrument", "RTK"}},
		{"allocate", buildAllocate, []string{"--instrument", "RTK", "--from", "alice::1220", "--to", "bob::1220", "--amount", "5"}},
		{"allocations", buildAllocations, nil},
		{"transfers", buildTransfers, nil},
		{"balances", buildBalances, nil},
		{"party new", buildPartyNew, []string{"carol"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := func(deps Deps) (string, error) {
				seedStalePartial(t)
				cmd := tc.build(deps)
				var out bytes.Buffer
				cmd.SetOut(&out)
				cmd.SetErr(&out)
				cmd.SetArgs(append(tc.args, "--instance", "demo"))
				err := cmd.Execute()
				return out.String(), err
			}
			if _, err := run(dockerDownDeps()); !errors.Is(err, ErrLiveCheckFailed) {
				t.Errorf("docker down: err = %v, want ErrLiveCheckFailed", err)
			}
			out, err := run(recoveredDeps())
			if err == nil || errors.Is(err, ErrNeedsV2LocalNet) || strings.Contains(out, "no captured ledger port") {
				t.Errorf("running instance: want an attempt to reach its ledger, got err=%v\n%s", err, out)
			}
		})
	}
}

func TestTokenListsFallBackToRecordedDataWithWarning(t *testing.T) {
	for name, build := range map[string]func(Deps) *cobra.Command{"ls": buildList, "balance": buildBalance, "party ls": buildPartyList} {
		t.Run(name, func(t *testing.T) {
			seedStalePartial(t)
			cmd := build(dockerDownDeps())
			var out, errw bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&errw)
			cmd.SetArgs([]string{"--instance", "demo"})
			if err := cmd.Execute(); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(errw.String(), "docker unavailable") || !strings.Contains(errw.String(), "recorded") {
				t.Errorf("stderr = %q, want the reason and that the data is recorded", errw.String())
			}
		})
	}
}

func TestEndpointsCheckDockerOncePerCommand(t *testing.T) {
	seedStalePartial(t)
	calls := 0
	recovered := recoveredDeps()
	deps := liveDeps(func(name string) (*registry.State, error) {
		calls++
		return recovered.LiveState(context.Background(), name)
	})
	endpoints := deps.endpoints(context.Background(), "demo")
	for _, role := range []string{"", DefaultRole, "app-user", "sv"} {
		if _, err := endpoints.find(role); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Errorf("checked Docker %d times, want 1", calls)
	}
}
