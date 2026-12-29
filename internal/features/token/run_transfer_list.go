package token

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
)

var pendingTransfersScanCap = maxHoldingsScan

type ListPendingTransfersOptions struct {
	Instance string
	Party    string

	Endpoint string
	Token    string
	Role     string
	Insecure bool
}

func RunListPendingTransfers(ctx context.Context, opts ListPendingTransfersOptions) (rows []types.TransferSummary, truncated bool, err error) {
	if opts.Endpoint == "" {
		return nil, false, ErrNeedsV2LocalNet
	}
	opts.Role = roleOrDefault(opts.Instance, opts.Role)
	party := ResolveAlias(aliasMapForInstance(opts.Instance), opts.Party)

	conn := LedgerConn{
		Endpoint: opts.Endpoint,
		Token:    opts.Token,
		Insecure: opts.Insecure,
		Instance: opts.Instance,
		Role:     opts.Role,
	}
	client, cleanup, err := dialLedgerFn(ctx, conn)
	if err != nil {
		return nil, false, err
	}
	defer cleanup()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	surfaces, err := discoverTokenSurfaces(ctx, client)
	if err != nil {
		return nil, false, err
	}
	if !surfaces.Any() {
		return nil, false, ErrNeedsV2LocalNet
	}

	end, err := client.LedgerEnd(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("ledger end: %w", err)
	}
	var parties []string
	if party != "" {
		parties = []string{party}
	}
	stream, err := client.ActiveContracts(ctx, ledger.ActiveContractsRequest{
		ActiveAtOffset: end.Offset,
		EventFormat:    transferInstructionInterfaceFilter(surfaces, parties),
	})
	if err != nil {
		return nil, false, fmt.Errorf("ACS query: %w", err)
	}
	out := make([]types.TransferSummary, 0)
	var scanned int
	for item := range stream {
		if item.Err != nil {
			return nil, false, fmt.Errorf("ACS stream: %w", item.Err)
		}
		scanned++
		if scanned > pendingTransfersScanCap {
			truncated = true
			break
		}
		entry, ok := item.Value.ContractEntry.(*lapiv2.GetActiveContractsResponse_ActiveContract)
		if !ok {
			continue
		}
		created := entry.ActiveContract.GetCreatedEvent()
		if created == nil {
			continue
		}
		tv, ok := extractTransferInstructionView(created.GetInterfaceViews())
		if !ok {
			continue
		}
		if party != "" && tv.Sender != party && tv.Receiver != party {
			continue
		}
		out = append(out, types.TransferSummary{
			ContractID:    created.GetContractId(),
			Sender:        tv.Sender,
			Receiver:      tv.Receiver,
			InstrumentID:  tv.InstrumentID,
			Amount:        tv.Amount,
			Generation:    tv.Generation,
			RequestedAt:   tv.RequestedAt,
			ExecuteBefore: tv.ExecuteBefore,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].RequestedAt != out[j].RequestedAt {
			return out[i].RequestedAt > out[j].RequestedAt
		}
		return out[i].ContractID < out[j].ContractID
	})
	return out, truncated, nil
}

type transferInstructionView struct {
	Sender        string
	Receiver      string
	InstrumentID  string
	Amount        string
	Generation    string
	RequestedAt   string
	ExecuteBefore string
}

func extractTransferInstructionView(views []*lapiv2.InterfaceView) (transferInstructionView, bool) {
	for _, iv := range views {
		id := iv.GetInterfaceId()
		if id == nil || id.GetEntityName() != "TransferInstruction" {
			continue
		}
		if iv.ViewValue == nil {
			continue
		}
		out := transferInstructionView{Generation: "v1"}
		if g, ok := interfaceGeneration(id); ok && g == genV2 {
			out.Generation = "v2"
		}
		for _, f := range iv.ViewValue.Fields {
			if f.Label != "transfer" {
				continue
			}
			if rec := recordOf(f.Value); rec != nil {
				walkTransferFields(rec.Fields, &out)
			}
		}
		if out.Sender == "" && out.Receiver == "" && out.Amount == "" {
			continue
		}
		return out, true
	}
	return transferInstructionView{}, false
}

func walkTransferFields(fields []*lapiv2.RecordField, out *transferInstructionView) {
	for _, f := range fields {
		switch f.Label {
		case "sender":
			out.Sender = transferPartyOf(f.Value)
		case "receiver":
			out.Receiver = transferPartyOf(f.Value)
		case "amount":
			out.Amount = numericOf(f.Value)
		case "instrumentId":
			if rec := recordOf(f.Value); rec != nil {
				for _, af := range rec.Fields {
					if af.Label == "id" {
						out.InstrumentID = textOf(af.Value)
					}
				}
			}
		case "requestedAt":
			out.RequestedAt = microTimeOf(f.Value)
		case "executeBefore":
			out.ExecuteBefore = microTimeOf(f.Value)
		}
	}
}

func transferPartyOf(v *lapiv2.Value) string {
	if rec := recordOf(v); rec != nil {
		for _, af := range rec.Fields {
			if af.Label == "owner" {
				return optionalPartyOf(af.Value)
			}
		}
		return ""
	}
	return partyOf(v)
}

func microTimeOf(v *lapiv2.Value) string {
	if v == nil {
		return ""
	}
	if ts, ok := v.Sum.(*lapiv2.Value_Timestamp); ok {
		return time.UnixMicro(ts.Timestamp).UTC().Format(time.RFC3339)
	}
	return ""
}
