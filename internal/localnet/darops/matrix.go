package darops

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	adminproto "github.com/bitdynamics-ab/canton-devkit/internal/canton/admin/proto"
	"github.com/bitdynamics-ab/canton-devkit/internal/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
)

type MatrixRequest struct {
	State         *registry.State
	MainIDs       []string
	Synchronizers []string
}

func VettingMatrix(ctx context.Context, dial Dialers, req MatrixRequest) (map[string][]types.DARVettingRow, error) {
	out := make(map[string][]types.DARVettingRow, len(req.MainIDs))
	matched := map[string]bool{}
	readLedger := false
	now := time.Now()
	for _, name := range participants.Names(req.State) {
		rows, refs, err := ledgerVetting(ctx, dial.Ledger, req, name, now)
		if err != nil {
			rows = listDarsVetting(ctx, dial.Admin, req.State, name, req.MainIDs)
		} else {
			readLedger = true
		}
		for _, ref := range refs {
			matched[ref] = true
		}
		for _, main := range req.MainIDs {
			out[main] = append(out[main], rows[main]...)
		}
	}
	if readLedger {
		for _, ref := range req.Synchronizers {
			if !matched[ref] {
				return nil, fmt.Errorf("%w %q: no participant is connected to it", ledger.ErrUnknownSynchronizer, ref)
			}
		}
	}
	return out, nil
}

func ledgerVetting(ctx context.Context, dial LedgerDialer, req MatrixRequest, name string, now time.Time) (map[string][]types.DARVettingRow, []string, error) {
	reader, closeFn, err := dial(ctx, req.State, name)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = closeFn() }()
	id, err := reader.GetParticipantId(ctx)
	if err != nil {
		return nil, nil, err
	}
	connected, err := reader.ConnectedSynchronizersAll(ctx)
	if err != nil {
		return nil, nil, err
	}
	rows := make(map[string][]types.DARVettingRow, len(req.MainIDs))
	if len(connected) == 0 {
		for _, main := range req.MainIDs {
			rows[main] = []types.DARVettingRow{{Role: name, Participant: name, Error: "not connected to a synchronizer"}}
		}
		return rows, nil, nil
	}
	targets, refs := filterSynchronizers(sortedSynchronizers(connected), req.Synchronizers)
	vetted, err := vettedOn(ctx, reader, id.GetParticipantId(), req.MainIDs, targets, now)
	if err != nil {
		return nil, nil, err
	}
	for _, main := range req.MainIDs {
		for _, s := range targets {
			rows[main] = append(rows[main], types.DARVettingRow{
				Role:         name,
				Participant:  name,
				Synchronizer: s.Alias,
				Vetted:       vetted[main][s.ID],
			})
		}
	}
	return rows, refs, nil
}

func sortedSynchronizers(connected []ledger.ConnectedSynchronizer) []ledger.ConnectedSynchronizer {
	out := slices.Clone(connected)
	slices.SortFunc(out, func(a, b ledger.ConnectedSynchronizer) int {
		return cmp.Or(cmp.Compare(a.Alias, b.Alias), cmp.Compare(a.ID, b.ID))
	})
	return out
}

func filterSynchronizers(connected []ledger.ConnectedSynchronizer, refs []string) ([]ledger.ConnectedSynchronizer, []string) {
	if len(refs) == 0 {
		return connected, nil
	}
	var out []ledger.ConnectedSynchronizer
	var matched []string
	for _, s := range connected {
		hit := false
		for _, ref := range refs {
			if ref == s.Alias || ref == s.ID {
				hit = true
				matched = append(matched, ref)
			}
		}
		if hit {
			out = append(out, s)
		}
	}
	return out, matched
}

func listDarsVetting(ctx context.Context, dial AdminDialer, state *registry.State, name string, mainIDs []string) map[string][]types.DARVettingRow {
	vetted, errMsg := listDars(ctx, dial, state, name)
	rows := make(map[string][]types.DARVettingRow, len(mainIDs))
	for _, main := range mainIDs {
		row := types.DARVettingRow{Role: name, Participant: name, Error: errMsg}
		if errMsg == "" {
			row.Vetted = isVetted(vetted, main)
		}
		rows[main] = []types.DARVettingRow{row}
	}
	return rows
}

func listDars(ctx context.Context, dial AdminDialer, state *registry.State, name string) ([]*adminproto.DarDescription, string) {
	cfg, err := ResolveParticipant(state, name, "", true)
	if err != nil {
		return nil, shortResolveError(err)
	}
	lister, closeFn, err := dial(ctx, cfg)
	if err != nil {
		return nil, "dial: " + err.Error()
	}
	defer func() { _ = closeFn() }()
	resp, err := lister.ListDars(ctx, &adminproto.ListDarsRequest{})
	if err != nil {
		return nil, "list: " + err.Error()
	}
	return resp.GetDars(), ""
}
