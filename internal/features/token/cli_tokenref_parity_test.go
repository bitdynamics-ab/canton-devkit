package token

import (
	"encoding/json"
	"reflect"
	"sort"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func TestTokenRefJSONParity(t *testing.T) {
	src := registry.TokenRef{
		Name:          "Retail Token",
		Symbol:        "RTK",
		Decimals:      6,
		InitialSupply: "1000000",
		IssuerParty:   "alice::1220ab",
		InstrumentID:  "instr-1",
		CreatedAt:     "2026-06-03T00:00:00Z",
		Status:        "active",
	}
	raw, err := json.Marshal(src)
	if err != nil {
		t.Fatal(err)
	}

	var dst types.TokenRef
	if err := json.Unmarshal(raw, &dst); err != nil {
		t.Fatalf("registry.TokenRef JSON does not fit types.TokenRef: %v", err)
	}
	rawBack, err := json.Marshal(dst)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != string(rawBack) {
		t.Errorf("JSON shape drift between the two TokenRef structs:\n registry: %s\n types:    %s", raw, rawBack)
	}

	if got, want := jsonTags(reflect.TypeOf(types.TokenRef{})), jsonTags(reflect.TypeOf(registry.TokenRef{})); !reflect.DeepEqual(got, want) {
		t.Errorf("json tag sets differ:\n types:    %v\n registry: %v", got, want)
	}
}

func jsonTags(t reflect.Type) []string {
	tags := make([]string, 0, t.NumField())
	for i := 0; i < t.NumField(); i++ {
		tags = append(tags, t.Field(i).Tag.Get("json"))
	}
	sort.Strings(tags)
	return tags
}
