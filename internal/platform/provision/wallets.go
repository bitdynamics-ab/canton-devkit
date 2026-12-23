package provision

import (
	"cmp"
	"context"
	"fmt"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
)

func walletUsers(plan *types.LocalNetConfigPlan) []types.LocalNetConfigUserPlan {
	var out []types.LocalNetConfigUserPlan
	for _, u := range plan.Users {
		if u.PrimaryParty != "" {
			out = append(out, u)
		}
	}
	return out
}

func (r *run) validator(ctx context.Context, n *node) (Validator, error) {
	if n.validator != nil {
		return n.validator, nil
	}
	v, err := r.clients.Validator(n.name)
	if err != nil {
		return nil, err
	}
	var users []string
	err = r.opts.Retry.Do(ctx, func(ctx context.Context) error {
		if err := v.Ready(ctx); err != nil {
			return err
		}
		var err error
		users, err = v.WalletUsers(ctx)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("wait for the validator of %s: %w", n.name, err)
	}
	n.validator = v
	n.wallets = map[string]bool{}
	for _, u := range users {
		n.wallets[u] = true
	}
	return v, nil
}

func (r *run) wallets(ctx context.Context) error {
	for _, u := range walletUsers(r.plan) {
		r.step(u.Node + "/" + u.ID)
		party, err := r.walletParty(ctx, u)
		if err != nil {
			return err
		}
		if party == "" {
			continue
		}
		if err := r.ensureWallet(ctx, u.Node, u.ID, party); err != nil {
			return err
		}
	}
	return nil
}

func (r *run) walletParty(ctx context.Context, u types.LocalNetConfigUserPlan) (string, error) {
	it := Item{Kind: "wallet", Node: u.Node, Subject: u.ID}
	declared, err := r.ensureParty(ctx, u.Node, u.PrimaryParty)
	if err != nil {
		return "", err
	}
	n, err := r.node(ctx, u.Node)
	if err != nil {
		return "", r.fail(it, err)
	}
	primary, exists, err := r.primaryParty(ctx, n, u.ID)
	if err != nil {
		return "", r.fail(it, err)
	}
	if exists {
		return primary, nil
	}
	return declared, nil
}

func (r *run) walletHolder(ctx context.Context, n *node, hint, party string) (user string, implicit bool, err error) {
	for _, u := range walletUsers(r.plan) {
		if u.Node != n.name {
			continue
		}
		primary, exists, err := r.primaryParty(ctx, n, u.ID)
		if err != nil {
			return "", false, err
		}
		if primary == party || !exists && u.PrimaryParty == hint {
			return u.ID, false, nil
		}
	}
	primary, exists, err := r.primaryParty(ctx, n, hint)
	if err != nil {
		return "", false, err
	}
	if exists && primary != party {
		return "", false, fmt.Errorf("user %s exists with primary party %s, so it cannot hold the wallet of %s; declare a new user with primaryParty: %s", hint, cmp.Or(primary, "(none)"), party, hint)
	}
	return hint, true, nil
}

func (r *run) ensureWallet(ctx context.Context, nodeName, user, party string) error {
	it := Item{Kind: "wallet", Node: nodeName, Subject: user, Detail: party}
	n, err := r.node(ctx, nodeName)
	if err != nil {
		return r.fail(it, err)
	}
	v, err := r.validator(ctx, n)
	if err != nil {
		return r.fail(it, err)
	}
	if n.wallets[user] {
		it.Action = ActionExists
		r.record(it)
		return nil
	}
	if err := r.opts.Retry.Do(ctx, func(ctx context.Context) error { return v.Onboard(ctx, user, party) }); err != nil {
		return r.fail(it, fmt.Errorf("onboard: %w", err))
	}
	n.wallets[user] = true
	it.Action = ActionCreated
	r.record(it)
	return nil
}
