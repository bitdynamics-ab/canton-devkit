package darops

import (
	"context"
	"fmt"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/admin"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	adminproto "github.com/digital-asset/dazl-client/v8/go/api/com/digitalasset/canton/admin/participant/v30"
)

type DARRef struct {
	Name    string
	Version string
}

func (d DARRef) String() string { return d.Name + "-" + d.Version }

type PackageAdmin interface {
	PackageLister
	Uploader
}

var _ PackageAdmin = adminproto.PackageServiceClient(nil)

type AdminDialer func(ctx context.Context, cfg admin.Config) (PackageAdmin, func() error, error)

func DialPackageAdmin(ctx context.Context, cfg admin.Config) (PackageAdmin, func() error, error) {
	client, err := admin.Connect(ctx, cfg)
	if err != nil {
		return nil, func() error { return nil }, err
	}
	return client.Package, client.Close, nil
}

type VetStage string

const (
	StageUploading VetStage = "uploading"
	StageVetted    VetStage = "vetted"
)

type VetEvent struct {
	Stage VetStage
	Role  string
	Host  string
	DAR   DARRef
}

type VetRequest struct {
	State       *registry.State
	Roles       []string
	DARs        []DARRef
	Load        func(DARRef) ([]byte, error)
	Description string
	OnEvent     func(VetEvent)
}

func EnsureVetted(ctx context.Context, dial AdminDialer, req VetRequest) ([]string, error) {
	roles := req.Roles
	if len(roles) == 0 {
		roles = participants.Names(req.State)
	}
	done := make([]string, 0, len(roles))
	for _, role := range roles {
		cfg, err := ResolveParticipant(req.State, role, "", true)
		if err != nil {
			return nil, fmt.Errorf("resolve participant %s: %w", role, err)
		}
		if err := vetOne(ctx, dial, cfg, role, req); err != nil {
			return nil, err
		}
		done = append(done, role)
	}
	return done, nil
}

func vetOne(ctx context.Context, dial AdminDialer, cfg admin.Config, role string, req VetRequest) error {
	client, closeFn, err := dial(ctx, cfg)
	if err != nil {
		return fmt.Errorf("dial %s (%s): %w", role, cfg.Host, err)
	}
	defer func() { _ = closeFn() }()

	stored, err := storedDARs(ctx, client)
	if err != nil {
		return fmt.Errorf("list DARs on %s (%s): %w", role, cfg.Host, err)
	}

	on := SynchronizersOf(req.State, role, "").once()
	missing := make([]DARRef, 0, len(req.DARs))
	for _, d := range req.DARs {
		mainID, ok := stored[d]
		if !ok {
			missing = append(missing, d)
			continue
		}
		if connected, err := on(ctx); err == nil && len(connected) == 1 {
			continue
		}
		if err := Vet(ctx, client, mainID, on); err != nil {
			return fmt.Errorf("vet %s on %s (%s): %w", d, role, cfg.Host, err)
		}
	}
	if len(missing) == 0 {
		return nil
	}

	for _, d := range missing {
		data, err := req.Load(d)
		if err != nil {
			return err
		}
		emit(req.OnEvent, VetEvent{Stage: StageUploading, Role: role, Host: cfg.Host, DAR: d})
		upload := &adminproto.UploadDarRequest_UploadDarData{Bytes: data}
		if req.Description != "" {
			desc := req.Description
			upload.Description = &desc
		}
		if _, err := Upload(ctx, client, &adminproto.UploadDarRequest{
			Dars:               []*adminproto.UploadDarRequest_UploadDarData{upload},
			VetAllPackages:     true,
			SynchronizeVetting: true,
		}, on); err != nil {
			return fmt.Errorf("upload %s on %s (%s): %w", d, role, cfg.Host, err)
		}
	}

	stored, err = storedDARs(ctx, client)
	if err != nil {
		return fmt.Errorf("re-list DARs on %s (%s) after upload: %w", role, cfg.Host, err)
	}
	for _, d := range missing {
		if _, ok := stored[d]; !ok {
			return fmt.Errorf("%s is not vetted on %s (%s) after upload", d, role, cfg.Host)
		}
		emit(req.OnEvent, VetEvent{Stage: StageVetted, Role: role, Host: cfg.Host, DAR: d})
	}
	return nil
}

func storedDARs(ctx context.Context, lister PackageLister) (map[DARRef]string, error) {
	resp, err := lister.ListDars(ctx, &adminproto.ListDarsRequest{})
	if err != nil {
		return nil, err
	}
	stored := make(map[DARRef]string, len(resp.GetDars()))
	for _, d := range resp.GetDars() {
		stored[DARRef{Name: d.GetName(), Version: d.GetVersion()}] = d.GetMain()
	}
	return stored, nil
}

func emit(fn func(VetEvent), ev VetEvent) {
	if fn != nil {
		fn(ev)
	}
}
