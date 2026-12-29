package localnetconfig

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

const SchemaURL = "https://raw.githubusercontent.com/bitdynamics-ab/canton-devkit/main/schema/localnet.v1.schema.json"

type schema = map[string]any

type schemaProvider interface {
	jsonSchema() schema
}

func JSONSchema() []byte {
	root := typeSchema(reflect.TypeFor[File]())
	root["$schema"] = "http://json-schema.org/draft-07/schema#"
	root["$id"] = SchemaURL
	root["title"] = "Canton DevKit LocalNet config, version 1"
	root["description"] = "localnet config validate also checks what this schema cannot express: " +
		"references between synchronizers, validators, upload targets and vetting lists, duplicate names, " +
		"DAR and project paths, and which Splice releases are supported."
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(root)
	return b.Bytes()
}

func typeSchema(t reflect.Type) schema {
	if p, ok := reflect.New(t).Interface().(schemaProvider); ok {
		return p.jsonSchema()
	}
	switch t.Kind() {
	case reflect.Pointer:
		return typeSchema(t.Elem())
	case reflect.Struct:
		return structSchema(t)
	case reflect.Slice:
		return schema{"type": "array", "items": typeSchema(t.Elem())}
	case reflect.Map:
		return schema{"type": "object", "additionalProperties": typeSchema(t.Elem())}
	case reflect.Int:
		return schema{"type": "integer"}
	}
	return schema{"type": "string"}
}

func structSchema(t reflect.Type) schema {
	props := schema{}
	var required []string
	var exclusive []any
	for _, f := range structFields(t) {
		s := typeSchema(t.Field(f.index).Type)
		maps.Copy(s, fieldRules[t.Name()+"."+f.name])
		props[f.name] = s
		if f.alias != "" {
			alias := maps.Clone(s)
			alias["description"] = fmt.Sprintf("Same as %s. Set one of the two, not both.", f.name)
			props[f.alias] = alias
			exclusive = append(exclusive, schema{"not": schema{"required": []string{f.name, f.alias}}})
		}
		if f.required {
			required = append(required, f.name)
		}
	}
	out := schema{"type": "object", "properties": props, "additionalProperties": false}
	if required != nil {
		out["required"] = required
	}
	if exclusive != nil {
		out["allOf"] = exclusive
	}
	maps.Copy(out, typeRules[t.Name()])
	return out
}

func partyHintSchema() schema {
	return schema{
		"type":    "string",
		"pattern": cantonPartyHint.String(),
		"not":     schema{"pattern": "(::|:$)"},
	}
}

func enumOf(values ...string) schema {
	return schema{"enum": values}
}

var fieldRules = map[string]schema{
	"File.name": {"pattern": registry.InstanceNamePattern.String()},
	"File.spliceVersion": {
		"pattern":     releaseTag.String(),
		"description": fmt.Sprintf("Splice release, MAJOR.MINOR.PATCH. LocalNet config files support Splice %s. Newer releases are accepted with a warning.", supportedLines()),
		"examples":    qualifiedVersions,
	},
	"File.basePort":               {"minimum": minBasePort, "maximum": maxBasePort},
	"Auth.mode":                   {"enum": []string{AuthUnsafeHS256}},
	"Auth.keycloak":               {"description": "Ignored, because DevKit runs Splice LocalNet's HS256 auth."},
	"DedicatedSynchronizer.alias": {"pattern": synchronizerNamePattern.String(), "not": enumOf(reservedSynchronizers...)},
	"Validator.name":              {"pattern": validatorNamePattern.String(), "maxLength": maxValidatorName, "not": enumOf(append(append([]string{SVName}, spliceCantonNodes...), cantonConsoleNames...)...)},
	"Connection.name":             {"pattern": synchronizerNamePattern.String(), "not": enumOf(GlobalSynchronizer)},
	"Connection.priority":         {"minimum": 0, "maximum": maxPriority},
	"Party.hint":                  partyHintSchema(),
	"Party.displayName":           {"maxLength": maxDisplayName, "description": "Ignored, because Ledger API party allocation takes no display name."},
	"User.id":                     {"pattern": cantonUserID.String(), "not": enumOf(ledgerAdminUser)},
	"User.primaryParty":           partyHintSchema(),
	"User.rights":                 {"items": schema{"enum": Rights}},
	"UserParty.hint":              partyHintSchema(),
	"UserParty.rights":            {"items": schema{"enum": PartyRights}},
	"Package.uploadTo":            {"minItems": 1, "uniqueItems": true},
	"Package.vet":                 {"propertyNames": schema{"pattern": synchronizerNamePattern.String()}, "additionalProperties": schema{"type": "array", "items": schema{"type": "string"}, "uniqueItems": true}},
	"Package.dar":                 {"minLength": 1},
	"Package.project":             {"minLength": 1},
	"Remote.host":                 {"minLength": 1},
	"Remote.user":                 {"minLength": 1},
	"Remote.port":                 {"minimum": 1, "maximum": 65535},
}

var typeRules = map[string]schema{
	"Package": {"oneOf": []any{schema{"required": []string{"dar"}}, schema{"required": []string{"project"}}}},
}

func (*FileVersion) jsonSchema() schema {
	return schema{
		"description": `Use 1. The string "1.0" is read as version 1.`,
		"oneOf":       []any{schema{"type": "integer", "const": 1}, schema{"type": "string", "const": "1.0"}},
	}
}

func (*Validators) jsonSchema() schema {
	return schema{
		"description": fmt.Sprintf("A number N of validators named validator-1 to validator-N, or a list of validators. Omit it for %s and %s.", AppProvider, AppUser),
		"oneOf": []any{
			schema{"type": "integer", "minimum": 1, "maximum": MaxValidators},
			schema{"type": "array", "minItems": 1, "maxItems": MaxValidators, "items": typeSchema(reflect.TypeFor[Validator]())},
		},
	}
}

func (*Packages) jsonSchema() schema {
	return schema{
		"description": fmt.Sprintf("A list of packages, or %q for the Daml project DevKit runs from. Launched through dpm from a Daml project, a file without packages uses that project.", PackagesFromProject),
		"oneOf": []any{
			schema{"type": "array", "items": typeSchema(reflect.TypeFor[Package]())},
			schema{"type": "string", "const": PackagesFromProject},
		},
	}
}

func (*Decimal) jsonSchema() schema {
	return schema{
		"type":             []string{"number", "string"},
		"pattern":          amuletAmount.String(),
		"exclusiveMinimum": 0,
		"maximum":          maxAmuletAmount,
	}
}

func (*DedicatedSynchronizers) jsonSchema() schema {
	return schema{
		"type":          "object",
		"maxProperties": MaxDedicatedSynchronizers,
		"propertyNames": schema{"pattern": synchronizerNamePattern.String(), "not": enumOf(reservedSynchronizers...)},
		"additionalProperties": schema{"oneOf": []any{
			schema{"type": "null"},
			typeSchema(reflect.TypeFor[DedicatedSynchronizer]()),
		}},
	}
}
