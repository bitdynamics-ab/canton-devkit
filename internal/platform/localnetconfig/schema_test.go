package localnetconfig

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

func TestSchemaUpToDate(t *testing.T) {
	committedSchema := filepath.Join(repoRoot(t), "schema", "localnet.v1.schema.json")
	got := JSONSchema()
	if os.Getenv("DEVKIT_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(committedSchema, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(committedSchema)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("schema/localnet.v1.schema.json is out of date; regenerate it with DEVKIT_UPDATE_GOLDEN=1 go test ./internal/platform/localnetconfig -run TestSchemaUpToDate")
	}
}

func decodedSchema(t *testing.T) map[string]any {
	t.Helper()
	var root map[string]any
	if err := json.Unmarshal(JSONSchema(), &root); err != nil {
		t.Fatal(err)
	}
	return root
}

func at(t *testing.T, node any, keys ...any) any {
	t.Helper()
	for _, k := range keys {
		switch k := k.(type) {
		case string:
			node = node.(map[string]any)[k]
		case int:
			node = node.([]any)[k]
		}
		if node == nil {
			t.Fatalf("schema has no %v", keys)
		}
	}
	return node
}

func TestSchemaListsEveryKeyAndAlias(t *testing.T) {
	root := decodedSchema(t)
	var got []string
	for k := range at(t, root, "properties").(map[string]any) {
		got = append(got, k)
	}
	slices.Sort(got)
	want := []string{"auth", "basePort", "dedicated-synchronizers", "dedicatedSynchronizers", "name", "packages", "remote", "splice", "spliceVersion", "sv", "validators", "version"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("properties = %v, want %v", got, want)
	}
	if got := at(t, root, "required"); !reflect.DeepEqual(got, []any{"version"}) {
		t.Errorf("required = %v", got)
	}
	if got := at(t, root, "allOf", 0, "not", "required"); !reflect.DeepEqual(got, []any{"spliceVersion", "splice"}) {
		t.Errorf("alias exclusion = %v", got)
	}
}

func TestSchemaClosesEveryObject(t *testing.T) {
	var walk func(path string, node any)
	objects := 0
	walk = func(path string, node any) {
		switch n := node.(type) {
		case map[string]any:
			if _, ok := n["properties"]; ok {
				objects++
				if n["additionalProperties"] != false {
					t.Errorf("%s allows unknown keys", path)
				}
			}
			for k, v := range n {
				walk(path+"/"+k, v)
			}
		case []any:
			for _, v := range n {
				walk(path+"[]", v)
			}
		}
	}
	walk("", decodedSchema(t))
	if objects < 12 {
		t.Errorf("walked %d object schemas, want every struct in the model", objects)
	}
}

func TestSchemaUsesTheValidationLimits(t *testing.T) {
	root := decodedSchema(t)
	validators := at(t, root, "properties", "validators", "oneOf")
	if at(t, validators, 0, "maximum") != float64(MaxValidators) || at(t, validators, 1, "maxItems") != float64(MaxValidators) {
		t.Errorf("validators bounds = %v", validators)
	}
	if got := at(t, root, "properties", "dedicatedSynchronizers", "maxProperties"); got != float64(MaxDedicatedSynchronizers) {
		t.Errorf("dedicatedSynchronizers maxProperties = %v", got)
	}
	name := at(t, validators, 1, "items", "properties", "name")
	if at(t, name, "pattern") != validatorNamePattern.String() || at(t, name, "maxLength") != float64(maxValidatorName) {
		t.Errorf("validator name = %v", name)
	}
	rights := at(t, validators, 1, "items", "properties", "users", "items", "properties", "rights", "items", "enum").([]any)
	if len(rights) != len(Rights) {
		t.Errorf("rights enum = %v", rights)
	}
	packages := at(t, root, "properties", "packages", "oneOf")
	if got := at(t, packages, 0, "items", "oneOf"); len(got.([]any)) != 2 {
		t.Errorf("package oneOf = %v", got)
	}
	if got := at(t, packages, 1, "const"); got != PackagesFromProject {
		t.Errorf("packages keyword = %v", got)
	}
}
