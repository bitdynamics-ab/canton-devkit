package darops

import (
	"context"
	"fmt"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	adminproto "github.com/bitdynamics-ab/canton-devkit/internal/canton/admin/proto"
	"github.com/bitdynamics-ab/canton-devkit/internal/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	"google.golang.org/grpc"
)

type DARContentsReader interface {
	GetDarContents(ctx context.Context, in *adminproto.GetDarContentsRequest, opts ...grpc.CallOption) (*adminproto.GetDarContentsResponse, error)
}

var _ DARContentsReader = adminproto.PackageServiceClient(nil)

type VettingRequest struct {
	State         *registry.State
	Participant   string
	MainID        string
	Synchronizers []string
	Vet           bool
	DryRun        bool
}

func UpdateVetting(ctx context.Context, pkg DARContentsReader, dial LedgerVetterDialer, req VettingRequest) ([]types.DARVettingChange, error) {
	vetter, closeFn, err := dial(ctx, req.State, req.Participant)
	if err != nil {
		return nil, err
	}
	defer func() { _ = closeFn() }()
	connected, err := vetter.ConnectedSynchronizersAll(ctx)
	if err != nil {
		return nil, fmt.Errorf("look up the synchronizers of %s: %w", req.Participant, err)
	}
	targets, err := vettingTargets(req, connected)
	if err != nil {
		return nil, err
	}
	ids, err := vettingPackages(ctx, pkg, req)
	if err != nil {
		return nil, err
	}
	preview, err := submitVetting(ctx, vetter, req, ids, targets, true)
	if req.DryRun {
		return preview, err
	}
	if err != nil {
		return nil, err
	}
	return submitVetting(ctx, vetter, req, ids, targets, false)
}

func vettingTargets(req VettingRequest, connected []ledger.ConnectedSynchronizer) ([]ledger.ConnectedSynchronizer, error) {
	if !req.Vet && len(req.Synchronizers) == 0 && len(connected) > 1 {
		return nil, &SynchronizerRequiredError{Participant: req.Participant, Connected: len(connected)}
	}
	return SelectSynchronizers(sortedSynchronizers(connected), req.Synchronizers)
}

func vettingPackages(ctx context.Context, pkg DARContentsReader, req VettingRequest) ([]string, error) {
	if !req.Vet {
		return []string{req.MainID}, nil
	}
	contents, err := pkg.GetDarContents(ctx, &adminproto.GetDarContentsRequest{MainPackageId: req.MainID})
	if err != nil {
		return nil, fmt.Errorf("read DAR %s: %w", req.MainID, err)
	}
	ids := make([]string, 0, len(contents.GetPackages()))
	for _, p := range contents.GetPackages() {
		ids = append(ids, p.GetPackageId())
	}
	return ids, nil
}

func submitVetting(ctx context.Context, vetter LedgerVetter, req VettingRequest, ids []string, targets []ledger.ConnectedSynchronizer, dryRun bool) ([]types.DARVettingChange, error) {
	verb := "vet"
	update := ledger.VettingUpdate{DryRun: dryRun, Vet: ids}
	if !req.Vet {
		verb = "unvet"
		update = ledger.VettingUpdate{DryRun: dryRun, Unvet: ids}
	}
	changes := make([]types.DARVettingChange, 0, len(targets))
	for _, s := range targets {
		update.SynchronizerID = s.ID
		resp, err := vetter.UpdateVettedPackages(ctx, update)
		if err != nil {
			return changes, fmt.Errorf("%s %s on %s: %w", verb, req.MainID, s.Alias, err)
		}
		past := resp.GetPastVettedPackages().GetPackages()
		next := resp.GetNewVettedPackages().GetPackages()
		changes = append(changes, types.DARVettingChange{
			Synchronizer: s.Alias,
			Added:        packageDiff(next, past),
			Removed:      packageDiff(past, next),
		})
	}
	return changes, nil
}

func packageDiff(a, b []*lapiv2.VettedPackage) []types.DARPackageRef {
	in := make(map[string]bool, len(b))
	for _, p := range b {
		in[p.GetPackageId()] = true
	}
	var out []types.DARPackageRef
	for _, p := range a {
		if !in[p.GetPackageId()] {
			out = append(out, types.DARPackageRef{PackageID: p.GetPackageId(), Name: p.GetPackageName(), Version: p.GetPackageVersion()})
		}
	}
	return out
}
