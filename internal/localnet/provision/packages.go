package provision

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/dar"
	"github.com/bitdynamics-ab/canton-devkit/internal/dar/darbuild"
	"github.com/bitdynamics-ab/canton-devkit/internal/topology"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
)

type DAR struct {
	Name     string
	Path     string
	Main     string
	Packages []string
	Bytes    []byte
}

type BuildFunc func(ctx context.Context, dir string, all bool) error

func BuildWithDPM(ctx context.Context, dir string, all bool) error {
	tool, err := darbuild.Tool("auto")
	if err != nil {
		return err
	}
	return darbuild.Build(ctx, tool, dir, all)
}

func OpenDAR(path string) (DAR, error) {
	raw, err := dar.ReadDARFile(path)
	if err != nil {
		return DAR{}, err
	}
	info, err := dar.OpenBytes(raw)
	if err != nil {
		return DAR{}, fmt.Errorf("read %s: %w", path, err)
	}
	d := DAR{Name: darName(path), Path: path, Main: info.MainPackageID, Bytes: raw}
	for _, p := range info.Packages {
		d.Packages = append(d.Packages, p.PackageID)
	}
	return d, nil
}

func darName(path string) string {
	return filepath.Base(path[:len(path)-len(filepath.Ext(path))])
}

func shortID(id string) string {
	return id[:min(len(id), 12)]
}

func packageSteps(plan *types.TopologyPlan) int {
	n := len(plan.Vetting)
	for _, p := range plan.Packages {
		n += 1 + len(p.UploadTo)
	}
	return n
}

func (r *run) packages(ctx context.Context) error {
	for _, p := range r.plan.Packages {
		r.step("build " + p.Name)
		dars, err := r.packageDARs(ctx, p)
		if err != nil {
			return err
		}
		r.dars[p.Name] = dars
		for _, target := range p.UploadTo {
			r.step(target + "/" + p.Name)
			for _, d := range dars {
				if err := r.upload(ctx, target, d); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (r *run) packageDARs(ctx context.Context, p types.TopologyPackagePlan) ([]DAR, error) {
	paths := []string{p.Path}
	if p.Source == topology.PackageSourceDaml {
		built, err := r.build(ctx, p)
		if err != nil {
			return nil, err
		}
		paths = built
	}
	out := make([]DAR, 0, len(paths))
	for _, path := range paths {
		d, err := r.opts.OpenDAR(path)
		if err != nil {
			return nil, r.fail(Item{Kind: "dar", Subject: p.Name}, err)
		}
		out = append(out, d)
	}
	return out, nil
}

func (r *run) build(ctx context.Context, p types.TopologyPackagePlan) ([]string, error) {
	it := Item{Kind: "build", Subject: p.Name}
	found, err := topology.DiscoverDARs(p.Path)
	if err != nil {
		return nil, r.fail(it, err)
	}
	var stale []string
	for _, d := range found {
		s, err := darbuild.Stale(d.Path, packageDir(d.Path))
		if err != nil {
			return nil, r.fail(it, err)
		}
		if s {
			stale = append(stale, d.Name)
		}
	}
	paths := make([]string, 0, len(found))
	for _, d := range found {
		paths = append(paths, d.Path)
	}
	if len(stale) == 0 {
		it.Action = ActionExists
		it.Detail = fmt.Sprintf("%d DAR(s) up to date", len(found))
		r.record(it)
		return paths, nil
	}
	_, noPackage := os.Stat(filepath.Join(p.Path, "daml.yaml"))
	if err := r.opts.Build(ctx, p.Path, noPackage != nil); err != nil {
		return nil, r.fail(it, err)
	}
	for _, path := range paths {
		if _, err := os.Stat(path); err != nil {
			return nil, r.fail(it, fmt.Errorf("the build did not produce %s", path))
		}
	}
	it.Action = ActionCreated
	it.Detail = fmt.Sprintf("built %d DAR(s)", len(found))
	r.record(it)
	return paths, nil
}

func packageDir(darPath string) string {
	return filepath.Dir(filepath.Dir(filepath.Dir(darPath)))
}

func (r *run) upload(ctx context.Context, target string, d DAR) error {
	it := Item{Kind: "package", Node: target, Subject: d.Name}
	n, err := r.node(ctx, target)
	if err != nil {
		return r.fail(it, err)
	}
	var known bool
	if err := r.opts.Retry.Do(ctx, func(ctx context.Context) error {
		st, err := n.ledger.GetPackageStatus(ctx, d.Main)
		if err != nil {
			return err
		}
		known = st.GetPackageStatus() == lapiv2.PackageStatus_PACKAGE_STATUS_REGISTERED
		return nil
	}); err != nil {
		return r.fail(it, fmt.Errorf("look up package %s: %w", shortID(d.Main), err))
	}
	it.Detail = "main package " + shortID(d.Main)
	if known {
		it.Action = ActionExists
		r.record(it)
		return nil
	}
	if err := r.opts.Retry.Do(ctx, func(ctx context.Context) error {
		_, err := n.ledger.UploadDarFile(ctx, &adminv2.UploadDarFileRequest{
			DarFile:       d.Bytes,
			SubmissionId:  fmt.Sprintf("devkit-upload-%s-%s", r.opts.RunID, shortID(d.Main)),
			VettingChange: adminv2.UploadDarFileRequest_VETTING_CHANGE_DONT_VET_ANY_PACKAGES,
		})
		return err
	}); err != nil {
		return r.fail(it, fmt.Errorf("upload %s: %w", d.Path, err))
	}
	it.Action = ActionCreated
	r.record(it)
	return nil
}

func (r *run) vetting(ctx context.Context) error {
	for _, cell := range r.plan.Vetting {
		r.step(cell.Node + "/" + cell.Package + " on " + cell.Synchronizer)
		for _, d := range r.dars[cell.Package] {
			if err := r.vet(ctx, cell, d); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *run) vet(ctx context.Context, cell types.TopologyVetCell, d DAR) error {
	it := Item{Kind: "vetting", Node: cell.Node, Subject: d.Name + " on " + cell.Synchronizer}
	n, err := r.node(ctx, cell.Node)
	if err != nil {
		return r.fail(it, err)
	}
	sync := n.syncs[r.aliases[cell.Synchronizer]]
	if sync == "" {
		return r.fail(it, fmt.Errorf("%s is not connected to %s", cell.Node, cell.Synchronizer))
	}
	missing, err := r.unvetted(ctx, n, sync, d)
	if err != nil {
		return r.fail(it, err)
	}
	if len(missing) == 0 {
		it.Action = ActionExists
		it.Detail = fmt.Sprintf("%d packages vetted", len(d.Packages))
		r.record(it)
		return nil
	}
	if err := r.opts.Retry.Do(ctx, func(ctx context.Context) error {
		_, err := n.ledger.UpdateVettedPackages(ctx, ledger.VettingUpdate{SynchronizerID: sync, Vet: missing})
		return err
	}); err != nil {
		return r.fail(it, fmt.Errorf("vet %d packages: %w", len(missing), err))
	}
	if err := r.opts.Retry.Do(ctx, func(ctx context.Context) error {
		left, err := r.unvettedOnce(ctx, n, sync, d)
		if err != nil {
			return err
		}
		if len(left) > 0 {
			return pending("%d of %d packages are not vetted yet", len(left), len(d.Packages))
		}
		return nil
	}); err != nil {
		return r.fail(it, err)
	}
	it.Action = ActionCreated
	it.Detail = fmt.Sprintf("vetted %d of %d packages", len(missing), len(d.Packages))
	r.record(it)
	return nil
}

func (r *run) unvetted(ctx context.Context, n *node, sync string, d DAR) ([]string, error) {
	var out []string
	err := r.opts.Retry.Do(ctx, func(ctx context.Context) error {
		var err error
		out, err = r.unvettedOnce(ctx, n, sync, d)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("list the vetted packages: %w", err)
	}
	return out, nil
}

func vettedAt(p *lapiv2.VettedPackage, now time.Time) bool {
	if from := p.GetValidFromInclusive(); from != nil && now.Before(from.AsTime()) {
		return false
	}
	if until := p.GetValidUntilExclusive(); until != nil && !now.Before(until.AsTime()) {
		return false
	}
	return true
}

func (r *run) unvettedOnce(ctx context.Context, n *node, sync string, d DAR) ([]string, error) {
	rows, err := n.ledger.ListVettedPackages(ctx, ledger.VettedPackagesFilter{
		PackageIDs:      d.Packages,
		ParticipantIDs:  []string{n.id},
		SynchronizerIDs: []string{sync},
	})
	if err != nil {
		return nil, err
	}
	now := r.opts.Now()
	vetted := map[string]bool{}
	for _, row := range rows {
		if row.GetParticipantId() != n.id || row.GetSynchronizerId() != sync {
			continue
		}
		for _, p := range row.GetPackages() {
			if vettedAt(p, now) {
				vetted[p.GetPackageId()] = true
			}
		}
	}
	return slices.DeleteFunc(slices.Clone(d.Packages), func(id string) bool { return vetted[id] }), nil
}
