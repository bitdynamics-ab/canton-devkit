package topology

import (
	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
)

type CheckOptions struct {
	SpliceVersion string
	Strict        bool
	Dirs          []string
}

func Check(data []byte, opts CheckOptions) types.TopologyValidateResponse {
	f, issues := Parse(data)
	if f != nil {
		if opts.SpliceVersion != "" {
			f.SpliceVersion = opts.SpliceVersion
		}
		issues = sortIssues(append(issues, Validate(f, ValidateEnv{Dirs: opts.Dirs})...))
	}
	resp := types.TopologyValidateResponse{SchemaVersion: types.SchemaVersion, Issues: make([]types.TopologyIssue, 0, len(issues))}
	for _, i := range issues {
		if i.Severity == SeverityError {
			resp.Errors++
		} else {
			resp.Warnings++
		}
		resp.Issues = append(resp.Issues, types.TopologyIssue{
			Path:     i.Path,
			Line:     i.Line,
			Column:   i.Column,
			Severity: string(i.Severity),
			Code:     i.Code,
			Message:  i.Message,
		})
	}
	resp.Valid = resp.Errors == 0 && (!opts.Strict || resp.Warnings == 0)
	return resp
}

func InitYAML(name string) ([]byte, error) {
	data, err := BuiltinYAML(name)
	if err != nil {
		return nil, err
	}
	return append([]byte("# yaml-language-server: $schema="+SchemaURL+"\n"), data...), nil
}

func BuiltinsReport() types.TopologyBuiltinsResponse {
	resp := types.TopologyBuiltinsResponse{SchemaVersion: types.SchemaVersion, Builtins: make([]types.TopologyBuiltin, 0, len(builtinNames))}
	for _, name := range builtinNames {
		data, _ := InitYAML(name)
		resp.Builtins = append(resp.Builtins, types.TopologyBuiltin{Name: name, YAML: string(data)})
	}
	return resp
}
