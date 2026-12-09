package uiports

import "testing"

func TestEnvVars_StableContract(t *testing.T) {
	want := []string{
		"APP_USER_UI_PORT",
		"APP_PROVIDER_UI_PORT",
		"SV_UI_PORT",
		"SWAGGER_UI_PORT",
		"DB_PORT",
	}
	got := EnvVars()
	if len(got) != len(want) {
		t.Fatalf("EnvVars length: got %d want %d", len(got), len(want))
	}
	for i, ev := range want {
		if got[i] != ev {
			t.Errorf("EnvVars[%d] = %q, want %q", i, got[i], ev)
		}
	}
}
