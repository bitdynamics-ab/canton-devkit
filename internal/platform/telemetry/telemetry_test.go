package telemetry

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
)

func sandbox(t *testing.T) {
	t.Helper()
	t.Setenv(envDir, t.TempDir())
	t.Setenv(envDoNotTrack, "")
	t.Setenv(envToggle, "")
	t.Setenv(envEndpoint, "")
	t.Setenv(envDebug, "")
	Install(noopSink{})
}

func TestEnabledByDefault_OptOut(t *testing.T) {
	sandbox(t)
	on, src := Enabled()
	if !on || src != SourceDefault {
		t.Fatalf("default should be ON via SourceDefault, got %v / %s", on, src)
	}
}

func TestPrecedence(t *testing.T) {
	sandbox(t)
	if err := SetEnabled(false); err != nil {
		t.Fatal(err)
	}
	if on, src := Enabled(); on || src != SourceConfig {
		t.Errorf("config off: got %v/%s", on, src)
	}
	t.Setenv(envToggle, "on")
	if on, src := Enabled(); !on || src != SourceEnvToggle {
		t.Errorf("env on should win over config: %v/%s", on, src)
	}
	t.Setenv(envDoNotTrack, "1")
	if on, src := Enabled(); on || src != SourceDoNotTrack {
		t.Errorf("DO_NOT_TRACK should win: %v/%s", on, src)
	}
}

func TestInc_PeriodAggregate_NoIDsNoTimestamps(t *testing.T) {
	sandbox(t)
	Install(NewSink("dev"))
	Inc("dpm/command", "up")
	Inc("dpm/command", "up")
	Inc("dpm/command", "down")
	Inc("dpm/os", "darwin")
	Inc("dpm/nonsense", "x")
	Persist()

	agg, err := PreviewCurrentPeriod()
	if err != nil {
		t.Fatal(err)
	}
	if agg.Counters["dpm/command"]["up"] != 2 || agg.Counters["dpm/command"]["down"] != 1 {
		t.Errorf("command counts wrong: %+v", agg.Counters["dpm/command"])
	}
	if _, ok := agg.Counters["dpm/nonsense"]; ok {
		t.Error("non-allow-listed counter leaked through")
	}
	b, _ := json.Marshal(agg)
	low := strings.ToLower(string(b))
	for _, bad := range []string{"install", "uuid", "machine", "\"ts\"", "timestamp", "::", "/users/", "party", "jwt"} {
		if strings.Contains(low, bad) {
			t.Errorf("period file leaked %q: %s", bad, b)
		}
	}
	if agg.Granularity != "daily" {
		t.Errorf("granularity = %q, want daily", agg.Granularity)
	}
}

func TestInc_DroppedWhenDisabled(t *testing.T) {
	sandbox(t)
	_ = SetEnabled(false)
	if IsEnabled() {
		t.Fatal("should be disabled")
	}
	Inc("dpm/command", "up")
	Persist()
	agg, _ := PreviewCurrentPeriod()
	if len(agg.Counters) != 0 {
		t.Errorf("disabled telemetry must not record, got %+v", agg.Counters)
	}
}

func TestUpload_PastPeriodAndDrop(t *testing.T) {
	sandbox(t)
	var mu sync.Mutex
	var got map[string]any
	fail := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if fail {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	t.Setenv(envEndpoint, srv.URL)

	past := &PeriodAggregate{SchemaVersion: SchemaVersion, Period: "2000-W01", Granularity: "weekly",
		Counters: map[string]map[string]int{"dpm/command": {"up": 3}}}
	if err := savePeriod(past); err != nil {
		t.Fatal(err)
	}

	tryUpload()
	if _, err := os.Stat(periodFilePath("2000-W01")); err != nil {
		t.Fatal("file should survive first failure")
	}
	w1, _ := loadPeriod("2000-W01")
	if !w1.Deferred {
		t.Error("should be marked deferred after first failure")
	}
	tryUpload()
	if _, err := os.Stat(periodFilePath("2000-W01")); !os.IsNotExist(err) {
		t.Error("file should be dropped after second failure")
	}

	if err := savePeriod(past); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	fail = false
	mu.Unlock()
	tryUpload()
	mu.Lock()
	evPeriod, _ := got["period"].(string)
	evGran, _ := got["granularity"].(string)
	mu.Unlock()
	if evPeriod != "2000-W01" {
		t.Errorf("collector got period %q, want 2000-W01", evPeriod)
	}
	if evGran != "weekly" {
		t.Errorf("collector got granularity %q, want weekly (the file's own tag)", evGran)
	}
	if _, err := os.Stat(periodFilePath("2000-W01")); !os.IsNotExist(err) {
		t.Error("file should be removed after successful upload")
	}
}

func TestUpload_V1UpgradeFile_TagsWeeklyByKeyShape(t *testing.T) {
	sandbox(t)
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	t.Setenv(envEndpoint, srv.URL)

	if err := os.MkdirAll(telemetryDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	v1 := []byte(`{
  "schema_version": 1,
  "week": "2000-W01",
  "counters": {"dpm/command": {"up": 3}}
}`)
	if err := os.WriteFile(periodFilePath("2000-W01"), v1, 0o644); err != nil {
		t.Fatal(err)
	}

	tryUpload()

	evPeriod, _ := got["period"].(string)
	evGran, _ := got["granularity"].(string)
	if evPeriod != "2000-W01" {
		t.Errorf("collector got period %q, want 2000-W01", evPeriod)
	}
	if evGran != "weekly" {
		t.Errorf("collector got granularity %q, want weekly (inferred from -W key shape)", evGran)
	}
	if _, err := os.Stat(periodFilePath("2000-W01")); !os.IsNotExist(err) {
		t.Error("file should be removed after successful upload")
	}
}

func TestUpload_V1UpgradeFile_DeferredReSavePreservesWeeklyTag(t *testing.T) {
	sandbox(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	t.Setenv(envEndpoint, srv.URL)

	if err := os.MkdirAll(telemetryDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	v1 := []byte(`{"schema_version":1,"week":"2000-W01","counters":{"dpm/command":{"up":3}}}`)
	if err := os.WriteFile(periodFilePath("2000-W01"), v1, 0o644); err != nil {
		t.Fatal(err)
	}

	tryUpload()

	reloaded, err := loadPeriod("2000-W01")
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Granularity != "weekly" {
		t.Errorf("after Deferred re-save granularity = %q, want weekly", reloaded.Granularity)
	}
	if !reloaded.Deferred {
		t.Error("should be marked Deferred after first failure")
	}
}

func TestComposeBucket(t *testing.T) {
	cases := map[string]string{"2.19.1": "v2.20-", "v2.20.0": "v2.20-v2.27", "2.27.9": "v2.20-v2.27", "2.28.0": "v2.28+", "2.35.1": "v2.28+", "5.0.2": "v2.28+", "v5.1.0-desktop.1": "v2.28+", "3.0.0": "v2.28+", "1.29.2": "", "": "", "garbage": ""}
	for in, want := range cases {
		if got := ComposeBucket(in); got != want {
			t.Errorf("ComposeBucket(%q)=%q want %q", in, got, want)
		}
	}
}

func TestNormEngineAndSlug(t *testing.T) {
	if NormEngine("rancher") != "other" || NormEngine("colima") != "colima" || NormEngine("") != "" {
		t.Error("NormEngine clamp wrong")
	}
	if Slug("Docker Compose v2") != "docker-compose-v2" {
		t.Errorf("Slug = %q", Slug("Docker Compose v2"))
	}
}
