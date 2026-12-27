package token

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/invocation"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
)

type LedgerClient interface {
	LedgerEnd(ctx context.Context) (ledger.LedgerEnd, error)
	ActiveContracts(ctx context.Context, req ledger.ActiveContractsRequest) (<-chan ledger.StreamItem[*lapiv2.GetActiveContractsResponse], error)
	Updates(ctx context.Context, req ledger.UpdatesRequest) (<-chan ledger.StreamItem[*lapiv2.GetUpdatesResponse], error)
	ResolveActAndReadParties(ctx context.Context) ([]string, error)
	ListKnownParties(ctx context.Context) (*adminv2.ListKnownPartiesResponse, error)
	GrantUserActAndReadAs(ctx context.Context, userID string, parties []string) error
	GrantUserActAndReadAsAnyParty(ctx context.Context, userID string) error
	ListKnownPackages(ctx context.Context) (*adminv2.ListKnownPackagesResponse, error)
}

var dialLedgerFn = func(ctx context.Context, conn LedgerConn) (LedgerClient, func(), error) {
	return dialLedger(ctx, conn)
}

var dialLedgerConcreteFn = dialLedger

var dialSenderFn = dialLedger

type LedgerConn struct {
	Endpoint string
	Token    string
	Insecure bool

	Instance string
	Role     string

	Endpoints endpointLookup
}

func connForParty(conn LedgerConn, instance, partyID string) (LedgerConn, error) {
	role := hostingRole(instance, partyID)
	if role == "" || role == conn.Role {
		return conn, nil
	}
	ep, err := conn.Endpoints.find(role)
	if err != nil {
		return LedgerConn{}, fmt.Errorf("find validator %s: %w", role, err)
	}
	if ep == "" {
		return conn, nil
	}
	conn.Endpoint = ep
	conn.Role = role
	conn.Token = ""
	return conn, nil
}

func submitConnForParty(conn LedgerConn, instance, partyID string) (LedgerConn, error) {
	if role := hostingRole(instance, partyID); role == "" || role == conn.Role {
		return conn, nil
	}
	if own, err := conn.Endpoints.find(conn.Role); err != nil || own != conn.Endpoint {
		return conn, nil
	}
	return connForParty(conn, instance, partyID)
}

func announceSubmitConn(out io.Writer, verb, party string, conn LedgerConn, instance, partyID string) (LedgerConn, error) {
	submit, err := submitConnForParty(conn, instance, partyID)
	if err != nil {
		return LedgerConn{}, err
	}
	if submit.Role != conn.Role {
		emit(out, verb+": using the "+party+"'s validator", map[string]any{
			"validator": submit.Role, "endpoint": submit.Endpoint,
		})
	}
	return submit, nil
}

type validatorClients struct {
	clients map[string]*ledger.Client
	closers []func()
}

func newValidatorClients(base LedgerConn, client *ledger.Client) *validatorClients {
	return &validatorClients{clients: map[string]*ledger.Client{base.Endpoint: client}}
}

func (v *validatorClients) client(ctx context.Context, conn LedgerConn) (*ledger.Client, error) {
	if c, ok := v.clients[conn.Endpoint]; ok {
		return c, nil
	}
	c, closeClient, err := dialLedgerConcreteFn(ctx, conn)
	if err != nil {
		return nil, err
	}
	v.clients[conn.Endpoint] = c
	v.closers = append(v.closers, closeClient)
	return c, nil
}

func (v *validatorClients) tokenRules(ctx context.Context, conn LedgerConn, admin string) (*lapiv2.DisclosedContract, LedgerConn, error) {
	issuerConn, err := connForParty(conn, conn.Instance, admin)
	if err != nil {
		return nil, conn, err
	}
	client, err := v.client(ctx, issuerConn)
	if err != nil {
		return nil, issuerConn, fmt.Errorf("dial the issuer's validator %s: %w", issuerConn.Role, err)
	}
	cid, rules, err := findTokenRulesDisclosedFn(ctx, client, admin)
	if err != nil {
		return nil, issuerConn, fmt.Errorf("look up TokenRules: %w", err)
	}
	if cid == "" {
		return nil, issuerConn, fmt.Errorf("no on-ledger TokenRules for issuer %s — "+
			"run `localnet token create --endpoint ...` first", admin)
	}
	return rules, issuerConn, nil
}

func (v *validatorClients) close() {
	for _, closeClient := range v.closers {
		closeClient()
	}
}

func ledgerEndpoint(state *registry.State, role string) string {
	if state.Status != registry.StatusRunning {
		return ""
	}
	p, err := participants.Resolve(state, role)
	if err != nil {
		return ""
	}
	if port := p.Ports[registry.PortLedger]; port > 0 {
		return "localhost:" + strconv.Itoa(port)
	}
	return ""
}

func dialLedger(ctx context.Context, conn LedgerConn) (*ledger.Client, func(), error) {
	if conn.Endpoint == "" {
		return nil, func() {}, fmt.Errorf("ledger endpoint is required (host:port)")
	}
	token, err := resolveLedgerToken(conn)
	if err != nil {
		return nil, func() {}, err
	}

	dialCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	opts := ledger.DialOptions{
		Endpoint:  conn.Endpoint,
		PlainText: conn.Insecure || !strings.HasPrefix(conn.Endpoint, "https://"),
	}
	if token != "" {
		opts.Token = ledger.StaticToken(token)
	}
	client, err := ledger.Dial(dialCtx, opts)
	if err != nil {
		return nil, func() {}, fmt.Errorf("dial ledger %s: %w", conn.Endpoint, err)
	}
	if err := ensureLocalPartyRights(ctx, client, conn.Role); err != nil {
		_ = client.Close()
		return nil, func() {}, err
	}
	return client, func() { _ = client.Close() }, nil
}

var jwtPattern = regexp.MustCompile(`eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+`)

func redactJWTs(err error) error {
	if err == nil {
		return nil
	}
	masked := jwtPattern.ReplaceAllString(err.Error(), "[redacted-jwt]")
	if masked == err.Error() {
		return err
	}
	return errors.New(masked)
}

func ensureLocalPartyRights(ctx context.Context, c LedgerClient, role string) error {
	_ = c.GrantUserActAndReadAsAnyParty(ctx, exerciseUserID)

	rights, err := c.ResolveActAndReadParties(ctx)
	if err != nil {
		return fmt.Errorf("probe user rights: %w", err)
	}
	if len(rights) > 0 {
		return nil
	}
	parties, err := localPartiesForRole(ctx, c, role)
	if err != nil {
		return fmt.Errorf("discover local parties for role %q: %w", role, err)
	}
	if len(parties) == 0 {
		return fmt.Errorf("no local parties found for role %q on this participant — "+
			"V2 onboarding may not have completed; check `localnet status`", role)
	}
	if err := c.GrantUserActAndReadAs(ctx, exerciseUserID, parties); err != nil {
		return fmt.Errorf("grant Act/Read rights for parties %v: %w", parties, err)
	}
	return nil
}

func localPartiesForRole(ctx context.Context, c LedgerClient, role string) ([]string, error) {
	resp, err := c.ListKnownParties(ctx)
	if err != nil {
		return nil, err
	}
	prefix := builtinPartyPrefix(role)
	var out []string
	for _, p := range resp.GetPartyDetails() {
		if !p.GetIsLocal() {
			continue
		}
		if strings.HasPrefix(p.GetParty(), prefix) {
			out = append(out, p.GetParty())
		}
	}
	return out, nil
}

func resolveReadableParties(ctx context.Context, c LedgerClient, instance, role string) ([]string, error) {
	if extra := partiesFromState(instance); len(extra) > 0 {
		_ = c.GrantUserActAndReadAs(ctx, exerciseUserID, extra)
	}
	parties, err := c.ResolveActAndReadParties(ctx)
	if err != nil {
		return nil, fmt.Errorf("resolve readable parties: %w", err)
	}
	if len(parties) == 0 {
		parties, _ = localPartiesForRole(ctx, c, role)
	}
	return dropPhantomAliases(parties, aliasSet(instance)), nil
}

func aliasSet(instance string) map[string]struct{} {
	set := map[string]struct{}{}
	if instance == "" {
		return set
	}
	state, err := registry.Read(instance)
	if err != nil {
		return set
	}
	for alias := range state.Parties {
		set[alias] = struct{}{}
	}
	return set
}

func dropPhantomAliases(parties []string, aliases map[string]struct{}) []string {
	out := make([]string, 0, len(parties))
	for _, p := range parties {
		if !strings.Contains(p, "::") {
			if _, isAlias := aliases[p]; isAlias {
				continue
			}
		}
		out = append(out, p)
	}
	return out
}

func resolveLedgerToken(conn LedgerConn) (string, error) {
	tok, err := resolveLedgerTokenRaw(conn)
	return tok, redactJWTs(err)
}

func resolveLedgerTokenRaw(conn LedgerConn) (string, error) {
	if conn.Token != "" {
		return conn.Token, nil
	}
	if conn.Instance == "" {
		return "", nil
	}
	state, err := registry.Read(conn.Instance)
	if err != nil {
		return "", fmt.Errorf("read instance state: %w", err)
	}

	p, err := participants.Resolve(state, conn.Role)
	if err != nil {
		return "", err
	}
	tok, err := participants.Token(state, p)
	if err != nil {
		return "", fmt.Errorf(
			"no captured credentials for validator %q and could not sign a token (%w); "+
				"run `"+invocation.Name()+" localnet creds %s --validator %s --format raw` "+
				"to confirm token issuance, or pass --token explicitly",
			p.Name, err, conn.Instance, p.Name)
	}
	return tok, nil
}

type Generation int

const (
	genV1 Generation = 1
	genV2 Generation = 2
)

func (g Generation) String() string {
	switch g {
	case genV1:
		return "v1"
	case genV2:
		return "v2"
	default:
		return ""
	}
}

type Surfaces struct {
	HasV1 bool
	HasV2 bool

	HasEventLog bool
}

func (s Surfaces) Any() bool { return s.HasV1 || s.HasV2 }

func discoverTokenSurfaces(ctx context.Context, client LedgerClient) (Surfaces, error) {
	resp, err := client.ListKnownPackages(ctx)
	if err != nil {
		return Surfaces{}, fmt.Errorf("list known packages: %w", err)
	}
	var s Surfaces
	for _, p := range resp.GetPackageDetails() {
		switch p.GetName() {
		case "splice-api-token-holding-v1":
			s.HasV1 = true
		case "splice-api-token-holding-v2":
			s.HasV2 = true
		case "splice-api-token-transfer-events-v2":
			s.HasEventLog = true
		}
	}
	return s, nil
}

func interfaceFilterEntry(interfaceID string) *lapiv2.CumulativeFilter {
	pkg, mod, entity := splitInterfaceID(interfaceID)
	return &lapiv2.CumulativeFilter{
		IdentifierFilter: &lapiv2.CumulativeFilter_InterfaceFilter{
			InterfaceFilter: &lapiv2.InterfaceFilter{
				InterfaceId:             &lapiv2.Identifier{PackageId: pkg, ModuleName: mod, EntityName: entity},
				IncludeInterfaceView:    true,
				IncludeCreatedEventBlob: false,
			},
		},
	}
}

func generationInterfaceFilter(surfaces Surfaces, v1ID, v2ID string, parties []string) *lapiv2.EventFormat {
	var cumulative []*lapiv2.CumulativeFilter
	if surfaces.HasV1 {
		cumulative = append(cumulative, interfaceFilterEntry(v1ID))
	}
	if surfaces.HasV2 {
		cumulative = append(cumulative, interfaceFilterEntry(v2ID))
	}
	filter := &lapiv2.Filters{Cumulative: cumulative}
	if len(parties) == 0 {
		return &lapiv2.EventFormat{FiltersForAnyParty: filter, Verbose: true}
	}
	byParty := make(map[string]*lapiv2.Filters, len(parties))
	for _, p := range parties {
		byParty[p] = filter
	}
	return &lapiv2.EventFormat{FiltersByParty: byParty, Verbose: true}
}

func holdingInterfaceFilter(surfaces Surfaces, parties []string) *lapiv2.EventFormat {
	return generationInterfaceFilter(surfaces, HoldingInterfaceV1, HoldingInterfaceV2, parties)
}

func transferInstructionInterfaceFilter(surfaces Surfaces, parties []string) *lapiv2.EventFormat {
	return generationInterfaceFilter(surfaces,
		TransferInstructionInterfaceV1, TransferInstructionInterfaceV2, parties)
}

type holdingView struct {
	Generation   Generation
	Owner        string
	Provider     string
	AccountID    string
	InstrumentID string
	Admin        string
	Amount       string
	Locked       bool
	LockExpiry   time.Time
}

func (v holdingView) lockedAt(now time.Time) bool {
	return v.Locked && (v.LockExpiry.IsZero() || now.Before(v.LockExpiry))
}

func lockExpiryOf(lock *lapiv2.Value) time.Time {
	rec := recordOf(lock)
	if rec == nil {
		return time.Time{}
	}
	for _, f := range rec.Fields {
		if f.Label != "expiresAt" {
			continue
		}
		if ts, ok := f.Value.GetOptional().GetValue().GetSum().(*lapiv2.Value_Timestamp); ok {
			return time.UnixMicro(ts.Timestamp)
		}
	}
	return time.Time{}
}

func extractHoldingViewV2(view *lapiv2.InterfaceView) (holdingView, bool) {
	if view == nil || view.ViewValue == nil {
		return holdingView{}, false
	}
	fields := view.ViewValue.Fields
	out := holdingView{Generation: genV2}
	for _, f := range fields {
		switch f.Label {
		case "account":
			rec := recordOf(f.Value)
			if rec == nil {
				return out, false
			}
			for _, af := range rec.Fields {
				switch af.Label {
				case "owner":
					out.Owner = optionalPartyOf(af.Value)
				case "provider":
					out.Provider = optionalPartyOf(af.Value)
				case "id":
					out.AccountID = textOf(af.Value)
				}
			}
		case "instrumentId":
			rec := recordOf(f.Value)
			if rec == nil {
				return out, false
			}
			for _, ifld := range rec.Fields {
				switch ifld.Label {
				case "admin":
					out.Admin = partyOf(ifld.Value)
				case "id":
					out.InstrumentID = textOf(ifld.Value)
				}
			}
		case "amount":
			out.Amount = numericOf(f.Value)
		case "lock":
			if o, ok := f.Value.Sum.(*lapiv2.Value_Optional); ok && o.Optional != nil && o.Optional.Value != nil {
				out.Locked = true
				out.LockExpiry = lockExpiryOf(o.Optional.Value)
			}
		}
	}
	if out.InstrumentID == "" || out.Amount == "" {
		return out, false
	}
	return out, true
}

func extractHoldingViewV1(view *lapiv2.InterfaceView) (holdingView, bool) {
	if view == nil || view.ViewValue == nil {
		return holdingView{}, false
	}
	out := holdingView{Generation: genV1}
	for _, f := range view.ViewValue.Fields {
		switch f.Label {
		case "owner":
			out.Owner = partyOf(f.Value)
		case "instrumentId":
			rec := recordOf(f.Value)
			if rec == nil {
				return out, false
			}
			for _, ifld := range rec.Fields {
				switch ifld.Label {
				case "admin":
					out.Admin = partyOf(ifld.Value)
				case "id":
					out.InstrumentID = textOf(ifld.Value)
				}
			}
		case "amount":
			out.Amount = numericOf(f.Value)
		case "lock":
			if o, ok := f.Value.Sum.(*lapiv2.Value_Optional); ok && o.Optional != nil && o.Optional.Value != nil {
				out.Locked = true
				out.LockExpiry = lockExpiryOf(o.Optional.Value)
			}
		}
	}
	if out.InstrumentID == "" || out.Amount == "" {
		return out, false
	}
	return out, true
}

func interfaceGeneration(id *lapiv2.Identifier) (Generation, bool) {
	if id == nil {
		return 0, false
	}
	switch {
	case strings.Contains(id.ModuleName, "HoldingV2"),
		strings.Contains(id.ModuleName, "TransferInstructionV2"):
		return genV2, true
	case strings.Contains(id.ModuleName, "HoldingV1"),
		strings.Contains(id.ModuleName, "TransferInstructionV1"):
		return genV1, true
	}
	return 0, false
}

func extractBestHoldingView(views []*lapiv2.InterfaceView) (holdingView, bool) {
	var v1, unclassified *lapiv2.InterfaceView
	for _, iv := range views {
		gen, ok := interfaceGeneration(iv.GetInterfaceId())
		if !ok {
			if unclassified == nil {
				unclassified = iv
			}
			continue
		}
		if gen == genV2 {
			if hv, ok := extractHoldingViewV2(iv); ok {
				return hv, true
			}
		} else if v1 == nil {
			v1 = iv
		}
	}
	if v1 != nil {
		if hv, ok := extractHoldingViewV1(v1); ok {
			return hv, true
		}
	}
	if unclassified != nil {
		if hv, ok := extractHoldingViewV2(unclassified); ok && hv.Owner != "" {
			return hv, true
		}
		return extractHoldingViewV1(unclassified)
	}
	return holdingView{}, false
}

func recordOf(v *lapiv2.Value) *lapiv2.Record {
	if v == nil {
		return nil
	}
	if r, ok := v.Sum.(*lapiv2.Value_Record); ok {
		return r.Record
	}
	return nil
}

func partyOf(v *lapiv2.Value) string {
	if v == nil {
		return ""
	}
	if p, ok := v.Sum.(*lapiv2.Value_Party); ok {
		return p.Party
	}
	return ""
}

func optionalPartyOf(v *lapiv2.Value) string {
	if v == nil {
		return ""
	}
	if o, ok := v.Sum.(*lapiv2.Value_Optional); ok && o.Optional != nil && o.Optional.Value != nil {
		return partyOf(o.Optional.Value)
	}
	return ""
}

func textOf(v *lapiv2.Value) string {
	if v == nil {
		return ""
	}
	if t, ok := v.Sum.(*lapiv2.Value_Text); ok {
		return t.Text
	}
	return ""
}

func numericOf(v *lapiv2.Value) string {
	if v == nil {
		return ""
	}
	if n, ok := v.Sum.(*lapiv2.Value_Numeric); ok {
		return n.Numeric
	}
	return ""
}
