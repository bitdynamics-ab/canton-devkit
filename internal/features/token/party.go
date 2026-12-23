package token

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

var validAlias = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)

var (
	ErrAliasInvalid = errors.New("invalid party alias")
	ErrAliasInUse   = errors.New("party alias already registered")
	ErrAliasUnknown = errors.New("party alias not registered")
)

type PartyOptions struct {
	Instance string
	Alias    string
	Endpoint string
	Token    string
	Role     string
	Insecure bool
}

func RunPartyNew(ctx context.Context, deps Deps, opts PartyOptions) (*registry.PartyRef, error) {
	if !validAlias.MatchString(opts.Alias) {
		return nil, fmt.Errorf("%w: %q must be lowercase — a letter a-z followed by lowercase letters, digits or hyphens",
			ErrAliasInvalid, opts.Alias)
	}

	ref, err := deps.PutParty(opts.Instance, func(state *registry.State) (registry.PartyRef, error) {
		return allocateParty(ctx, state, opts)
	})
	if err != nil {
		return nil, err
	}
	return &ref, nil
}

func allocateParty(ctx context.Context, state *registry.State, opts PartyOptions) (registry.PartyRef, error) {
	if _, dup := state.Parties[opts.Alias]; dup {
		return registry.PartyRef{}, fmt.Errorf("%w: %q", ErrAliasInUse, opts.Alias)
	}

	conn := LedgerConn{
		Endpoint: opts.Endpoint, Token: opts.Token,
		Insecure: opts.Insecure, Instance: opts.Instance, Role: roleOrDefault(opts.Instance, opts.Role),
	}
	client, cleanup, err := dialLedger(ctx, conn)
	if err != nil {
		return registry.PartyRef{}, err
	}
	defer cleanup()

	var partyID string
	var isLocal bool
	resp, err := client.AllocateParty(ctx, &adminv2.AllocatePartyRequest{
		PartyIdHint:    opts.Alias,
		SynchronizerId: partySynchronizer(ctx, client, conn.Role),
		UserId:         exerciseUserID,
	})
	if err != nil {
		existing, lookupErr := findPartyByHint(ctx, client, opts.Alias)
		if lookupErr != nil || existing == "" {
			return registry.PartyRef{}, fmt.Errorf("allocate party %q: %w", opts.Alias, err)
		}
		partyID = existing
		isLocal = true
	} else {
		details := resp.GetPartyDetails()
		partyID = details.GetParty()
		isLocal = details.GetIsLocal()
	}
	if partyID == "" {
		return registry.PartyRef{}, fmt.Errorf("participant returned an empty party id for alias %q", opts.Alias)
	}

	if err := client.GrantUserActAndReadAs(ctx, exerciseUserID, []string{partyID}); err != nil {
		return registry.PartyRef{}, fmt.Errorf("grant rights for %q: %w", opts.Alias, err)
	}

	return registry.PartyRef{
		Alias:     opts.Alias,
		PartyID:   partyID,
		Role:      roleOrDefault(opts.Instance, opts.Role),
		IsLocal:   isLocal,
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}, nil
}

func RunPartyList(ctx context.Context, deps Deps, opts PartyOptions) ([]registry.PartyRef, error) {
	if opts.Endpoint != "" {
		_ = seedRoleParties(ctx, deps, opts)
	}
	state, err := registry.Read(opts.Instance)
	if err != nil {
		return nil, fmt.Errorf("read instance state: %w", err)
	}
	out := make([]registry.PartyRef, 0, len(state.Parties))
	for _, ref := range state.Parties {
		out = append(out, ref)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Alias < out[j].Alias })
	return out, nil
}

func RunPartyRemove(deps Deps, instance, alias string) error {
	removed, err := deps.DeleteParty(instance, alias)
	if err != nil {
		return err
	}
	if !removed {
		return fmt.Errorf("%w: %q", ErrAliasUnknown, alias)
	}
	return nil
}

func seedRoleParties(ctx context.Context, deps Deps, opts PartyOptions) error {
	conn := LedgerConn{
		Endpoint: opts.Endpoint, Token: opts.Token,
		Insecure: opts.Insecure, Instance: opts.Instance, Role: roleOrDefault(opts.Instance, opts.Role),
	}
	client, cleanup, err := dialLedger(ctx, conn)
	if err != nil {
		return err
	}
	defer cleanup()

	role := roleOrDefault(opts.Instance, opts.Role)
	locals, err := localPartiesForRole(ctx, client, role)
	if err != nil || len(locals) == 0 {
		return err
	}
	sort.Strings(locals)

	return deps.SeedRoleParty(opts.Instance, registry.PartyRef{
		Alias:     role,
		PartyID:   locals[0],
		Role:      role,
		IsLocal:   true,
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	})
}

func findPartyByHint(ctx context.Context, c *ledger.Client, hint string) (string, error) {
	resp, err := c.ListKnownParties(ctx)
	if err != nil {
		return "", err
	}
	prefix := hint + "::"
	for _, p := range resp.GetPartyDetails() {
		if p.GetIsLocal() && strings.HasPrefix(p.GetParty(), prefix) {
			return p.GetParty(), nil
		}
	}
	return "", nil
}

type synchronizerSource interface {
	LedgerClient
	ConnectedSynchronizersAll(ctx context.Context) ([]ledger.ConnectedSynchronizer, error)
	ConnectedSynchronizersFor(ctx context.Context, party string) ([]ledger.ConnectedSynchronizer, error)
}

func partySynchronizer(ctx context.Context, c synchronizerSource, role string) string {
	connected, _ := c.ConnectedSynchronizersAll(ctx)
	if len(connected) == 0 {
		if locals, _ := localPartiesForRole(ctx, c, role); len(locals) > 0 {
			connected, _ = c.ConnectedSynchronizersFor(ctx, locals[0])
		}
	}
	for _, s := range connected {
		if s.Alias == registry.GlobalSynchronizerAlias {
			return s.ID
		}
	}
	if len(connected) == 0 {
		return ""
	}
	return connected[0].ID
}
