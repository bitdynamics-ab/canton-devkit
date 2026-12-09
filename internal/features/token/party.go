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

func RunPartyNew(ctx context.Context, opts PartyOptions) (*registry.PartyRef, error) {
	if !validAlias.MatchString(opts.Alias) {
		return nil, fmt.Errorf("%w: %q must be lowercase — a letter a-z followed by lowercase letters, digits or hyphens",
			ErrAliasInvalid, opts.Alias)
	}

	release, err := registry.Lock(opts.Instance)
	if err != nil {
		return nil, fmt.Errorf("acquire instance lock: %w", err)
	}
	defer release()

	state, err := registry.Read(opts.Instance)
	if err != nil {
		return nil, fmt.Errorf("read instance state: %w", err)
	}
	if _, dup := state.Parties[opts.Alias]; dup {
		return nil, fmt.Errorf("%w: %q", ErrAliasInUse, opts.Alias)
	}

	conn := LedgerConn{
		Endpoint: opts.Endpoint, Token: opts.Token,
		Insecure: opts.Insecure, Instance: opts.Instance, Role: roleOrDefault(opts.Role),
	}
	client, cleanup, err := dialLedger(ctx, conn)
	if err != nil {
		return nil, err
	}
	defer cleanup()

	var partyID string
	var isLocal bool
	syncID := ""
	if locals, _ := localPartiesForRole(ctx, client, conn.Role); len(locals) > 0 {
		if cs, csErr := client.ConnectedSynchronizers(ctx, locals[0]); csErr == nil {
			for _, s := range cs.GetConnectedSynchronizers() {
				if id := s.GetSynchronizerId(); id != "" {
					syncID = id
					break
				}
			}
		}
	}
	resp, err := client.AllocateParty(ctx, &adminv2.AllocatePartyRequest{
		PartyIdHint:    opts.Alias,
		SynchronizerId: syncID,
		UserId:         exerciseUserID,
	})
	if err != nil {
		existing, lookupErr := findPartyByHint(ctx, client, opts.Alias)
		if lookupErr != nil || existing == "" {
			return nil, fmt.Errorf("allocate party %q: %w", opts.Alias, err)
		}
		partyID = existing
		isLocal = true
	} else {
		details := resp.GetPartyDetails()
		partyID = details.GetParty()
		isLocal = details.GetIsLocal()
	}
	if partyID == "" {
		return nil, fmt.Errorf("participant returned an empty party id for alias %q", opts.Alias)
	}

	if err := client.GrantUserActAndReadAs(ctx, exerciseUserID, []string{partyID}); err != nil {
		return nil, fmt.Errorf("grant rights for %q: %w", opts.Alias, err)
	}

	ref := registry.PartyRef{
		Alias:     opts.Alias,
		PartyID:   partyID,
		Role:      roleOrDefault(opts.Role),
		IsLocal:   isLocal,
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	if state.Parties == nil {
		state.Parties = map[string]registry.PartyRef{}
	}
	state.Parties[opts.Alias] = ref
	if err := registry.Write(state); err != nil {
		return nil, fmt.Errorf("persist instance state: %w", err)
	}
	return &ref, nil
}

func RunPartyList(ctx context.Context, opts PartyOptions) ([]registry.PartyRef, error) {
	if opts.Endpoint != "" {
		_ = seedRoleParties(ctx, opts)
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

func RunPartyRemove(instance, alias string) error {
	release, err := registry.Lock(instance)
	if err != nil {
		return fmt.Errorf("acquire instance lock: %w", err)
	}
	defer release()

	state, err := registry.Read(instance)
	if err != nil {
		return fmt.Errorf("read instance state: %w", err)
	}
	if _, ok := state.Parties[alias]; !ok {
		return fmt.Errorf("%w: %q", ErrAliasUnknown, alias)
	}
	delete(state.Parties, alias)
	if err := registry.Write(state); err != nil {
		return fmt.Errorf("persist instance state: %w", err)
	}
	return nil
}

func seedRoleParties(ctx context.Context, opts PartyOptions) error {
	conn := LedgerConn{
		Endpoint: opts.Endpoint, Token: opts.Token,
		Insecure: opts.Insecure, Instance: opts.Instance, Role: roleOrDefault(opts.Role),
	}
	client, cleanup, err := dialLedger(ctx, conn)
	if err != nil {
		return err
	}
	defer cleanup()

	role := roleOrDefault(opts.Role)
	locals, err := localPartiesForRole(ctx, client, role)
	if err != nil || len(locals) == 0 {
		return err
	}
	sort.Strings(locals)

	release, err := registry.Lock(opts.Instance)
	if err != nil {
		return err
	}
	defer release()
	state, err := registry.Read(opts.Instance)
	if err != nil {
		return err
	}
	if state.Parties == nil {
		state.Parties = map[string]registry.PartyRef{}
	}
	if AliasFor(state.Parties, locals[0]) != "" {
		return nil
	}
	if _, taken := state.Parties[role]; taken {
		return nil
	}
	state.Parties[role] = registry.PartyRef{
		Alias:     role,
		PartyID:   locals[0],
		Role:      role,
		IsLocal:   true,
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	return registry.Write(state)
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

func roleOrDefault(role string) string {
	if role == "" {
		return DefaultRole
	}
	return role
}
