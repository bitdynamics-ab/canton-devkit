package verify

import (
	"context"
	"fmt"
	"math/big"
	"slices"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig/network"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig/provision"
)

const (
	Pass = "pass"
	Warn = "warn"
	Fail = "fail"
)

type run struct {
	plan   *types.LocalNetConfigPlan
	net    network.Network
	retry  network.RetryPolicy
	nodes  map[string]*node
	dars   map[string]loadedDARs
	report *types.LocalNetConfigVerifyResponse
}

type node struct {
	network.Node
	id  network.Identity
	err error
}

type loadedDARs struct {
	list []provision.DAR
	err  error
}

func Run(ctx context.Context, plan *types.LocalNetConfigPlan, net network.Network, retry network.RetryPolicy) types.LocalNetConfigVerifyResponse {
	r := &run{plan: plan, net: net, retry: retry, nodes: map[string]*node{}, dars: map[string]loadedDARs{}, report: &types.LocalNetConfigVerifyResponse{
		SchemaVersion: types.SchemaVersion, Instance: plan.Instance, Checks: []types.LocalNetConfigCheck{},
	}}
	for _, n := range plan.Nodes {
		for _, c := range n.Synchronizers {
			alias := provision.Alias(plan, c.Synchronizer)
			r.check(ctx, "connection", n.Name, alias, func(n *node) (string, error) {
				if n.id.Synchronizers[alias] == "" {
					return "", fmt.Errorf("not connected")
				}
				return "connected", nil
			})
		}
	}
	for _, p := range provision.Parties(plan) {
		r.check(ctx, "party", p.Node, p.Hint, func(n *node) (string, error) { return r.party(ctx, n, p) })
	}
	for _, u := range plan.Users {
		r.check(ctx, "user", u.Node, u.ID, func(n *node) (string, error) { return r.user(ctx, n, u) })
	}
	for _, p := range provision.Funded(plan) {
		r.check(ctx, "balance", p.Node, p.Hint, func(n *node) (string, error) { return r.balance(ctx, n, p) })
	}
	for _, p := range plan.Packages {
		for _, target := range p.UploadTo {
			r.check(ctx, "package", target, p.Name, func(n *node) (string, error) { return r.uploaded(ctx, n, p) })
			for _, alias := range provision.Aliases(plan, target) {
				r.vetting(ctx, p, target, alias)
			}
		}
	}
	r.report.OK = r.report.Failed == 0
	return *r.report
}

type difference struct{ message string }

func (d *difference) Error() string { return d.message }

func differs(format string, args ...any) error {
	return &difference{message: fmt.Sprintf(format, args...)}
}

func (r *run) check(ctx context.Context, kind, validator, name string, do func(*node) (string, error)) {
	c := types.LocalNetConfigCheck{Kind: kind, Validator: validator, Name: name, Status: Pass}
	n := r.node(ctx, validator)
	message, err := "", n.err
	if err == nil {
		message, err = do(n)
	}
	c.Message = message
	if err != nil {
		c.Status, c.Message = Fail, err.Error()
		if _, ok := err.(*difference); ok {
			c.Status = Warn
		}
	}
	switch c.Status {
	case Pass:
		r.report.Passed++
	case Warn:
		r.report.Warnings++
	default:
		r.report.Failed++
	}
	r.report.Checks = append(r.report.Checks, c)
}

func read[T any](ctx context.Context, r *run, op func(context.Context) (T, error)) (T, error) {
	var out T
	err := r.retry.Do(ctx, func(ctx context.Context) (err error) {
		out, err = op(ctx)
		return err
	})
	return out, err
}

func (r *run) node(ctx context.Context, name string) *node {
	if n, ok := r.nodes[name]; ok {
		return n
	}
	n := &node{}
	r.nodes[name] = n
	if n.Node, n.err = r.net.Node(ctx, name); n.err == nil {
		n.id, n.err = read(ctx, r, n.Identity)
	}
	if n.err != nil {
		n.err = fmt.Errorf("cannot reach %s: %w", name, n.err)
	}
	return n
}

func (r *run) party(ctx context.Context, n *node, p provision.PartyRef) (string, error) {
	hosted, err := read(ctx, r, func(ctx context.Context) ([]string, error) { return n.PartySynchronizers(ctx, n.id.PartyID(p.Hint)) })
	if err != nil {
		return "", err
	}
	if len(hosted) == 0 {
		return "", fmt.Errorf("not found")
	}
	var on, missing []string
	for _, alias := range provision.Aliases(r.plan, p.Node) {
		if id := n.id.Synchronizers[alias]; id != "" && slices.Contains(hosted, id) {
			on = append(on, alias)
		} else {
			missing = append(missing, alias)
		}
	}
	if len(missing) > 0 {
		return "", fmt.Errorf("not on %s", strings.Join(missing, ", "))
	}
	return "on " + strings.Join(on, ", "), nil
}

func (r *run) primaryParty(n *node) provision.PrimaryParty {
	return func(ctx context.Context, user string) (string, bool, error) {
		var exists bool
		party, err := read(ctx, r, func(ctx context.Context) (party string, err error) {
			party, exists, err = n.PrimaryParty(ctx, user)
			return party, err
		})
		return party, exists, err
	}
}

func (r *run) user(ctx context.Context, n *node, u types.LocalNetConfigUserPlan) (string, error) {
	primary, exists, err := r.primaryParty(n)(ctx, u.ID)
	if err != nil {
		return "", err
	}
	if !exists {
		return "", fmt.Errorf("not found")
	}
	have, err := read(ctx, r, func(ctx context.Context) ([]network.Right, error) { return n.Rights(ctx, u.ID) })
	if err != nil {
		return "", fmt.Errorf("read its rights: %w", err)
	}
	want := provision.Rights(u, n.id)
	var missing []string
	for _, w := range want {
		if !slices.Contains(have, w) {
			missing = append(missing, w.String())
		}
	}
	if len(missing) > 0 {
		return "", fmt.Errorf("missing rights: %s", strings.Join(missing, ", "))
	}
	if u.PrimaryParty == "" {
		return fmt.Sprintf("%d rights", len(want)), nil
	}
	if primary != n.id.PartyID(u.PrimaryParty) {
		return "", differs("its primary party is %q, not %s; an existing user keeps its primary party", primary, u.PrimaryParty)
	}
	wallets, err := read(ctx, r, n.WalletUsers)
	if err != nil {
		return "", fmt.Errorf("list the wallets: %w", err)
	}
	if !slices.Contains(wallets, u.ID) {
		return "", fmt.Errorf("has no wallet")
	}
	return fmt.Sprintf("%d rights and a wallet", len(want)), nil
}

func (r *run) balance(ctx context.Context, n *node, p types.LocalNetConfigPartyPlan) (string, error) {
	target, ok := new(big.Rat).SetString(p.Amulets)
	if !ok {
		return "", fmt.Errorf("%q is not a decimal", p.Amulets)
	}
	user, err := provision.WalletUser(ctx, r.plan, provision.PartyRef{Node: p.Node, Hint: p.Hint}, n.id, r.primaryParty(n))
	if err != nil {
		return "", err
	}
	wallets, err := read(ctx, r, n.WalletUsers)
	if err != nil {
		return "", fmt.Errorf("list the wallets: %w", err)
	}
	if !slices.Contains(wallets, user) {
		return "", fmt.Errorf("%s has no wallet", user)
	}
	balance, err := read(ctx, r, func(ctx context.Context) (*big.Rat, error) { return n.Balance(ctx, user) })
	if err != nil {
		return "", err
	}
	held := strings.TrimSuffix(strings.TrimRight(balance.FloatString(10), "0"), ".")
	if !provision.Reached(balance, target) {
		return "", differs("holds %s Amulet, less than the declared %s", held, p.Amulets)
	}
	return fmt.Sprintf("holds %s Amulet", held), nil
}

func (r *run) load(ctx context.Context, p types.LocalNetConfigPackagePlan) ([]provision.DAR, error) {
	loaded, ok := r.dars[p.Name]
	if !ok {
		found, err := provision.Prepare(ctx, &types.LocalNetConfigPlan{Packages: []types.LocalNetConfigPackagePlan{p}}, nil)
		loaded = loadedDARs{list: found[p.Name], err: err}
		r.dars[p.Name] = loaded
	}
	return loaded.list, loaded.err
}

func (r *run) uploaded(ctx context.Context, n *node, p types.LocalNetConfigPackagePlan) (string, error) {
	dars, err := r.load(ctx, p)
	if err != nil {
		return "", err
	}
	for _, d := range dars {
		known, err := read(ctx, r, func(ctx context.Context) (bool, error) { return n.HasPackage(ctx, d.Main) })
		if err != nil {
			return "", err
		}
		if !known {
			return "", fmt.Errorf("%s is not uploaded", d.Path)
		}
	}
	return "uploaded", nil
}

func (r *run) vetting(ctx context.Context, p types.LocalNetConfigPackagePlan, validator, alias string) {
	declared := func(match func(types.LocalNetConfigPackagePlan) bool) bool {
		return slices.ContainsFunc(r.plan.Packages, func(other types.LocalNetConfigPackagePlan) bool {
			return match(other) && slices.ContainsFunc(r.plan.Vetting, func(c types.LocalNetConfigVetCell) bool {
				return c.Package == other.Name && c.Node == validator && provision.Alias(r.plan, c.Synchronizer) == alias
			})
		})
	}
	dars, err := r.load(ctx, p)
	vetted := func(n *node) (map[string]bool, error) {
		if err != nil {
			return nil, err
		}
		synchronizer := n.id.Synchronizers[alias]
		if synchronizer == "" {
			return nil, fmt.Errorf("not connected to %s", alias)
		}
		return read(ctx, r, func(ctx context.Context) (map[string]bool, error) { return n.VettedPackages(ctx, synchronizer) })
	}
	name := p.Name + " on " + alias
	if declared(func(other types.LocalNetConfigPackagePlan) bool { return other.Name == p.Name }) {
		r.check(ctx, "vetting", validator, name, func(n *node) (string, error) {
			have, err := vetted(n)
			if err != nil {
				return "", err
			}
			if missing := provision.Unvetted(dars, have); len(missing) > 0 {
				return "", fmt.Errorf("%d packages are not vetted", len(missing))
			}
			return "vetted", nil
		})
		return
	}
	r.check(ctx, "vetting", validator, name, func(n *node) (string, error) {
		have, err := vetted(n)
		if err != nil {
			return "", err
		}
		for _, d := range dars {
			neededBy := func(other types.LocalNetConfigPackagePlan) bool {
				list, err := r.load(ctx, other)
				return err == nil && slices.ContainsFunc(list, func(o provision.DAR) bool { return slices.Contains(o.Packages, d.Main) })
			}
			if have[d.Main] && !declared(neededBy) {
				return "", differs("vetted, but the file does not declare it")
			}
		}
		return "not vetted, as declared", nil
	})
}
