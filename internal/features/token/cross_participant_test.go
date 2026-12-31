package token

import (
	"context"
	"errors"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
	regstate "github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

func seedCrossParticipantInstance(t *testing.T, name string) {
	t.Helper()
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	s := regstate.NewState(name, "0.6.12")
	s.ProjectDir = t.TempDir()
	s.DataDir = t.TempDir()
	s.Status = regstate.StatusRunning
	s.Parties = map[string]regstate.PartyRef{
		"alice": {Alias: "alice", PartyID: "alice::1220ab", Role: "app-provider", IsLocal: true},
		"bob":   {Alias: "bob", PartyID: "bob::1220fa", Role: "app-user", IsLocal: true},
	}
	s.Ports = map[string]int{
		"participant_ledger_app-provider": 3901,
		"participant_ledger_app-user":     2901,
	}
	if err := regstate.Write(s); err != nil {
		t.Fatal(err)
	}
}

func newNilLedgerClient(t *testing.T) *ledger.Client {
	t.Helper()
	c, err := ledger.Dial(context.Background(), ledger.DialOptions{
		Endpoint:  "localhost:1",
		PlainText: true,
		ExtraDialOptions: []grpc.DialOption{
			grpc.WithTransportCredentials(insecure.NewCredentials()),
		},
	})
	if err != nil {
		t.Fatalf("newNilLedgerClient: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func withStubbedSenderDial(t *testing.T) {
	t.Helper()
	nopClient := newNilLedgerClient(t)
	prev := dialSenderFn
	dialSenderFn = func(ctx context.Context, conn LedgerConn) (*ledger.Client, func(), error) {
		return nopClient, func() {}, nil
	}
	t.Cleanup(func() { dialSenderFn = prev })
}

func withRecordingAcceptDial(t *testing.T) *[]LedgerConn {
	t.Helper()
	var dialed []LedgerConn
	prev := dialLedgerConcreteFn
	dialLedgerConcreteFn = func(ctx context.Context, conn LedgerConn) (*ledger.Client, func(), error) {
		dialed = append(dialed, conn)
		return nil, func() {}, errors.New("test: accept dial intercepted")
	}
	t.Cleanup(func() { dialLedgerConcreteFn = prev })
	return &dialed
}

func TestConnForParty_CrossParticipant(t *testing.T) {
	seedCrossParticipantInstance(t, "rac-test")

	senderConn := LedgerConn{
		Endpoint:  "localhost:3901",
		Role:      "app-provider",
		Instance:  "rac-test",
		Endpoints: recordedEndpoints("rac-test"),
		Insecure:  true,
	}
	got, err := connForParty(senderConn, "rac-test", "bob::1220fa")
	if err != nil {
		t.Fatal(err)
	}
	if got.Role != "app-user" {
		t.Errorf("role = %q, want app-user", got.Role)
	}
	if got.Endpoint != "localhost:2901" {
		t.Errorf("endpoint = %q, want localhost:2901", got.Endpoint)
	}
}

func TestConnForParty_SameRole(t *testing.T) {
	seedCrossParticipantInstance(t, "rac-same")

	senderConn := LedgerConn{
		Endpoint:  "localhost:3901",
		Role:      "app-provider",
		Instance:  "rac-same",
		Endpoints: recordedEndpoints("rac-same"),
		Insecure:  true,
	}
	got, err := connForParty(senderConn, "rac-same", "alice::1220ab")
	if err != nil {
		t.Fatal(err)
	}
	if got.Role != "app-provider" {
		t.Errorf("role = %q, want app-provider", got.Role)
	}
	if got.Endpoint != "localhost:3901" {
		t.Errorf("endpoint = %q, want localhost:3901 (unchanged)", got.Endpoint)
	}
}

func TestConnForParty_UnknownParty(t *testing.T) {
	seedCrossParticipantInstance(t, "rac-unknown")

	senderConn := LedgerConn{
		Endpoint:  "localhost:3901",
		Role:      "app-provider",
		Instance:  "rac-unknown",
		Endpoints: recordedEndpoints("rac-unknown"),
	}
	got, err := connForParty(senderConn, "rac-unknown", "carol::9999")
	if err != nil {
		t.Fatal(err)
	}
	if got.Role != "app-provider" {
		t.Errorf("role = %q, want app-provider (fallback)", got.Role)
	}
}

func TestMintAcceptConn_CrossParticipant(t *testing.T) {
	seedCrossParticipantInstance(t, "xp-mint")
	withStubbedSenderDial(t)
	prevRules := findTokenRulesDisclosedFn
	findTokenRulesDisclosedFn = func(_ context.Context, _ *ledger.Client, _ string) (string, *lapiv2.DisclosedContract, error) {
		return "rules::cid", nil, nil
	}
	prevMint := mintViaOfferMintFn
	mintViaOfferMintFn = func(_ context.Context, _ *ledger.Client, _, _, _, _, _ string) (string, error) {
		return "offer::cid", nil
	}
	t.Cleanup(func() {
		findTokenRulesDisclosedFn = prevRules
		mintViaOfferMintFn = prevMint
	})
	acceptDialed := withRecordingAcceptDial(t)

	opts := MintOptions{
		Instance:  "xp-mint",
		Endpoints: recordedEndpoints("xp-mint"),
		Role:      "app-provider",
		Endpoint:  "localhost:3901",
		Insecure:  true,
		To:        "bob::1220fa",
		Amount:    "100",
	}
	ref := regstate.TokenRef{IssuerParty: "alice::1220ab", Symbol: "T1"}
	_ = runMintLive(context.Background(), nil, opts, ref)

	if len(*acceptDialed) < 1 {
		t.Fatalf("accept dial not called; receiver participant was not dialed")
	}
	got := (*acceptDialed)[0]
	if got.Role != "app-user" {
		t.Errorf("accept dial role = %q, want app-user", got.Role)
	}
	if got.Endpoint != "localhost:2901" {
		t.Errorf("accept dial endpoint = %q, want localhost:2901", got.Endpoint)
	}
}

func TestMintAcceptConn_SameRole(t *testing.T) {
	seedCrossParticipantInstance(t, "xp-mint-same")
	withStubbedSenderDial(t)
	prevRules := findTokenRulesDisclosedFn
	findTokenRulesDisclosedFn = func(_ context.Context, _ *ledger.Client, _ string) (string, *lapiv2.DisclosedContract, error) {
		return "rules::cid", nil, nil
	}
	prevMint := mintViaOfferMintFn
	mintViaOfferMintFn = func(_ context.Context, _ *ledger.Client, _, _, _, _, _ string) (string, error) {
		return "offer::cid", nil
	}
	t.Cleanup(func() {
		findTokenRulesDisclosedFn = prevRules
		mintViaOfferMintFn = prevMint
	})
	acceptDialed := withRecordingAcceptDial(t)

	opts := MintOptions{
		Instance:  "xp-mint-same",
		Endpoints: recordedEndpoints("xp-mint-same"),
		Role:      "app-provider",
		Endpoint:  "localhost:3901",
		Insecure:  true,
		To:        "alice::1220ab",
		Amount:    "100",
	}
	ref := regstate.TokenRef{IssuerParty: "admin::1111", Symbol: "T1"}
	_ = runMintLive(context.Background(), nil, opts, ref)

	if len(*acceptDialed) != 0 {
		t.Errorf("expected 0 accept-side dials, got %d: %v", len(*acceptDialed), *acceptDialed)
	}
}

func TestMintStopsBeforeOfferWhenReceiverCannotBeChecked(t *testing.T) {
	seedCrossParticipantInstance(t, "xp-down")
	withStubbedSenderDial(t)
	prevRules, prevMint := findTokenRulesDisclosedFn, mintViaOfferMintFn
	t.Cleanup(func() { findTokenRulesDisclosedFn, mintViaOfferMintFn = prevRules, prevMint })
	findTokenRulesDisclosedFn = func(context.Context, *ledger.Client, string) (string, *lapiv2.DisclosedContract, error) {
		return "rules::cid", nil, nil
	}
	mintViaOfferMintFn = func(context.Context, *ledger.Client, string, string, string, string, string) (string, error) {
		t.Error("submitted a mint offer nobody can accept")
		return "", errors.New("unexpected offer")
	}

	err := runMintLive(context.Background(), nil, MintOptions{
		Instance: "xp-down", Role: "app-provider", Endpoint: "localhost:3901", Insecure: true,
		To: "bob::1220fa", Amount: "100",
		Endpoints: func(string) (string, error) { return "", ErrLiveCheckFailed },
	}, regstate.TokenRef{IssuerParty: "alice::1220ab", Symbol: "T1"})
	if !errors.Is(err, ErrLiveCheckFailed) {
		t.Fatalf("err = %v, want ErrLiveCheckFailed", err)
	}
}
