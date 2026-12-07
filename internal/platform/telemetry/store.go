package telemetry

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const SchemaVersion = 2

const envDir = "CANTON_DEVKIT_TELEMETRY_DIR"

type periodKind string

const (
	periodDaily  periodKind = "daily"
	periodWeekly periodKind = "weekly"
)

const aggregationPeriod = periodDaily

func telemetryDir() string {
	if d := os.Getenv(envDir); d != "" {
		return d
	}
	cfg, err := os.UserConfigDir()
	if err != nil {
		return filepath.Join(".", ".config", "canton-devkit", "telemetry")
	}
	return filepath.Join(cfg, "canton-devkit", "telemetry")
}

func currentPeriod() string {
	now := time.Now().UTC()
	if aggregationPeriod == periodWeekly {
		y, w := now.ISOWeek()
		return fmt.Sprintf("%04d-W%02d", y, w)
	}
	return now.Format("2006-01-02")
}

type PeriodAggregate struct {
	SchemaVersion int                       `json:"schema_version"`
	Period        string                    `json:"period"`
	Granularity   string                    `json:"granularity"`
	Counters      map[string]map[string]int `json:"counters"`
	Deferred      bool                      `json:"deferred,omitempty"`
}

func periodFilePath(period string) string {
	return filepath.Join(telemetryDir(), period+".json")
}

func inferGranularity(period string) periodKind {
	if strings.Contains(period, "-W") {
		return periodWeekly
	}
	return periodDaily
}

func newPeriodAggregate(period string) *PeriodAggregate {
	return &PeriodAggregate{
		SchemaVersion: SchemaVersion,
		Period:        period,
		Granularity:   string(aggregationPeriod),
		Counters:      map[string]map[string]int{},
	}
}

func loadPeriod(period string) (*PeriodAggregate, error) {
	b, err := os.ReadFile(periodFilePath(period))
	if err != nil {
		if os.IsNotExist(err) {
			return newPeriodAggregate(period), nil
		}
		return nil, err
	}
	var w PeriodAggregate
	if err := json.Unmarshal(b, &w); err != nil {
		return newPeriodAggregate(period), nil
	}
	w.Period = period
	if w.Counters == nil {
		w.Counters = map[string]map[string]int{}
	}
	if w.Granularity == "" {
		w.Granularity = string(inferGranularity(w.Period))
	}
	return &w, nil
}

func savePeriod(w *PeriodAggregate) error {
	if err := os.MkdirAll(telemetryDir(), 0o755); err != nil {
		return err
	}
	w.SchemaVersion = SchemaVersion
	if w.Granularity == "" {
		w.Granularity = string(inferGranularity(w.Period))
	}
	b, err := json.MarshalIndent(w, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(periodFilePath(w.Period), b, 0o644)
}

func mergePeriod(snapshot map[string]map[string]int) error {
	period := currentPeriod()
	agg, err := loadPeriod(period)
	if err != nil {
		return err
	}
	for chart, buckets := range snapshot {
		dst := agg.Counters[chart]
		if dst == nil {
			dst = map[string]int{}
			agg.Counters[chart] = dst
		}
		for bucket, n := range buckets {
			dst[bucket] += n
		}
	}
	agg.Deferred = false
	return savePeriod(agg)
}
