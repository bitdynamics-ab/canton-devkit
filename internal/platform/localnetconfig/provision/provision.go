package provision

import (
	"context"
	"fmt"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig/network"
)

type Options struct {
	Retry    network.RetryPolicy
	Progress func(item string, percent int)
}

type Result struct {
	Created int
	Updated int
	Kept    int
	Notes   []string
}

func (r Result) String() string {
	var parts []string
	for _, c := range []struct {
		n    int
		what string
	}{{r.Created, "created"}, {r.Updated, "updated"}, {r.Kept, "already in place"}} {
		if c.n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", c.n, c.what))
		}
	}
	if len(parts) == 0 {
		return "nothing to create"
	}
	return strings.Join(parts, ", ")
}

func Declares(plan *types.LocalNetConfigPlan) bool {
	return len(plan.Parties)+len(plan.Users)+len(plan.Packages) > 0
}

type run struct {
	plan  *types.LocalNetConfigPlan
	net   network.Network
	opts  Options
	nodes map[string]*node
	dars  DARs
	steps int
	done  int
	out   Result
}

type node struct {
	network.Node
	name      string
	id        network.Identity
	declared  []string
	primaries map[string]string
	wallets   map[string]bool
}

func Apply(ctx context.Context, plan *types.LocalNetConfigPlan, dars DARs, net network.Network, opts Options) (Result, error) {
	if opts.Retry == (network.RetryPolicy{}) {
		opts.Retry = network.DefaultRetry
	}
	r := &run{plan: plan, net: net, opts: opts, dars: dars, nodes: map[string]*node{}}
	parties, funded := Parties(plan), Funded(plan)
	r.steps = len(parties) + len(plan.Users) + len(funded) + len(plan.Vetting)
	for _, p := range plan.Packages {
		r.steps += len(p.UploadTo)
	}
	for _, p := range parties {
		if err := r.step(ctx, "party "+p.Hint, p.Node, func(n *node) error { return r.party(ctx, n, p.Hint) }); err != nil {
			return r.out, err
		}
	}
	for _, u := range plan.Users {
		if err := r.step(ctx, "user "+u.ID, u.Node, func(n *node) error { return r.user(ctx, n, u) }); err != nil {
			return r.out, err
		}
	}
	for _, p := range funded {
		if err := r.step(ctx, "balance of "+p.Hint, p.Node, func(n *node) error { return r.fund(ctx, n, p) }); err != nil {
			return r.out, err
		}
	}
	for _, p := range plan.Packages {
		for _, target := range p.UploadTo {
			if err := r.step(ctx, "package "+p.Name, target, func(n *node) error { return r.upload(ctx, n, p.Name) }); err != nil {
				return r.out, err
			}
		}
	}
	for _, c := range plan.Vetting {
		if err := r.step(ctx, "vetting of "+c.Package+" for "+c.Synchronizer, c.Node, func(n *node) error { return r.vet(ctx, n, c) }); err != nil {
			return r.out, err
		}
	}
	return r.out, nil
}

func (r *run) progress(item string) {
	if r.opts.Progress != nil {
		r.opts.Progress(item, 100*r.done/max(r.steps, 1))
	}
	r.done++
}

func (r *run) step(ctx context.Context, what, on string, do func(*node) error) error {
	what += " on " + on
	r.progress(what)
	n, err := r.node(ctx, on)
	if err == nil {
		err = do(n)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

func (r *run) retry(ctx context.Context, op func(context.Context) error) error {
	return r.opts.Retry.Do(ctx, op)
}

func (r *run) count(created, updated bool) {
	switch {
	case created:
		r.out.Created++
	case updated:
		r.out.Updated++
	default:
		r.out.Kept++
	}
}

func (r *run) node(ctx context.Context, name string) (*node, error) {
	if n, ok := r.nodes[name]; ok {
		return n, nil
	}
	client, err := r.net.Node(ctx, name)
	if err != nil {
		return nil, err
	}
	n := &node{Node: client, name: name, declared: Aliases(r.plan, name), primaries: map[string]string{}}
	err = r.retry(ctx, func(ctx context.Context) error {
		n.id, err = client.Identity(ctx)
		if err != nil {
			return err
		}
		for _, alias := range n.declared {
			if n.id.Synchronizers[alias] == "" {
				return network.Pending("%s is not connected to %s yet", name, alias)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	r.nodes[name] = n
	return n, nil
}
