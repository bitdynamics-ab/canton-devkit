package darops

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	adminproto "github.com/digital-asset/dazl-client/v8/go/api/com/digitalasset/canton/admin/participant/v30"
	"google.golang.org/grpc"
)

const (
	needsSynchronizerCode = "PACKAGE_SERVICE_CANNOT_AUTODETECT_SYNCHRONIZER"
	synchronizersTimeout  = 3 * time.Second
)

type Synchronizer struct {
	Alias string
	ID    string
}

type Synchronizers func(ctx context.Context) ([]Synchronizer, error)

func SynchronizersOf(state *registry.State, validator, token string) Synchronizers {
	return func(ctx context.Context) ([]Synchronizer, error) {
		p, err := participants.Resolve(state, validator)
		if err != nil {
			return nil, err
		}
		port := p.Ports[registry.PortLedger]
		if port == 0 {
			return nil, fmt.Errorf("the ledger port of %s is not recorded", p.Name)
		}
		client, err := ledger.Dial(ctx, ledger.DialOptions{
			Endpoint:  "localhost:" + strconv.Itoa(port),
			Token:     ledger.StaticToken(cmp.Or(token, p.Auth.JWT)),
			PlainText: true,
		})
		if err != nil {
			return nil, err
		}
		defer func() { _ = client.Close() }()
		ctx, cancel := context.WithTimeout(ctx, synchronizersTimeout)
		defer cancel()
		connected, err := client.ParticipantSynchronizers(ctx)
		if err != nil {
			return nil, fmt.Errorf("read the synchronizers of %s: %w", p.Name, err)
		}
		var out []Synchronizer
		for _, s := range connected.GetConnectedSynchronizers() {
			out = append(out, Synchronizer{Alias: s.GetSynchronizerAlias(), ID: s.GetSynchronizerId()})
		}
		return out, nil
	}
}

func (s Synchronizers) once() Synchronizers {
	var (
		read      sync.Once
		connected []Synchronizer
		err       error
	)
	return func(ctx context.Context) ([]Synchronizer, error) {
		read.Do(func() { connected, err = s(ctx) })
		return connected, err
	}
}

func (s Synchronizers) each(ctx context.Context, call func(synchronizerID *string) error) error {
	connected, unknown := s(ctx)
	if len(connected) < 2 {
		err := call(nil)
		if err != nil && unknown != nil && strings.Contains(err.Error(), needsSynchronizerCode) {
			return fmt.Errorf("%w (%w)", err, unknown)
		}
		return err
	}
	var errs []error
	for _, c := range connected {
		if err := call(&c.ID); err != nil {
			errs = append(errs, fmt.Errorf("on %s: %w", cmp.Or(c.Alias, c.ID), err))
		}
	}
	return errors.Join(errs...)
}

type Uploader interface {
	UploadDar(ctx context.Context, in *adminproto.UploadDarRequest, opts ...grpc.CallOption) (*adminproto.UploadDarResponse, error)
	VetDar(ctx context.Context, in *adminproto.VetDarRequest, opts ...grpc.CallOption) (*adminproto.VetDarResponse, error)
}

func Upload(ctx context.Context, pkg Uploader, req *adminproto.UploadDarRequest, on Synchronizers) ([]string, error) {
	var ids []string
	upload := func(synchronizerID *string) error {
		resp, err := pkg.UploadDar(ctx, &adminproto.UploadDarRequest{
			Dars:               req.GetDars(),
			VetAllPackages:     req.GetVetAllPackages(),
			SynchronizeVetting: req.GetSynchronizeVetting(),
			SynchronizerId:     synchronizerID,
		})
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
		var errs []error
		for _, id := range ids {
			errs = append(errs, vet(ctx, pkg, id, req.GetSynchronizeVetting(), synchronizerID))
		}
		return errors.Join(errs...)
	})
	return ids, err
}

func Validate(ctx context.Context, pkg adminproto.PackageServiceClient, req *adminproto.ValidateDarRequest, on Synchronizers) (string, error) {
	var mainID string
	err := on.each(ctx, func(synchronizerID *string) error {
		resp, err := pkg.ValidateDar(ctx, &adminproto.ValidateDarRequest{
			Data: req.GetData(), Filename: req.GetFilename(), SynchronizerId: synchronizerID,
		})
		mainID = cmp.Or(resp.GetMainPackageId(), mainID)
		return err
	})
	return mainID, err
}

func vet(ctx context.Context, pkg Uploader, mainID string, synchronize bool, synchronizerID *string) error {
	_, err := pkg.VetDar(ctx, &adminproto.VetDarRequest{MainPackageId: mainID, Synchronize: synchronize, SynchronizerId: synchronizerID})
	return err
}

func Vet(ctx context.Context, pkg Uploader, mainID string, on Synchronizers) error {
	return on.each(ctx, func(synchronizerID *string) error { return vet(ctx, pkg, mainID, true, synchronizerID) })
}

func Unvet(ctx context.Context, pkg adminproto.PackageServiceClient, mainID string, on Synchronizers) error {
	return on.each(ctx, func(synchronizerID *string) error {
		_, err := pkg.UnvetDar(ctx, &adminproto.UnvetDarRequest{MainPackageId: mainID, SynchronizerId: synchronizerID})
		return err
	})
}
