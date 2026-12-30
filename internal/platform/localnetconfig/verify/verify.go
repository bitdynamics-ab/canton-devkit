package verify

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig/network"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig/provision"
)

const (
	Pass = "pass"
	Warn = "warn"
	Fail = "fail"
)

type Options struct {
	Retry network.RetryPolicy
	Limit time.Duration
	DARs  provision.DARs
}

type run struct {
	plan   *types.LocalNetConfigPlan
	net    network.Network
	opts   Options
	nodes  map[string]*node
	dars   map[string]answer[[]provision.DAR]
	report *types.LocalNetConfigVerifyResponse
}

type answer[T any] struct {
	value T
	err   error
}

type account struct {
	party  string
	exists bool
}

type node struct {
	network.Node
	id       network.Identity
	err      error
	wallets  map[string]answer[[]string]
	accounts map[string]answer[account]
	vetted   map[string]answer[map[string]bool]

	priorities *answer[map[string]int]
}

func Run(caller context.Context, plan *types.LocalNetConfigPlan, net network.Network, opts Options) (types.LocalNetConfigVerifyResponse, error) {
	ctx, cancel := context.WithTimeout(caller, opts.Limit)
	defer cancel()
	r := &run{plan: plan, net: net, opts: opts, nodes: map[string]*node{}, dars: map[string]answer[[]provision.DAR]{}, report: &types.LocalNetConfigVerifyResponse{
		SchemaVersion: types.SchemaVersion, Instance: plan.Instance, Checks: []types.LocalNetConfigCheck{},
	}}
	for _, n := range plan.Nodes {
		for _, c := range n.Synchronizers {
			alias := provision.Alias(plan, c.Synchronizer)
			r.check(ctx, "connection", n.Name, alias, func(checked *node) (string, error) { return r.connection(ctx, checked, n, alias, c.Priority) })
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
	return *r.report, caller.Err()
}

type difference struct{ message string }

func (d *difference) Error() string { return d.message }

func differs(format string, args ...any) error {
	return &difference{message: fmt.Sprintf(format, args...)}
}

func (r *run) check(ctx context.Context, kind, validator, name string, do func(*node) (string, error)) {
	c := types.LocalNetConfigCheck{Kind: kind, Validator: validator, Name: name, Status: Pass}
	err := ctx.Err()
	if err == nil {
		n := r.node(ctx, validator)
		if err = n.err; err == nil {
			c.Message, err = do(n)
		}
	}
	var changed *difference
	switch {
	case err == nil:
	case errors.As(err, &changed):
		c.Status, c.Message = Warn, err.Error()
	case ctx.Err() != nil:
		c.Status, c.Message = Fail, fmt.Sprintf("not checked within %s", r.opts.Limit)
	default:
		c.Status, c.Message = Fail, err.Error()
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
	err := r.opts.Retry.Do(ctx, func(ctx context.Context) (err error) {
		out, err = op(ctx)
		return err
	})
	return out, err
}

func once[T any](ctx context.Context, r *run, answers map[string]answer[T], key string, op func(context.Context) (T, error)) (T, error) {
	known, ok := answers[key]
	if !ok {
		known.value, known.err = read(ctx, r, op)
		answers[key] = known
	}
	return known.value, known.err
}

func (r *run) node(ctx context.Context, name string) *node {
	if n, ok := r.nodes[name]; ok {
		return n
	}
	n := &node{wallets: map[string]answer[[]string]{}, accounts: map[string]answer[account]{}, vetted: map[string]answer[map[string]bool]{}}
	r.nodes[name] = n
	if n.Node, n.err = r.net.Node(ctx, name); n.err == nil {
		n.err = r.identify(ctx, n, name)
	}
	if n.err != nil {
		n.err = fmt.Errorf("cannot reach %s: %w", name, n.err)
	}
	return n
}

func (r *run) identify(ctx context.Context, n *node, name string) error {
	answered := false
	err := r.opts.Retry.Do(ctx, func(ctx context.Context) error {
		id, err := n.Identity(ctx)
		if err != nil {
			return err
		}
		n.id, answered = id, true
		for _, alias := range provision.Aliases(r.plan, name) {
			if id.Synchronizers[alias] == "" {
				return network.Pending("not connected to %s yet", alias)
			}
		}
		return nil
	})
	if answered {
		return nil
	}
	return err
}

func (r *run) priorities(ctx context.Context, n *node, declared types.LocalNetConfigNode) (map[string]int, error) {
	if n.priorities != nil {
		return n.priorities.value, n.priorities.err
	}
	n.priorities = &answer[map[string]int]{}
	answered := false
	err := r.opts.Retry.Do(ctx, func(ctx context.Context) error {
		found, err := n.Priorities(ctx)
		if err != nil {
			return err
		}
		n.priorities.value, answered = found, true
		for _, c := range declared.Synchronizers {
			alias := provision.Alias(r.plan, c.Synchronizer)
			if got, known := found[alias]; n.id.Synchronizers[alias] != "" && (!known || got != c.Priority) {
				return network.Pending("%s does not have priority %d yet", alias, c.Priority)
			}
		}
		return nil
	})
	if !answered {
		n.priorities.err = err
	}
	return n.priorities.value, n.priorities.err
}

func (r *run) connection(ctx context.Context, n *node, declared types.LocalNetConfigNode, alias string, want int) (string, error) {
	if n.id.Synchronizers[alias] == "" {
		return "", fmt.Errorf("not connected")
	}
	priorities, err := r.priorities(ctx, n, declared)
	if err != nil {
		return "", fmt.Errorf("read its priority: %w", err)
	}
	got, known := priorities[alias]
	switch {
	case !known:
		return "", fmt.Errorf("its priority is unknown")
	case got != want:
		return "", fmt.Errorf("its priority is %d, not %d", got, want)
	case want == 0:
		return "connected", nil
	}
	return fmt.Sprintf("connected with priority %d", want), nil
}

func (r *run) walletUsers(ctx context.Context, n *node) ([]string, error) {
	users, err := once(ctx, r, n.wallets, "", n.WalletUsers)
	if err != nil {
		return nil, fmt.Errorf("list the wallets: %w", err)
	}
	return users, nil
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
		found, err := once(ctx, r, n.accounts, user, func(ctx context.Context) (a account, err error) {
			a.party, a.exists, err = n.PrimaryParty(ctx, user)
			return a, err
		})
		return found.party, found.exists, err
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
	declared := ""
	if u.PrimaryParty != "" {
		declared = n.id.PartyID(u.PrimaryParty)
	}
	if primary != declared {
		return "", differs("its primary party is %s, not %s; an existing user keeps its primary party", cmp.Or(primary, "(none)"), cmp.Or(u.PrimaryParty, "(none)"))
	}
	if declared == "" {
		return count(len(want), "right"), nil
	}
	wallets, err := r.walletUsers(ctx, n)
	if err != nil {
		return "", err
	}
	if !slices.Contains(wallets, u.ID) {
		return "", fmt.Errorf("has no wallet")
	}
	return count(len(want), "right") + " and a wallet", nil
}

func count(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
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
	wallets, err := r.walletUsers(ctx, n)
	if err != nil {
		return "", err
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
	if dars, ok := r.opts.DARs[p.Name]; ok {
		return dars, nil
	}
	loaded, ok := r.dars[p.Name]
	if !ok {
		var found provision.DARs
		found, loaded.err = provision.Prepare(ctx, &types.LocalNetConfigPlan{Packages: []types.LocalNetConfigPackagePlan{p}}, nil)
		loaded.value = found[p.Name]
		r.dars[p.Name] = loaded
	}
	return loaded.value, loaded.err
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
	state := func(n *node) ([]provision.DAR, map[string]bool, error) {
		dars, err := r.load(ctx, p)
		if err != nil {
			return nil, nil, err
		}
		synchronizer := n.id.Synchronizers[alias]
		if synchronizer == "" {
			return nil, nil, fmt.Errorf("not connected to %s", alias)
		}
		vetted, err := once(ctx, r, n.vetted, synchronizer, func(ctx context.Context) (map[string]bool, error) { return n.VettedPackages(ctx, synchronizer) })
		return dars, vetted, err
	}
	name := p.Name + " on " + alias
	if declared(func(other types.LocalNetConfigPackagePlan) bool { return other.Name == p.Name }) {
		r.check(ctx, "vetting", validator, name, func(n *node) (string, error) {
			dars, vetted, err := state(n)
			if err != nil {
				return "", err
			}
			if missing := provision.Unvetted(dars, vetted); len(missing) > 0 {
				return "", fmt.Errorf("%s not vetted", count(len(missing), "package"))
			}
			return "vetted", nil
		})
		return
	}
	r.check(ctx, "vetting", validator, name, func(n *node) (string, error) {
		dars, vetted, err := state(n)
		if err != nil {
			return "", err
		}
		for _, d := range dars {
			neededBy := func(other types.LocalNetConfigPackagePlan) bool {
				list, err := r.load(ctx, other)
				return err == nil && slices.ContainsFunc(list, func(o provision.DAR) bool { return slices.Contains(o.Packages, d.Main) })
			}
			if vetted[d.Main] && !declared(neededBy) {
				return "", differs("vetted, but the file does not declare it")
			}
		}
		return "not vetted, as declared", nil
	})
}
