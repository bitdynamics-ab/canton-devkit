package provision

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
)

const (
	amuletDecimals = 10
	slackDecimals  = 6
	fundingTries   = 3
)

var (
	balanceSlack    = big.NewRat(1, 1_000_000)
	alreadyFundedAt = big.NewRat(1, 10_000_000_000)
)

type MiningRound struct {
	Number      int64
	AmuletPrice string
	OpensAt     time.Time
}

func fundedParties(plan *types.LocalNetConfigPlan) []types.LocalNetConfigPartyPlan {
	var out []types.LocalNetConfigPartyPlan
	for _, p := range plan.Parties {
		if p.Amulets != "" {
			out = append(out, p)
		}
	}
	return out
}

func WalletUser(plan *types.LocalNetConfigPlan, node, hint string) (string, bool) {
	for _, u := range plan.Users {
		if u.Node == node && u.PrimaryParty == hint {
			return u.ID, false
		}
	}
	return hint, true
}

func (r *run) funding(ctx context.Context) error {
	for _, p := range fundedParties(r.plan) {
		r.step(p.Node + "/" + p.Hint)
		if err := r.fund(ctx, p); err != nil {
			return err
		}
	}
	return nil
}

func (r *run) fund(ctx context.Context, p types.LocalNetConfigPartyPlan) error {
	it := Item{Kind: "funding", Node: p.Node, Subject: p.Hint}
	target, ok := new(big.Rat).SetString(p.Amulets)
	if !ok {
		return r.fail(it, fmt.Errorf("amulets %q is not a decimal", p.Amulets))
	}
	party, err := r.ensureParty(ctx, p.Node, p.Hint)
	if err != nil {
		return err
	}
	n, err := r.node(ctx, p.Node)
	if err != nil {
		return r.fail(it, err)
	}
	user, implicit, err := WalletHolder(ctx, r.plan, PartyRef{Node: p.Node, Hint: p.Hint}, party, r.primaryParties(n))
	if err != nil {
		return r.fail(it, err)
	}
	if implicit || !n.wallets[user] {
		if err := r.ensureWallet(ctx, p.Node, user, party); err != nil {
			return err
		}
	}
	w, err := r.clients.Wallet(p.Node, user)
	if err != nil {
		return r.fail(it, err)
	}
	before, err := r.balance(ctx, w)
	if err != nil {
		return r.fail(it, fmt.Errorf("read the balance of %s: %w", user, err))
	}
	if new(big.Rat).Sub(target, before).Cmp(alreadyFundedAt) <= 0 {
		it.Action = ActionExists
		it.Detail = fmt.Sprintf("balance %s, at least %s", formatAmulets(before), p.Amulets)
		r.record(it)
		return nil
	}
	balance := before
	var tapped []string
	for try := 1; try <= fundingTries; try++ {
		price, err := r.amuletPrice(ctx, n)
		if err != nil {
			return r.fail(it, err)
		}
		usd := ceilDecimal(new(big.Rat).Mul(new(big.Rat).Sub(target, balance), price))
		id := r.commandID(p, balance, try)
		if err := r.opts.Retry.Do(ctx, func(ctx context.Context) error { return w.Tap(ctx, usd, id) }); err != nil {
			return r.fail(it, fmt.Errorf("tap %s USD for %s: %w", usd, user, err))
		}
		tapped = append(tapped, usd)
		shown, err := r.awaitTap(ctx, w, target, balance)
		if err != nil {
			if ctx.Err() != nil {
				return r.fail(it, err)
			}
			return r.fail(it, fmt.Errorf("the balance of %s still reads %s after a tap of %s USD (%w); DevKit taps again only after a tap shows in the balance, so run the provisioning again once it does", user, formatAmulets(shown), usd, err))
		}
		balance = shown
		if reached(balance, target) {
			it.Action = ActionUpdated
			it.Detail = fmt.Sprintf("balance %s → %s (tapped %s USD)", formatAmulets(before), formatAmulets(balance), strings.Join(tapped, " + "))
			r.record(it)
			return nil
		}
	}
	return r.fail(it, fmt.Errorf("balance of %s is %s after %d taps, want at least %s", user, formatAmulets(balance), fundingTries, p.Amulets))
}

func (r *run) commandID(p types.LocalNetConfigPartyPlan, balance *big.Rat, try int) string {
	sum := sha256.Sum256([]byte(p.Node + "/" + p.Hint + "/" + balance.FloatString(slackDecimals)))
	return fmt.Sprintf("devkit-fund-%s-%s-%s-%d", r.opts.Instance, hex.EncodeToString(sum[:6]), r.opts.RunID, try)
}

func (r *run) balance(ctx context.Context, w Wallet) (*big.Rat, error) {
	var out *big.Rat
	err := r.opts.Retry.Do(ctx, func(ctx context.Context) error {
		raw, err := w.Balance(ctx)
		if err != nil {
			return err
		}
		v, ok := new(big.Rat).SetString(raw)
		if !ok {
			return fmt.Errorf("balance %q is not a decimal", raw)
		}
		out = v
		return nil
	})
	return out, err
}

func reached(balance, target *big.Rat) bool {
	return new(big.Rat).Add(balance, balanceSlack).Cmp(target) >= 0
}

func (r *run) awaitTap(ctx context.Context, w Wallet, target, beforeTap *big.Rat) (*big.Rat, error) {
	last := beforeTap
	policy := r.opts.Retry
	policy.Budget = min(policy.Budget, time.Minute)
	err := policy.Do(ctx, func(ctx context.Context) error {
		b, err := r.balance(ctx, w)
		if err != nil {
			return err
		}
		last = b
		if !reached(b, target) && new(big.Rat).Sub(b, beforeTap).Cmp(balanceSlack) <= 0 {
			return Pending("the tap does not show yet")
		}
		return nil
	})
	return last, err
}

func (r *run) amuletPrice(ctx context.Context, n *node) (*big.Rat, error) {
	v, err := r.validator(ctx, n)
	if err != nil {
		return nil, err
	}
	var rounds []MiningRound
	if err := r.opts.Retry.Do(ctx, func(ctx context.Context) error {
		var err error
		rounds, err = v.OpenRounds(ctx)
		return err
	}); err != nil {
		return nil, fmt.Errorf("read the open mining rounds: %w", err)
	}
	round, err := latestOpenRound(rounds, r.opts.Now())
	if err != nil {
		return nil, err
	}
	price, ok := new(big.Rat).SetString(round.AmuletPrice)
	if !ok || price.Sign() <= 0 {
		return nil, fmt.Errorf("round %d has amulet price %q", round.Number, round.AmuletPrice)
	}
	return price, nil
}

func latestOpenRound(rounds []MiningRound, now time.Time) (MiningRound, error) {
	open := slices.DeleteFunc(slices.Clone(rounds), func(m MiningRound) bool { return m.OpensAt.After(now) })
	if len(open) == 0 {
		return MiningRound{}, fmt.Errorf("no mining round is open yet")
	}
	return slices.MaxFunc(open, func(a, b MiningRound) int { return cmp.Compare(a.Number, b.Number) }), nil
}

func ceilDecimal(v *big.Rat) string {
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(amuletDecimals), nil)
	num := new(big.Int).Mul(v.Num(), scale)
	q, m := new(big.Int).QuoRem(num, v.Denom(), new(big.Int))
	if m.Sign() > 0 {
		q.Add(q, big.NewInt(1))
	}
	return new(big.Rat).SetFrac(q, scale).FloatString(amuletDecimals)
}

func formatAmulets(v *big.Rat) string {
	s := v.FloatString(amuletDecimals)
	s = strings.TrimRight(s, "0")
	return strings.TrimSuffix(s, ".")
}

func parseRounds(raw []byte) ([]MiningRound, error) {
	var resp struct {
		Open []struct {
			Contract struct {
				Payload struct {
					Round struct {
						Number json.Number `json:"number"`
					} `json:"round"`
					AmuletPrice json.Number `json:"amuletPrice"`
					OpensAt     time.Time   `json:"opensAt"`
				} `json:"payload"`
			} `json:"contract"`
		} `json:"open_mining_rounds"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, err
	}
	out := make([]MiningRound, 0, len(resp.Open))
	for _, c := range resp.Open {
		pl := c.Contract.Payload
		n, err := pl.Round.Number.Int64()
		if err != nil {
			return nil, fmt.Errorf("round number %q: %w", pl.Round.Number, err)
		}
		out = append(out, MiningRound{Number: n, AmuletPrice: pl.AmuletPrice.String(), OpensAt: pl.OpensAt})
	}
	return out, nil
}
