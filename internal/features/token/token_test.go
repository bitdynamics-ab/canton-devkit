package token

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func seedInstance(t *testing.T, name string) {
	t.Helper()
	s := registry.NewState(name, "0.6.4")
	s.ComposeProject = "canton-" + name
	s.DataDir = t.TempDir()
	s.ProjectDir = t.TempDir()
	s.Status = registry.StatusRunning
	if err := registry.Write(s); err != nil {
		t.Fatalf("seed %q: %v", name, err)
	}
}

func happyOpts(instance string) CreateOptions {
	return CreateOptions{
		Instance:      instance,
		Name:          "Retail Token",
		Symbol:        "RTK",
		Decimals:      6,
		InitialSupply: "1000000",
		Issuer:        "alice::abc",
	}
}

func TestRunCreate_HappyPath_PersistsRef(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")

	var out bytes.Buffer
	res, err := RunCreate(&out, registryDeps(), happyOpts("demo"))
	if err != nil {
		t.Fatalf("RunCreate: %v", err)
	}
	if res.TokenRef.Symbol != "RTK" {
		t.Errorf("Symbol = %q, want RTK", res.TokenRef.Symbol)
	}
	if res.TokenRef.InstrumentID == "" {
		t.Errorf("InstrumentID must be populated")
	}
	if res.TokenRef.Status != "recorded" {
		t.Errorf("Status = %q, want recorded (until v2 submit lands)", res.TokenRef.Status)
	}

	got, err := registry.Read("demo")
	if err != nil {
		t.Fatalf("read after create: %v", err)
	}
	if persisted, ok := got.Tokens["RTK"]; !ok {
		t.Errorf("RTK not persisted; tokens = %+v", got.Tokens)
	} else if persisted.InstrumentID != res.TokenRef.InstrumentID {
		t.Errorf("persisted InstrumentID drifted: %q vs %q",
			persisted.InstrumentID, res.TokenRef.InstrumentID)
	}
}

func TestRunCreate_DuplicateSymbol(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")
	if _, err := RunCreate(nil, registryDeps(), happyOpts("demo")); err != nil {
		t.Fatalf("first create: %v", err)
	}

	_, err := RunCreate(nil, registryDeps(), happyOpts("demo"))
	if err == nil {
		t.Fatal("expected error on duplicate symbol, got nil")
	}
	if !errors.Is(err, ErrSymbolInUse) {
		t.Errorf("expected ErrSymbolInUse, got %v", err)
	}

	got, _ := registry.Read("demo")
	if len(got.Tokens) != 1 {
		t.Errorf("Tokens len = %d after dup create, want 1 unchanged", len(got.Tokens))
	}
}

func TestRunCreate_ValidationRejects(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")
	base := happyOpts("demo")

	cases := []struct {
		name string
		mut  func(*CreateOptions)
		want string
	}{
		{"empty instance", func(o *CreateOptions) { o.Instance = "" }, "instance name is required"},
		{"empty name", func(o *CreateOptions) { o.Name = "" }, "instrument name is required"},
		{"empty symbol", func(o *CreateOptions) { o.Symbol = "" }, "symbol is required"},
		{"symbol too long", func(o *CreateOptions) { o.Symbol = strings.Repeat("X", 17) }, "exceeds 16"},
		{"symbol bad char", func(o *CreateOptions) { o.Symbol = "RTK-1" }, "disallowed character"},
		{"decimals negative", func(o *CreateOptions) { o.Decimals = -1 }, "out of range"},
		{"decimals too big", func(o *CreateOptions) { o.Decimals = 19 }, "out of range"},
		{"empty supply", func(o *CreateOptions) { o.InitialSupply = "" }, "initial supply is required"},
		{"non-numeric supply", func(o *CreateOptions) { o.InitialSupply = "1.2e3" }, "not a valid decimal"},
		{"empty issuer", func(o *CreateOptions) { o.Issuer = "" }, "issuer party is required"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts := base
			tc.mut(&opts)
			_, err := RunCreate(nil, registryDeps(), opts)
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not contain %q", err.Error(), tc.want)
			}
		})
	}
}

func TestResolveBySymbol_MissingIsFriendlyError(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")
	_, err := ResolveBySymbol("demo", "GHOST")
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "token create") {
		t.Errorf("error %q should mention `token create`", err.Error())
	}
}

func TestListTokens_EmptyReturnsEmptySlice(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")
	got, err := ListTokens("demo")
	if err != nil {
		t.Fatalf("ListTokens: %v", err)
	}
	if got == nil {
		t.Error("ListTokens returned nil; want empty slice")
	}
	if len(got) != 0 {
		t.Errorf("len = %d, want 0", len(got))
	}
}

func TestIdentities(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	builtin := []string{"app-provider", "app-user", "sv"}
	if got := Identities(""); !slices.Equal(got, builtin) {
		t.Errorf("Identities(\"\") = %v, want %v", got, builtin)
	}
	if got := Identities("not-registered"); !slices.Equal(got, builtin) {
		t.Errorf("Identities(unregistered) = %v, want %v", got, builtin)
	}
	s := registry.NewState("demo", "0.10.4")
	s.Topology = &registry.Topology{
		DefaultParticipant: "alpha",
		Participants:       []registry.Participant{{Name: "alpha"}, {Name: "beta"}},
	}
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
	if got := Identities("demo"); !slices.Equal(got, []string{"alpha", "beta"}) {
		t.Errorf("Identities(demo) = %v, want [alpha beta]", got)
	}
}
