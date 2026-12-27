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
	"dave":   "app-provider",
	"dana":   "app-user",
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

	for _, holder := range []string{"alice", "bob"} {
		j.Step("allocate, withdraw and cancel for "+holder+" on "+hosts[holder], func() { j.allocateAndRelease(holder) })
		j.Step("burn from "+holder+" on "+hosts[holder], func() { j.burn(holder) })
	}

	j.Step("Amulet moves between validators", j.moveAmulet)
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
	}, "1")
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
		}, "1")
	}
	path := "/api/tokens/" + symbol + "/transfer?instance=" + name + "&validator=" + r.validator
	body := map[string]any{"from": r.from, "to": r.to, "amount": "1"}
	j.settles(r, "Web plan and auto_accept", func() (*harness.Call, error) {
		data, err := json.Marshal(body)
		j.Must(err)
		plan := j.web.Do(http.MethodPost, path+"&plan=1", "application/json", strings.NewReader(string(data)))
		if plan.Status != http.StatusOK {
			return plan.Call, fmt.Errorf("plan: HTTP %d: %s", plan.Status, plan.Body)
		}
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
	}, "1")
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
	}, "1")
}

func (j *journey) allocateAndRelease(holder string) {
	j.Helper()
	release := func(label, executor, action string, viaWeb bool) {
		j.Helper()
		before, err := j.balance(holder)
		j.Must(err)
		id, allocate, err := j.allocate(holder, executor, viaWeb)
		if err != nil {
			j.Errorf("%s, allocate: %v", label, err)
			return
		}
		j.Must(j.hasAllocation(holder, id, true))
		allocate.Verified("the allocation is on the holder's validator")
		var call *harness.Call
		if viaWeb {
			call, err = j.post("/api/tokens/allocations/"+url.PathEscape(id)+"/"+action+"?instance="+name, map[string]any{})
		} else {
			call, err = cliError(j.TryCLI("localnet", "token", "allocations", action, "--instance", name, "--allocation", id))
		}
		if err != nil {
			j.Errorf("%s, %s: %v", label, action, err)
			return
		}
		j.Eventually(settle, "the allocation is gone", func() error { return j.hasAllocation(holder, id, false) })
		j.requireBalance(holder, before)
		call.Verified("the allocation is gone and the holder has the amount back")
		j.Logf("%s: settled", label)
	}
	release("CLI withdraw", "", "withdraw", false)
	release("CLI cancel", "", "cancel", false)
	release("CLI cancel by an executor on sv", "carol", "cancel", false)
	release("Web withdraw", "", "withdraw", true)
	release("Web cancel by an executor on sv", "carol", "cancel", true)
}

func (j *journey) allocate(holder, executor string, viaWeb bool) (string, *harness.Call, error) {
	j.Helper()
	var created struct {
		ID string `json:"allocation_id"`
	}
	if viaWeb {
		body, err := json.Marshal(map[string]any{"from": holder, "to": "amy", "amount": "1", "executor": executor})
		j.Must(err)
		resp := j.web.Do(http.MethodPost, "/api/tokens/"+symbol+"/allocate?instance="+name, "application/json", strings.NewReader(string(body)))
		if resp.Status/100 != 2 {
			return "", resp.Call, fmt.Errorf("HTTP %d: %s", resp.Status, resp.Body)
		}
		resp.Decode(j.Harness, &created)
		return created.ID, resp.Call, nil
	}
	result := j.TryCLI("localnet", "token", "allocate", "--instance", name, "--instrument", symbol,
		"--from", holder, "--to", "amy", "--amount", "1", "--executor", executor, "--format", "json")
	if call, err := cliError(result); err != nil {
		return "", call, err
	}
	result.Decode(j.Harness, &created)
	return created.ID, result.Call, nil
}

func (j *journey) hasAllocation(holder, id string, want bool) error {
	got, err := j.ledgers[hosts[holder]].HasContract(j.parties[holder], id)
	if err == nil && got != want {
		err = fmt.Errorf("allocation %s on the ledger: %t, want %t", id, got, want)
	}
	return err
}

func (j *journey) burn(holder string) {
	j.Helper()
	burns := func(how string, run func() (*harness.Call, error)) {
		j.Helper()
		before, err := j.balance(holder)
		j.Must(err)
		supply, err := j.supplySeenByIssuer()
		j.Must(err)
		call, err := run()
		if err != nil {
			j.Errorf("burn from %s, %s: %v", holder, how, err)
			return
		}
		j.requireBalance(holder, before.Sub(before, rat("2")))
		supply.Sub(supply, rat("2"))
		j.Eventually(settle, "the total supply is "+supply.RatString(), func() error {
			got, err := j.supplySeenByIssuer()
			if err == nil && got.Cmp(supply) != 0 {
				err = fmt.Errorf("the supply is %s", got.RatString())
			}
			return err
		})
		call.Verified("the holder's balance and the total supply both drop by the amount")
		j.Logf("%s: settled", how)
	}
	burns("CLI", func() (*harness.Call, error) {
		return cliError(j.TryCLI("localnet", "token", "burn", "--instance", name,
			"--instrument", symbol, "--from", holder, "--amount", "2", "--yes"))
	})
	burns("Web", func() (*harness.Call, error) {
		return j.post("/api/tokens/"+symbol+"/burn?instance="+name, map[string]any{"from": holder, "amount": "2"})
	})
}

func (j *journey) moveAmulet() {
	j.Helper()
	const validator = "app-provider"
	var list struct {
		Validators []struct {
			Name   string `json:"name"`
			UIPort int    `json:"ui_port"`
		} `json:"validators"`
	}
	j.CLI("localnet", "validators", "--name", name, "--format", "json").Decode(j.Harness, &list)
	for _, v := range list.Validators {
		if v.Name == validator {
			wallet := fmt.Sprintf("http://wallet.%s.%s.localhost:%d", validator, name, v.UIPort)
			j.Eventually(settle, "the wallet taps Amulet", func() error {
				return harness.TapAmulet(wallet, validator, j.ledgers[validator].Token, "100")
			})
		}
	}
	for _, to := range []string{"dave", "dana"} {
		j.settles(route{from: validator, to: to, validator: validator}, "faucet to "+to, func() (*harness.Call, error) {
			return cliError(j.TryCLI("localnet", "token", "faucet", to, "500", "--instance", name, "--instrument", "Amulet"))
		}, "500")
	}
	for _, r := range []route{{"dave", "dana", validator}, {"dana", "dave", validator}} {
		j.settles(r, r.from+" to "+r.to+", CLI", func() (*harness.Call, error) {
			return cliError(j.TryCLI("localnet", "token", "transfer", "--instance", name, "--instrument", "Amulet",
				"--from", r.from, "--to", r.to, "--amount", "1", "--auto-accept"))
		}, "1")
		j.settles(r, r.from+" to "+r.to+", Web", func() (*harness.Call, error) {
			return j.post("/api/tokens/Amulet/transfer?instance="+name,
				map[string]any{"from": r.from, "to": r.to, "amount": "1", "auto_accept": true})
		}, "1")
	}
}

func (j *journey) settles(r route, how string, run func() (*harness.Call, error), amount string) {
	j.Helper()
	before, err := j.balance(r.to)
	j.Must(err)
	call, err := run()
	if err != nil {
		j.Errorf("%s, %s: %v", r, how, err)
		return
	}
	j.requireBalance(r.to, before.Add(before, rat(amount)))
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

func (j *journey) supplySeenByIssuer() (*big.Rat, error) { return j.balance("issuer") }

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
