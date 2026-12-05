package topology

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/splice"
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
		resp.Issues = append(resp.Issues, apiIssue(i))
	}
	resp.Valid = resp.Errors == 0 && (!opts.Strict || resp.Warnings == 0)
	return resp
}

func apiIssue(i Issue) types.TopologyIssue {
	return types.TopologyIssue{
		Path:     i.Path,
		Line:     i.Line,
		Column:   i.Column,
		Severity: string(i.Severity),
		Code:     i.Code,
		Message:  i.Message,
	}
}

type PlanOptions struct {
	Instance string
	Dirs     []string
}

func PlanReport(data []byte, opts PlanOptions) types.TopologyPlanResponse {
	check := Check(data, CheckOptions{Dirs: opts.Dirs})
	resp := types.TopologyPlanResponse{SchemaVersion: types.SchemaVersion, Valid: check.Valid, Issues: check.Issues}
	if !check.Valid {
		return resp
	}
	f, _ := Parse(data)
	instance := cmp.Or(opts.Instance, f.Name)
	var prior *types.TopologyPlan
	if instance != "" {
		state, err := registry.Read(instance)
		switch {
		case err == nil:
			prior = ImplicitPlan(state)
		case !errors.Is(err, registry.ErrNotFound):
			resp.Issues = append(resp.Issues, apiIssue(Issue{
				Severity: SeverityWarning,
				Code:     CodeInstance,
				Message:  fmt.Sprintf("the plan is not compared with instance %s, because its state cannot be read: %v", instance, err),
			}))
		}
	}
	plan, issues := NewPlan(f, PlanInput{Instance: instance, Dirs: opts.Dirs, Prior: prior})
	for _, i := range issues {
		resp.Issues = append(resp.Issues, apiIssue(i))
	}
	resp.Valid = !HasErrors(issues)
	resp.Plan = plan
	if prior != nil {
		changes := Diff(instance, BasisInferred, prior, plan)
		resp.Changes = &changes
	}
	return resp
}

func InitYAML(name string) ([]byte, error) {
	data, err := BuiltinYAML(name)
	if err != nil {
		return nil, err
	}
	out := []byte("# yaml-language-server: $schema=" + SchemaURL + "\n")
	if version := initSpliceVersion(); version != "" {
		data = bytes.Replace(data, []byte("version: 1\n"), []byte("version: 1\nspliceVersion: "+version+"\n"), 1)
	}
	return append(out, data...), nil
}

func initSpliceVersion() string {
	if _, ok := DefaultSpliceVersion(); ok {
		return ""
	}
	candidate, _ := newestIn(splice.Supported(), qualificationTargets)
	return candidate
}

func BuiltinsReport() types.TopologyBuiltinsResponse {
	resp := types.TopologyBuiltinsResponse{SchemaVersion: types.SchemaVersion, Builtins: make([]types.TopologyBuiltin, 0, len(builtinNames))}
	for _, name := range builtinNames {
		data, _ := InitYAML(name)
		resp.Builtins = append(resp.Builtins, types.TopologyBuiltin{Name: name, YAML: string(data)})
	}
	return resp
}
