package darops

import (
	"context"
	"fmt"

	adminproto "github.com/bitdynamics-ab/canton-devkit/internal/canton/admin/proto"
	"github.com/bitdynamics-ab/canton-devkit/internal/canton/ledger"
	"google.golang.org/grpc"
)

type DARUploader interface {
	UploadDar(ctx context.Context, in *adminproto.UploadDarRequest, opts ...grpc.CallOption) (*adminproto.UploadDarResponse, error)
	VetDar(ctx context.Context, in *adminproto.VetDarRequest, opts ...grpc.CallOption) (*adminproto.VetDarResponse, error)
}

type DARValidator interface {
	ValidateDar(ctx context.Context, in *adminproto.ValidateDarRequest, opts ...grpc.CallOption) (*adminproto.ValidateDarResponse, error)
}

var (
	_ DARUploader  = adminproto.PackageServiceClient(nil)
	_ DARValidator = adminproto.PackageServiceClient(nil)
)

type DARFile struct {
	Bytes       []byte
	Description string
}

type UploadRequest struct {
	DARs          []DARFile
	Vet           bool
	Synchronize   bool
	Synchronizers []ledger.ConnectedSynchronizer
}

type UploadResult struct {
	DarIDs        []string
	Synchronizers []string
}

func Upload(ctx context.Context, pkg DARUploader, req UploadRequest) (UploadResult, error) {
	upload := &adminproto.UploadDarRequest{VetAllPackages: req.Vet, SynchronizeVetting: req.Synchronize}
	for _, d := range req.DARs {
		data := &adminproto.UploadDarRequest_UploadDarData{Bytes: d.Bytes}
		if d.Description != "" {
			desc := d.Description
			data.Description = &desc
		}
		upload.Dars = append(upload.Dars, data)
	}
	var targets []ledger.ConnectedSynchronizer
	if req.Vet {
		targets = req.Synchronizers
	}
	if len(targets) > 0 {
		upload.SynchronizerId = &targets[0].ID
	}
	resp, err := pkg.UploadDar(ctx, upload)
	if err != nil {
		return UploadResult{}, err
	}
	res := UploadResult{DarIDs: resp.GetDarIds()}
	for i, s := range targets {
		if i > 0 {
			if err := vetOn(ctx, pkg, res.DarIDs, s, req.Synchronize); err != nil {
				return res, err
			}
		}
		res.Synchronizers = append(res.Synchronizers, s.Alias)
	}
	return res, nil
}

func vetOn(ctx context.Context, pkg DARUploader, mainIDs []string, s ledger.ConnectedSynchronizer, synchronize bool) error {
	for _, id := range mainIDs {
		syncID := s.ID
		if _, err := pkg.VetDar(ctx, &adminproto.VetDarRequest{
			MainPackageId:  id,
			Synchronize:    synchronize,
			SynchronizerId: &syncID,
		}); err != nil {
			return fmt.Errorf("vet %s on %s: %w", id, s.Alias, err)
		}
	}
	return nil
}

func Validate(ctx context.Context, pkg DARValidator, data []byte, filename string, targets []ledger.ConnectedSynchronizer) (string, error) {
	if len(targets) == 0 {
		resp, err := pkg.ValidateDar(ctx, &adminproto.ValidateDarRequest{Data: data, Filename: filename})
		if err != nil {
			return "", err
		}
		return resp.GetMainPackageId(), nil
	}
	var main string
	for _, s := range targets {
		syncID := s.ID
		resp, err := pkg.ValidateDar(ctx, &adminproto.ValidateDarRequest{Data: data, Filename: filename, SynchronizerId: &syncID})
		if err != nil {
			return "", fmt.Errorf("validate on %s: %w", s.Alias, err)
		}
		main = resp.GetMainPackageId()
	}
	return main, nil
}

type DARUnvetter interface {
	UnvetDar(ctx context.Context, in *adminproto.UnvetDarRequest, opts ...grpc.CallOption) (*adminproto.UnvetDarResponse, error)
}

var _ DARUnvetter = adminproto.PackageServiceClient(nil)

func Unvet(ctx context.Context, pkg DARUnvetter, mainID string, targets []ledger.ConnectedSynchronizer) ([]string, error) {
	if len(targets) == 0 {
		_, err := pkg.UnvetDar(ctx, &adminproto.UnvetDarRequest{MainPackageId: mainID})
		return nil, err
	}
	done := make([]string, 0, len(targets))
	for _, s := range targets {
		syncID := s.ID
		if _, err := pkg.UnvetDar(ctx, &adminproto.UnvetDarRequest{MainPackageId: mainID, SynchronizerId: &syncID}); err != nil {
			return done, fmt.Errorf("unvet on %s: %w", s.Alias, err)
		}
		done = append(done, s.Alias)
	}
	return done, nil
}
