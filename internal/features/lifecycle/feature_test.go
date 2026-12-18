package lifecycle

import "testing"

func TestFeatureProfilesAreAccepted(t *testing.T) {
	for _, p := range []string{ObservabilityProfileName, PrometheusProfileName, GrafanaProfileName, TokensV2ProfileName} {
		if err := ValidateProfiles([]string{p}, Feature().Profiles); err != nil {
			t.Errorf("profile %q must be accepted (UI toggle relies on it): %v", p, err)
		}
	}
	for _, p := range []string{"production", "", "../etc", "tokens_v2"} {
		if err := ValidateProfiles([]string{p}, Feature().Profiles); err == nil {
			t.Errorf("profile %q must NOT be accepted", p)
		}
	}
}
