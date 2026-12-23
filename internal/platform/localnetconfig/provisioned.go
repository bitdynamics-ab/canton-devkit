package localnetconfig

import (
	"path/filepath"
	"slices"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func ProvisionedPackages(s *registry.State) ([]types.LocalNetConfigPackagePlan, error) {
	saved, err := readSavedPlan(s)
	if saved == nil || saved.Plan == nil || err != nil {
		return nil, err
	}
	return slices.DeleteFunc(slices.Clone(saved.Plan.Packages), func(p types.LocalNetConfigPackagePlan) bool {
		return !slices.Contains(saved.Provisioned, p.Name)
	}), nil
}

type ProvisionedDAR struct {
	Name          string   `json:"name"`
	MainPackageID string   `json:"main_package_id"`
	PackageIDs    []string `json:"package_ids"`
}

func ProvisionedDARs(s *registry.State) (map[string][]ProvisionedDAR, error) {
	saved, err := readSavedPlan(s)
	if saved == nil || err != nil {
		return nil, err
	}
	return saved.DARs, nil
}

func SourceGone(p types.LocalNetConfigPackagePlan) bool {
	if p.Source == PackageSourceDAR {
		return !fileExists(p.Path)
	}
	return !fileExists(filepath.Join(p.Path, damlProjectFile)) && !fileExists(filepath.Join(p.Path, multiPackageFile))
}

func StillProvisioned(provisioned []types.LocalNetConfigPackagePlan, prev, next *types.LocalNetConfigPlan) []string {
	var names []string
	for _, p := range provisioned {
		i := slices.IndexFunc(next.Packages, func(n types.LocalNetConfigPackagePlan) bool { return n.Name == p.Name })
		if i >= 0 && next.Packages[i].Path == p.Path && len(notYetProvisioned(p, prev, next.Packages[i], next)) == 0 {
			names = append(names, p.Name)
		}
	}
	return names
}

func notYetProvisioned(was types.LocalNetConfigPackagePlan, prev *types.LocalNetConfigPlan, now types.LocalNetConfigPackagePlan, next *types.LocalNetConfigPlan) []string {
	var out []string
	for _, node := range missing(now.UploadTo, was.UploadTo) {
		out = append(out, "upload it to "+node)
	}
	for _, cell := range next.Vetting {
		if cell.Package == now.Name && !slices.Contains(prev.Vetting, cell) {
			out = append(out, "vet it for "+cell.Node+" on "+cell.Synchronizer)
		}
	}
	return out
}

func provisionedAt(provisioned []types.LocalNetConfigPackagePlan, dirs []string, source, path string) (types.LocalNetConfigPackagePlan, bool) {
	paths := candidatePaths(dirs, path)
	i := slices.IndexFunc(provisioned, func(p types.LocalNetConfigPackagePlan) bool {
		return p.Source == source && slices.Contains(paths, p.Path)
	})
	if i < 0 {
		return types.LocalNetConfigPackagePlan{}, false
	}
	return provisioned[i], true
}

func candidatePaths(dirs []string, path string) []string {
	if filepath.IsAbs(path) {
		return []string{path}
	}
	out := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		out = append(out, filepath.Join(dir, path))
	}
	return out
}
