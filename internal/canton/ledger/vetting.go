package ledger

import (
	"context"
	"fmt"

	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
)

const vettedPackagesPageSize = 100

type VettedPackagesFilter struct {
	PackageIDs          []string
	PackageNamePrefixes []string
	ParticipantIDs      []string
	SynchronizerIDs     []string
}

func (c *Client) ListVettedPackages(ctx context.Context, filter VettedPackagesFilter) ([]*lapiv2.VettedPackages, error) {
	req := &lapiv2.ListVettedPackagesRequest{PageSize: vettedPackagesPageSize}
	if len(filter.PackageIDs) > 0 || len(filter.PackageNamePrefixes) > 0 {
		req.PackageMetadataFilter = &lapiv2.PackageMetadataFilter{
			PackageIds:          filter.PackageIDs,
			PackageNamePrefixes: filter.PackageNamePrefixes,
		}
	}
	if len(filter.ParticipantIDs) > 0 || len(filter.SynchronizerIDs) > 0 {
		req.TopologyStateFilter = &lapiv2.TopologyStateFilter{
			ParticipantIds:  filter.ParticipantIDs,
			SynchronizerIds: filter.SynchronizerIDs,
		}
	}
	var out []*lapiv2.VettedPackages
	seen := map[string]bool{}
	for {
		resp, err := c.pkg.ListVettedPackages(ctx, req)
		if err != nil {
			return nil, fmt.Errorf("ledger.ListVettedPackages: %w", err)
		}
		out = append(out, resp.GetVettedPackages()...)
		next := resp.GetNextPageToken()
		if next == "" {
			return out, nil
		}
		if seen[next] {
			return nil, fmt.Errorf("ledger.ListVettedPackages: page token %q repeated", next)
		}
		seen[next] = true
		req.PageToken = next
	}
}

type VettingUpdate struct {
	SynchronizerID string
	DryRun         bool
	Vet            []string
	Unvet          []string
}

func (c *Client) UpdateVettedPackages(ctx context.Context, u VettingUpdate) (*adminv2.UpdateVettedPackagesResponse, error) {
	req := &adminv2.UpdateVettedPackagesRequest{SynchronizerId: u.SynchronizerID, DryRun: u.DryRun}
	if len(u.Vet) > 0 {
		req.Changes = append(req.Changes, &adminv2.VettedPackagesChange{
			Operation: &adminv2.VettedPackagesChange_Vet_{Vet: &adminv2.VettedPackagesChange_Vet{Packages: packageRefs(u.Vet)}},
		})
	}
	if len(u.Unvet) > 0 {
		req.Changes = append(req.Changes, &adminv2.VettedPackagesChange{
			Operation: &adminv2.VettedPackagesChange_Unvet_{Unvet: &adminv2.VettedPackagesChange_Unvet{Packages: packageRefs(u.Unvet)}},
		})
	}
	if len(req.Changes) == 0 {
		return nil, fmt.Errorf("ledger.UpdateVettedPackages: no packages to vet or unvet")
	}
	resp, err := c.packageMgmt.UpdateVettedPackages(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("ledger.UpdateVettedPackages: %w", err)
	}
	return resp, nil
}

func packageRefs(ids []string) []*adminv2.VettedPackagesRef {
	refs := make([]*adminv2.VettedPackagesRef, 0, len(ids))
	for _, id := range ids {
		refs = append(refs, &adminv2.VettedPackagesRef{PackageId: id})
	}
	return refs
}
