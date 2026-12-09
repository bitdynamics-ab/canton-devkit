package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/token"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	regclient "github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/idempotency"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const tokensBodyMax = 64 << 10

func Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/tokens", handleTokensList)
	mux.HandleFunc("GET /api/tokens/identity", handleTokenIdentity)
	mux.HandleFunc("GET /api/tokens/matrix", handleTokenMatrix)
	mux.HandleFunc("GET /api/tokens/{symbol}", handleTokenDetail)
	mux.HandleFunc("GET /api/tokens/{symbol}/summary", handleTokenSummary)
	mux.HandleFunc("GET /api/tokens/{symbol}/activity", handleTokenActivity)
	mux.HandleFunc("GET /api/tokens/{symbol}/holdings", handleTokenHoldings)
	idem := idempotency.NewStore()
	mux.HandleFunc("POST /api/tokens", idem.Wrap(handleTokensCreate))
	mux.HandleFunc("POST /api/tokens/demo", idem.Wrap(handleTokensDemo))
	mux.HandleFunc("POST /api/tokens/{symbol}/mint", idem.Wrap(handleTokenMint))
	mux.HandleFunc("POST /api/tokens/{symbol}/transfer", idem.Wrap(handleTokenTransfer))
	mux.HandleFunc("GET /api/tokens/transfers", handlePendingTransfersList)
	mux.HandleFunc("POST /api/tokens/transfers/{id}/accept", idem.Wrap(handleTokenAccept))
	mux.HandleFunc("POST /api/tokens/{symbol}/burn", idem.Wrap(handleTokenBurn))
	mux.HandleFunc("POST /api/tokens/{symbol}/faucet", idem.Wrap(handleTokenFaucet))
	mux.HandleFunc("GET /api/tokens/allocations", handleAllocationsList)
	mux.HandleFunc("POST /api/tokens/{symbol}/allocate", idem.Wrap(handleTokenAllocate))
	mux.HandleFunc("POST /api/tokens/allocations/{id}/withdraw", idem.Wrap(handleAllocationWithdraw))
	mux.HandleFunc("POST /api/tokens/allocations/{id}/cancel", idem.Wrap(handleAllocationCancel))
	mux.HandleFunc("GET /api/parties", handlePartiesList)
	mux.HandleFunc("POST /api/parties", handlePartiesCreate)
	mux.HandleFunc("DELETE /api/parties/{alias}", handlePartiesRemove)
}

func aliasMap(instance string) map[string]string {
	out := map[string]string{}
	state, err := registry.Read(instance)
	if err != nil {
		return out
	}
	for _, ref := range state.Parties {
		if ref.PartyID != "" {
			out[ref.PartyID] = ref.Alias
		}
	}
	return out
}

func handlePartiesList(w http.ResponseWriter, r *http.Request) {
	instance, err := instanceFromQuery(r)
	if err != nil {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
		return
	}
	role := roleFromQuery(r)
	parties, err := token.RunPartyList(r.Context(), token.PartyOptions{
		Instance: instance, Role: role, Insecure: true,
		Endpoint: liveLedgerEndpoint(instance, role),
	})
	if err != nil {
		httpjson.WriteError(w, http.StatusInternalServerError, "list parties", err)
		return
	}
	httpjson.WriteJSON(w, http.StatusOK, map[string]any{
		"schema_version": types.SchemaVersion,
		"parties":        parties,
	})
}

func handlePartiesCreate(w http.ResponseWriter, r *http.Request) {
	instance, err := instanceFromQuery(r)
	if err != nil {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
		return
	}
	var req struct {
		Alias string `json:"alias"`
		Role  string `json:"role"`
	}
	if err := decodeJSON(r.Body, &req); err != nil {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
		return
	}
	role := req.Role
	if role == "" {
		role = token.DefaultRole
	}
	ep := liveLedgerEndpoint(instance, role)
	if ep == "" {
		httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable, "PARTICIPANT_PORT_NOT_RECORDED",
			"no live ledger endpoint for instance "+instance+" — restart it so ports are captured")
		return
	}
	ref, err := token.RunPartyNew(r.Context(), token.PartyOptions{
		Instance: instance, Alias: req.Alias, Role: role, Insecure: true, Endpoint: ep,
	})
	if err != nil {
		mapTokenError(w, err, "party new")
		return
	}
	httpjson.WriteJSON(w, http.StatusCreated, ref)
}

func handlePartiesRemove(w http.ResponseWriter, r *http.Request) {
	instance, err := instanceFromQuery(r)
	if err != nil {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
		return
	}
	if err := token.RunPartyRemove(instance, r.PathValue("alias")); err != nil {
		mapTokenError(w, err, "party rm")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func handleTokenIdentity(w http.ResponseWriter, r *http.Request) {
	instance, err := instanceFromQuery(r)
	if err != nil {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
		return
	}
	httpjson.WriteJSON(w, http.StatusOK, types.TokenIdentityResponse{
		SchemaVersion:  types.SchemaVersion,
		Instance:       instance,
		AvailableRoles: token.Roles(),
		CurrentRole:    roleFromQuery(r),
	})
}

func handleTokensList(w http.ResponseWriter, r *http.Request) {
	instance, err := instanceFromQuery(r)
	if err != nil {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
		return
	}
	role := roleFromQuery(r)
	endpoint := liveLedgerEndpoint(instance, role)
	resp, err := token.ListInstruments(r.Context(), token.BalanceOptions{
		Instance: instance, Role: role, Insecure: true,
		Endpoint: endpoint,
	})
	if err != nil {
		httpjson.WriteError(w, http.StatusInternalServerError, "list tokens", err)
		return
	}
	resp.ResolvedEndpoint = types.ResolvedEndpoint{Endpoint: endpoint, Role: role}
	httpjson.WriteJSON(w, http.StatusOK, resp)
}

func handleTokenMatrix(w http.ResponseWriter, r *http.Request) {
	instance, err := instanceFromQuery(r)
	if err != nil {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
		return
	}
	role := roleFromQuery(r)
	ep := liveLedgerEndpoint(instance, role)
	if ep == "" {
		httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable, "PARTICIPANT_PORT_NOT_RECORDED",
			"no live ledger endpoint for instance "+instance+" — restart it so ports are captured")
		return
	}
	matrix, err := token.RunBalanceMatrix(r.Context(), token.BalanceOptions{
		Instance: instance, Role: role, Insecure: true, Endpoint: ep,
	})
	if err != nil {
		httpjson.WriteError(w, http.StatusInternalServerError, "balance matrix", err)
		return
	}
	httpjson.WriteJSON(w, http.StatusOK, map[string]any{
		"schema_version": types.SchemaVersion,
		"matrix":         matrix,
		"aliases":        aliasMap(instance),
	})
}

func handleTokenDetail(w http.ResponseWriter, r *http.Request) {
	instance, err := instanceFromQuery(r)
	if err != nil {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
		return
	}
	sym := r.PathValue("symbol")
	ref, err := token.ResolveBySymbol(instance, sym)
	if err != nil {
		httpjson.WriteErrorWithCode(w, http.StatusNotFound, "INSTRUMENT_NOT_FOUND", err.Error())
		return
	}
	httpjson.WriteJSON(w, http.StatusOK, ref)
}

func handleTokenSummary(w http.ResponseWriter, r *http.Request) {
	instance, err := instanceFromQuery(r)
	if err != nil {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
		return
	}
	role := roleFromQuery(r)
	ep := liveLedgerEndpoint(instance, role)
	if ep == "" {
		httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable, "PARTICIPANT_PORT_NOT_RECORDED",
			"no live ledger endpoint for instance "+instance+" — restart it so ports are captured")
		return
	}
	sym := r.PathValue("symbol")
	instrumentID := sym
	if ref, rerr := token.ResolveBySymbol(instance, sym); rerr == nil && ref.InstrumentID != "" {
		instrumentID = ref.InstrumentID
	}
	summary, err := token.RunInstrumentSummary(r.Context(), token.BalanceOptions{
		Instance: instance, Role: role, Insecure: true, Endpoint: ep,
		Instrument: instrumentID,
	})
	if err != nil {
		httpjson.WriteError(w, http.StatusInternalServerError, "instrument summary", err)
		return
	}
	httpjson.WriteJSON(w, http.StatusOK, map[string]any{
		"schema_version": types.SchemaVersion,
		"summary":        summary,
		"aliases":        aliasMap(instance),
	})
}

func handleTokenActivity(w http.ResponseWriter, r *http.Request) {
	instance, err := instanceFromQuery(r)
	if err != nil {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
		return
	}
	role := roleFromQuery(r)
	ep := liveLedgerEndpoint(instance, role)
	if ep == "" {
		httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable, "PARTICIPANT_PORT_NOT_RECORDED",
			"no live ledger endpoint for instance "+instance+" — restart it so ports are captured")
		return
	}
	sym := r.PathValue("symbol")
	instrumentID := sym
	if ref, rerr := token.ResolveBySymbol(instance, sym); rerr == nil && ref.InstrumentID != "" {
		instrumentID = ref.InstrumentID
	}
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, perr := strconv.Atoi(v); perr == nil && n > 0 && n <= 500 {
			limit = n
		}
	}
	res, err := token.RunActivityResult(r.Context(), token.BalanceOptions{
		Instance: instance, Role: role, Insecure: true, Endpoint: ep,
		Instrument: instrumentID, Limit: limit,
	})
	if err != nil {
		httpjson.WriteError(w, http.StatusInternalServerError, "token activity", err)
		return
	}
	httpjson.WriteJSON(w, http.StatusOK, map[string]any{
		"schema_version": types.SchemaVersion,
		"events":         res.Events,
		"truncated":      res.Truncated,
		"aliases":        aliasMap(instance),
		"endpoint":       ep,
		"role":           role,
	})
}

func handleTokenHoldings(w http.ResponseWriter, r *http.Request) {
	instance, err := instanceFromQuery(r)
	if err != nil {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
		return
	}
	role := roleFromQuery(r)
	endpoint := token.ResolveLedgerEndpoint(instance, role)
	opts := token.BalanceOptions{
		Instance:   instance,
		Party:      r.URL.Query().Get("party"),
		Instrument: r.PathValue("symbol"),
		Role:       role,
		Insecure:   true,
		Endpoint:   endpoint,
	}
	if r.URL.Query().Get("expand") == "contracts" && endpoint != "" {
		contracts, cerr := token.RunWorkspaceHoldings(r.Context(), opts)
		if cerr != nil {
			mapTokenError(w, cerr, "holdings")
			return
		}
		httpjson.WriteJSON(w, http.StatusOK, map[string]any{
			"schema_version": types.SchemaVersion,
			"contracts":      contracts,
		})
		return
	}
	rows, truncated, err := token.RunBalance(r.Context(), nil, opts)
	if err != nil {
		mapTokenError(w, err, "balance")
		return
	}
	source := token.SourceRegistry
	if endpoint != "" {
		source = token.SourceLedger
	}
	httpjson.WriteJSON(w, http.StatusOK, types.TokenHoldingsResponse{
		SchemaVersion:    types.SchemaVersion,
		ResolvedEndpoint: types.ResolvedEndpoint{Endpoint: endpoint, Role: role},
		Source:           types.HoldingSource(source),
		Holdings:         httpToHoldings(rows),
		Truncated:        truncated,
	})
}

func httpToHoldings(rows []token.BalanceRow) []types.TokenHolding {
	out := make([]types.TokenHolding, 0, len(rows))
	for _, r := range rows {
		out = append(out, types.TokenHolding{
			InstrumentSymbol: r.InstrumentSymbol,
			InstrumentID:     r.InstrumentID,
			Party:            r.Party,
			Amount:           r.Amount,
			Source:           types.HoldingSource(r.Source),
		})
	}
	return out
}

func handleTokensCreate(w http.ResponseWriter, r *http.Request) {
	instance, err := instanceFromQuery(r)
	if err != nil {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
		return
	}
	var req types.TokenCreateRequest
	if err := decodeJSON(r.Body, &req); err != nil {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
		return
	}
	role := roleFromQuery(r)
	res, err := runTokenCreate(token.CreateOptions{
		Instance:      instance,
		Name:          req.Name,
		Symbol:        req.Symbol,
		Decimals:      req.Decimals,
		InitialSupply: req.InitialSupply,
		Issuer:        req.Issuer,
		Endpoint:      liveLedgerEndpoint(instance, role),
		Role:          role,
		Insecure:      true,
	})
	if err != nil {
		mapTokenError(w, err, "create")
		return
	}
	httpjson.WriteJSON(w, http.StatusCreated, res.Response())
}

func handleTokensDemo(w http.ResponseWriter, r *http.Request) {
	instance, err := instanceFromQuery(r)
	if err != nil {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
		return
	}
	var req struct {
		Symbol        string `json:"symbol"`
		InitialSupply string `json:"initial_supply"`
		Decimals      int    `json:"decimals"`
	}
	if err := decodeJSON(r.Body, &req); err != nil && !errors.Is(err, io.EOF) {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
		return
	}
	role := roleFromQuery(r)
	res, err := runTokenDemo(r.Context(), nil, token.DemoOptions{
		Instance:      instance,
		Role:          role,
		Endpoint:      liveLedgerEndpoint(instance, role),
		Insecure:      true,
		Symbol:        req.Symbol,
		InitialSupply: req.InitialSupply,
		Decimals:      req.Decimals,
	})
	if err != nil {
		mapTokenError(w, err, "demo")
		return
	}
	httpjson.WriteJSON(w, http.StatusCreated, res)
}

func handleTokenMint(w http.ResponseWriter, r *http.Request) {
	instance, err := instanceFromQuery(r)
	if err != nil {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
		return
	}
	var body struct {
		To     string `json:"to"`
		Amount string `json:"amount"`
	}
	if err := decodeJSON(r.Body, &body); err != nil {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
		return
	}
	role := roleFromQuery(r)
	err = token.RunMint(r.Context(), nil, token.MintOptions{
		Instance:   instance,
		Instrument: r.PathValue("symbol"),
		To:         body.To,
		Amount:     body.Amount,
		Endpoint:   liveLedgerEndpoint(instance, role),
		Role:       role,
		Insecure:   true,
	})
	mapTokenError(w, err, "mint")
}

func handleTokenTransfer(w http.ResponseWriter, r *http.Request) {
	instance, err := instanceFromQuery(r)
	if err != nil {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
		return
	}
	var body struct {
		From       string `json:"from"`
		To         string `json:"to"`
		Amount     string `json:"amount"`
		NoWait     bool   `json:"no_wait"`
		AutoAccept bool   `json:"auto_accept"`
		Atomic     bool   `json:"atomic"`
		Reason     string `json:"reason"`
	}
	if err := decodeJSON(r.Body, &body); err != nil {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
		return
	}
	role := roleFromQuery(r)
	opts := token.TransferOptions{
		Instance:   instance,
		Instrument: r.PathValue("symbol"),
		From:       body.From,
		To:         body.To,
		Amount:     body.Amount,
		Role:       role,
		Insecure:   true,
	}
	if r.URL.Query().Get("plan") == "1" {
		plan, perr := token.RunTransferPlan(r.Context(), opts)
		if perr != nil {
			mapTokenError(w, perr, "transfer plan")
			return
		}
		httpjson.WriteJSON(w, http.StatusOK, map[string]any{
			"schema_version": types.SchemaVersion,
			"plan":           plan,
		})
		return
	}
	opts.Endpoint = liveLedgerEndpoint(instance, role)
	opts.NoWait = body.NoWait
	opts.AutoAccept = body.AutoAccept
	opts.Atomic = body.Atomic
	opts.Reason = body.Reason
	var buf bytes.Buffer
	if err := runTokenTransfer(r.Context(), &buf, opts); err != nil {
		mapTokenError(w, err, "transfer")
		return
	}
	httpjson.WriteJSON(w, http.StatusOK, map[string]any{
		"schema_version":          types.SchemaVersion,
		"transfer_instruction_id": extractEmittedID(buf.String()),
		"settled":                 opts.AutoAccept,
	})
}

func extractEmittedID(emitted string) string {
	for _, line := range strings.Split(emitted, "\n") {
		brace := strings.Index(line, "{")
		if brace < 0 {
			continue
		}
		var payload struct {
			TransferInstructionID string `json:"transfer_instruction_id"`
		}
		if json.Unmarshal([]byte(line[brace:]), &payload) == nil && payload.TransferInstructionID != "" {
			return payload.TransferInstructionID
		}
	}
	return ""
}

func handleTokenFaucet(w http.ResponseWriter, r *http.Request) {
	instance, err := instanceFromQuery(r)
	if err != nil {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
		return
	}
	var body struct {
		To     string `json:"to"`
		Amount string `json:"amount"`
		Source string `json:"source"`
	}
	if err := decodeJSON(r.Body, &body); err != nil {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
		return
	}
	role := roleFromQuery(r)
	ep := liveLedgerEndpoint(instance, role)
	if ep == "" {
		httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable, "PARTICIPANT_PORT_NOT_RECORDED",
			"no live ledger endpoint for instance "+instance)
		return
	}
	mapTokenError(w, token.RunFaucet(r.Context(), nil, token.FaucetOptions{
		Instance:   instance,
		Instrument: r.PathValue("symbol"),
		To:         body.To,
		Amount:     body.Amount,
		Source:     body.Source,
		Role:       role,
		Insecure:   true,
		Endpoint:   ep,
	}), "faucet")
}

func handleTokenAccept(w http.ResponseWriter, r *http.Request) {
	instance, err := instanceFromQuery(r)
	if err != nil {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
		return
	}
	role := roleFromQuery(r)
	err = runTokenAccept(r.Context(), token.AcceptOptions{
		Instance:              instance,
		TransferInstructionID: r.PathValue("id"),
		Party:                 r.URL.Query().Get("party"),
		Endpoint:              liveLedgerEndpoint(instance, role),
		Role:                  role,
		Insecure:              true,
	})
	mapTokenError(w, err, "accept")
}

func handleTokenBurn(w http.ResponseWriter, r *http.Request) {
	instance, err := instanceFromQuery(r)
	if err != nil {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
		return
	}
	var body struct {
		From   string `json:"from"`
		Amount string `json:"amount"`
	}
	if err := decodeJSON(r.Body, &body); err != nil {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
		return
	}
	role := roleFromQuery(r)
	err = token.RunBurn(r.Context(), nil, token.BurnOptions{
		Instance:   instance,
		Instrument: r.PathValue("symbol"),
		From:       body.From,
		Amount:     body.Amount,
		Endpoint:   liveLedgerEndpoint(instance, role),
		Role:       role,
		Insecure:   true,
	})
	mapTokenError(w, err, "burn")
}

var runTokenCreate = func(opts token.CreateOptions) (*token.CreateResult, error) {
	return token.RunCreate(nil, opts)
}

var runTokenTransfer = func(ctx context.Context, out io.Writer, opts token.TransferOptions) error {
	return token.RunTransfer(ctx, out, opts)
}

var runTokenAccept = func(ctx context.Context, opts token.AcceptOptions) error {
	return token.RunAccept(ctx, nil, opts)
}

var runTokenDemo = token.RunDemo

func roleFromQuery(r *http.Request) string {
	role := r.URL.Query().Get("role")
	if role == "" {
		role = token.DefaultRole
	}
	return role
}

var liveLedgerEndpoint = func(instance, role string) string {
	return token.ResolveLedgerEndpoint(instance, role)
}

func instanceFromQuery(r *http.Request) (string, error) {
	instance := r.URL.Query().Get("instance")
	if instance == "" {
		return "", errors.New("missing required query param: instance")
	}
	if err := registry.ValidateName(instance); err != nil {
		return "", err
	}
	return instance, nil
}

func decodeJSON(r io.ReadCloser, into any) error {
	defer func() { _ = r.Close() }()
	dec := json.NewDecoder(io.LimitReader(r, tokensBodyMax))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		return err
	}
	return nil
}

var partyIDFingerprint = regexp.MustCompile(`([A-Za-z0-9._-]+::)[A-Za-z0-9]{8,}`)

func sanitize400(msg string) string {
	return partyIDFingerprint.ReplaceAllString(msg, "$1…")
}

func mapTokenError(w http.ResponseWriter, err error, op string) {
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, token.ErrTokenDARUnavailable):
		httpjson.WriteErrorWithCode(w, http.StatusPreconditionFailed,
			"TEST_TOKEN_DAR_UNAVAILABLE", err.Error())
	case errors.Is(err, token.ErrNeedsV2LocalNet):
		httpjson.WriteErrorWithCode(w, http.StatusPreconditionFailed,
			"NEEDS_V2_LOCALNET", err.Error())
	case errors.Is(err, token.ErrUnresolvedLedgerEndpoint):
		httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable,
			"PARTICIPANT_PORT_NOT_RECORDED", err.Error())
	case errors.Is(err, token.ErrUnsupportedOnInstrument):
		httpjson.WriteErrorWithCode(w, http.StatusUnprocessableEntity,
			"UNSUPPORTED_ON_INSTRUMENT", err.Error())
	case errors.Is(err, token.ErrSupplyCapExceeded):
		httpjson.WriteErrorWithCode(w, http.StatusUnprocessableEntity,
			"SUPPLY_CAP_EXCEEDED", err.Error())
	case errors.Is(err, token.ErrSymbolInUse):
		httpjson.WriteErrorWithCode(w, http.StatusConflict,
			"SYMBOL_IN_USE", err.Error())
	case errors.Is(err, token.ErrAliasInvalid):
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
			"ALIAS_INVALID", err.Error())
	case errors.Is(err, token.ErrAliasInUse):
		httpjson.WriteErrorWithCode(w, http.StatusConflict,
			"ALIAS_IN_USE", err.Error())
	case errors.Is(err, token.ErrAliasUnknown):
		httpjson.WriteErrorWithCode(w, http.StatusNotFound,
			"ALIAS_UNKNOWN", err.Error())
	default:
		var apiErr *regclient.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode >= 400 && apiErr.StatusCode < 500 {
			reason := registryErrorReason(apiErr)
			httpjson.WriteErrorWithCode(w, apiErr.StatusCode,
				httpjson.CodeForStatus(apiErr.StatusCode), reason)
			return
		}
		if s, ok := status.FromError(err); ok && s.Code() != codes.OK {
			switch s.Code() {
			case codes.NotFound:
				httpjson.WriteErrorWithCode(w, http.StatusNotFound, "NOT_FOUND", s.Message())
			case codes.PermissionDenied, codes.Unauthenticated:
				httpjson.WriteErrorWithCode(w, http.StatusForbidden, "PERMISSION_DENIED", s.Message())
			case codes.InvalidArgument:
				httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, sanitize400(s.Message()))
			case codes.Unavailable, codes.DeadlineExceeded:
				httpjson.WriteError(w, http.StatusServiceUnavailable, op, err)
			default:
				httpjson.WriteError(w, http.StatusBadGateway, op, err)
			}
			return
		}
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
	}
}

func registryErrorReason(e *regclient.APIError) string {
	var probe struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal([]byte(e.Body), &probe); err == nil {
		if probe.Code != "" {
			return probe.Code
		}
		if probe.Message != "" {
			return sanitize400(truncate(probe.Message, 200))
		}
	}
	return sanitize400(truncate(e.Body, 200))
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
