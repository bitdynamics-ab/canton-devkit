package token

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/prototext"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/registry"
	regstate "github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

const (
	aliceParty    = "alice::1220ab"
	bobParty      = "bob::1220fa"
	builtinIssuer = "app_provider_xv-localparty-1::1220ab"
)

type fakeValidator struct {
	lapiv2.UnimplementedStateServiceServer
	lapiv2.UnimplementedCommandServiceServer
	lapiv2.UnimplementedEventQueryServiceServer
	adminv2.UnimplementedUserManagementServiceServer
	adminv2.UnimplementedPartyManagementServiceServer
	adminv2.UnimplementedPackageManagementServiceServer

	owner     string
	issuer    string
	hosted    []string
	executor  string
	refuse    string
	behind    int
	submitted []*lapiv2.Commands
}

func (v *fakeValidator) missing(cid string) error {
	if v.behind == 0 {
		return nil
	}
	v.behind--
	return status.Error(codes.NotFound, "CONTRACT_EVENTS_NOT_FOUND "+cid)
}

func (v *fakeValidator) GetLedgerEnd(context.Context, *lapiv2.GetLedgerEndRequest) (*lapiv2.GetLedgerEndResponse, error) {
	return &lapiv2.GetLedgerEndResponse{Offset: 7}, nil
}

func (v *fakeValidator) ListUserRights(context.Context, *adminv2.ListUserRightsRequest) (*adminv2.ListUserRightsResponse, error) {
	return &adminv2.ListUserRightsResponse{Rights: []*adminv2.Right{
		{Kind: &adminv2.Right_CanActAs_{CanActAs: &adminv2.Right_CanActAs{Party: v.owner}}},
	}}, nil
}

func (v *fakeValidator) ListKnownPackages(context.Context, *adminv2.ListKnownPackagesRequest) (*adminv2.ListKnownPackagesResponse, error) {
	return &adminv2.ListKnownPackagesResponse{PackageDetails: []*adminv2.PackageDetails{
		{Name: "splice-api-token-holding-v2", PackageId: "holding-pkg"},
		{Name: "splice-test-token-v2", PackageId: "test-token-pkg"},
	}}, nil
}

func (v *fakeValidator) GetActiveContracts(req *lapiv2.GetActiveContractsRequest, stream grpc.ServerStreamingServer[lapiv2.GetActiveContractsResponse]) error {
	if req.GetEventFormat().GetFiltersForAnyParty() != nil {
		if v.behind > 0 {
			return nil
		}
		return stream.Send(&lapiv2.GetActiveContractsResponse{ContractEntry: &lapiv2.GetActiveContractsResponse_ActiveContract{
			ActiveContract: &lapiv2.ActiveContract{CreatedEvent: &lapiv2.CreatedEvent{
				ContractId: "allocation", InterfaceViews: []*lapiv2.InterfaceView{v.allocationView()},
			}},
		}})
	}
	asked := req.GetEventFormat().GetFiltersByParty()
	if !slices.ContainsFunc(v.hosted, func(party string) bool { return asked[party] != nil }) {
		return nil
	}
	if strings.Contains(prototext.Format(req), "TokenRules") {
		return stream.Send(&lapiv2.GetActiveContractsResponse{ContractEntry: &lapiv2.GetActiveContractsResponse_ActiveContract{
			ActiveContract: &lapiv2.ActiveContract{
				CreatedEvent: &lapiv2.CreatedEvent{ContractId: "rules", CreatedEventBlob: []byte("rules-blob")},
			},
		}})
	}
	return stream.Send(holdingContract(v.owner, "APP", v.issuer, "100"))
}

func (v *fakeValidator) allocationView() *lapiv2.InterfaceView {
	return &lapiv2.InterfaceView{
		InterfaceId: &lapiv2.Identifier{ModuleName: "Splice.Api.Token.AllocationV2", EntityName: "Allocation"},
		ViewValue: recordOf(recordValue([]field{
			{"settlement", recordValue([]field{{"executors", listValue([]string{v.executor}, partyValue)}})},
			{"allocation", recordValue([]field{
				{"admin", partyValue(v.issuer)},
				{"authorizer", buildAccountRecord(registry.NewOwnedAccount(bobParty))},
			})},
			{"holdingCids", listValue([]string{"locked"}, contractIDValue)},
		})),
	}
}

func (v *fakeValidator) GetEventsByContractId(_ context.Context, req *lapiv2.GetEventsByContractIdRequest) (*lapiv2.GetEventsByContractIdResponse, error) {
	if err := v.missing(req.GetContractId()); err != nil {
		return nil, err
	}
	created := &lapiv2.CreatedEvent{ContractId: req.GetContractId(), CreatedEventBlob: []byte(req.GetContractId() + "-blob")}
	if req.GetContractId() == "offer" {
		created.CreateArguments = recordOf(recordValue([]field{{"transfer", recordValue([]field{
			{"sender", buildAccountRecord(registry.NewOwnedAccount(aliceParty))},
			{"receiver", buildAccountRecord(registry.NewOwnedAccount(bobParty))},
			{"instrumentId", buildInstrumentIDRecord(registry.InstrumentID{Admin: v.issuer, ID: "APP"})},
			{"inputHoldingCids", listValue([]string{"locked"}, contractIDValue)},
		})}}))
	}
	return &lapiv2.GetEventsByContractIdResponse{Created: &lapiv2.Created{CreatedEvent: created}}, nil
}

func (v *fakeValidator) SubmitAndWaitForTransaction(_ context.Context, req *lapiv2.SubmitAndWaitForTransactionRequest) (*lapiv2.SubmitAndWaitForTransactionResponse, error) {
	if v.refuse != "" && strings.Contains(prototext.Format(req.GetCommands()), v.refuse) {
		return nil, errors.New("refused")
	}
	if v.behind > 0 {
		return nil, status.Error(codes.NotFound, "CONTRACT_NOT_FOUND")
	}
	v.submitted = append(v.submitted, req.GetCommands())
	return &lapiv2.SubmitAndWaitForTransactionResponse{Transaction: &lapiv2.Transaction{Events: []*lapiv2.Event{
		{Event: &lapiv2.Event_Created{Created: &lapiv2.CreatedEvent{
			ContractId: "offer",
			TemplateId: &lapiv2.Identifier{ModuleName: "Splice.Testing.Tokens.TestTokenV2", EntityName: "TokenTransferOffer"},
			InterfaceViews: []*lapiv2.InterfaceView{
				{InterfaceId: &lapiv2.Identifier{ModuleName: "Splice.Api.Token.TransferInstructionV2", EntityName: "TransferInstruction"}},
				{InterfaceId: &lapiv2.Identifier{ModuleName: "Splice.Api.Token.AllocationV2", EntityName: "Allocation"}},
			},
		}}},
	}}}, nil
}

func (v *fakeValidator) serve(t *testing.T) int {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := grpc.NewServer()
	lapiv2.RegisterStateServiceServer(srv, v)
	lapiv2.RegisterCommandServiceServer(srv, v)
	lapiv2.RegisterEventQueryServiceServer(srv, v)
	adminv2.RegisterUserManagementServiceServer(srv, v)
	adminv2.RegisterPartyManagementServiceServer(srv, v)
	adminv2.RegisterPackageManagementServiceServer(srv, v)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	return lis.Addr().(*net.TCPAddr).Port
}

func startTwoValidators(t *testing.T, name, issuer string) (provider, user *fakeValidator) {
	t.Helper()
	seedCrossParticipantInstance(t, name)
	provider = &fakeValidator{owner: aliceParty, issuer: issuer, hosted: []string{aliceParty, issuer}}
	user = &fakeValidator{owner: bobParty, issuer: issuer, hosted: []string{bobParty}}
	state, err := regstate.Read(name)
	if err != nil {
		t.Fatal(err)
	}
	state.Ports["participant_ledger_app-provider"] = provider.serve(t)
	state.Ports["participant_ledger_app-user"] = user.serve(t)
	state.Credentials = map[string]regstate.Credential{
		"app-provider": {Role: "app-provider", JWT: "provider-jwt"},
		"app-user":     {Role: "app-user", JWT: "user-jwt"},
	}
	state.Tokens = map[string]regstate.TokenRef{"APP": {
		Symbol: "APP", InstrumentID: "APP", IssuerParty: issuer, InitialSupply: "1000", Status: "on-ledger",
	}}
	if err := regstate.Write(state); err != nil {
		t.Fatal(err)
	}
	return provider, user
}

func requireSubmission(t *testing.T, v *fakeValidator, actAs, disclosed []string) {
	t.Helper()
	if len(v.submitted) != 1 {
		t.Fatalf("%d submissions on the validator of %s, want one", len(v.submitted), v.owner)
	}
	requireCommands(t, v.submitted[0], actAs, disclosed)
}

func requireCommands(t *testing.T, cmds *lapiv2.Commands, actAs, disclosed []string) {
	t.Helper()
	var ids []string
	for _, d := range cmds.GetDisclosedContracts() {
		if len(d.GetCreatedEventBlob()) == 0 {
			t.Errorf("%s is disclosed without its blob", d.GetContractId())
		}
		ids = append(ids, d.GetContractId())
	}
	if got := cmds.GetActAs(); !slices.Equal(got, actAs) {
		t.Errorf("acts as %v, want %v", got, actAs)
	}
	if !slices.Equal(ids, disclosed) {
		t.Errorf("discloses %v, want %v", ids, disclosed)
	}
}

func TestTransferBetweenValidatorsActsAsHostedPartiesAndDisclosesTheRest(t *testing.T) {
	cases := []struct {
		name, issuer, from, to string
		transferActAs          []string
		transferDisclosed      []string
	}{
		{"issuer with the sender", aliceParty, "alice", "bob", []string{aliceParty}, nil},
		{"issuer with the receiver", aliceParty, "bob", "alice", []string{bobParty}, []string{"rules"}},
		{"built-in issuer with the sender", builtinIssuer, "alice", "bob", []string{aliceParty, builtinIssuer}, nil},
		{"built-in issuer with the receiver", builtinIssuer, "bob", "alice", []string{bobParty}, []string{"rules"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sender, receiver := startTwoValidators(t, "xv-transfer", tc.issuer)
			if tc.from == "bob" {
				sender, receiver = receiver, sender
			}
			err := RunTransfer(context.Background(), nil, TransferOptions{
				Instance: "xv-transfer", Instrument: "APP", From: tc.from, To: tc.to, Amount: "5",
				AutoAccept: true, Role: "app-provider", Insecure: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			requireSubmission(t, sender, tc.transferActAs, tc.transferDisclosed)
			requireSubmission(t, receiver, []string{receiver.owner}, []string{"rules", "locked"})
		})
	}
}

func TestAcceptBetweenValidatorsRunsOnTheReceivers(t *testing.T) {
	for _, issuer := range []string{aliceParty, builtinIssuer} {
		for _, party := range []string{"bob", ""} {
			t.Run(issuer+" party "+party, func(t *testing.T) {
				provider, user := startTwoValidators(t, "xv-accept", issuer)
				err := RunAccept(context.Background(), nil, AcceptOptions{
					Instance: "xv-accept", TransferInstructionID: "offer", Party: party,
					Role: "app-provider", Insecure: true,
				})
				if err != nil {
					t.Fatal(err)
				}
				if len(provider.submitted) != 0 {
					t.Errorf("%d submissions on app-provider, want none", len(provider.submitted))
				}
				requireSubmission(t, user, []string{bobParty}, []string{"rules", "locked"})
			})
		}
	}
}

func TestTransferPlanReadsTheSendersValidator(t *testing.T) {
	startTwoValidators(t, "xv-plan", aliceParty)
	plan, err := RunTransferPlan(context.Background(), TransferOptions{
		Instance: "xv-plan", Instrument: "APP", From: "bob", To: "alice", Amount: "5", Role: "app-provider", Insecure: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Sufficient {
		t.Errorf("plan = %+v, want bob's holding on app-user found", plan)
	}
}

func TestTransferSubmitsOnTheSendersValidatorUnlessAnEndpointIsGiven(t *testing.T) {
	seedCrossParticipantInstance(t, "xv-route")
	cases := []struct {
		name, from, endpoint              string
		wantRole, wantEndpoint, wantToken string
	}{
		{"sender elsewhere", "bob", "localhost:3901", "app-user", "localhost:2901", ""},
		{"sender here", "alice", "localhost:3901", "app-provider", "localhost:3901", "provider-jwt"},
		{"unknown sender", "carol::1220cc", "localhost:3901", "app-provider", "localhost:3901", "provider-jwt"},
		{"own endpoint", "bob", "myhost:6001", "app-provider", "myhost:6001", "provider-jwt"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got TransferOptions
			defer swapTransferOffLedger(func(_ context.Context, _ io.Writer, o TransferOptions) error {
				got = o
				return nil
			})()
			var out bytes.Buffer
			err := RunTransfer(context.Background(), &out, TransferOptions{
				Instance: "xv-route", Instrument: "XYZ", From: tc.from, To: "alice", Amount: "5",
				Role: "app-provider", Endpoint: tc.endpoint, Token: "provider-jwt",
			})
			if err != nil {
				t.Fatal(err)
			}
			if got.Role != tc.wantRole || got.Endpoint != tc.wantEndpoint || got.Token != tc.wantToken {
				t.Errorf("submits with role=%q endpoint=%q token=%q", got.Role, got.Endpoint, got.Token)
			}
			if said := strings.Contains(out.String(), "using the sender's validator"); said != (tc.wantRole != "app-provider") {
				t.Errorf("output %q", out.String())
			}
		})
	}
}

func TestHostingRoleRecognizesBuiltinParties(t *testing.T) {
	seedCrossParticipantInstance(t, "xv-builtin")
	for party, want := range map[string]string{
		builtinIssuer:                      "app-provider",
		"app_user_xv-localparty-1::1220fa": "app-user",
		"carol::1220cc":                    "",
	} {
		if got := hostingRole("xv-builtin", party); got != want {
			t.Errorf("hostingRole(%s) = %q, want %q", party, got, want)
		}
	}
}

func TestAllocateRunsOnTheAuthorizersValidator(t *testing.T) {
	provider, user := startTwoValidators(t, "xv-allocate", aliceParty)
	id, err := RunAllocate(context.Background(), nil, AllocationOptions{
		Instance: "xv-allocate", Instrument: "APP", From: "bob", To: "alice", Amount: "5",
		Role: "app-provider", Endpoint: ResolveLedgerEndpoint("xv-allocate", "app-provider"), Insecure: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if id == "" || len(provider.submitted) != 0 {
		t.Errorf("id = %q with %d submissions on app-provider, want an id and none", id, len(provider.submitted))
	}
	requireSubmission(t, user, []string{bobParty}, []string{"rules"})
}

func TestAllocationActionsRunWhereTheActingPartyIs(t *testing.T) {
	cases := []struct {
		name     string
		run      func(context.Context, io.Writer, AllocationActionOptions) error
		executor string
		party    string
		onUser   bool
	}{
		{"withdraw as the authorizer", RunAllocationWithdraw, aliceParty, "", true},
		{"withdraw with --party", RunAllocationWithdraw, aliceParty, "bob", true},
		{"cancel as an executor beside the issuer", RunAllocationCancel, aliceParty, "", false},
		{"cancel as an executor beside the authorizer", RunAllocationCancel, bobParty, "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			provider, user := startTwoValidators(t, "xv-action", aliceParty)
			provider.executor, user.executor = tc.executor, tc.executor
			err := tc.run(context.Background(), nil, AllocationActionOptions{
				Instance: "xv-action", AllocationID: "allocation", Party: tc.party,
				Role: "app-provider", Endpoint: ResolveLedgerEndpoint("xv-action", "app-provider"), Insecure: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			acting, other := provider, user
			if tc.onUser {
				acting, other = user, provider
			}
			if len(other.submitted) != 0 {
				t.Errorf("%d submissions on the validator of %s, want none", len(other.submitted), other.owner)
			}
			requireSubmission(t, acting, []string{acting.owner}, []string{"rules", "locked"})
		})
	}
}

func burnFromBob(instance string) error {
	return RunBurn(context.Background(), nil, BurnOptions{
		Instance: instance, Instrument: "APP", From: "bob", Amount: "5", Role: "app-provider", Insecure: true,
	})
}

func TestBurnAwayFromTheIssuerMovesTheAmountToTheIssuerFirst(t *testing.T) {
	provider, user := startTwoValidators(t, "xv-burn", aliceParty)
	if err := burnFromBob("xv-burn"); err != nil {
		t.Fatal(err)
	}
	requireSubmission(t, user, []string{bobParty}, []string{"rules"})
	if len(provider.submitted) != 2 {
		t.Fatalf("%d submissions on the issuer's validator, want the accept and the burn", len(provider.submitted))
	}
	requireCommands(t, provider.submitted[0], []string{aliceParty}, []string{"rules", "locked"})
	requireCommands(t, provider.submitted[1], []string{aliceParty}, nil)
	if got := provider.submitted[1].GetCommands()[0].GetExercise().GetChoice(); got != "Archive" {
		t.Errorf("last choice on the issuer's validator = %q, want Archive", got)
	}
}

func TestBurnAwayFromTheIssuerSaysWhereTheAmountIsWhenAStepFails(t *testing.T) {
	for refuse, want := range map[string]string{
		"TransferInstruction_Accept": "nothing was burned, and 5 stays locked in the pending offer offer to the issuer",
		"Archive":                    "localnet token burn --instance xv-burn-fail --instrument APP --from " + aliceParty + " --amount 5",
	} {
		t.Run(refuse, func(t *testing.T) {
			provider, _ := startTwoValidators(t, "xv-burn-fail", aliceParty)
			provider.refuse = refuse
			if err := burnFromBob("xv-burn-fail"); err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("err = %v, want %q", err, want)
			}
		})
	}
}

func TestBurnBesideTheIssuerIsOneSubmission(t *testing.T) {
	provider, user := startTwoValidators(t, "xv-burn-one", builtinIssuer)
	err := RunBurn(context.Background(), nil, BurnOptions{
		Instance: "xv-burn-one", Instrument: "APP", From: "alice", Amount: "5", Role: "app-user", Insecure: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	requireSubmission(t, provider, []string{aliceParty, builtinIssuer}, nil)
	if len(user.submitted) != 0 {
		t.Errorf("%d submissions on app-user, want none", len(user.submitted))
	}
}

func TestAcceptFallsBackToTheRegistryWithoutTokenRules(t *testing.T) {
	provider, _ := startTwoValidators(t, "xv-amulet", "DSO::1220dd")
	provider.hosted = nil
	fellBack := false
	defer swapAcceptOffLedger(func(context.Context, io.Writer, AcceptOptions) error {
		fellBack = true
		return nil
	})()
	err := RunAccept(context.Background(), nil, AcceptOptions{
		Instance: "xv-amulet", TransferInstructionID: "offer", Role: "app-provider", Insecure: true,
	})
	if err != nil || !fellBack {
		t.Errorf("err = %v, used the registry = %v", err, fellBack)
	}
}

func TestContractsMayArriveLateOnTheOtherValidator(t *testing.T) {
	setContractWait(t, time.Second, time.Millisecond)
	action := AllocationActionOptions{Instance: "xv-late", AllocationID: "allocation", Role: "app-user", Insecure: true}
	for name, run := range map[string]func(*regstate.State) error{
		"transfer with auto-accept": func(*regstate.State) error {
			return RunTransfer(context.Background(), nil, TransferOptions{
				Instance: "xv-late", Instrument: "APP", From: "alice", To: "bob", Amount: "5", AutoAccept: true, Role: "app-provider", Insecure: true,
			})
		},
		"accept": func(*regstate.State) error {
			return RunAccept(context.Background(), nil, AcceptOptions{Instance: "xv-late", TransferInstructionID: "offer", Party: "bob", Role: "app-provider", Insecure: true})
		},
		"withdraw": func(s *regstate.State) error {
			action.Endpoint = fmt.Sprintf("localhost:%d", s.Ports["participant_ledger_app-user"])
			return RunAllocationWithdraw(context.Background(), nil, action)
		},
		"cancel": func(s *regstate.State) error {
			action.Endpoint = fmt.Sprintf("localhost:%d", s.Ports["participant_ledger_app-user"])
			return RunAllocationCancel(context.Background(), nil, action)
		},
		"withdraw through the other validator": func(s *regstate.State) error {
			return RunAllocationWithdraw(context.Background(), nil, AllocationActionOptions{
				Instance: "xv-late", AllocationID: "allocation", Role: "app-provider", Insecure: true,
				Endpoint: fmt.Sprintf("localhost:%d", s.Ports["participant_ledger_app-provider"]),
			})
		},
		"mint": func(s *regstate.State) error {
			return RunMint(context.Background(), nil, MintOptions{
				Instance: "xv-late", Instrument: "APP", To: "bob", Amount: "5", Role: "app-provider", Insecure: true,
				Endpoint: fmt.Sprintf("localhost:%d", s.Ports["participant_ledger_app-provider"]),
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			provider, user := startTwoValidators(t, "xv-late", aliceParty)
			provider.executor, user.executor = bobParty, bobParty
			user.behind = 3
			state, err := regstate.Read("xv-late")
			if err != nil {
				t.Fatal(err)
			}
			if err := run(state); err != nil || len(user.submitted) != 1 {
				t.Errorf("%d submissions on app-user, %v", len(user.submitted), err)
			}

			user.behind, user.submitted = 1_000_000, nil
			if err := run(state); status.Code(err) != codes.NotFound || !strings.Contains(err.Error(), "validator app-user still does not know contract") {
				t.Errorf("never arrives: %v", err)
			}
		})
	}
}
