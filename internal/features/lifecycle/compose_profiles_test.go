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

func TestComposeProfiles_UnknownVersionDoesNotPanic(t *testing.T) {
	state := &registry.State{SpliceVersion: "not-a-real-version", Profiles: nil}
	if got := composeProfiles(state); got != nil {
		t.Errorf("composeProfiles(unknown version) = %v, want nil", got)
	}
}
