package ledger

import (
	"context"
	"fmt"

	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
)

const vettedPackagesPageSize = 100

type VettedPackagesFilter struct {
	PackageIDs      []string
	ParticipantIDs  []string
	SynchronizerIDs []string
}

func (c *Client) ListVettedPackages(ctx context.Context, filter VettedPackagesFilter) ([]*lapiv2.VettedPackages, error) {
	req := &lapiv2.ListVettedPackagesRequest{
		PackageMetadataFilter: &lapiv2.PackageMetadataFilter{PackageIds: filter.PackageIDs},
		TopologyStateFilter:   &lapiv2.TopologyStateFilter{ParticipantIds: filter.ParticipantIDs, SynchronizerIds: filter.SynchronizerIDs},
		PageSize:              vettedPackagesPageSize,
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

func (c *Client) VetPackages(ctx context.Context, synchronizerID string, packageIDs []string) error {
	refs := make([]*adminv2.VettedPackagesRef, 0, len(packageIDs))
	for _, id := range packageIDs {
		refs = append(refs, &adminv2.VettedPackagesRef{PackageId: id})
	}
	if _, err := c.packageMgmt.UpdateVettedPackages(ctx, &adminv2.UpdateVettedPackagesRequest{
		SynchronizerId: synchronizerID,
		Changes: []*adminv2.VettedPackagesChange{{
			Operation: &adminv2.VettedPackagesChange_Vet_{Vet: &adminv2.VettedPackagesChange_Vet{Packages: refs}},
		}},
	}); err != nil {
		return fmt.Errorf("ledger.VetPackages: %w", err)
	}
	return nil
}
