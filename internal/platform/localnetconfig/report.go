package localnetconfig

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
)

type CheckOptions struct {
	SpliceVersion string
	Strict        bool
	Dirs          []string
	Project       DamlProject
}

func Check(data []byte, opts CheckOptions) types.LocalNetConfigValidateResponse {
	f, issues := Parse(data)
	if f != nil {
		if opts.SpliceVersion != "" {
			f.SpliceVersion = opts.SpliceVersion
		}
		f.UseProject(opts.Project)
		issues = SortIssues(append(issues, Validate(f, ValidateEnv{Dirs: opts.Dirs})...))
	}
	resp := types.LocalNetConfigValidateResponse{SchemaVersion: types.SchemaVersion, Issues: make([]types.LocalNetConfigIssue, 0, len(issues))}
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

func apiIssue(i Issue) types.LocalNetConfigIssue {
	return types.LocalNetConfigIssue{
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
	Project  DamlProject
	Baseline func(instance string) (Baseline, error)
}

type Baseline struct {
	Plan          *types.LocalNetConfigPlan
	Basis         string
	SpliceVersion string
	RunsHere      bool
	Project       DamlProject
}

func InstanceBaseline(name string) (Baseline, error) {
	existing, err := registry.Read(name)
	if errors.Is(err, registry.ErrNotFound) {
		return Baseline{}, nil
	}
	if err != nil {
		return Baseline{}, fmt.Errorf("its state cannot be read: %w", err)
	}
	return Baseline{Plan: ImplicitPlan(existing), Basis: BasisInferred, SpliceVersion: existing.SpliceVersion}, nil
}

func RemoteUnsupported(r *Remote) string {
	return fmt.Sprintf("up runs a LocalNet on this machine only, not on %s; to run this LocalNet there, follow docs/remote-vps-walkthrough.md", r.Host)
}

func PlanReport(data []byte, opts PlanOptions) types.LocalNetConfigPlanResponse {
	f, _ := Parse(data)
	instance := opts.Instance
	if f != nil {
		instance = cmp.Or(instance, f.Name)
	}
	var base Baseline
	var baseErr error
	if instance != "" && opts.Baseline != nil {
		base, baseErr = opts.Baseline(instance)
	}
	pin := ""
	if f != nil && f.SpliceVersion == "" {
		pin = base.SpliceVersion
	}
	project := ProjectFor(opts.Project, base.Project)
	check := Check(data, CheckOptions{Dirs: opts.Dirs, SpliceVersion: pin, Project: project})
	resp := types.LocalNetConfigPlanResponse{SchemaVersion: types.SchemaVersion, Valid: check.Valid, Issues: check.Issues}
	if !check.Valid {
		return resp
	}
	if baseErr != nil {
		resp.Issues = append(resp.Issues, apiIssue(Issue{
			Severity: SeverityWarning,
			Code:     CodeInstance,
			Message:  fmt.Sprintf("the plan is not compared with instance %s: %v", instance, baseErr),
		}))
	}
	if f.Remote != nil && !base.RunsHere {
		at := (&collector{positions: f.positions}).locate("remote.host")
		resp.Issues = append(resp.Issues, apiIssue(Issue{Path: "remote.host", Line: at.Line, Column: at.Column, Severity: SeverityWarning, Code: CodeRemote, Message: RemoteUnsupported(f.Remote)}))
	}
	if pin != "" {
		f.SpliceVersion = pin
	}
	f.UseProject(project)
	plan, issues := NewPlan(f, PlanInput{Instance: instance, Dirs: opts.Dirs, Prior: base.Plan})
	for _, i := range issues {
		resp.Issues = append(resp.Issues, apiIssue(i))
	}
	resp.Valid = !HasErrors(issues)
	resp.Plan = plan
	if base.Plan != nil {
		changes := Diff(instance, base.Basis, base.Plan, plan)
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
	catalogued := splice.Supported()
	for i := len(catalogued) - 1; i >= 0; i-- {
		if line, err := SpliceLineFor(catalogued[i]); err == nil && line.Major == SpliceMajor(catalogued[i]) {
			return catalogued[i]
		}
	}
	return ""
}

func BuiltinsReport() types.LocalNetConfigBuiltinsResponse {
	resp := types.LocalNetConfigBuiltinsResponse{SchemaVersion: types.SchemaVersion, Builtins: make([]types.LocalNetConfigBuiltin, 0, len(builtinNames))}
	for _, name := range builtinNames {
		data, _ := InitYAML(name)
		resp.Builtins = append(resp.Builtins, types.LocalNetConfigBuiltin{Name: name, YAML: string(data)})
	}
	return resp
}
