package darops

import (
	"context"
	"fmt"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/canton/admin"
	adminproto "github.com/bitdynamics-ab/canton-devkit/internal/canton/admin/proto"
	"github.com/bitdynamics-ab/canton-devkit/internal/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
)

type DARRef struct {
	Name    string
	Version string
}

func (d DARRef) String() string { return d.Name + "-" + d.Version }

type PackageAdmin interface {
	PackageLister
	DARUploader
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
	Stage         VetStage
	Role          string
	Host          string
	DAR           DARRef
	Synchronizers []string
}

type VetRequest struct {
	State         *registry.State
	Roles         []string
	DARs          []DARRef
	Synchronizers []string
	Load          func(DARRef) ([]byte, error)
	Description   string
	OnEvent       func(VetEvent)
}

type Dialers struct {
	Admin  AdminDialer
	Ledger LedgerDialer
}

func EnsureVetted(ctx context.Context, dial Dialers, req VetRequest) ([]string, error) {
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

func vetOne(ctx context.Context, dial Dialers, cfg admin.Config, role string, req VetRequest) error {
	client, closeFn, err := dial.Admin(ctx, cfg)
	if err != nil {
		return fmt.Errorf("dial %s (%s): %w", role, cfg.Host, err)
	}
	defer func() { _ = closeFn() }()

	reader, closeLedger, err := dial.Ledger(ctx, req.State, role)
	if err != nil {
		return vetOnOnlySynchronizer(ctx, client, cfg, role, req)
	}
	defer func() { _ = closeLedger() }()
	connected, err := reader.ConnectedSynchronizersAll(ctx)
	if err != nil || len(connected) <= 1 {
		return vetOnOnlySynchronizer(ctx, client, cfg, role, req)
	}
	targets, err := SelectSynchronizers(connected, req.Synchronizers)
	if err != nil {
		return fmt.Errorf("%s: %w", role, err)
	}
	return vetPerSynchronizer(ctx, client, reader, cfg, role, targets, req)
}

func vetOnOnlySynchronizer(ctx context.Context, client PackageAdmin, cfg admin.Config, role string, req VetRequest) error {
	present, err := darMains(ctx, client)
	if err != nil {
		return fmt.Errorf("list DARs on %s (%s): %w", role, cfg.Host, err)
	}
	missing := make([]DARRef, 0, len(req.DARs))
	for _, d := range req.DARs {
		if _, ok := present[d]; !ok {
			missing = append(missing, d)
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
		if _, err := Upload(ctx, client, UploadRequest{
			DARs:        []DARFile{{Bytes: data, Description: req.Description}},
			Vet:         true,
			Synchronize: true,
		}); err != nil {
			return fmt.Errorf("upload %s on %s (%s): %w", d, role, cfg.Host, WithSynchronizerHint(role, err))
		}
	}
	present, err = darMains(ctx, client)
	if err != nil {
		return fmt.Errorf("re-list DARs on %s (%s) after upload: %w", role, cfg.Host, err)
	}
	for _, d := range missing {
		if _, ok := present[d]; !ok {
			return fmt.Errorf("%s is not vetted on %s (%s) after upload", d, role, cfg.Host)
		}
		emit(req.OnEvent, VetEvent{Stage: StageVetted, Role: role, Host: cfg.Host, DAR: d})
	}
	return nil
}

func vetPerSynchronizer(ctx context.Context, client PackageAdmin, reader LedgerReader, cfg admin.Config, role string, targets []ledger.ConnectedSynchronizer, req VetRequest) error {
	pid, err := reader.GetParticipantId(ctx)
	if err != nil {
		return fmt.Errorf("participant id of %s: %w", role, err)
	}
	participantID := pid.GetParticipantId()
	present, err := darMains(ctx, client)
	if err != nil {
		return fmt.Errorf("list DARs on %s (%s): %w", role, cfg.Host, err)
	}
	mains := make([]string, 0, len(req.DARs))
	for _, d := range req.DARs {
		if id, ok := present[d]; ok {
			mains = append(mains, id)
		}
	}
	vetted, err := vettedOn(ctx, reader, participantID, mains, targets, time.Now())
	if err != nil {
		return fmt.Errorf("list vetted packages on %s: %w", role, err)
	}

	type pending struct {
		dar     DARRef
		main    string
		missing []ledger.ConnectedSynchronizer
	}
	var todo []pending
	for _, d := range req.DARs {
		main, uploaded := present[d]
		var missing []ledger.ConnectedSynchronizer
		for _, s := range targets {
			if !uploaded || !vetted[main][s.ID] {
				missing = append(missing, s)
			}
		}
		if len(missing) == 0 {
			continue
		}
		emit(req.OnEvent, VetEvent{Stage: StageUploading, Role: role, Host: cfg.Host, DAR: d, Synchronizers: Aliases(missing)})
		if uploaded {
			for _, s := range missing {
				if err := vetOn(ctx, client, []string{main}, s, true); err != nil {
					return fmt.Errorf("%s on %s (%s): %w", d, role, cfg.Host, err)
				}
			}
		} else {
			data, err := req.Load(d)
			if err != nil {
				return err
			}
			res, err := Upload(ctx, client, UploadRequest{
				DARs:          []DARFile{{Bytes: data, Description: req.Description}},
				Vet:           true,
				Synchronize:   true,
				Synchronizers: missing,
			})
			if err != nil {
				return fmt.Errorf("upload %s on %s (%s): %w", d, role, cfg.Host, err)
			}
			if len(res.DarIDs) > 0 {
				main = res.DarIDs[0]
			}
		}
		todo = append(todo, pending{dar: d, main: main, missing: missing})
	}
	if len(todo) == 0 {
		return nil
	}

	mains = mains[:0]
	for _, p := range todo {
		mains = append(mains, p.main)
	}
	vetted, err = vettedOn(ctx, reader, participantID, mains, targets, time.Now())
	if err != nil {
		return fmt.Errorf("re-list vetted packages on %s after upload: %w", role, err)
	}
	for _, p := range todo {
		for _, s := range p.missing {
			if !vetted[p.main][s.ID] {
				return fmt.Errorf("%s is not vetted on %s@%s (%s) after upload", p.dar, role, s.Alias, cfg.Host)
			}
		}
		emit(req.OnEvent, VetEvent{Stage: StageVetted, Role: role, Host: cfg.Host, DAR: p.dar, Synchronizers: Aliases(p.missing)})
	}
	return nil
}

func darMains(ctx context.Context, lister PackageLister) (map[DARRef]string, error) {
	resp, err := lister.ListDars(ctx, &adminproto.ListDarsRequest{})
	if err != nil {
		return nil, err
	}
	out := make(map[DARRef]string, len(resp.GetDars()))
	for _, d := range resp.GetDars() {
		out[DARRef{Name: d.GetName(), Version: d.GetVersion()}] = d.GetMain()
	}
	return out, nil
}

func emit(fn func(VetEvent), ev VetEvent) {
	if fn != nil {
		fn(ev)
	}
}
