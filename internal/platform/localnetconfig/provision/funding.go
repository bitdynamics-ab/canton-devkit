package provision

import (
	"context"
	"crypto/rand"
	"fmt"
	"math/big"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig/network"
)

const (
	usdDecimals = 10
	maxTaps     = 3
	tapTimeout  = time.Minute
)

var (
	maxSlack   = big.NewRat(1, 1_000_000)
	slackShare = big.NewRat(1, 1000)
)

func slack(amount *big.Rat) *big.Rat {
	share := new(big.Rat).Mul(amount, slackShare)
	if share.Cmp(maxSlack) > 0 {
		return maxSlack
	}
	return share
}

func Reached(balance, target *big.Rat) bool {
	return new(big.Rat).Add(balance, slack(target)).Cmp(target) >= 0
}

func (r *run) wallet(ctx context.Context, n *node, user, party string) (bool, error) {
	if n.wallets == nil {
		var users []string
		if err := r.retry(ctx, func(ctx context.Context) (err error) {
			users, err = n.WalletUsers(ctx)
			return err
		}); err != nil {
			return false, fmt.Errorf("list the wallets: %w", err)
		}
		n.wallets = map[string]bool{}
		for _, u := range users {
			n.wallets[u] = true
		}
	}
	if n.wallets[user] {
		return false, nil
	}
	if err := r.retry(ctx, func(ctx context.Context) error { return n.OnboardWallet(ctx, user, party) }); err != nil {
		return false, fmt.Errorf("create the wallet of %s: %w", user, err)
	}
	n.wallets[user] = true
	return true, nil
}

type PrimaryParty func(ctx context.Context, user string) (party string, exists bool, err error)

func WalletUser(ctx context.Context, plan *types.LocalNetConfigPlan, ref PartyRef, id network.Identity, primary PrimaryParty) (string, error) {
	party := id.PartyID(ref.Hint)
	for _, u := range plan.Users {
		if u.Node != ref.Node || u.PrimaryParty == "" {
			continue
		}
		held, _, err := primary(ctx, u.ID)
		if err != nil {
			return "", err
		}
		if held == party {
			return u.ID, nil
		}
	}
	held, exists, err := primary(ctx, ref.Hint)
	if err != nil {
		return "", err
	}
	if exists && held != party {
		return "", fmt.Errorf("user %s belongs to another party (%s), so it cannot hold this wallet; declare a new user with primaryParty: %s", ref.Hint, orNone(held), ref.Hint)
	}
	return ref.Hint, nil
}

func (r *run) fund(ctx context.Context, n *node, p types.LocalNetConfigPartyPlan) error {
	target, ok := new(big.Rat).SetString(p.Amulets)
	if !ok {
		return fmt.Errorf("%q is not a decimal", p.Amulets)
	}
	user, err := WalletUser(ctx, r.plan, PartyRef{Node: p.Node, Hint: p.Hint}, n.id, func(ctx context.Context, user string) (string, bool, error) {
		return r.primaryParty(ctx, n, user)
	})
	if err != nil {
		return err
	}
	if _, err := r.wallet(ctx, n, user, n.id.PartyID(p.Hint)); err != nil {
		return err
	}
	var balance *big.Rat
	if err := r.retry(ctx, func(ctx context.Context) (err error) {
		balance, err = n.Balance(ctx, user)
		return err
	}); err != nil {
		return err
	}
	if Reached(balance, target) {
		r.count(false, false)
		return nil
	}
	for range maxTaps {
		if balance, err = r.tap(ctx, n, user, balance, target); err != nil {
			return err
		}
		if Reached(balance, target) {
			r.count(false, true)
			return nil
		}
	}
	return fmt.Errorf("it is %s after %d taps, not %s", balance.FloatString(usdDecimals), maxTaps, p.Amulets)
}

func (r *run) tap(ctx context.Context, n *node, user string, balance, target *big.Rat) (*big.Rat, error) {
	var price *big.Rat
	if err := r.retry(ctx, func(ctx context.Context) (err error) {
		price, err = n.AmuletPrice(ctx)
		return err
	}); err != nil {
		return nil, fmt.Errorf("read the Amulet price: %w", err)
	}
	missing := new(big.Rat).Sub(target, balance)
	usd := ceil(new(big.Rat).Mul(missing, price))
	command := "devkit-fund-" + rand.Text()
	if err := r.retry(ctx, func(ctx context.Context) error { return n.Tap(ctx, user, usd, command) }); err != nil {
		return nil, fmt.Errorf("tap %s USD: %w", usd, err)
	}
	wait := r.opts.Retry
	wait.Budget = min(wait.Budget, tapTimeout)
	now := balance
	err := wait.Do(ctx, func(ctx context.Context) (err error) {
		if now, err = n.Balance(ctx, user); err != nil {
			return err
		}
		if new(big.Rat).Sub(now, balance).Cmp(slack(missing)) <= 0 {
			return network.Pending("a tap of %s USD does not show in the balance yet", usd)
		}
		return nil
	})
	return now, err
}

func ceil(v *big.Rat) string {
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(usdDecimals), nil)
	units, rest := new(big.Int).QuoRem(new(big.Int).Mul(v.Num(), scale), v.Denom(), new(big.Int))
	if rest.Sign() > 0 {
		units.Add(units, big.NewInt(1))
	}
	return new(big.Rat).SetFrac(units, scale).FloatString(usdDecimals)
}
