package topology

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/provision"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/splice"
	"github.com/bitdynamics-ab/canton-devkit/internal/topology/render"
)

const provisionLab = `version: 1
spliceVersion: %s
dedicatedSynchronizers:
  settlement: {}
validators:
  - name: alpha
    synchronizers:
      - name: settlement
    parties:
      - hint: issuer
        amulets: "1000"
    users:
      - id: issuer-app
        primaryParty: issuer
        rights: [CanReadAs]
        parties:
          - hint: treasury
            rights: [CanReadAs]
      - id: ops
        rights: [CanReadAsAnyParty, CanActAsAnyParty]
  - name: beta
    parties:
      - hint: alice
        amulets: "250.5"
      - hint: bob
        amulets: "100"
    users:
      - id: alice-wallet
        primaryParty: alice
packages:
  - project: gate-assets
`

const gateAssetsModule = `module Asset where

template Asset
  with
    issuer : Party
    owner : Party
    label : Text
  where
    signatory issuer
    observer owner
`

func gateProject(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("dpm"); err != nil {
		t.Fatal("the provisioning gate builds a Daml project: put dpm on PATH")
	}
	work := t.TempDir()
	dir := filepath.Join(work, "gate-assets")
	damlc := cmp.Or(os.Getenv("DEVKIT_E2E_TOPOLOGY_DAMLC"), "3.5.2")
	files := map[string]string{
		"daml.yaml":       "name: gate-assets\nsource: daml\nversion: 1.0.0\ndependencies:\n  - daml-prim\n  - daml-stdlib\ncomponents:\n  - damlc:" + damlc + "\n",
		"daml/Asset.daml": gateAssetsModule,
	}
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return work
}

func requireVetted(t *testing.T, st *registry.State, node, darPath string, want []string) {
	t.Helper()
	d, err := provision.OpenDAR(darPath)
	if err != nil {
		t.Fatal(err)
	}
	c := dialCaptured(t, st, node, st.Credentials[node].JWT)
	pid, err := participantID(c)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	connected, err := c.ConnectedSynchronizersAll(ctx)
	if err != nil {
		t.Fatal(err)
	}
	aliases := map[string]string{}
	for _, s := range connected {
		aliases[s.ID] = s.Alias
	}
	rows, err := c.ListVettedPackages(ctx, ledger.VettedPackagesFilter{PackageIDs: []string{d.Main}, ParticipantIDs: []string{pid}})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, row := range rows {
		if row.GetParticipantId() == pid && len(row.GetPackages()) > 0 {
			got = append(got, aliases[row.GetSynchronizerId()])
		}
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("%s vetted on %s's synchronizers %v, want %v", d.Name, node, got, want)
	}
}

func apiGet(t *testing.T, port int, path, token string, out any) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, "http://127.0.0.1:"+strconv.Itoa(port)+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: HTTP %d: %s", path, resp.StatusCode, raw)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		t.Fatalf("GET %s: %v: %s", path, err, raw)
	}
}

func provisionReport(t *testing.T, st *registry.State) provision.Report {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(st.DataDir, render.DirName, localnet.TopologyProvisionFile))
	if err != nil {
		t.Fatalf("provisioning report: %v", err)
	}
	var r provision.Report
	if err := json.Unmarshal(data, &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func reportActions(r provision.Report) map[string]provision.Action {
	out := map[string]provision.Action{}
	for _, ph := range r.Phases {
		for _, it := range ph.Items {
			out[fmt.Sprintf("%s %s/%s", it.Kind, it.Node, it.Subject)] = it.Action
		}
	}
	return out
}

func userRights(t *testing.T, st *registry.State, node, user string) []string {
	t.Helper()
	var out struct {
		Rights []struct {
			Kind map[string]struct {
				Value struct {
					Party string `json:"party"`
				} `json:"value"`
			} `json:"kind"`
		} `json:"rights"`
	}
	apiGet(t, st.Ports[registry.ParticipantPortKey(registry.PortJSON, node)], "/v2/users/"+user+"/rights", st.Credentials[node].JWT, &out)
	var rights []string
	for _, r := range out.Rights {
		for kind, v := range r.Kind {
			rights = append(rights, strings.TrimSuffix(kind+" "+strings.SplitN(v.Value.Party, "::", 2)[0], " "))
		}
	}
	slices.Sort(rights)
	return rights
}

func requireHosted(t *testing.T, st *registry.State, node, hint string, want []string) {
	t.Helper()
	c := dialCaptured(t, st, node, st.Credentials[node].JWT)
	pid, err := participantID(c)
	if err != nil {
		t.Fatal(err)
	}
	party := hint + "::" + strings.TrimPrefix(pid, "participant::")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	hosted, err := c.ConnectedSynchronizersFor(ctx, party)
	if err != nil {
		t.Fatalf("%s on %s: %v", party, node, err)
	}
	var aliases []string
	for _, s := range hosted {
		aliases = append(aliases, s.Alias)
	}
	slices.Sort(aliases)
	if !slices.Equal(aliases, want) {
		t.Fatalf("%s on %s hosted on %v, want %v", hint, node, aliases, want)
	}
}

func requireWallet(t *testing.T, st *registry.State, node, user, hint string) {
	t.Helper()
	port := st.Ports[registry.ParticipantPortKey(registry.PortValidatorAdmin, node)]
	if port == 0 {
		t.Fatalf("no captured validator API port for %s: %v", node, st.Ports)
	}
	var users struct {
		Usernames []string `json:"usernames"`
	}
	apiGet(t, port, "/api/validator/v0/admin/users", st.Credentials[node].JWT, &users)
	if !slices.Contains(users.Usernames, user) {
		t.Fatalf("%s wallet users %v lack %s", node, users.Usernames, user)
	}
	token, err := splice.SignToken(splice.CredentialInputs{User: user, Audience: render.Audience})
	if err != nil {
		t.Fatal(err)
	}
	var status struct {
		PartyID   string `json:"party_id"`
		Onboarded bool   `json:"user_onboarded"`
		Installed bool   `json:"user_wallet_installed"`
	}
	apiGet(t, port, "/api/validator/v0/wallet/user-status", token, &status)
	if !status.Onboarded || !status.Installed || !strings.HasPrefix(status.PartyID, hint+"::") {
		t.Fatalf("%s wallet status %+v", user, status)
	}
}

func requireBalance(t *testing.T, st *registry.State, node, user, want string) {
	t.Helper()
	token, err := splice.SignToken(splice.CredentialInputs{User: user, Audience: render.Audience})
	if err != nil {
		t.Fatal(err)
	}
	var b struct {
		Unlocked    string `json:"effective_unlocked_qty"`
		HoldingFees string `json:"total_holding_fees"`
	}
	apiGet(t, st.Ports[registry.ParticipantPortKey(registry.PortValidatorAdmin, node)], "/api/validator/v0/wallet/balance", token, &b)
	held, ok1 := new(big.Rat).SetString(b.Unlocked)
	fees, ok2 := new(big.Rat).SetString(b.HoldingFees)
	target, ok3 := new(big.Rat).SetString(want)
	if !ok1 || !ok2 || !ok3 {
		t.Fatalf("%s balance %+v", user, b)
	}
	if held.Add(held, fees).Cmp(target) < 0 {
		t.Fatalf("%s on %s holds %s, want at least %s", user, node, held.FloatString(10), want)
	}
}

func TestProvisionGates(t *testing.T) {
	requireTopologyE2E(t)
	for _, tag := range spliceTags() {
		t.Run(tag, func(t *testing.T) {
			name := "topo-prov" + strings.ReplaceAll(tag, ".", "")
			in := newInstance(t, name, tag)
			work := gateProject(t)
			opts := topologyUp(name, fmt.Sprintf(provisionLab, tag))
			opts.Topology.Dirs = []string{work}
			st := in.mustUp(opts)
			first := provisionReport(t, st)
			if first.FinishedAt == "" || first.Error != "" {
				t.Fatalf("report %+v", first)
			}
			for k, a := range reportActions(first) {
				want := provision.ActionCreated
				if strings.HasPrefix(k, "funding ") {
					want = provision.ActionUpdated
				}
				if a != want {
					t.Errorf("first up: %s %s, want %s", k, a, want)
				}
			}
			if a := reportActions(first)["wallet beta/bob"]; a != provision.ActionCreated {
				t.Errorf("bob's implicit wallet user: %q", a)
			}

			requireHosted(t, st, "alpha", "issuer", []string{"global", "settlement"})
			requireHosted(t, st, "alpha", "treasury", []string{"global", "settlement"})
			requireHosted(t, st, "beta", "alice", []string{"global"})
			if got := userRights(t, st, "alpha", "issuer-app"); !slices.Equal(got, []string{"CanActAs issuer", "CanReadAs issuer", "CanReadAs treasury"}) {
				t.Errorf("issuer-app rights %v", got)
			}
			if got := userRights(t, st, "alpha", "ops"); !slices.Equal(got, []string{"CanActAsAnyParty", "CanReadAsAnyParty"}) {
				t.Errorf("ops rights %v", got)
			}
			requireWallet(t, st, "alpha", "issuer-app", "issuer")
			requireWallet(t, st, "beta", "alice-wallet", "alice")
			requireWallet(t, st, "beta", "bob", "bob")
			requireBalance(t, st, "alpha", "issuer-app", "1000")
			requireBalance(t, st, "beta", "alice-wallet", "250.5")
			requireBalance(t, st, "beta", "bob", "100")
			dar := filepath.Join(work, "gate-assets", ".daml", "dist", "gate-assets-1.0.0.dar")
			requireVetted(t, st, "alpha", dar, []string{"global", "settlement"})
			requireVetted(t, st, "beta", dar, []string{"global"})
			t.Logf("first up provisioned: %s", (&first).Summary())

			in.downAndStart()
			again := provisionReport(t, in.state())
			if again.RunID == first.RunID {
				t.Error("the replay reused the run id")
			}
			for k, a := range reportActions(again) {
				if a != provision.ActionExists {
					t.Errorf("replay: %s %s, want exists", k, a)
				}
			}
			t.Logf("replay found everything in place: %s", (&again).Summary())
			settle(t)
		})
	}
}
