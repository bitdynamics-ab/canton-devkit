package darops

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
)

const (
	cannotPickSynchronizer = "PACKAGE_SERVICE_CANNOT_AUTODETECT_SYNCHRONIZER"
	synchronizerTimeout    = 10 * time.Second
)

type LedgerReader interface {
	GetParticipantId(ctx context.Context) (*adminv2.GetParticipantIdResponse, error)
	ConnectedSynchronizersAll(ctx context.Context) ([]ledger.ConnectedSynchronizer, error)
}

var _ LedgerReader = (*ledger.Client)(nil)

type LedgerDialer func(ctx context.Context, state *registry.State, participant string) (LedgerReader, func() error, error)

func DialLedger(ctx context.Context, state *registry.State, participant string) (LedgerReader, func() error, error) {
	client, err := DialLedgerClient(ctx, state, participant, "")
	if err != nil {
		return nil, nil, err
	}
	return client, client.Close, nil
}

func DialLedgerClient(ctx context.Context, state *registry.State, participant, token string) (*ledger.Client, error) {
	p, err := participants.Resolve(state, participant)
	if err != nil {
		return nil, err
	}
	port := p.Ports[registry.PortLedger]
	if port == 0 {
		return nil, fmt.Errorf("the Ledger API port of %s was not captured", p.Name)
	}
	if token == "" {
		token = p.Auth.JWT
	}
	if token == "" {
		return nil, &ErrNoCredential{Participant: p.Name}
	}
	return ledger.Dial(ctx, ledger.DialOptions{
		Endpoint:  "localhost:" + strconv.Itoa(port),
		Token:     ledger.StaticToken(token),
		PlainText: true,
	})
}

type Synchronizers func(ctx context.Context) ([]ledger.ConnectedSynchronizer, error)

func SynchronizersOf(state *registry.State, participant, token string) Synchronizers {
	return func(ctx context.Context) ([]ledger.ConnectedSynchronizer, error) {
		client, err := DialLedgerClient(ctx, state, participant, token)
		if err != nil {
			return nil, err
		}
		defer func() { _ = client.Close() }()
		ctx, cancel := context.WithTimeout(ctx, synchronizerTimeout)
		defer cancel()
		connected, err := client.ConnectedSynchronizersAll(ctx)
		if err != nil {
			return nil, fmt.Errorf("read the synchronizers of %s: %w", cmp.Or(participant, participants.Default(state)), err)
		}
		return connected, nil
	}
}

func (s Synchronizers) each(ctx context.Context, call func(synchronizerID *string) error) error {
	connected, unknown := s(ctx)
	if len(connected) < 2 {
		return explain(call(nil), unknown)
	}
	var errs []error
	for _, c := range connected {
		if err := call(&c.ID); err != nil {
			errs = append(errs, fmt.Errorf("on %s: %w", c.Alias, err))
		}
	}
	return errors.Join(errs...)
}

func (s Synchronizers) global(ctx context.Context) (*string, error) {
	connected, err := s(ctx)
	if len(connected) < 2 {
		return nil, err
	}
	for _, c := range connected {
		if c.Alias == registry.GlobalSynchronizerAlias {
			return &c.ID, nil
		}
	}
	return nil, nil
}

func explain(err, unknown error) error {
	if err == nil || unknown == nil || !strings.Contains(err.Error(), cannotPickSynchronizer) {
		return err
	}
	return fmt.Errorf("%w (%w)", err, unknown)
}
