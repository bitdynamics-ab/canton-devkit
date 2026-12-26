package lifecycle

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/sidecars"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
)

func fakeSpliceProjectDir(t *testing.T) string {
	t.Helper()
	projectDir := t.TempDir()
	envDir := filepath.Join(projectDir, "env")
	if err := os.MkdirAll(envDir, 0o755); err != nil {
		t.Fatalf("mkdir env: %v", err)
	}
	for name, body := range map[string]string{
		"sv-auth-on.env":           "AUTH_SV_VALIDATOR_USER_NAME=u\nAUTH_SV_AUDIENCE=a\n",
		"app-provider-auth-on.env": "AUTH_APP_PROVIDER_VALIDATOR_USER_NAME=u\nAUTH_APP_PROVIDER_AUDIENCE=a\n",
		"app-user-auth-on.env":     "AUTH_APP_USER_VALIDATOR_USER_NAME=u\nAUTH_APP_USER_AUDIENCE=a\n",
	} {
		if err := os.WriteFile(filepath.Join(envDir, name), []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	return projectDir
}

func adapterBaseProfiles(t *testing.T) []string {
	t.Helper()
	version, err := splice.Resolve(splice.LatestAlias)
	if err != nil {
		t.Fatalf("resolve version: %v", err)
	}
	adapter, err := adapterFor(version)
	if err != nil {
		t.Fatalf("adapterFor: %v", err)
	}
	return adapter.Profiles()
}

func TestValidateProfiles(t *testing.T) {
	cases := []struct {
		name     string
		profiles []string
		wantErr  bool
	}{
		{"nil ok", nil, false},
		{"empty ok", []string{}, false},
		{"observability ok", []string{sidecars.ObservabilityProfile}, false},
		{"per-component ok", []string{sidecars.PrometheusProfile, sidecars.GrafanaProfile}, false},
		{"tokens-v2 ok", []string{TokensV2ProfileName}, false},
		{"all known ok", Feature().Profiles, false},
		{"typo rejected", []string{"observabilty"}, true},
		{"arbitrary rejected", []string{"production"}, true},
		{"underscore variant rejected", []string{"tokens_v2"}, true},
		{"one bad among good", []string{sidecars.ObservabilityProfile, "nope"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateProfiles(tc.profiles, Feature().Profiles)
			if (err != nil) != tc.wantErr {
				t.Fatalf("ValidateProfiles(%v) err=%v, wantErr=%v", tc.profiles, err, tc.wantErr)
			}
			if tc.wantErr {
				msg := err.Error()
				if !strings.Contains(msg, "unknown profile") ||
					!strings.Contains(msg, sidecars.ObservabilityProfile) {
					t.Errorf("error message not actionable: %q", msg)
				}
			}
		})
	}
}

func TestRunUp_RejectsUnknownProfile(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())

	fetchCalled := false
	var out, errBuf bytes.Buffer
	code := RunUp(context.Background(),
		&progress.TextProgress{OutW: &out, ErrW: &errBuf},
		&UpOptions{
			Name:          "typo",
			Version:       splice.LatestAlias,
			Profiles:      []string{"observabilty"},
			SkipPreflight: true,
			FetchFn: func(context.Context, splice.Version, string, io.Writer) (string, error) {
				fetchCalled = true
				return "", nil
			},
			NewRunner: func(string, []string, []string, []string, string, io.Writer) composeOps {
				return &composeRunnerStub{}
			},
		})
	if code != exitcode.ExitUserError {
		t.Fatalf("RunUp with unknown profile = %d, want ExitUserError (%d)\nstderr=%q",
			code, exitcode.ExitUserError, errBuf.String())
	}
	if fetchCalled {
		t.Error("profile validation must fail BEFORE fetch — no side effects on a typo")
	}
	if !strings.Contains(errBuf.String(), "unknown profile") {
		t.Errorf("expected an unknown-profile error on stderr, got %q", errBuf.String())
	}
}

func TestRunUp_InheritsOptInProfilesOnReup(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	stubSharedRunner(t, &recordingSharedRunner{upErr: errors.New("shared stack stubbed out")})
	projectDir := fakeSpliceProjectDir(t)
	base := adapterBaseProfiles(t)

	const name = "survivor"
	seeded := registry.NewState(name, splice.LatestAlias)
	seeded.Status = registry.StatusStopped
	seeded.Profiles = append(append([]string(nil), base...), sidecars.ObservabilityProfile)
	seeded.Ports = map[string]int{}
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
	if !slices.Contains(state.Profiles, sidecars.ObservabilityProfile) {
		t.Errorf("re-up dropped the inherited observability profile: state.Profiles = %v", state.Profiles)
	}
	for _, b := range base {
		if !slices.Contains(state.Profiles, b) {
			t.Errorf("re-up lost adapter base profile %q: state.Profiles = %v", b, state.Profiles)
		}
	}
	if got, want := len(state.Profiles), len(base)+1; got != want {
		t.Errorf("state.Profiles len = %d, want %d (base + observability, no doubling): %v", got, want, state.Profiles)
	}
	combined := out.String() + errBuf.String()
	if !strings.Contains(combined, "re-enabling profiles") || !strings.Contains(combined, sidecars.ObservabilityProfile) {
		t.Errorf("expected a re-enabling-profiles notice naming the opt-in; got:\n%s", combined)
	}
}

func TestRunUp_ExplicitProfilesOverrideStoredOnReup(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	projectDir := fakeSpliceProjectDir(t)
	base := adapterBaseProfiles(t)

	const name = "override"
	seeded := registry.NewState(name, splice.LatestAlias)
	seeded.Status = registry.StatusStopped
	seeded.Profiles = append(append([]string(nil), base...), sidecars.ObservabilityProfile)
	seeded.Ports = map[string]int{}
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
			Profiles:      []string{TokensV2ProfileName},
			KnownProfiles: Feature().Profiles,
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
	if !slices.Contains(state.Profiles, TokensV2ProfileName) {
		t.Errorf("explicit profile not applied: state.Profiles = %v", state.Profiles)
	}
	if slices.Contains(state.Profiles, sidecars.ObservabilityProfile) {
		t.Errorf("explicit --profile must override the stored set, not merge it: state.Profiles = %v", state.Profiles)
	}
}

func TestSubtractProfiles(t *testing.T) {
	base := []string{"sv", "app-provider", "app-user", "swagger-ui"}
	cases := []struct {
		name string
		a, b []string
		want []string
	}{
		{"full set minus base", append(append([]string(nil), base...), "observability"), base, []string{"observability"}},
		{"multiple opt-ins", append(append([]string(nil), base...), "prometheus", "tokens-v2"), base, []string{"prometheus", "tokens-v2"}},
		{"old opts-only set passes through", []string{"observability"}, base, []string{"observability"}},
		{"base only -> nil", base, base, nil},
		{"empty -> nil", nil, base, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := subtractProfiles(tc.a, tc.b); !slices.Equal(got, tc.want) {
				t.Errorf("subtractProfiles(%v, %v) = %v, want %v", tc.a, tc.b, got, tc.want)
			}
		})
	}
}

type bringUpResult struct {
	code   int
	output string
}

func seedStoppedWithSavedProfiles(t *testing.T, name string) []string {
	t.Helper()
	version, err := splice.Resolve(splice.LatestAlias)
	if err != nil {
		t.Fatalf("resolve version: %v", err)
	}
	seedInstance(t, name, version.Tag, map[string]int{}, registry.StatusStopped)
	state, err := registry.Read(name)
	if err != nil {
		t.Fatalf("read seeded state: %v", err)
	}
	state.Profiles = append(adapterBaseProfiles(t), sidecars.ObservabilityProfile)
	if err := registry.Write(state); err != nil {
		t.Fatalf("write seeded profiles: %v", err)
	}
	return state.Profiles
}

func runRealUpWithFakes(t *testing.T) <-chan bringUpResult {
	t.Helper()
	stubSharedRunner(t, &recordingSharedRunner{upErr: errors.New("shared stack stubbed out")})
	projectDir := fakeSpliceProjectDir(t)
	results := make(chan bringUpResult, 1)
	origUp := runUp
	t.Cleanup(func() { runUp = origUp })
	runUp = func(ctx context.Context, _ progress.Progress, opts *UpOptions) int {
		opts.SkipPreflight = true
		opts.FetchFn = func(context.Context, splice.Version, string, io.Writer) (string, error) {
			return projectDir, nil
		}
		opts.NewRunner = func(string, []string, []string, []string, string, io.Writer) composeOps {
			return &composeRunnerStub{}
		}
		var output bytes.Buffer
		code := RunUp(ctx, &progress.TextProgress{OutW: &output, ErrW: &output}, opts)
		results <- bringUpResult{code: code, output: output.String()}
		return code
	}
	return results
}

func assertBroughtUpWithSavedProfiles(t *testing.T, name string, want []string, results <-chan bringUpResult) {
	t.Helper()
	select {
	case got := <-results:
		if got.code != exitcode.ExitSuccess {
			t.Fatalf("bring-up exit = %d, want %d\n%s", got.code, exitcode.ExitSuccess, got.output)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("bring-up never ran")
	}
	state, err := registry.Read(name)
	if err != nil {
		t.Fatalf("registry.Read: %v", err)
	}
	if !slices.Equal(state.Profiles, want) {
		t.Errorf("compose profiles = %v, want the saved set %v", state.Profiles, want)
	}
}
