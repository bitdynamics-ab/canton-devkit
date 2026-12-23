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
	party, err := WalletParty(ctx, u.ID, declared, r.primaryParties(n))
	if err != nil {
		return "", r.fail(it, err)
	}
	return party, nil
}

type PrimaryParty func(ctx context.Context, user string) (party string, exists bool, err error)

func WalletParty(ctx context.Context, user, declared string, primary PrimaryParty) (string, error) {
	party, exists, err := primary(ctx, user)
	if err != nil || exists {
		return party, err
	}
	return declared, nil
}

func WalletHolder(ctx context.Context, plan *types.LocalNetConfigPlan, ref PartyRef, party string, primary PrimaryParty) (user string, implicit bool, err error) {
	for _, u := range walletUsers(plan) {
		if u.Node != ref.Node {
			continue
		}
		held, exists, err := primary(ctx, u.ID)
		if err != nil {
			return "", false, err
		}
		if held == party || !exists && u.PrimaryParty == ref.Hint {
			return u.ID, false, nil
		}
	}
	held, exists, err := primary(ctx, ref.Hint)
	if err != nil {
		return "", false, err
	}
	if exists && held != party {
		return "", false, fmt.Errorf("user %s exists with primary party %s, so it cannot hold the wallet of %s; declare a new user with primaryParty: %s", ref.Hint, cmp.Or(held, "(none)"), party, ref.Hint)
	}
	return ref.Hint, true, nil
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
