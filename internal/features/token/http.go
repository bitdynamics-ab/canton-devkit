package token

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	regclient "github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/idempotency"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const tokensBodyMax = 64 << 10

func Mount(mux *http.ServeMux, deps Deps) {
	mux.HandleFunc("GET /api/tokens", handleTokensList(deps))
	mux.HandleFunc("GET /api/tokens/identity", handleTokenIdentity)
	mux.HandleFunc("GET /api/tokens/matrix", handleTokenMatrix(deps))
	mux.HandleFunc("GET /api/tokens/{symbol}", handleTokenDetail)
	mux.HandleFunc("GET /api/tokens/{symbol}/summary", handleTokenSummary(deps))
	mux.HandleFunc("GET /api/tokens/{symbol}/activity", handleTokenActivity(deps))
	mux.HandleFunc("GET /api/tokens/{symbol}/holdings", handleTokenHoldings(deps))
	idem := idempotency.NewStore()
	mux.HandleFunc("POST /api/tokens", idem.Wrap(handleTokensCreate(deps)))
	mux.HandleFunc("POST /api/tokens/demo", idem.Wrap(handleTokensDemo(deps)))
	mux.HandleFunc("POST /api/tokens/{symbol}/mint", idem.Wrap(handleTokenMint(deps)))
	mux.HandleFunc("POST /api/tokens/{symbol}/transfer", idem.Wrap(handleTokenTransfer(deps)))
	mux.HandleFunc("GET /api/tokens/transfers", handlePendingTransfersList(deps))
	mux.HandleFunc("POST /api/tokens/transfers/{id}/accept", idem.Wrap(handleTokenAccept(deps)))
	mux.HandleFunc("POST /api/tokens/{symbol}/burn", idem.Wrap(handleTokenBurn(deps)))
	mux.HandleFunc("POST /api/tokens/{symbol}/faucet", idem.Wrap(handleTokenFaucet(deps)))
	mux.HandleFunc("GET /api/tokens/allocations", handleAllocationsList(deps))
	mux.HandleFunc("POST /api/tokens/{symbol}/allocate", idem.Wrap(handleTokenAllocate(deps)))
	mux.HandleFunc("POST /api/tokens/allocations/{id}/withdraw", idem.Wrap(handleAllocationWithdraw(deps)))
	mux.HandleFunc("POST /api/tokens/allocations/{id}/cancel", idem.Wrap(handleAllocationCancel(deps)))
	mux.HandleFunc("GET /api/parties", handlePartiesList(deps))
	mux.HandleFunc("POST /api/parties", handlePartiesCreate(deps))
	mux.HandleFunc("DELETE /api/parties/{alias}", handlePartiesRemove(deps))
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

func handlePartiesList(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		instance, err := instanceFromQuery(r)
		if err != nil {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
			return
		}
		role, ok := roleFromQuery(w, r, instance)
		if !ok {
			return
		}
		parties, err := RunPartyList(r.Context(), deps, PartyOptions{
			Instance: instance, Role: role, Insecure: true,
			Endpoint: liveEndpointOrRecorded(r, deps, instance, role),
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
}

func handlePartiesCreate(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		instance, err := instanceFromQuery(r)
		if err != nil {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
			return
		}
		var req struct {
			Alias     string `json:"alias"`
			Role      string `json:"role"`
			Validator string `json:"validator"`
		}
		if err := decodeJSON(r.Body, &req); err != nil {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
			return
		}
		role, ok := participants.Pick(w, req.Validator, req.Role)
		if !ok {
			return
		}
		role, ok = requireRole(w, instance, role)
		if !ok {
			return
		}
		ep, ok := liveEndpoint(w, r, deps, instance, role)
		if !ok {
			return
		}
		if ep == "" {
			httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable, "PARTICIPANT_PORT_NOT_RECORDED",
				"no live ledger endpoint for instance "+instance+" — restart it so ports are captured")
			return
		}
		ref, err := RunPartyNew(r.Context(), deps, PartyOptions{
			Instance: instance, Alias: req.Alias, Role: role, Insecure: true, Endpoint: ep,
		})
		if err != nil {
			mapTokenError(w, err, "party new")
			return
		}
		httpjson.WriteJSON(w, http.StatusCreated, ref)
	}
}

func handlePartiesRemove(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		instance, err := instanceFromQuery(r)
		if err != nil {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
			return
		}
		if err := RunPartyRemove(deps, instance, r.PathValue("alias")); err != nil {
			mapTokenError(w, err, "party rm")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func handleTokenIdentity(w http.ResponseWriter, r *http.Request) {
	instance, err := instanceFromQuery(r)
	if err != nil {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
		return
	}
	role, ok := roleFromQuery(w, r, instance)
	if !ok {
		return
	}
	httpjson.WriteJSON(w, http.StatusOK, types.TokenIdentityResponse{
		SchemaVersion:  types.SchemaVersion,
		Instance:       instance,
		AvailableRoles: Identities(instance),
		CurrentRole:    role,
	})
}

func handleTokensList(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		instance, err := instanceFromQuery(r)
		if err != nil {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
			return
		}
		role, ok := roleFromQuery(w, r, instance)
		if !ok {
			return
		}
		endpoint := liveEndpointOrRecorded(r, deps, instance, role)
		resp, err := ListInstruments(r.Context(), BalanceOptions{
			Instance: instance, Role: role, Insecure: true,
			Endpoint: endpoint,
		})
		if err != nil {
			httpjson.WriteError(w, http.StatusInternalServerError, "list tokens", err)
			return
		}
		resp.ResolvedEndpoint = types.ResolvedEndpoint{Endpoint: endpoint, Role: role, Validator: role}
		httpjson.WriteJSON(w, http.StatusOK, resp)
	}
}

func handleTokenMatrix(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		instance, err := instanceFromQuery(r)
		if err != nil {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
			return
		}
		role, ok := roleFromQuery(w, r, instance)
		if !ok {
			return
		}
		ep, ok := liveEndpoint(w, r, deps, instance, role)
		if !ok {
			return
		}
		if ep == "" {
			httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable, "PARTICIPANT_PORT_NOT_RECORDED",
				"no live ledger endpoint for instance "+instance+" — restart it so ports are captured")
			return
		}
		matrix, err := RunBalanceMatrix(r.Context(), BalanceOptions{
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
}

func handleTokenDetail(w http.ResponseWriter, r *http.Request) {
	instance, err := instanceFromQuery(r)
	if err != nil {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
		return
	}
	sym := r.PathValue("symbol")
	ref, err := ResolveBySymbol(instance, sym)
	if err != nil {
		httpjson.WriteErrorWithCode(w, http.StatusNotFound, "INSTRUMENT_NOT_FOUND", err.Error())
		return
	}
	httpjson.WriteJSON(w, http.StatusOK, ref)
}

func handleTokenSummary(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		instance, err := instanceFromQuery(r)
		if err != nil {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
			return
		}
		role, ok := roleFromQuery(w, r, instance)
		if !ok {
			return
		}
		ep, ok := liveEndpoint(w, r, deps, instance, role)
		if !ok {
			return
		}
		if ep == "" {
			httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable, "PARTICIPANT_PORT_NOT_RECORDED",
				"no live ledger endpoint for instance "+instance+" — restart it so ports are captured")
			return
		}
		sym := r.PathValue("symbol")
		instrumentID := sym
		if ref, rerr := ResolveBySymbol(instance, sym); rerr == nil && ref.InstrumentID != "" {
			instrumentID = ref.InstrumentID
		}
		summary, err := RunInstrumentSummary(r.Context(), BalanceOptions{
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
}

func handleTokenActivity(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		instance, err := instanceFromQuery(r)
		if err != nil {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
			return
		}
		role, ok := roleFromQuery(w, r, instance)
		if !ok {
			return
		}
		ep, ok := liveEndpoint(w, r, deps, instance, role)
		if !ok {
			return
		}
		if ep == "" {
			httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable, "PARTICIPANT_PORT_NOT_RECORDED",
				"no live ledger endpoint for instance "+instance+" — restart it so ports are captured")
			return
		}
		sym := r.PathValue("symbol")
		instrumentID := sym
		if ref, rerr := ResolveBySymbol(instance, sym); rerr == nil && ref.InstrumentID != "" {
			instrumentID = ref.InstrumentID
		}
		limit := 50
		if v := r.URL.Query().Get("limit"); v != "" {
			if n, perr := strconv.Atoi(v); perr == nil && n > 0 && n <= 500 {
				limit = n
			}
		}
		res, err := RunActivityResult(r.Context(), BalanceOptions{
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
			"validator":      role,
		})
	}
}

func handleTokenHoldings(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		instance, err := instanceFromQuery(r)
		if err != nil {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
			return
		}
		role, ok := roleFromQuery(w, r, instance)
		if !ok {
			return
		}
		endpoint := liveEndpointOrRecorded(r, deps, instance, role)
		opts := BalanceOptions{
			Instance:   instance,
			Party:      r.URL.Query().Get("party"),
			Instrument: r.PathValue("symbol"),
			Role:       role,
			Insecure:   true,
			Endpoint:   endpoint,
		}
		if r.URL.Query().Get("expand") == "contracts" && endpoint != "" {
			contracts, cerr := RunWorkspaceHoldings(r.Context(), opts)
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
		rows, truncated, err := RunBalance(r.Context(), nil, opts)
		if err != nil {
			mapTokenError(w, err, "balance")
			return
		}
		source := SourceRegistry
		if endpoint != "" {
			source = SourceLedger
		}
		httpjson.WriteJSON(w, http.StatusOK, types.TokenHoldingsResponse{
			SchemaVersion:    types.SchemaVersion,
			ResolvedEndpoint: types.ResolvedEndpoint{Endpoint: endpoint, Role: role, Validator: role},
			Source:           types.HoldingSource(source),
			Holdings:         toHoldings(rows),
			Truncated:        truncated,
		})
	}
}

func handleTokensCreate(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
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
		role, ok := roleFromQuery(w, r, instance)
		if !ok {
			return
		}
		ep, ok := liveEndpoint(w, r, deps, instance, role)
		if !ok {
			return
		}
		res, err := runTokenCreate(deps, CreateOptions{
			Instance:      instance,
			Name:          req.Name,
			Symbol:        req.Symbol,
			Decimals:      req.Decimals,
			InitialSupply: req.InitialSupply,
			Issuer:        req.Issuer,
			Endpoint:      ep,
			Role:          role,
			Insecure:      true,
		})
		if err != nil {
			mapTokenError(w, err, "create")
			return
		}
		httpjson.WriteJSON(w, http.StatusCreated, res.Response())
	}
}

func handleTokensDemo(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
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
		role, ok := roleFromQuery(w, r, instance)
		if !ok {
			return
		}
		res, err := RunDemo(r.Context(), nil, deps, DemoOptions{
			Instance:      instance,
			Role:          role,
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
}

func handleTokenMint(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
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
		role, ok := roleFromQuery(w, r, instance)
		if !ok {
			return
		}
		err = RunMint(r.Context(), nil, MintOptions{
			Instance:   instance,
			Instrument: r.PathValue("symbol"),
			To:         body.To,
			Amount:     body.Amount,
			Endpoints:  deps.endpoints(r.Context(), instance),
			Role:       role,
			Insecure:   true,
		})
		mapTokenError(w, err, "mint")
	}
}

func handleTokenTransfer(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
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
		role, ok := roleFromQuery(w, r, instance)
		if !ok {
			return
		}
		opts := TransferOptions{
			Instance:   instance,
			Instrument: r.PathValue("symbol"),
			From:       body.From,
			To:         body.To,
			Amount:     body.Amount,
			Role:       role,
			Insecure:   true,
			Endpoints:  deps.endpoints(r.Context(), instance),
		}
		if r.URL.Query().Get("plan") == "1" {
			plan, perr := RunTransferPlan(r.Context(), opts)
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

func handleTokenFaucet(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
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
		role, ok := roleFromQuery(w, r, instance)
		if !ok {
			return
		}
		endpoints := deps.endpoints(r.Context(), instance)
		ep, err := endpoints.find(role)
		if err != nil {
			mapTokenError(w, err, "faucet")
			return
		}
		if ep == "" {
			httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable, "PARTICIPANT_PORT_NOT_RECORDED",
				"no live ledger endpoint for instance "+instance)
			return
		}
		mapTokenError(w, RunFaucet(r.Context(), nil, FaucetOptions{
			Instance:   instance,
			Instrument: r.PathValue("symbol"),
			To:         body.To,
			Amount:     body.Amount,
			Source:     body.Source,
			Role:       role,
			Insecure:   true,
			Endpoint:   ep,
			Endpoints:  endpoints,
		}), "faucet")
	}
}

func handleTokenAccept(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		instance, err := instanceFromQuery(r)
		if err != nil {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
			return
		}
		role, ok := roleFromQuery(w, r, instance)
		if !ok {
			return
		}
		err = runTokenAccept(r.Context(), AcceptOptions{
			Instance:              instance,
			TransferInstructionID: r.PathValue("id"),
			Party:                 r.URL.Query().Get("party"),
			Endpoints:             deps.endpoints(r.Context(), instance),
			Role:                  role,
			Insecure:              true,
		})
		mapTokenError(w, err, "accept")
	}
}

func handleTokenBurn(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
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
		role, ok := roleFromQuery(w, r, instance)
		if !ok {
			return
		}
		err = RunBurn(r.Context(), nil, BurnOptions{
			Instance:   instance,
			Instrument: r.PathValue("symbol"),
			From:       body.From,
			Amount:     body.Amount,
			Endpoints:  deps.endpoints(r.Context(), instance),
			Role:       role,
			Insecure:   true,
		})
		mapTokenError(w, err, "burn")
	}
}

var runTokenCreate = func(deps Deps, opts CreateOptions) (*CreateResult, error) {
	return RunCreate(nil, deps, opts)
}

var runTokenTransfer = func(ctx context.Context, out io.Writer, opts TransferOptions) error {
	return RunTransfer(ctx, out, opts)
}

var runTokenAccept = func(ctx context.Context, opts AcceptOptions) error {
	return RunAccept(ctx, nil, opts)
}

func roleFromQuery(w http.ResponseWriter, r *http.Request, instance string) (string, bool) {
	role, ok := participants.Query(w, r)
	if !ok {
		return "", false
	}
	return requireRole(w, instance, role)
}

func liveEndpoint(w http.ResponseWriter, r *http.Request, deps Deps, instance, role string) (string, bool) {
	endpoint, err := deps.endpoints(r.Context(), instance).find(role)
	if err != nil {
		mapTokenError(w, err, "live check")
		return "", false
	}
	return endpoint, true
}

func liveEndpointOrRecorded(r *http.Request, deps Deps, instance, role string) string {
	endpoint, err := deps.endpoints(r.Context(), instance).find(role)
	if err != nil {
		log.Printf("tokens: %s: %v; answering from recorded data", instance, err)
	}
	return endpoint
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
	case errors.Is(err, ErrLiveCheckFailed):
		httpjson.WriteError(w, http.StatusServiceUnavailable, ErrLiveCheckFailed.Error(), err)
	case errors.Is(err, ErrTokenDARUnavailable):
		httpjson.WriteErrorWithCode(w, http.StatusPreconditionFailed,
			"TEST_TOKEN_DAR_UNAVAILABLE", err.Error())
	case errors.Is(err, ErrNeedsV2LocalNet):
		httpjson.WriteErrorWithCode(w, http.StatusPreconditionFailed,
			"NEEDS_V2_LOCALNET", err.Error())
	case errors.Is(err, ErrUnresolvedLedgerEndpoint):
		httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable,
			"PARTICIPANT_PORT_NOT_RECORDED", err.Error())
	case errors.Is(err, ErrUnsupportedOnInstrument):
		httpjson.WriteErrorWithCode(w, http.StatusUnprocessableEntity,
			"UNSUPPORTED_ON_INSTRUMENT", err.Error())
	case errors.Is(err, ErrNoFaucetSource):
		httpjson.WriteErrorWithCode(w, http.StatusUnprocessableEntity,
			"NO_FAUCET_SOURCE", err.Error())
	case errors.Is(err, ErrSupplyCapExceeded):
		httpjson.WriteErrorWithCode(w, http.StatusUnprocessableEntity,
			"SUPPLY_CAP_EXCEEDED", err.Error())
	case errors.Is(err, ErrSymbolInUse):
		httpjson.WriteErrorWithCode(w, http.StatusConflict,
			"SYMBOL_IN_USE", err.Error())
	case errors.Is(err, ErrAliasInvalid):
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
			"ALIAS_INVALID", err.Error())
	case errors.Is(err, ErrAliasInUse):
		httpjson.WriteErrorWithCode(w, http.StatusConflict,
			"ALIAS_IN_USE", err.Error())
	case errors.Is(err, ErrAliasUnknown):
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
