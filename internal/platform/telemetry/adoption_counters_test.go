package telemetry

import "testing"

func TestAllowlist_TokenAndUIFeature(t *testing.T) {
	good := [][2]string{
		{"dpm/token_action", "create"},
		{"dpm/token_action", "mint"},
		{"dpm/token_action", "transfer"},
		{"dpm/token_action", "burn"},
		{"dpm/token_action", "balance"},
		{"dpm/ui_feature", "dar"},
		{"dpm/ui_feature", "explorer"},
		{"dpm/ui_feature", "tokens"},
		{"dpm/ui_feature", "metrics"},
		{"dpm/command", "token"},
		{"dpm/ui_feature", "health"},
		{"dpm/command", "check"},
		{"dpm/command_exit", "token/ok"},
		{"dpm/command_exit", "check/fail"},
		{"dpm/check_fail", "participant.ledger"},
	}
	for _, c := range good {
		if !allowed(c[0], c[1]) {
			t.Errorf("allowed(%q,%q) = false, want true", c[0], c[1])
		}
	}
	bad := [][2]string{
		{"dpm/token_action", "destroy"},
		{"dpm/ui_feature", "secret-panel"},
		{"dpm/token_action", ""},
		{"dpm/check_fail", ""},
	}
	for _, c := range bad {
		if allowed(c[0], c[1]) {
			t.Errorf("allowed(%q,%q) = true, want false", c[0], c[1])
		}
	}
}

func TestIncOnce_DedupesPerProcess(t *testing.T) {
	sandbox(t)
	onceMu.Lock()
	onceSet = map[string]struct{}{}
	onceMu.Unlock()

	Install(NewSink("dev"))
	for i := 0; i < 5; i++ {
		IncOnce("dpm/ui_feature", "dar")
	}
	IncOnce("dpm/ui_feature", "explorer")
	IncOnce("dpm/ui_feature", "explorer")
	Persist()

	agg, err := PreviewCurrentPeriod()
	if err != nil {
		t.Fatal(err)
	}
	if got := agg.Counters["dpm/ui_feature"]["dar"]; got != 1 {
		t.Errorf("dar counted %d times, want 1 (IncOnce must dedupe)", got)
	}
	if got := agg.Counters["dpm/ui_feature"]["explorer"]; got != 1 {
		t.Errorf("explorer counted %d times, want 1", got)
	}
}
