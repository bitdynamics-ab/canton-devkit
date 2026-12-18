package feature

import (
	"testing"

	"github.com/spf13/cobra"
)

func TestSectionString(t *testing.T) {
	for s, want := range map[Section]string{Lifecycle: "lifecycle", Developing: "developing"} {
		if got := s.String(); got != want {
			t.Errorf("Section(%d).String() = %q, want %q", s, got, want)
		}
	}
}

func TestStaticIgnoresCLI(t *testing.T) {
	built := &cobra.Command{Use: "probe"}
	got := Static(func() *cobra.Command { return built })(CLI{ViaDPM: true, Profiles: []string{"p"}})
	if got != built {
		t.Fatalf("Static returned %v, want the command its builder returned", got)
	}
}
