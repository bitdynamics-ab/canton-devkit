package lifecycle

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
)

func TestCoreServicesFor_Known(t *testing.T) {
	got := CoreServicesFor("0.6.4")
	want := []string{"canton", "splice", "postgres", "nginx"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("CoreServicesFor(0.6.4) = %v, want %v", got, want)
	}
}

func TestCoreServicesFor_Unknown(t *testing.T) {
	if got := CoreServicesFor("bogus-version-9.9.9"); got != nil {
		t.Fatalf("CoreServicesFor(bogus) = %v, want nil", got)
	}
}

func TestCoreServicesFor_VersionsAgree(t *testing.T) {
	v05 := CoreServicesFor("0.5.18")
	v06 := CoreServicesFor("0.6.4")
	if !reflect.DeepEqual(v05, v06) {
		t.Fatalf("core services drifted between majors: 0.5.18=%v 0.6.4=%v", v05, v06)
	}
	v07 := CoreServicesFor("0.7.5")
	v08 := CoreServicesFor("0.8.1")
	v09 := CoreServicesFor("0.9.0")
	v10 := CoreServicesFor("0.10.0")
	v11 := CoreServicesFor("0.11.0")
	if !reflect.DeepEqual(v06, v07) {
		t.Fatalf("core services drifted between majors: 0.6.4=%v 0.7.5=%v", v06, v07)
	}
	if !reflect.DeepEqual(v06, v08) {
		t.Fatalf("core services drifted between majors: 0.6.4=%v 0.8.1=%v", v06, v08)
	}
	if !reflect.DeepEqual(v06, v09) {
		t.Fatalf("core services drifted between majors: 0.6.4=%v 0.9.0=%v", v06, v09)
	}
	if !reflect.DeepEqual(v06, v10) {
		t.Fatalf("core services drifted between majors: 0.6.4=%v 0.10.0=%v", v06, v10)
	}
	if !reflect.DeepEqual(v06, v11) {
		t.Fatalf("core services drifted between majors: 0.6.4=%v 0.11.0=%v", v06, v11)
	}
}

func TestAdapterFor_UnknownLines(t *testing.T) {
	for _, tag := range []string{"0.12.0", "0.12.0-rc.1", "1.0.0"} {
		v, err := splice.ResolveForOperation(tag)
		if err != nil {
			t.Fatal(err)
		}
		a, err := adapterFor(v)
		if err != nil || a.MajorVersion() != "0.11" {
			t.Errorf("%s: adapter = %v, err = %v, want the 0.11 adapter", tag, a, err)
		}
	}
	for _, v := range []splice.Version{{Tag: "0.4.9", Major: "0.4"}, {Tag: "main"}} {
		if _, err := adapterFor(v); err == nil {
			t.Errorf("%s: want an error", v.Tag)
		}
	}
}

func TestKnownLines_AgreeAcrossUpConfigFilesAndRefreshWorkflow(t *testing.T) {
	lines := make([]string, len(adapters))
	for i, a := range adapters {
		lines[i] = a.MajorVersion()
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

func TestRunUp_WarnsAboutALineItDoesNotKnow(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	for tag, major := range map[string]string{"0.12.0": "0.12", "0.11.99": "0.11"} {
		if err := splice.WriteResolvedCache(&splice.ResolvedVersionCache{Entries: []splice.ResolvedVersion{
			{Version: splice.Version{Tag: tag, Commit: "abc123", Major: major}},
		}}); err != nil {
			t.Fatal(err)
		}
		var out, errOut bytes.Buffer
		fetched := false
		RunUp(context.Background(), &progress.TextProgress{OutW: &out, ErrW: &errOut}, &UpOptions{
			Name:           "lab",
			Version:        tag,
			AllowUncurated: true,
			SkipPreflight:  true,
			FetchFn: func(context.Context, splice.Version, string, io.Writer) (string, error) {
				fetched = true
				return "", errors.New("stop here")
			},
		})
		if !fetched {
			t.Errorf("%s: up stopped before the fetch:\n%s", tag, errOut.String())
		}
		warning := "DevKit does not know Splice 0.12 yet and uses the settings of Splice 0.11, so the LocalNet may not start"
		if got := strings.Contains(out.String()+errOut.String(), warning); got != (tag == "0.12.0") {
			t.Errorf("%s: warned = %v:\n%s%s", tag, got, out.String(), errOut.String())
		}
	}
}
