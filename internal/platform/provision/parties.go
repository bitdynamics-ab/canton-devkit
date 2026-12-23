package provision

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type node struct {
	name      string
	id        string
	plan      *types.LocalNetConfigNode
	ledger    Ledger
	namespace string
	syncs     map[string]string
	aliases   []string
	parties   map[string]string
	primaries map[string]string
	validator Validator
	wallets   map[string]bool
}

func (r *run) node(ctx context.Context, name string) (*node, error) {
	if n, ok := r.nodes[name]; ok {
		return n, nil
	}
	pn, err := r.planNode(name)
	if err != nil {
		return nil, err
	}
	l, err := r.clients.Ledger(ctx, name)
	if err != nil {
		return nil, err
	}
	n := &node{name: name, plan: pn, ledger: l, syncs: map[string]string{}, aliases: r.aliasesOf(pn), parties: map[string]string{}, primaries: map[string]string{}}
	err = r.opts.Retry.Do(ctx, func(ctx context.Context) error {
		id, err := l.GetParticipantId(ctx)
		if err != nil {
			return err
		}
		ns, ok := strings.CutPrefix(id.GetParticipantId(), "participant::")
		if !ok || ns == "" {
			return fmt.Errorf("unexpected participant id %q", id.GetParticipantId())
		}
		n.id = id.GetParticipantId()
		n.namespace = ns
		connected, err := l.ConnectedSynchronizersAll(ctx)
		if err != nil {
			return err
		}
		for _, s := range connected {
			n.syncs[s.Alias] = s.ID
		}
		if missing := n.missingSynchronizers(); len(missing) > 0 {
			return Pending("%s is not connected to %s yet", name, strings.Join(missing, ", "))
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("wait for %s: %w", name, err)
	}
	r.nodes[name] = n
	return n, nil
}

func (n *node) missingSynchronizers() []string {
	var out []string
	for _, a := range n.aliases {
		if n.syncs[a] == "" {
			out = append(out, a)
		}
	}
	return out
}

func (r *run) parties(ctx context.Context) error {
	for _, p := range r.plan.Parties {
		r.step(p.Node + "/" + p.Hint)
		if _, err := r.ensureParty(ctx, p.Node, p.Hint); err != nil {
			return err
		}
	}
	return nil
}

func (r *run) ensureParty(ctx context.Context, nodeName, hint string) (string, error) {
	it := Item{Kind: "party", Node: nodeName, Subject: hint}
	n, err := r.node(ctx, nodeName)
	if err != nil {
		return "", r.fail(it, err)
	}
	if id, ok := n.parties[hint]; ok {
		return id, nil
	}
	id, created, err := r.partyOnParticipant(ctx, n, hint)
	if err != nil {
		return "", r.fail(it, err)
	}
	wanted := n.aliases
	if created {
		wanted = wanted[1:]
	}
	added, err := r.partyOnSynchronizers(ctx, n, hint, id, wanted)
	if err != nil {
		return "", r.fail(it, err)
	}
	it.Action = ActionExists
	switch {
	case created:
		it.Action = ActionCreated
	case len(added) > 0:
		it.Action = ActionUpdated
	}
	it.Detail = "on " + strings.Join(n.aliases, ", ")
	if len(added) > 0 && !created {
		it.Detail = "added on " + strings.Join(added, ", ")
	}
	r.record(it)
	n.parties[hint] = id
	return id, nil
}

func (r *run) partyOnParticipant(ctx context.Context, n *node, hint string) (string, bool, error) {
	id := hint + "::" + n.namespace
	var local bool
	err := r.opts.Retry.Do(ctx, func(ctx context.Context) error {
		details, err := n.ledger.GetParties(ctx, []string{id})
		if err != nil {
			return err
		}
		local = slices.ContainsFunc(details, func(d *adminv2.PartyDetails) bool { return d.GetParty() == id && d.GetIsLocal() })
		return nil
	})
	if err != nil || local {
		return id, false, err
	}
	allocated, err := r.allocate(ctx, n, hint, n.aliases[0])
	return allocated, err == nil, err
}

func (r *run) allocate(ctx context.Context, n *node, hint, alias string) (string, error) {
	var id string
	err := r.opts.Retry.Do(ctx, func(ctx context.Context) error {
		resp, err := n.ledger.AllocateParty(ctx, &adminv2.AllocatePartyRequest{PartyIdHint: hint, SynchronizerId: n.syncs[alias]})
		if err != nil {
			return err
		}
		id = resp.GetPartyDetails().GetParty()
		return nil
	})
	if status.Code(err) == codes.AlreadyExists {
		return hint + "::" + n.namespace, nil
	}
	if err != nil {
		return "", fmt.Errorf("allocate on %s: %w", alias, err)
	}
	return id, nil
}

func (r *run) partyOnSynchronizers(ctx context.Context, n *node, hint, id string, wanted []string) ([]string, error) {
	if len(wanted) == 0 {
		return nil, nil
	}
	var hosted []ledger.ConnectedSynchronizer
	err := r.opts.Retry.Do(ctx, func(ctx context.Context) error {
		var err error
		hosted, err = n.ledger.ConnectedSynchronizersFor(ctx, id)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("look up the synchronizers of %s: %w", id, err)
	}
	var added []string
	for _, alias := range wanted {
		if slices.ContainsFunc(hosted, func(s ledger.ConnectedSynchronizer) bool { return s.ID == n.syncs[alias] }) {
			continue
		}
		if _, err := r.allocate(ctx, n, hint, alias); err != nil {
			return added, err
		}
		added = append(added, alias)
	}
	return added, nil
}
