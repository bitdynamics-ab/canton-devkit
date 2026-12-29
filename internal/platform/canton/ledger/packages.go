package ledger

import (
	"context"
	"fmt"
	"time"

	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
)

func (c *Client) ListPackages(ctx context.Context) (*lapiv2.ListPackagesResponse, error) {
	resp, err := c.pkg.ListPackages(ctx, &lapiv2.ListPackagesRequest{})
	if err != nil {
		return nil, fmt.Errorf("ledger.ListPackages: %w", err)
	}
	return resp, nil
}

func (c *Client) GetPackage(ctx context.Context, packageId string) (*lapiv2.GetPackageResponse, error) {
	resp, err := c.pkg.GetPackage(ctx, &lapiv2.GetPackageRequest{PackageId: packageId})
	if err != nil {
		return nil, fmt.Errorf("ledger.GetPackage(%q): %w", packageId, err)
	}
	return resp, nil
}

func (c *Client) GetPackageStatus(ctx context.Context, packageId string) (*lapiv2.GetPackageStatusResponse, error) {
	resp, err := c.pkg.GetPackageStatus(ctx, &lapiv2.GetPackageStatusRequest{PackageId: packageId})
	if err != nil {
		return nil, fmt.Errorf("ledger.GetPackageStatus(%q): %w", packageId, err)
	}
	return resp, nil
}

func (c *Client) VettedPackages(ctx context.Context, synchronizerIDs ...string) (map[string]bool, error) {
	self, err := c.GetParticipantId(ctx)
	if err != nil {
		return nil, err
	}
	request := &lapiv2.ListVettedPackagesRequest{
		TopologyStateFilter: &lapiv2.TopologyStateFilter{ParticipantIds: []string{self.GetParticipantId()}, SynchronizerIds: synchronizerIDs},
	}
	vetted, now := map[string]bool{}, time.Now()
	for {
		page, err := c.pkg.ListVettedPackages(ctx, request)
		if err != nil {
			return nil, fmt.Errorf("ledger.ListVettedPackages: %w", err)
		}
		for _, synchronizer := range page.GetVettedPackages() {
			for _, p := range synchronizer.GetPackages() {
				if validAt(p, now) {
					vetted[p.GetPackageId()] = true
				}
			}
		}
		if request.PageToken = page.GetNextPageToken(); request.PageToken == "" {
			return vetted, nil
		}
	}
}

func validAt(p *lapiv2.VettedPackage, now time.Time) bool {
	from, until := p.GetValidFromInclusive(), p.GetValidUntilExclusive()
	return (from == nil || !now.Before(from.AsTime())) && (until == nil || now.Before(until.AsTime()))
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
		return fmt.Errorf("ledger.UpdateVettedPackages: %w", err)
	}
	return nil
}
