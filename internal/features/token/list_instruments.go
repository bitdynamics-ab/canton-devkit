package token

import (
	"context"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
)

func ListInstruments(ctx context.Context, opts BalanceOptions) (types.TokenListResponse, error) {
	resp := types.TokenListResponse{SchemaVersion: types.SchemaVersion}
	if opts.Endpoint != "" {
		if insts, err := RunInstruments(ctx, opts); err == nil {
			instruments := make([]types.InstrumentRef, len(insts))
			for i, it := range insts {
				instruments[i] = types.InstrumentRef(it)
			}
			resp.Instruments = &instruments
			return resp, nil
		}
	}
	refs, err := ListTokens(opts.Instance)
	if err != nil {
		return types.TokenListResponse{}, err
	}
	tokens := make([]types.TokenRef, len(refs))
	for i, r := range refs {
		tokens[i] = types.TokenRef(r)
	}
	resp.Tokens = &tokens
	return resp, nil
}
