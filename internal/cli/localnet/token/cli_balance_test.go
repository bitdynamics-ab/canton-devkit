package token

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/token"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func seedTokenInstance(t *testing.T, name string) {
	t.Helper()
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	s := registry.NewState(name, "0.6.4")
	s.ComposeProject = "canton-" + name
	s.DataDir = t.TempDir()
	s.ProjectDir = t.TempDir()
	s.Status = registry.StatusRunning
	s.Tokens = map[string]registry.TokenRef{
		"RTK": {
			Name: "Retail Token", Symbol: "RTK", Decimals: 6,
			InitialSupply: "1000000", IssuerParty: "alice::abc",
			InstrumentID: "instr-1", Status: "recorded",
		},
	}
	if err := registry.Write(s); err != nil {
		t.Fatalf("seed %q: %v", name, err)
	}
}

func TestBalance_RegistryFallback_TextShowsSource(t *testing.T) {
	seedTokenInstance(t, "demo")
	cmd := buildBalance()
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"--instance", "demo"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("balance: %v", err)
	}
	stdout := out.String()
	if !strings.Contains(stdout, "SOURCE") {
		t.Errorf("text output missing SOURCE column header:\n%s", stdout)
	}
	if !strings.Contains(stdout, "registry") {
		t.Errorf("text output missing registry source tag:\n%s", stdout)
	}
	if !strings.Contains(errBuf.String(), "not on-ledger holdings") {
		t.Errorf("missing registry-fallback note on stderr:\n%s", errBuf.String())
	}
}

func TestBalance_RegistryFallback_JSONEnvelope(t *testing.T) {
	seedTokenInstance(t, "demo")
	cmd := buildBalance()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"--instance", "demo", "--format", "json"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("balance --format json: %v", err)
	}
	var got types.TokenHoldingsResponse
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("decode JSON envelope: %v\n%s", err, out.String())
	}
	if got.SchemaVersion != types.SchemaVersion {
		t.Errorf("schema_version = %d, want %d", got.SchemaVersion, types.SchemaVersion)
	}
	if got.Source != types.HoldingSourceRegistry {
		t.Errorf("response source = %q, want %q", got.Source, types.HoldingSourceRegistry)
	}
	if len(got.Holdings) != 1 || got.Holdings[0].Source != types.HoldingSourceRegistry {
		t.Errorf("row source drift: %+v", got.Holdings)
	}
	if got.Holdings[0].Amount != "1000000" {
		t.Errorf("issuer pseudo-balance = %q, want 1000000", got.Holdings[0].Amount)
	}
	if got.Endpoint != "" {
		t.Errorf("endpoint = %q, want empty on registry fallback", got.Endpoint)
	}
	if got.Role != token.DefaultRole {
		t.Errorf("role = %q, want %q", got.Role, token.DefaultRole)
	}
}

func TestBalanceRowJSONParity(t *testing.T) {
	src := token.BalanceRow{
		InstrumentSymbol: "RTK",
		InstrumentID:     "instr-1",
		Party:            "alice::abc",
		Amount:           "1000000",
		Source:           token.SourceLedger,
	}
	raw, err := json.Marshal(src)
	if err != nil {
		t.Fatal(err)
	}
	var dst types.TokenHolding
	if err := json.Unmarshal(raw, &dst); err != nil {
		t.Fatalf("token.BalanceRow JSON does not fit types.TokenHolding: %v", err)
	}
	rawBack, err := json.Marshal(dst)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != string(rawBack) {
		t.Errorf("JSON shape drift between BalanceRow and TokenHolding:\n token:  %s\n types:  %s", raw, rawBack)
	}
	if got, want := jsonTags(reflect.TypeOf(types.TokenHolding{})), jsonTags(reflect.TypeOf(token.BalanceRow{})); !reflect.DeepEqual(got, want) {
		t.Errorf("json tag sets differ:\n types: %v\n token: %v", got, want)
	}
}
