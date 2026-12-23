package darops

import (
	"context"

	adminproto "github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/admin/proto"
)

func Upload(ctx context.Context, pkg adminproto.PackageServiceClient, req *adminproto.UploadDarRequest, on Synchronizers) ([]string, error) {
	var ids []string
	upload := func(synchronizerID *string) error {
		req.SynchronizerId = synchronizerID
		resp, err := pkg.UploadDar(ctx, req)
		ids = resp.GetDarIds()
		return err
	}
	if !req.GetVetAllPackages() {
		err := upload(nil)
		return ids, err
	}
	err := on.each(ctx, func(synchronizerID *string) error {
		if len(ids) == 0 {
			return upload(synchronizerID)
		}
		for _, id := range ids {
			if err := vet(ctx, pkg, id, req.GetSynchronizeVetting(), synchronizerID); err != nil {
				return err
			}
		}
		return nil
	})
	return ids, err
}

func Validate(ctx context.Context, pkg adminproto.PackageServiceClient, req *adminproto.ValidateDarRequest, on Synchronizers) (string, error) {
	var mainID string
	err := on.each(ctx, func(synchronizerID *string) error {
		req.SynchronizerId = synchronizerID
		resp, err := pkg.ValidateDar(ctx, req)
		mainID = resp.GetMainPackageId()
		return err
	})
	return mainID, err
}

func Vet(ctx context.Context, pkg adminproto.PackageServiceClient, mainID string, on Synchronizers) error {
	return on.each(ctx, func(synchronizerID *string) error {
		return vet(ctx, pkg, mainID, true, synchronizerID)
	})
}

func vet(ctx context.Context, pkg adminproto.PackageServiceClient, mainID string, synchronize bool, synchronizerID *string) error {
	_, err := pkg.VetDar(ctx, &adminproto.VetDarRequest{
		MainPackageId:  mainID,
		Synchronize:    synchronize,
		SynchronizerId: synchronizerID,
	})
	return err
}

func Unvet(ctx context.Context, pkg adminproto.PackageServiceClient, mainID string, on Synchronizers) error {
	return on.each(ctx, func(synchronizerID *string) error {
		_, err := pkg.UnvetDar(ctx, &adminproto.UnvetDarRequest{MainPackageId: mainID, SynchronizerId: synchronizerID})
		return err
	})
}
