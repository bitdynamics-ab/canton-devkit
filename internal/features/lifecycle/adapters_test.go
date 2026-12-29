package lifecycle

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
)

func TestCoreServicesFor_Known(t *testing.T) {
	got := CoreServicesFor(splice.LatestAlias)
	want := []string{"canton", "splice", "postgres", "nginx"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("CoreServicesFor(latest) = %v, want %v", got, want)
	}
}

func TestCoreServicesFor_Unknown(t *testing.T) {
	if got := CoreServicesFor("bogus-version-9.9.9"); got != nil {
		t.Fatalf("CoreServicesFor(bogus) = %v, want nil", got)
	}
}

func TestCoreServicesFor_VersionsAgree(t *testing.T) {
	want := CoreServicesFor(splice.LatestAlias)
	for _, line := range splice.SupportedLines() {
		if got := CoreServicesFor(line + ".0"); !reflect.DeepEqual(got, want) {
			t.Errorf("core services of %s = %v, want %v", line, got, want)
		}
	}
}

func TestAdapterFor_LinesWithoutAnAdapter(t *testing.T) {
	oldest, newest := adapters[0].MajorVersion(), adapters[len(adapters)-1].MajorVersion()
	for tag, want := range map[string]string{
		"0.99.0": newest, "0.99.0-rc.1": newest, "1.0.0": newest,
		"0.8.4": oldest, "0.5.18": oldest,
	} {
		v, err := splice.ResolveForOperation(tag)
		if err != nil {
			t.Fatal(err)
		}
		if a, err := adapterFor(v); err != nil || a.MajorVersion() != want {
			t.Errorf("%s: adapter = %v, err = %v, want the %s adapter", tag, a, err, want)
		}
	}
	if _, err := adapterFor(splice.Version{Tag: "main"}); err == nil {
		t.Error("main: want an error")
	}
}

func TestInstancesOnDroppedVersionsKeepTheirComposeContext(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, tag := range []string{"0.8.4", "0.5.18", "token-standard-v2"} {
		state := &registry.State{SpliceVersion: tag, DataDir: t.TempDir()}
		overlay, err := WriteOverlayEnv(state.DataDir, map[string]string{"IMAGE_TAG": tag})
		if err != nil {
			t.Fatal(err)
		}
		files, err := composeEnvFiles(state)
		if want := []string{"compose.env", "env/common.env", overlay}; err != nil || !reflect.DeepEqual(files, want) {
			t.Errorf("%s: env files = %v, err = %v, want %v", tag, files, err, want)
		}
		if got, want := composeProfiles(state), adapters[0].Profiles(); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: profiles = %v, want %v", tag, got, want)
		}
	}
}

func TestKnownLines_AgreeAcrossUpConfigFilesAndRefreshWorkflow(t *testing.T) {
	lines := make([]string, len(adapters))
	for i, a := range adapters {
		lines[i] = a.MajorVersion()
	}
	for _, line := range splice.SupportedLines() {
		if !slices.Contains(lines, line) {
			t.Errorf("the catalogue has %s, which has no adapter", line)
		}
	}
	newest := lines[len(lines)-1]
	config, err := localnetconfig.SpliceLineFor("999.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if config.Major != newest {
		t.Errorf("newest line: config files know %s, up knows %s", config.Major, newest)
	}
	workflow, err := os.ReadFile(filepath.Join("..", "..", "..", ".github", "workflows", "refresh-versions.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if want := `supported_majors="` + strings.Join(lines, " ") + `"`; !strings.Contains(string(workflow), want) {
		t.Errorf("refresh-versions.yml does not contain %s", want)
	}
}

func TestRunUp_WarnsAboutUnsupportedLines(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	newest := adapters[len(adapters)-1].MajorVersion()
	for _, tc := range []struct{ tag, major, warning string }{
		{"0.99.0", "0.99", "DevKit does not know Splice 0.99 yet and uses the settings of Splice " + newest + ", so the LocalNet may not start"},
		{"0.8.4", "0.8", "DevKit supports only Splice " + splice.SupportedLinesText() + ", so a LocalNet on Splice 0.8 may not start"},
		{newest + ".99", newest, ""},
	} {
		if err := splice.WriteResolvedCache(&splice.ResolvedVersionCache{Entries: []splice.ResolvedVersion{
			{Version: splice.Version{Tag: tc.tag, Commit: "abc123", Major: tc.major}},
		}}); err != nil {
			t.Fatal(err)
		}
		var out, errOut bytes.Buffer
		fetched := false
		RunUp(context.Background(), &progress.TextProgress{OutW: &out, ErrW: &errOut}, &UpOptions{
			Name:           "lab",
			Version:        tc.tag,
			AllowUncurated: true,
			SkipPreflight:  true,
			FetchFn: func(context.Context, splice.Version, string, io.Writer) (string, error) {
				fetched = true
				return "", errors.New("stop here")
			},
		})
		if !fetched {
			t.Errorf("%s: up stopped before the fetch:\n%s", tc.tag, errOut.String())
		}
		output := out.String() + errOut.String()
		if !strings.Contains(output, tc.warning) || strings.Contains(output, "may not start") != (tc.warning != "") {
			t.Errorf("%s: want warning %q:\n%s", tc.tag, tc.warning, output)
		}
	}
}
