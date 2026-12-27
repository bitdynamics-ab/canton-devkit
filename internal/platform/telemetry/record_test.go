package telemetry

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRecord_ReducesDetectedValuesToFixedNames(t *testing.T) {
	sandbox(t)
	t.Setenv("CI", "")
	Install(NewSink("dev"))
	RecordDocker("alice-laptop-context", "2.35.1-alice")
	RecordDocker("", "alice")
	RecordDoctorFailure("Docker Compose v2")
	if RecordInstallSurfaceOnce("alice") {
		t.Error("unknown install surface was recorded")
	}
	Persist()

	agg, err := PreviewCurrentPeriod()
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(agg.Counters)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"dpm/compose_version_bucket":{"v2.28+":1},"dpm/docker_engine":{"other":1},"dpm/doctor_fail":{"docker-compose-v2":1}}`
	if string(got) != want {
		t.Errorf("counters = %s, want %s", got, want)
	}
	if strings.Contains(string(got), "alice") {
		t.Errorf("counters contain a raw value: %s", got)
	}
}
