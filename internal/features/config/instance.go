package config

import (
	"os"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

const verifyTitle = "canton-devkit config verify"

func statusOf(name string) (types.LocalNetConfigStatusResponse, error) {
	s, err := registry.ReadWithDataDir(name)
	if err != nil {
		return types.LocalNetConfigStatusResponse{}, err
	}
	plan, err := localnetconfig.DeclaredPlan(s)
	if err != nil {
		return types.LocalNetConfigStatusResponse{}, err
	}
	last, err := localnetconfig.LastVerify(s)
	if err != nil {
		return types.LocalNetConfigStatusResponse{}, err
	}
	for _, p := range plan.Packages {
		for i := range p.DARs {
			_, statErr := os.Stat(p.DARs[i].Path)
			p.DARs[i].Exists = statErr == nil
		}
	}
	return types.LocalNetConfigStatusResponse{
		SchemaVersion: types.SchemaVersion,
		Instance:      name,
		Status:        string(s.Status),
		Source:        s.Topology.Source,
		Plan:          plan,
		LastVerify:    last,
	}, nil
}

func exportOf(name string) (types.LocalNetConfigExportResponse, error) {
	s, err := registry.ReadWithDataDir(name)
	if err != nil {
		return types.LocalNetConfigExportResponse{}, err
	}
	resp := types.LocalNetConfigExportResponse{SchemaVersion: types.SchemaVersion, Instance: name, Basis: localnetconfig.BasisInferred}
	saved, err := localnetconfig.SavedInput(s)
	switch {
	case err != nil:
		return types.LocalNetConfigExportResponse{}, err
	case saved != nil:
		resp.Basis, resp.YAML = localnetconfig.BasisSaved, string(saved.YAML)
		return resp, nil
	}
	data, err := localnetconfig.ImplicitYAML(s)
	if err != nil {
		return types.LocalNetConfigExportResponse{}, err
	}
	resp.YAML = string(data)
	return resp, nil
}
