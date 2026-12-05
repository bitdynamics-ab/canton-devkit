package dar

import (
	"bytes"
	"context"
	"reflect"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/darops"
	"github.com/spf13/cobra"
)

func TestDARWritersTakeARepeatableSynchronizer(t *testing.T) {
	for name, cmd := range map[string]*cobra.Command{
		"upload":       buildUpload(),
		"build-upload": buildBuildUpload(false),
		"watch":        buildWatch(),
		"remove":       buildRemove(),
	} {
		if err := cmd.ParseFlags([]string{"--synchronizer", "global", "--synchronizer", "app-synchronizer"}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got, err := cmd.Flags().GetStringSlice("synchronizer")
		if err != nil || !reflect.DeepEqual(got, []string{"global", "app-synchronizer"}) {
			t.Errorf("%s: synchronizer = %v, %v", name, got, err)
		}
	}
}

func TestPrintUploaded(t *testing.T) {
	var out bytes.Buffer
	printUploaded(&out, "  ", "app-provider", darops.UploadResult{DarIDs: []string{"abc"}})
	printUploaded(&out, "", "app-provider", darops.UploadResult{DarIDs: []string{"def"}, Synchronizers: []string{"global", "app-synchronizer"}})
	want := "  uploaded: abc\n" +
		"uploaded def on app-provider@global\n" +
		"uploaded def on app-provider@app-synchronizer\n"
	if out.String() != want {
		t.Errorf("output =\n%s\nwant\n%s", out.String(), want)
	}
}

func TestAdminHostTakesSynchronizerIDsAsGiven(t *testing.T) {
	conn := connectFlags{AdminHost: "localhost:3902", Role: "app-provider"}
	want := []ledger.ConnectedSynchronizer{{Alias: "global-domain::1220a", ID: "global-domain::1220a"}}
	for name, get := range map[string]func(context.Context, []string) ([]ledger.ConnectedSynchronizer, error){
		"upload": conn.uploadTargets,
		"unvet":  conn.unvetTargets,
	} {
		got, err := get(context.Background(), []string{"global-domain::1220a"})
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %v, %v", name, got, err)
		}
	}
	if conn.participantLabel() != "localhost:3902" {
		t.Errorf("label = %q", conn.participantLabel())
	}
	if got, _ := conn.uploadTargets(context.Background(), nil); len(got) != 0 {
		t.Errorf("no refs = %v", got)
	}
}
