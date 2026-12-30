package harness

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math/big"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
)

type Ledger struct {
	URL   string
	Token string
}

type Holding struct {
	ContractID string
	Amount     string
}

func (l Ledger) Authenticate() error {
	var end struct {
		Offset int64 `json:"offset"`
	}
	if err := l.call(http.MethodGet, "/v2/state/ledger-end", nil, &end); err != nil {
		return err
	}
	if end.Offset <= 0 {
		return fmt.Errorf("ledger end is %d", end.Offset)
	}
	return nil
}

func (l Ledger) As(user string) (Ledger, error) {
	token, err := signAs(user, l.Token)
	return Ledger{URL: l.URL, Token: token}, err
}

func (l Ledger) Synchronizers(party string) (map[string]string, error) {
	var connected struct {
		Synchronizers []struct {
			Alias string `json:"synchronizerAlias"`
			ID    string `json:"synchronizerId"`
		} `json:"connectedSynchronizers"`
	}
	err := l.call(http.MethodGet, "/v2/state/connected-synchronizers?party="+url.QueryEscape(party), nil, &connected)
	byAlias := map[string]string{}
	for _, s := range connected.Synchronizers {
		byAlias[s.Alias] = s.ID
	}
	return byAlias, err
}

func (l Ledger) PartyID(hint string) (string, error) {
	var known struct {
		Parties []struct {
			ID    string `json:"party"`
			Local bool   `json:"isLocal"`
		} `json:"partyDetails"`
	}
	if err := l.call(http.MethodGet, "/v2/parties", nil, &known); err != nil {
		return "", err
	}
	for _, p := range known.Parties {
		if p.Local && strings.HasPrefix(p.ID, hint+"::") {
			return p.ID, nil
		}
	}
	return "", fmt.Errorf("no local party %s", hint)
}

func (l Ledger) AmuletBalance(party string) (*big.Rat, error) {
	active, err := l.activeContracts(party)
	total := new(big.Rat)
	for _, contract := range active {
		if !strings.HasSuffix(contract.template, ":Splice.Amulet:Amulet") {
			continue
		}
		text, ok := findAmount(contract.argument)
		amount, valid := new(big.Rat).SetString(text)
		if !ok || !valid {
			return nil, fmt.Errorf("amulet %s has no amount", contract.id)
		}
		total.Add(total, amount)
	}
	return total, err
}

type activeContract struct {
	id           string
	template     string
	synchronizer string
	argument     any
}

func (l Ledger) SynchronizerOf(party string, argument map[string]any) (string, error) {
	active, err := l.activeContracts(party)
	if err != nil {
		return "", err
	}
	for _, contract := range active {
		if reflect.DeepEqual(contract.argument, any(argument)) {
			return contract.synchronizer, nil
		}
	}
	return "", fmt.Errorf("no contract of %s with %v", party, argument)
}

func (l Ledger) Rights(user string) ([]string, error) {
	var granted struct {
		Rights []struct {
			Kind map[string]struct {
				Value struct {
					Party string `json:"party"`
				} `json:"value"`
			} `json:"kind"`
		} `json:"rights"`
	}
	err := l.call(http.MethodGet, "/v2/users/"+url.PathEscape(user)+"/rights", nil, &granted)
	var rights []string
	for _, right := range granted.Rights {
		for kind, of := range right.Kind {
			rights = append(rights, strings.TrimSpace(kind+" "+of.Value.Party))
		}
	}
	slices.Sort(rights)
	return rights, err
}

func (l Ledger) Holdings(party string) ([]Holding, error) {
	active, err := l.activeContracts(party)
	if err != nil {
		return nil, err
	}
	var holdings []Holding
	for _, contract := range active {
		if amount, ok := findAmount(contract.argument); ok {
			holdings = append(holdings, Holding{ContractID: contract.id, Amount: amount})
		}
	}
	slices.SortFunc(holdings, func(a, b Holding) int {
		return bytes.Compare([]byte(a.ContractID), []byte(b.ContractID))
	})
	return holdings, nil
}

func (l Ledger) HasContract(party, id string) (bool, error) {
	active, err := l.activeContracts(party)
	return slices.ContainsFunc(active, func(c activeContract) bool { return c.id == id }), err
}

func (l Ledger) activeContracts(party string) ([]activeContract, error) {
	var end struct {
		Offset int64 `json:"offset"`
	}
	if err := l.call(http.MethodGet, "/v2/state/ledger-end", nil, &end); err != nil {
		return nil, err
	}
	wildcard := map[string]any{"identifierFilter": map[string]any{
		"WildcardFilter": map[string]any{"value": map[string]any{"includeCreatedEventBlob": false}},
	}}
	request := map[string]any{
		"activeAtOffset": end.Offset,
		"eventFormat": map[string]any{
			"verbose":        true,
			"filtersByParty": map[string]any{party: map[string]any{"cumulative": []any{wildcard}}},
		},
	}
	var active []struct {
		ContractEntry struct {
			JSActiveContract *struct {
				SynchronizerID string `json:"synchronizerId"`
				CreatedEvent   struct {
					ContractID     string `json:"contractId"`
					TemplateID     string `json:"templateId"`
					CreateArgument any    `json:"createArgument"`
				} `json:"createdEvent"`
			} `json:"JsActiveContract"`
		} `json:"contractEntry"`
	}
	if err := l.call(http.MethodPost, "/v2/state/active-contracts", request, &active); err != nil {
		return nil, err
	}
	var contracts []activeContract
	for _, entry := range active {
		if contract := entry.ContractEntry.JSActiveContract; contract != nil {
			contracts = append(contracts, activeContract{
				id: contract.CreatedEvent.ContractID, template: contract.CreatedEvent.TemplateID,
				synchronizer: contract.SynchronizerID, argument: contract.CreatedEvent.CreateArgument,
			})
		}
	}
	return contracts, nil
}

func (l Ledger) HasPackage(id string) (bool, error) {
	var packages struct {
		IDs []string `json:"packageIds"`
	}
	err := l.call(http.MethodGet, "/v2/packages", nil, &packages)
	return slices.Contains(packages.IDs, id), err
}

func (l Ledger) Unvet(synchronizer, packageID string) error {
	unvet := map[string]any{"Unvet": map[string]any{"value": map[string]any{
		"packages": []any{map[string]any{"packageId": packageID}},
	}}}
	return l.call(http.MethodPost, "/v2/package-vetting/update", map[string]any{
		"changes": []any{map[string]any{"operation": unvet}}, "synchronizerId": synchronizer,
	}, &struct{}{})
}

func (l Ledger) NewParty(hint string) (string, error) {
	user, err := l.user()
	if err != nil {
		return "", err
	}
	var allocated struct {
		Details struct {
			Party string `json:"party"`
		} `json:"partyDetails"`
	}
	request := map[string]any{"partyIdHint": hint, "identityProviderId": ""}
	if err := l.call(http.MethodPost, "/v2/parties", request, &allocated); err != nil {
		return "", err
	}
	party := allocated.Details.Party
	actAs := map[string]any{"kind": map[string]any{
		"CanActAs": map[string]any{"value": map[string]any{"party": party}},
	}}
	return party, l.call(http.MethodPost, "/v2/users/"+user+"/rights", map[string]any{
		"userId": user, "identityProviderId": "", "rights": []any{actAs},
	}, &struct{}{})
}

func (l Ledger) Create(party, template string, arguments map[string]any) error {
	return l.create(party, template, arguments, map[string]any{})
}

func (l Ledger) CreateOn(synchronizer, party, template string, arguments map[string]any) error {
	if synchronizer == "" {
		return fmt.Errorf("no synchronizer to create %s on", template)
	}
	return l.create(party, template, arguments, map[string]any{"synchronizerId": synchronizer})
}

func (l Ledger) create(party, template string, arguments, request map[string]any) error {
	user, err := l.user()
	if err != nil {
		return err
	}
	maps.Copy(request, map[string]any{
		"commands": []any{map[string]any{"CreateCommand": map[string]any{
			"templateId": template, "createArguments": arguments,
		}}},
		"commandId": rand.Text(), "userId": user, "actAs": []string{party},
	})
	return l.call(http.MethodPost, "/v2/commands/submit-and-wait", request, &struct{}{})
}

func (l Ledger) user() (string, error) {
	parts := strings.Split(l.Token, ".")
	if len(parts) != 3 {
		return "", fmt.Errorf("token is not a JWT")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", err
	}
	var claims struct {
		Subject string `json:"sub"`
	}
	err = json.Unmarshal(payload, &claims)
	return claims.Subject, err
}

func (l Ledger) call(method, path string, body, into any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, l.URL+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+l.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := localClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s %s: HTTP %d: %s", method, path, resp.StatusCode, data)
	}
	return json.Unmarshal(data, into)
}

func findAmount(value any) (string, bool) {
	switch v := value.(type) {
	case map[string]any:
		for _, label := range []string{"amount", "initialAmount"} {
			amount, _ := v[label].(string)
			if r, ok := new(big.Rat).SetString(amount); ok {
				return r.RatString(), true
			}
		}
		for _, child := range v {
			if amount, ok := findAmount(child); ok {
				return amount, true
			}
		}
	case []any:
		for _, child := range v {
			if amount, ok := findAmount(child); ok {
				return amount, true
			}
		}
	}
	return "", false
}
