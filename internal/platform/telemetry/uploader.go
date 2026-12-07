package telemetry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"time"
)

var endpoint = ""

const envEndpoint = "CANTON_DEVKIT_TELEMETRY_ENDPOINT"

const uploadTimeout = 2 * time.Second

func resolveEndpoint() string {
	if e := os.Getenv(envEndpoint); e != "" {
		return e
	}
	return endpoint
}

func tryUpload() {
	url := resolveEndpoint()
	if url == "" {
		return
	}
	cur := currentPeriod()
	for _, period := range pendingPeriodFiles(cur) {
		agg, err := loadPeriod(period)
		if err != nil {
			continue
		}
		if uploadPeriod(url, agg) == nil {
			_ = os.Remove(periodFilePath(period))
			continue
		}
		if agg.Deferred {
			_ = os.Remove(periodFilePath(period))
		} else {
			agg.Deferred = true
			_ = savePeriod(agg)
		}
	}
}

var ErrNoCollector = errors.New("no collector configured — set CANTON_DEVKIT_TELEMETRY_ENDPOINT (or use a release build with a baked-in endpoint)")

func FlushNow() (int, error) {
	url := resolveEndpoint()
	if url == "" {
		return 0, ErrNoCollector
	}
	entries, err := os.ReadDir(telemetryDir())
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	var (
		n        int
		firstErr error
	)
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".json") || name == "config.json" {
			continue
		}
		period := strings.TrimSuffix(name, ".json")
		agg, err := loadPeriod(period)
		if err != nil {
			continue
		}
		if err := uploadPeriod(url, agg); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		_ = os.Remove(periodFilePath(period))
		n++
	}
	return n, firstErr
}

func pendingPeriodFiles(cur string) []string {
	entries, err := os.ReadDir(telemetryDir())
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".json") || name == "config.json" {
			continue
		}
		period := strings.TrimSuffix(name, ".json")
		if period != cur {
			out = append(out, period)
		}
	}
	return out
}

func uploadPeriod(url string, agg *PeriodAggregate) error {
	base := map[string]any{
		"schema_version": SchemaVersion,
		"period":         agg.Period,
		"granularity":    agg.Granularity,
		"counters":       agg.Counters,
	}
	id := installID()
	payload := base
	if id != "" {
		payload = make(map[string]any, len(base)+1)
		for k, v := range base {
			payload[k] = v
		}
		payload["install_id"] = id
	}

	status, err := postCounters(url, payload)
	if err != nil {
		return err
	}
	if status/100 == 2 {
		return nil
	}
	if status == http.StatusBadRequest && id != "" {
		status, err = postCounters(url, base)
		if err != nil {
			return err
		}
		if status/100 == 2 {
			return nil
		}
	}
	return errBadStatus(status)
}

func postCounters(url string, payload map[string]any) (int, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), uploadTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode, nil
}

type errBadStatus int

func (e errBadStatus) Error() string { return "collector returned non-2xx" }

func EffectiveEndpoint() string { return resolveEndpoint() }

func CurrentPeriodFile() string { return periodFilePath(currentPeriod()) }

func PreviewCurrentPeriod() (*PeriodAggregate, error) { return loadPeriod(currentPeriod()) }
