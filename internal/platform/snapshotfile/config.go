package snapshotfile

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

const (
	configName = localnetconfig.DirName + "/" + localnetconfig.InputFile
	planName   = localnetconfig.DirName + "/" + localnetconfig.PlanFile

	maxConfigEntry = 4 << 20
)

type ConfigFiles struct {
	YAML []byte
	Plan []byte
}

var errOtherPlan = errors.New("the saved plan is not the one in the record of the instance")

func RecordConfig(state *registry.State, header *types.Snapshot) error {
	header.SchemaVersion = SchemaVersion
	if !localnetconfig.FromFile(state) {
		return nil
	}
	if localnetconfig.Unapplied(state) {
		return fmt.Errorf("the last up with it did not finish; finish it with `localnet down %s` and `localnet up %s`", state.Name, state.Name)
	}
	yaml, err := readConfigFile(state, configName)
	if err == nil {
		err = checkYAML(yaml)
	}
	if err != nil {
		return fmt.Errorf("its copy cannot be used (%w); write it again with `localnet config apply %s --file <file>`", err, state.Name)
	}
	plan, err := readPlan(state)
	if err != nil {
		return fmt.Errorf("DevKit cannot take a snapshot of the instance without its saved plan: %w", err)
	}
	if plan.Digest != state.Topology.Applied {
		return fmt.Errorf("%w; save it again with `localnet config apply %s`", errOtherPlan, state.Name)
	}
	provisioned, err := localnetconfig.ProvisionedDARs(state)
	if err != nil {
		return err
	}
	for _, p := range plan.Packages {
		for _, d := range provisioned[p.Name] {
			header.Packages = append(header.Packages, types.SnapshotPackage{Package: p.Name, DAR: d.Name, MainPackageID: d.MainPackageID})
		}
	}
	header.SchemaVersion = ConfigSchemaVersion
	return nil
}

func readConfigFile(state *registry.State, name string) ([]byte, error) {
	body, err := os.ReadFile(filepath.Join(state.DataDir, filepath.FromSlash(name)))
	if err != nil {
		return nil, err
	}
	return body, checkSize(name, int64(len(body)))
}

func readPlan(state *registry.State) (*types.LocalNetConfigPlan, error) {
	body, err := readConfigFile(state, planName)
	if err != nil {
		return nil, err
	}
	return localnetconfig.ParseSavedPlan(body)
}

func checkSize(name string, size int64) error {
	if size > maxConfigEntry {
		return fmt.Errorf("%s oversized: %d bytes", name, size)
	}
	return nil
}

func checkYAML(data []byte) error {
	_, issues := localnetconfig.Parse(data)
	for _, i := range issues {
		if i.Severity == localnetconfig.SeverityError {
			return fmt.Errorf("%s:%s", configName, i)
		}
	}
	return nil
}

func writeConfig(tw *tar.Writer, state *registry.State) error {
	for _, name := range []string{configName, planName} {
		body, err := readConfigFile(state, name)
		if err != nil {
			return fmt.Errorf("read the LocalNet config of the instance: %w", err)
		}
		if err := writeTarEntry(tw, name, body); err != nil {
			return fmt.Errorf("write %s: %w", name, err)
		}
	}
	return nil
}

func (r *Reader) readConfig(state *registry.State) error {
	if !localnetconfig.FromFile(state) {
		return nil
	}
	if r.Header.SchemaVersion < ConfigSchemaVersion {
		return errors.New("the snapshot is of an instance created from a LocalNet config, but the archive does not hold the file; " +
			"take the snapshot again with this DevKit")
	}
	yaml, err := r.configEntry("third", configName)
	if err != nil {
		return err
	}
	if err := checkYAML(yaml); err != nil {
		return fmt.Errorf("the LocalNet config in the snapshot cannot be used: %w", err)
	}
	plan, err := r.configEntry("fourth", planName)
	if err != nil {
		return err
	}
	saved, err := localnetconfig.ParseSavedPlan(plan)
	if err != nil {
		return fmt.Errorf("the plan in the snapshot cannot be used: %w", err)
	}
	if saved.Digest != state.Topology.Applied {
		return fmt.Errorf("corrupt archive: %w", errOtherPlan)
	}
	r.Config = &ConfigFiles{YAML: yaml, Plan: plan}
	return nil
}

func (r *Reader) configEntry(position, name string) ([]byte, error) {
	hdr, err := r.tar.Next()
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", name, err)
	}
	if hdr.Name != name {
		return nil, fmt.Errorf("archive %s entry must be %s (got %q)", position, name, hdr.Name)
	}
	if err := checkSize(name, hdr.Size); err != nil {
		return nil, err
	}
	body, err := io.ReadAll(io.LimitReader(r.tar, hdr.Size))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", name, err)
	}
	return body, nil
}
