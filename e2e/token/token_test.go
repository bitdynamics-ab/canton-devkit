package token

import (
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/e2e/harness"
)

const (
	name         = "e2e-token"
	symbol       = "E2E"
	minted       = "100"
	readyTimeout = 5 * time.Minute
	settle       = time.Minute
)

var hosts = map[string]string{
	"issuer": "app-provider",
	"alice":  "app-provider",
	"amy":    "app-provider",
	"bob":    "app-user",
	"bella":  "app-user",
	"carol":  "sv",
}

type journey struct {
	*harness.Harness
	web     *harness.Web
	ledgers map[string]harness.Ledger
	parties map[string]string
}

type route struct {
	from, to  string
	validator string
}

func (r route) String() string {
	return fmt.Sprintf("%s on %s to %s on %s, submitted on %s",
		r.from, hosts[r.from], r.to, hosts[r.to], r.validator)
}

func TestToken(t *testing.T) {
	h := harness.New(t, "token")
	j := &journey{Harness: h, ledgers: map[string]harness.Ledger{}, parties: map[string]string{}}

	j.Step("a LocalNet is up", j.up)

	j.Step("parties live on three validators", func() {
		for alias, validator := range hosts {
			call := j.CLI("localnet", "token", "party", "new", alias,
				"--instance", name, "--validator", validator, "--format", "json")
			var party struct {
				ID string `json:"party_id"`
			}
			call.Decode(j.Harness, &party)
			j.parties[alias] = party.ID
			j.requireBalance(alias, new(big.Rat))
			call.Verified("the party exists on the chosen validator")
		}
	})

	j.Step("create and mint", func() {
		create := j.CLI("localnet", "token", "create", "--instance", name, "--non-interactive",
			"--name", "E2E Token", "--symbol", symbol, "--initial-supply", "1000", "--issuer", "issuer")
		for _, holder := range []string{"alice", "bob"} {
			mint := j.CLI("localnet", "token", "mint", "--instance", name,
				"--instrument", symbol, "--to", holder, "--amount", minted)
			j.requireBalance(holder, rat(minted))
			mint.Verified("the holder has the minted amount on its own validator")
		}
		create.Verified("the created token can be minted")
	})

	for _, r := range []route{
		{"alice", "amy", "app-provider"},
		{"alice", "bob", "app-provider"},
		{"alice", "carol", "app-provider"},
		{"bob", "bella", "app-user"},
		{"bob", "alice", "app-provider"},
		{"bob", "carol", "app-user"},
	} {
		j.Step(r.String(), func() { j.transferAndAccept(r) })
	}
}

func (j *journey) up() {
	var versions struct {
		Versions []harness.CatalogueVersion `json:"versions"`
	}
	j.CLI("localnet", "versions", "--offline", "--format", "json").Decode(j.Harness, &versions)
	j.SelectVersion(versions.Versions)
	localnet := j.Project("canton-" + name)
	j.Cleanup(func() {
		if j.Failed() {
			localnet.SaveLogs()
		}
		j.TryCLI("localnet", "remove", name, "--force")
	})
	j.CLI("localnet", "up", name, "--version", j.Version)
	localnet.RequireHealthy(readyTimeout)
	j.web = j.StartWeb()

	var env struct {
		Vars map[string]string `json:"vars"`
	}
	j.CLI("localnet", "env", name, "--format", "json").Decode(j.Harness, &env)
	for _, validator := range hosts {
		prefix := "CANTON_" + strings.ToUpper(strings.ReplaceAll(validator, "-", "_"))
		j.ledgers[validator] = harness.Ledger{URL: env.Vars[prefix+"_JSON_LEDGER_API_URL"], Token: env.Vars[prefix+"_JWT"]}
	}
}

func (j *journey) transferAndAccept(r route) {
	j.Helper()
	submit := []string{
		"localnet", "token", "transfer", "--instance", name, "--instrument", symbol,
		"--from", r.from, "--to", r.to, "--amount", "1", "--validator", r.validator,
	}
	j.settles(r, "CLI --auto-accept", func() (*harness.Call, error) {
		return cliError(j.TryCLI(append(submit, "--auto-accept")...))
	})
	for _, acceptor := range []string{hosts[r.to], r.validator} {
		j.settles(r, "CLI accept on "+acceptor, func() (*harness.Call, error) {
			if call, err := cliError(j.TryCLI(append(submit, "--no-wait")...)); err != nil {
				return call, err
			}
			offer, err := j.offer(r)
			if err != nil {
				return nil, err
			}
			return cliError(j.TryCLI("localnet", "token", "transfer", "accept", "--instance", name,
				"--id", offer, "--party", r.to, "--validator", acceptor))
		})
	}
	path := "/api/tokens/" + symbol + "/transfer?instance=" + name + "&validator=" + r.validator
	body := map[string]any{"from": r.from, "to": r.to, "amount": "1"}
	j.settles(r, "Web plan and auto_accept", func() (*harness.Call, error) {
		plan := j.web.Post(path+"&plan=1", body)
		var preview struct {
			Plan struct {
				Sufficient bool `json:"sufficient"`
			} `json:"plan"`
		}
		plan.Decode(j.Harness, &preview)
		if !preview.Plan.Sufficient {
			return nil, fmt.Errorf("the plan finds too little to spend: %s", plan.Body)
		}
		body["auto_accept"] = true
		return j.post(path, body)
	})
	j.settles(r, "Web accept", func() (*harness.Call, error) {
		delete(body, "auto_accept")
		body["no_wait"] = true
		if call, err := j.post(path, body); err != nil {
			return call, err
		}
		offer, err := j.offer(r)
		if err != nil {
			return nil, err
		}
		return j.post("/api/tokens/transfers/"+url.PathEscape(offer)+"/accept?instance="+name+
			"&validator="+hosts[r.to]+"&party="+url.QueryEscape(j.parties[r.to]), map[string]any{})
	})
}

func (j *journey) settles(r route, how string, run func() (*harness.Call, error)) {
	j.Helper()
	before, err := j.balance(r.to)
	j.Must(err)
	call, err := run()
	if err != nil {
		j.Errorf("%s, %s: %v", r, how, err)
		return
	}
	j.requireBalance(r.to, before.Add(before, rat("1")))
	call.Verified("the receiver has the amount on its own validator")
	j.Logf("%s: settled", how)
}

func (j *journey) offer(r route) (string, error) {
	j.Helper()
	var list struct {
		Pending []struct {
			ID       string `json:"contract_id"`
			Receiver string `json:"receiver"`
		} `json:"pending_transfers"`
	}
	j.CLI("localnet", "token", "transfers", "--instance", name, "--party", r.from,
		"--validator", hosts[r.from], "--format", "json").Decode(j.Harness, &list)
	for _, offer := range list.Pending {
		if offer.Receiver == j.parties[r.to] {
			return offer.ID, nil
		}
	}
	return "", fmt.Errorf("no pending offer to %s among %+v", r.to, list.Pending)
}

func (j *journey) post(path string, body any) (*harness.Call, error) {
	j.Helper()
	data, err := json.Marshal(body)
	j.Must(err)
	resp := j.web.Do(http.MethodPost, path, "application/json", strings.NewReader(string(data)))
	if resp.Status/100 != 2 {
		return resp.Call, fmt.Errorf("HTTP %d: %s", resp.Status, resp.Body)
	}
	return resp.Call, nil
}

func (j *journey) balance(alias string) (*big.Rat, error) {
	holdings, err := j.ledgers[hosts[alias]].Holdings(j.parties[alias])
	if err != nil {
		return nil, err
	}
	sum := new(big.Rat)
	for _, holding := range holdings {
		sum.Add(sum, rat(holding.Amount))
	}
	return sum, nil
}

func (j *journey) requireBalance(alias string, want *big.Rat) {
	j.Helper()
	j.Eventually(settle, alias+" holds "+want.RatString(), func() error {
		got, err := j.balance(alias)
		if err == nil && got.Cmp(want) != 0 {
			err = fmt.Errorf("holds %s", got.RatString())
		}
		return err
	})
}

func cliError(r *harness.Result) (*harness.Call, error) {
	if r.ExitCode != 0 {
		return r.Call, fmt.Errorf("exit %d\n%s%s", r.ExitCode, r.Stdout, r.Stderr)
	}
	return r.Call, nil
}

func rat(amount string) *big.Rat {
	r, ok := new(big.Rat).SetString(amount)
	if !ok {
		panic("not a decimal: " + amount)
	}
	return r
}
