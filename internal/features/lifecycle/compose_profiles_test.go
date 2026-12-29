package lifecycle

import (
	"reflect"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func TestComposeProfiles_PrefersPersistedSet(t *testing.T) {
	state := &registry.State{
		SpliceVersion: "0.6.4",
		Profiles:      []string{"sv", "app-provider", "app-user", "swagger-ui", "prometheus"},
	}
	got := composeProfiles(state)
	want := []string{"sv", "app-provider", "app-user", "swagger-ui", "prometheus"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("composeProfiles = %v, want %v (persisted set must win, incl. --profile opt-ins)", got, want)
	}
}

func TestComposeProfilesFor_DelegatesToComposeProfiles(t *testing.T) {
	for _, profiles := range [][]string{
		{"sv", "app-provider", "app-user", "swagger-ui", "observability"},
		nil,
	} {
		state := &registry.State{SpliceVersion: "0.6.4", Profiles: profiles}
		if got, want := ComposeProfilesFor(state), composeProfiles(state); !reflect.DeepEqual(got, want) {
			t.Errorf("ComposeProfilesFor(%v) = %v, want %v (must delegate to composeProfiles)", profiles, got, want)
		}
	}
}

func TestComposeProfiles_FallsBackToAdapter(t *testing.T) {
	state := &registry.State{
		SpliceVersion: "0.6.4",
		Profiles:      nil,
	}
	got := composeProfiles(state)
	if len(got) == 0 {
		t.Fatal("composeProfiles fell back to empty set for a pre-fix instance — " +
			"restart/pause/ps would target zero profile-gated services")
	}
	want := []string{"sv", "app-provider", "app-user", "swagger-ui"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("composeProfiles fallback = %v, want adapter base profiles %v", got, want)
	}
}

func TestComposeProfiles_UnknownVersionUsesTheBaseProfiles(t *testing.T) {
	state := &registry.State{SpliceVersion: "not-a-real-version"}
	if got, want := composeProfiles(state), adapters[0].Profiles(); !reflect.DeepEqual(got, want) {
		t.Errorf("composeProfiles(unknown version) = %v, want %v", got, want)
	}
}

func TestProfilesFromComposeFiles(t *testing.T) {
	cases := []struct {
		name  string
		files []string
		want  []string
	}{
		{
			name:  "no overlays",
			files: []string{"/abs/path/docker-compose.yaml"},
			want:  nil,
		},
		{
			name: "observability overlay",
			files: []string{
				"/abs/path/docker-compose.yaml",
				"/abs/path/compose/observability.yaml",
			},
			want: []string{"observability"},
		},
		{
			name: "tokens-v2 overlay",
			files: []string{
				"/abs/path/docker-compose.yaml",
				"/abs/path/compose/tokens-v2.yaml",
			},
			want: []string{"tokens-v2"},
		},
		{
			name: "both overlays",
			files: []string{
				"/abs/path/docker-compose.yaml",
				"/abs/path/compose/observability.yaml",
				"/abs/path/compose/tokens-v2.yaml",
			},
			want: []string{"observability", "tokens-v2"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := profilesFromComposeFiles(tc.files)
			if len(got) != len(tc.want) {
				t.Fatalf("len = %d, want %d (got=%v want=%v)",
					len(got), len(tc.want), got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Errorf("[%d] = %q, want %q", i, got[i], tc.want[i])
				}
			}
		})
	}
}
