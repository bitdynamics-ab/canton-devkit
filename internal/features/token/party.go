package token

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"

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

	partyID, isLocal, err := addParty(ctx, client, opts.Alias)
	if err != nil {
		return registry.PartyRef{}, err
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

type partyHost interface {
	ParticipantSynchronizers(ctx context.Context) (*lapiv2.GetConnectedSynchronizersResponse, error)
	ConnectedSynchronizers(ctx context.Context, party string) (*lapiv2.GetConnectedSynchronizersResponse, error)
	AllocateParty(ctx context.Context, req *adminv2.AllocatePartyRequest) (*adminv2.AllocatePartyResponse, error)
	ListKnownParties(ctx context.Context) (*adminv2.ListKnownPartiesResponse, error)
}

const partyExistsMessage = "Party already exists"

type connectedSynchronizer = lapiv2.GetConnectedSynchronizersResponse_ConnectedSynchronizer

func addParty(ctx context.Context, host partyHost, hint string) (partyID string, isLocal bool, err error) {
	connected, unread := host.ParticipantSynchronizers(ctx)
	targets := globalFirst(connected.GetConnectedSynchronizers())
	if len(targets) == 0 {
		targets = []*connectedSynchronizer{{}}
	}
	for _, target := range targets {
		resp, err := host.AllocateParty(ctx, &adminv2.AllocatePartyRequest{
			PartyIdHint:    hint,
			SynchronizerId: target.GetSynchronizerId(),
			UserId:         exerciseUserID,
		})
		if err == nil {
			partyID, isLocal = resp.GetPartyDetails().GetParty(), resp.GetPartyDetails().GetIsLocal()
			continue
		}
		refused := fmt.Errorf("allocate party %q on %s: %w", hint, cmp.Or(target.GetSynchronizerAlias(), "its synchronizer"), errors.Join(err, unread))
		if target.GetSynchronizerId() == "" && !strings.Contains(err.Error(), partyExistsMessage) {
			return "", false, refused
		}
		existing, lookupErr := partyOn(ctx, host, hint, target.GetSynchronizerId())
		if lookupErr != nil || existing == "" {
			return "", false, refused
		}
		partyID, isLocal = existing, true
	}
	return partyID, isLocal, nil
}

func globalFirst(connected []*connectedSynchronizer) []*connectedSynchronizer {
	out := slices.Clone(connected)
	slices.SortStableFunc(out, func(a, b *connectedSynchronizer) int {
		return cmp.Compare(notGlobal(a), notGlobal(b))
	})
	return out
}

func notGlobal(s *connectedSynchronizer) int {
	if s.GetSynchronizerAlias() == registry.GlobalSynchronizerAlias {
		return 0
	}
	return 1
}

func partyOn(ctx context.Context, host partyHost, hint, synchronizerID string) (string, error) {
	existing, err := findPartyByHint(ctx, host, hint)
	if err != nil || existing == "" || synchronizerID == "" {
		return existing, err
	}
	hosted, err := host.ConnectedSynchronizers(ctx, existing)
	if err != nil {
		return "", err
	}
	for _, s := range hosted.GetConnectedSynchronizers() {
		if s.GetSynchronizerId() == synchronizerID {
			return existing, nil
		}
	}
	return "", nil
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

func findPartyByHint(ctx context.Context, c partyHost, hint string) (string, error) {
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
