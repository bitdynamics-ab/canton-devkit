package ledger

import (
	"context"
	"fmt"

	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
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
