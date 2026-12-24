package lifecycle

import (
	"bytes"
	"context"
	"io"
	"reflect"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
)

func TestRunUp_KeepsPartyAliasesAndTokensOnReup(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	projectDir := fakeSpliceProjectDir(t)

	const name = "survivor"
	parties := map[string]registry.PartyRef{
		"alice": {Alias: "alice", PartyID: "alice::1220ab", Role: "app-provider"},
	}
	tokens := map[string]registry.TokenRef{
		"SMK": {Name: "Smoke", Symbol: "SMK", Decimals: 6, InstrumentID: "SMK", IssuerParty: "issuer::1220ab"},
	}
	seeded := registry.NewState(name, splice.LatestAlias)
	seeded.Status = registry.StatusStopped
	seeded.Ports = map[string]int{}
	seeded.Parties = parties
	seeded.Tokens = tokens
	if err := registry.Write(seeded); err != nil {
		t.Fatalf("seed prior state: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var out, errBuf bytes.Buffer
	code := RunUp(ctx, &progress.TextProgress{OutW: &out, ErrW: &errBuf},
		&UpOptions{
			Name:          name,
			Version:       splice.LatestAlias,
			SkipPreflight: true,
			FetchFn: func(context.Context, splice.Version, string, io.Writer) (string, error) {
				return projectDir, nil
			},
			NewRunner: func(string, []string, []string, []string, string, io.Writer) composeOps {
				return &composeRunnerStub{}
			},
		})
	if code != exitcode.ExitSuccess {
		t.Fatalf("RunUp = %d, want ExitSuccess\nstderr=%q", code, errBuf.String())
	}

	state, err := registry.Read(name)
	if err != nil {
		t.Fatalf("registry.Read: %v", err)
	}
	if !reflect.DeepEqual(state.Parties, parties) {
		t.Errorf("Parties = %+v, want %+v", state.Parties, parties)
	}
	if !reflect.DeepEqual(state.Tokens, tokens) {
		t.Errorf("Tokens = %+v, want %+v", state.Tokens, tokens)
	}
}
