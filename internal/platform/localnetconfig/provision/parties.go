package provision

import (
	"context"
	"fmt"
	"slices"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig/network"
)

func (r *run) party(ctx context.Context, n *node, hint string) error {
	id := n.id.PartyID(hint)
	var hosted []string
	read := func(ctx context.Context) (err error) {
		hosted, err = n.PartySynchronizers(ctx, id)
		return err
	}
	if err := r.retry(ctx, read); err != nil {
		return err
	}
	isNew, added := len(hosted) == 0, false
	for _, alias := range n.declared {
		synchronizer := n.id.Synchronizers[alias]
		if slices.Contains(hosted, synchronizer) {
			continue
		}
		added = true
		if err := r.retry(ctx, func(ctx context.Context) error { return n.AllocateParty(ctx, hint, synchronizer) }); err != nil {
			return fmt.Errorf("allocate it on %s: %w", alias, err)
		}
		if err := r.retry(ctx, func(ctx context.Context) error {
			if err := read(ctx); err != nil {
				return err
			}
			if !slices.Contains(hosted, synchronizer) {
				return network.Pending("the ledger does not show it on %s yet", alias)
			}
			return nil
		}); err != nil {
			return err
		}
	}
	r.count(isNew && added, added)
	return nil
}

func (r *run) user(ctx context.Context, n *node, u types.LocalNetConfigUserPlan) error {
	declared := ""
	if u.PrimaryParty != "" {
		declared = n.id.PartyID(u.PrimaryParty)
	}
	primary, exists, err := r.primaryParty(ctx, n, u.ID)
	if err != nil {
		return err
	}
	if !exists {
		if err := r.retry(ctx, func(ctx context.Context) error { return n.CreateUser(ctx, u.ID, declared) }); err != nil {
			return err
		}
		n.primaries[u.ID] = declared
		primary = declared
	}
	granted, err := r.grant(ctx, n, u.ID, Rights(u, n.id))
	if err != nil {
		return err
	}
	onboarded := false
	switch {
	case declared == "":
	case primary == declared:
		if onboarded, err = r.wallet(ctx, n, u.ID, declared); err != nil {
			return err
		}
	default:
		r.out.Notes = append(r.out.Notes, fmt.Sprintf("user %s on %s already existed and keeps its primary party (%s)", u.ID, n.name, orNone(primary)))
	}
	r.count(!exists, granted || onboarded)
	return nil
}

func orNone(party string) string {
	if party == "" {
		return "none"
	}
	return party
}

func (r *run) primaryParty(ctx context.Context, n *node, user string) (string, bool, error) {
	if party, ok := n.primaries[user]; ok {
		return party, true, nil
	}
	var party string
	var exists bool
	err := r.retry(ctx, func(ctx context.Context) (err error) {
		party, exists, err = n.PrimaryParty(ctx, user)
		return err
	})
	if exists {
		n.primaries[user] = party
	}
	return party, exists, err
}

func (r *run) grant(ctx context.Context, n *node, user string, want []network.Right) (bool, error) {
	if len(want) == 0 {
		return false, nil
	}
	var have []network.Right
	if err := r.retry(ctx, func(ctx context.Context) (err error) {
		have, err = n.Rights(ctx, user)
		return err
	}); err != nil {
		return false, fmt.Errorf("read its rights: %w", err)
	}
	missing := slices.DeleteFunc(slices.Clone(want), func(w network.Right) bool { return slices.Contains(have, w) })
	if len(missing) == 0 {
		return false, nil
	}
	if err := r.retry(ctx, func(ctx context.Context) error { return n.GrantRights(ctx, user, missing) }); err != nil {
		return false, fmt.Errorf("grant its rights: %w", err)
	}
	return true, nil
}
