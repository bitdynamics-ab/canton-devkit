package provision

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

func (r *run) users(ctx context.Context) error {
	for _, u := range r.plan.Users {
		r.step(u.Node + "/" + u.ID)
		if err := r.ensureUser(ctx, u); err != nil {
			return err
		}
	}
	return nil
}

func (r *run) referencedParties(ctx context.Context, u types.LocalNetConfigUserPlan) (string, map[string]string, error) {
	ids := map[string]string{}
	hints := []string{}
	if u.PrimaryParty != "" {
		hints = append(hints, u.PrimaryParty)
	}
	for _, p := range u.Parties {
		hints = append(hints, p.Hint)
	}
	for _, h := range hints {
		id, err := r.ensureParty(ctx, u.Node, h)
		if err != nil {
			return "", nil, err
		}
		ids[h] = id
	}
	return ids[u.PrimaryParty], ids, nil
}

func (r *run) ensureUser(ctx context.Context, u types.LocalNetConfigUserPlan) error {
	it := Item{Kind: "user", Node: u.Node, Subject: u.ID}
	primary, ids, err := r.referencedParties(ctx, u)
	if err != nil {
		return err
	}
	rights, anyParty, err := userRights(u, primary, ids)
	if err != nil {
		return r.fail(it, err)
	}
	n, err := r.node(ctx, u.Node)
	if err != nil {
		return r.fail(it, err)
	}
	existing, err := r.lookupUser(ctx, n, u.ID)
	if err != nil {
		return r.fail(it, err)
	}
	var notes []string
	if existing == nil {
		it.Action = ActionCreated
		err = r.opts.Retry.Do(ctx, func(ctx context.Context) error {
			_, err := n.ledger.CreateUser(ctx, &adminv2.User{Id: u.ID, PrimaryParty: primary}, nil)
			if status.Code(err) == codes.AlreadyExists {
				return nil
			}
			return err
		})
		if err != nil {
			return r.fail(it, fmt.Errorf("create: %w", err))
		}
		n.primaries[u.ID] = primary
	} else {
		kept := existing.GetPrimaryParty()
		n.primaries[u.ID] = kept
		if primary != "" && kept != primary {
			notes = append(notes, keptPrimary(kept))
		}
	}
	var granted int
	err = r.opts.Retry.Do(ctx, func(ctx context.Context) error {
		got, err := n.ledger.GrantUserRights(ctx, u.ID, rights)
		granted = len(got)
		return err
	})
	if err != nil {
		return r.fail(it, fmt.Errorf("grant rights: %w", err))
	}
	if anyParty {
		if err := r.opts.Retry.Do(ctx, func(ctx context.Context) error { return n.ledger.GrantActAsAnyParty(ctx, u.ID) }); err != nil {
			return r.fail(it, fmt.Errorf("grant %s: %w", localnetconfig.RightCanActAsAnyParty, err))
		}
	}
	if granted > 0 {
		notes = append(notes, fmt.Sprintf("%d %s granted", granted, plural(granted, "right", "rights")))
		if it.Action == "" {
			it.Action = ActionUpdated
		}
	}
	if it.Action == "" {
		it.Action = ActionExists
	}
	it.Detail = strings.Join(notes, "; ")
	r.record(it)
	return nil
}

func (r *run) lookupUser(ctx context.Context, n *node, id string) (*adminv2.User, error) {
	var user *adminv2.User
	err := r.opts.Retry.Do(ctx, func(ctx context.Context) error {
		u, err := n.ledger.GetUser(ctx, id)
		if status.Code(err) == codes.NotFound {
			return nil
		}
		user = u
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("look up: %w", err)
	}
	return user, nil
}

func (r *run) primaryParties(n *node) PrimaryParty {
	return func(ctx context.Context, user string) (string, bool, error) {
		if party, known := n.primaries[user]; known {
			return party, true, nil
		}
		u, err := r.lookupUser(ctx, n, user)
		if err != nil {
			return "", false, fmt.Errorf("user %s: %w", user, err)
		}
		if u == nil {
			return "", false, nil
		}
		n.primaries[user] = u.GetPrimaryParty()
		return u.GetPrimaryParty(), true, nil
	}
}

func PrimaryParties(l Ledger) PrimaryParty {
	return func(ctx context.Context, user string) (string, bool, error) {
		u, err := l.GetUser(ctx, user)
		if status.Code(err) == codes.NotFound {
			return "", false, nil
		}
		if err != nil {
			return "", false, fmt.Errorf("user %s: look up: %w", user, err)
		}
		return u.GetPrimaryParty(), true, nil
	}
}

func keptPrimary(party string) string {
	if party == "" {
		return "has no primary party, so it gets no wallet"
	}
	return "keeps primary party " + party
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func partyRight(right, party string) *adminv2.Right {
	switch localnetconfig.Right(right) {
	case localnetconfig.RightCanActAs:
		return &adminv2.Right{Kind: &adminv2.Right_CanActAs_{CanActAs: &adminv2.Right_CanActAs{Party: party}}}
	case localnetconfig.RightCanReadAs:
		return &adminv2.Right{Kind: &adminv2.Right_CanReadAs_{CanReadAs: &adminv2.Right_CanReadAs{Party: party}}}
	case localnetconfig.RightCanExecuteAs:
		return &adminv2.Right{Kind: &adminv2.Right_CanExecuteAs_{CanExecuteAs: &adminv2.Right_CanExecuteAs{Party: party}}}
	}
	return nil
}

func participantRight(right string) *adminv2.Right {
	switch localnetconfig.Right(right) {
	case localnetconfig.RightParticipantAdmin:
		return &adminv2.Right{Kind: &adminv2.Right_ParticipantAdmin_{ParticipantAdmin: &adminv2.Right_ParticipantAdmin{}}}
	case localnetconfig.RightIdentityProviderAdmin:
		return &adminv2.Right{Kind: &adminv2.Right_IdentityProviderAdmin_{IdentityProviderAdmin: &adminv2.Right_IdentityProviderAdmin{}}}
	case localnetconfig.RightCanReadAsAnyParty:
		return &adminv2.Right{Kind: &adminv2.Right_CanReadAsAnyParty_{CanReadAsAnyParty: &adminv2.Right_CanReadAsAnyParty{}}}
	case localnetconfig.RightCanExecuteAsAnyParty:
		return &adminv2.Right{Kind: &adminv2.Right_CanExecuteAsAnyParty_{CanExecuteAsAnyParty: &adminv2.Right_CanExecuteAsAnyParty{}}}
	}
	return nil
}

func userRights(u types.LocalNetConfigUserPlan, primary string, ids map[string]string) ([]*adminv2.Right, bool, error) {
	var out []*adminv2.Right
	add := func(r *adminv2.Right) {
		if !slices.ContainsFunc(out, func(h *adminv2.Right) bool { return proto.Equal(h, r) }) {
			out = append(out, r)
		}
	}
	if primary != "" {
		add(partyRight(string(localnetconfig.RightCanActAs), primary))
	}
	anyParty := false
	for _, right := range u.Rights {
		if right == string(localnetconfig.RightCanActAsAnyParty) {
			anyParty = true
			continue
		}
		if r := participantRight(right); r != nil {
			add(r)
			continue
		}
		if primary == "" {
			return nil, false, fmt.Errorf("right %s needs a primaryParty", right)
		}
		r := partyRight(right, primary)
		if r == nil {
			return nil, false, fmt.Errorf("unknown right %q", right)
		}
		add(r)
	}
	for _, p := range u.Parties {
		for _, right := range p.Rights {
			r := partyRight(right, ids[p.Hint])
			if r == nil {
				return nil, false, fmt.Errorf("unknown right %q for party %s", right, p.Hint)
			}
			add(r)
		}
	}
	return out, anyParty, nil
}
