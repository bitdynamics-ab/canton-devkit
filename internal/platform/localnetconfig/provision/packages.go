package provision

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/darbuild"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/darfile"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig/network"
)

type DAR struct {
	Path     string
	Main     string
	Packages []string
	labels   map[string]string
	data     []byte
}

type DARs map[string][]DAR

type BuildFunc func(ctx context.Context, dir string, all bool) error

func Prepare(ctx context.Context, plan *types.LocalNetConfigPlan, build BuildFunc) (DARs, error) {
	out := DARs{}
	for _, p := range plan.Packages {
		dars, err := prepare(ctx, p, build)
		if err != nil {
			return nil, fmt.Errorf("package %s: %w", p.Name, err)
		}
		out[p.Name] = dars
	}
	return out, nil
}

func prepare(ctx context.Context, p types.LocalNetConfigPackagePlan, build BuildFunc) ([]DAR, error) {
	if p.Source == localnetconfig.PackageSourceDAR {
		return readDARs(p.Path)
	}
	found, err := localnetconfig.DiscoverDARs(p.Path)
	if err != nil {
		return nil, err
	}
	stale := false
	var paths []string
	for _, d := range found {
		paths = append(paths, d.Path)
		if build == nil {
			continue
		}
		old, err := darbuild.Stale(d.Path, filepath.Dir(filepath.Dir(filepath.Dir(d.Path))))
		if err != nil {
			return nil, err
		}
		stale = stale || old
	}
	if stale {
		_, err := os.Stat(filepath.Join(p.Path, "daml.yaml"))
		if err := build(ctx, p.Path, err != nil); err != nil {
			return nil, err
		}
	}
	return readDARs(paths...)
}

func readDARs(paths ...string) ([]DAR, error) {
	var out []DAR
	for _, path := range paths {
		data, err := darfile.ReadDARFile(path)
		if err != nil {
			return nil, err
		}
		info, err := darfile.OpenBytes(data)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", path, err)
		}
		d := DAR{Path: path, Main: info.MainPackageID, labels: map[string]string{}, data: data}
		for _, pkg := range info.Packages {
			d.Packages = append(d.Packages, pkg.PackageID)
			if pkg.Version != "" && !fromDamlSDK(pkg.Name) {
				d.labels[pkg.PackageID] = pkg.Name + " " + pkg.Version
			}
		}
		out = append(out, d)
	}
	return out, nil
}

func fromDamlSDK(name string) bool {
	return strings.HasPrefix(name, "daml-prim") || strings.HasPrefix(name, "daml-stdlib")
}

func (r *run) upload(ctx context.Context, n *node, name string) error {
	uploaded := false
	for _, d := range r.dars[name] {
		var known bool
		if err := r.retry(ctx, func(ctx context.Context) (err error) {
			known, err = n.HasPackage(ctx, d.Main)
			return err
		}); err != nil {
			return err
		}
		if known {
			continue
		}
		if err := r.retry(ctx, func(ctx context.Context) error { return n.UploadDAR(ctx, d.data) }); err != nil {
			return fmt.Errorf("upload %s: %w", d.Path, err)
		}
		uploaded = true
	}
	r.count(uploaded, false)
	return nil
}

func Unvetted(dars []DAR, vetted map[string]bool) []string {
	var out []string
	for _, d := range dars {
		for _, id := range d.Packages {
			if !vetted[id] && !slices.Contains(out, id) {
				out = append(out, id)
			}
		}
	}
	return out
}

const sameVersionCode = "KNOWN_PACKAGE_VERSION"

type sameVersionError struct {
	label string
	cause error
}

func (e *sameVersionError) Error() string {
	return fmt.Sprintf("there are two different builds of %s, and a LocalNet can use only one. If you changed its Daml code, raise the version in its daml.yaml, and in the daml.yaml of each package that depends on it.\nCanton's error: %s", e.label, e.cause)
}

func (e *sameVersionError) Unwrap() error { return e.cause }

func explainSameVersion(err error, dars []DAR) error {
	if !strings.Contains(err.Error(), sameVersionCode) {
		return err
	}
	for _, d := range dars {
		for _, id := range d.Packages {
			label, known := d.labels[id]
			if known && id != "" && strings.Contains(err.Error(), id) {
				return &sameVersionError{label: label, cause: err}
			}
		}
	}
	return err
}

func (r *run) vet(ctx context.Context, n *node, c types.LocalNetConfigVetCell) error {
	synchronizer := n.id.Synchronizers[Alias(r.plan, c.Synchronizer)]
	if synchronizer == "" {
		return fmt.Errorf("%s is not connected to %s", n.name, c.Synchronizer)
	}
	var missing []string
	read := func(ctx context.Context) error {
		vetted, err := n.VettedPackages(ctx, synchronizer)
		missing = Unvetted(r.dars[c.Package], vetted)
		return err
	}
	if err := r.retry(ctx, read); err != nil {
		return err
	}
	if len(missing) == 0 {
		r.count(false, false)
		return nil
	}
	if err := r.retry(ctx, func(ctx context.Context) error { return n.VetPackages(ctx, synchronizer, missing) }); err != nil {
		return explainSameVersion(err, r.dars[c.Package])
	}
	if err := r.retry(ctx, func(ctx context.Context) error {
		if err := read(ctx); err != nil {
			return err
		}
		if len(missing) > 0 {
			return network.Pending("%d packages are not vetted yet", len(missing))
		}
		return nil
	}); err != nil {
		return err
	}
	r.count(true, false)
	return nil
}
