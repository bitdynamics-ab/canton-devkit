package telemetry

import "testing"

func TestIncOnce_DedupesPerProcess(t *testing.T) {
	sandbox(t)
	Install(NewSink("dev"))
	for i := 0; i < 5; i++ {
		incOnce("dpm/ui_feature", "dar")
	}
	incOnce("dpm/ui_feature", "explorer")
	incOnce("dpm/ui_feature", "explorer")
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
