package darops

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
)

const cannotAutodetect = "PACKAGE_SERVICE_CANNOT_AUTODETECT_SYNCHRONIZER"

type LedgerReader interface {
	GetParticipantId(ctx context.Context) (*adminv2.GetParticipantIdResponse, error)
	ConnectedSynchronizersAll(ctx context.Context) ([]ledger.ConnectedSynchronizer, error)
	ListVettedPackages(ctx context.Context, filter ledger.VettedPackagesFilter) ([]*lapiv2.VettedPackages, error)
}

var _ LedgerReader = (*ledger.Client)(nil)

type LedgerDialer func(ctx context.Context, state *registry.State, participant string) (LedgerReader, func() error, error)

type LedgerVetter interface {
	LedgerReader
	UpdateVettedPackages(ctx context.Context, u ledger.VettingUpdate) (*adminv2.UpdateVettedPackagesResponse, error)
}

var _ LedgerVetter = (*ledger.Client)(nil)

type LedgerVetterDialer func(ctx context.Context, state *registry.State, participant string) (LedgerVetter, func() error, error)

func DialLedger(ctx context.Context, state *registry.State, participant string) (LedgerReader, func() error, error) {
	client, err := dialLedgerClient(ctx, state, participant)
	if err != nil {
		return nil, nil, err
	}
	return client, client.Close, nil
}

func DialLedgerVetter(ctx context.Context, state *registry.State, participant string) (LedgerVetter, func() error, error) {
	client, err := dialLedgerClient(ctx, state, participant)
	if err != nil {
		return nil, nil, err
	}
	return client, client.Close, nil
}

func dialLedgerClient(ctx context.Context, state *registry.State, participant string) (*ledger.Client, error) {
	p, err := participants.Resolve(state, participant)
	if err != nil {
		return nil, err
	}
	port := p.Ports[registry.PortLedger]
	if port == 0 {
		return nil, fmt.Errorf("ledger port not recorded for participant %s", p.Name)
	}
	if p.Auth.JWT == "" {
		return nil, &ErrNoCredential{Participant: p.Name}
	}
	return ledger.Dial(ctx, ledger.DialOptions{
		Endpoint:  "localhost:" + strconv.Itoa(port),
		Token:     ledger.StaticToken(p.Auth.JWT),
		PlainText: true,
	})
}

func ConnectedSynchronizers(ctx context.Context, dial LedgerDialer, state *registry.State, participant string) ([]ledger.ConnectedSynchronizer, error) {
	reader, closeFn, err := dial(ctx, state, participant)
	if err != nil {
		return nil, err
	}
	defer func() { _ = closeFn() }()
	return reader.ConnectedSynchronizersAll(ctx)
}

func SelectSynchronizers(connected []ledger.ConnectedSynchronizer, refs []string) ([]ledger.ConnectedSynchronizer, error) {
	if len(refs) == 0 {
		return connected, nil
	}
	out := make([]ledger.ConnectedSynchronizer, 0, len(refs))
	seen := map[string]bool{}
	for _, ref := range refs {
		s, err := ledger.ResolveSynchronizer(connected, ref)
		if err != nil {
			return nil, err
		}
		if !seen[s.ID] {
			seen[s.ID] = true
			out = append(out, s)
		}
	}
	return out, nil
}

func UploadTargets(ctx context.Context, dial LedgerDialer, state *registry.State, participant string, refs []string) ([]ledger.ConnectedSynchronizer, error) {
	connected, err := ConnectedSynchronizers(ctx, dial, state, participant)
	if err != nil {
		if len(refs) == 0 {
			return nil, nil
		}
		return nil, fmt.Errorf("look up the synchronizers of %s: %w", participant, err)
	}
	return SelectSynchronizers(connected, refs)
}

func SynchronizersByID(refs []string) []ledger.ConnectedSynchronizer {
	out := make([]ledger.ConnectedSynchronizer, 0, len(refs))
	for _, ref := range refs {
		out = append(out, ledger.ConnectedSynchronizer{Alias: ref, ID: ref})
	}
	return out
}

func Aliases(targets []ledger.ConnectedSynchronizer) []string {
	out := make([]string, 0, len(targets))
	for _, s := range targets {
		out = append(out, s.Alias)
	}
	return out
}

type SynchronizerRequiredError struct {
	Participant string
	Connected   int
	Err         error
}

func (e *SynchronizerRequiredError) Error() string {
	count := "more than one synchronizer"
	if e.Connected > 1 {
		count = strconv.Itoa(e.Connected) + " synchronizers"
	}
	return fmt.Sprintf("%s is connected to %s; pass `--synchronizer`", e.Participant, count)
}

func (e *SynchronizerRequiredError) Unwrap() error { return e.Err }

func WithSynchronizerHint(participant string, err error) error {
	if err == nil || !strings.Contains(err.Error(), cannotAutodetect) {
		return err
	}
	return &SynchronizerRequiredError{Participant: participant, Err: err}
}

func vettedOn(ctx context.Context, reader LedgerReader, participantID string, mainIDs []string, targets []ledger.ConnectedSynchronizer, now time.Time) (map[string]map[string]bool, error) {
	out := map[string]map[string]bool{}
	if len(mainIDs) == 0 || len(targets) == 0 {
		return out, nil
	}
	ids := make([]string, 0, len(targets))
	for _, s := range targets {
		ids = append(ids, s.ID)
	}
	rows, err := reader.ListVettedPackages(ctx, ledger.VettedPackagesFilter{
		PackageIDs:      mainIDs,
		ParticipantIDs:  []string{participantID},
		SynchronizerIDs: ids,
	})
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if row.GetParticipantId() != participantID {
			continue
		}
		for _, p := range row.GetPackages() {
			if !vettedAt(p, now) {
				continue
			}
			if out[p.GetPackageId()] == nil {
				out[p.GetPackageId()] = map[string]bool{}
			}
			out[p.GetPackageId()][row.GetSynchronizerId()] = true
		}
	}
	return out, nil
}

func vettedAt(p *lapiv2.VettedPackage, now time.Time) bool {
	if from := p.GetValidFromInclusive(); from != nil && now.Before(from.AsTime()) {
		return false
	}
	if until := p.GetValidUntilExclusive(); until != nil && !now.Before(until.AsTime()) {
		return false
	}
	return true
}
