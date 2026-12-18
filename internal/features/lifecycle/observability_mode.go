package lifecycle

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type ObservabilityMode string

const (
	ObservabilityModeAuto        ObservabilityMode = "auto"
	ObservabilityModeShared      ObservabilityMode = "shared"
	ObservabilityModePerInstance ObservabilityMode = "per-instance"
)

func ObservabilityModes() []string {
	return []string{
		string(ObservabilityModeAuto),
		string(ObservabilityModeShared),
		string(ObservabilityModePerInstance),
	}
}

func normalizeObservabilityMode(m ObservabilityMode) ObservabilityMode {
	if m == "" {
		return ObservabilityModeAuto
	}
	return m
}

func ValidateObservabilityMode(m ObservabilityMode) error {
	switch normalizeObservabilityMode(m) {
	case ObservabilityModeAuto, ObservabilityModeShared, ObservabilityModePerInstance:
		return nil
	default:
		return fmt.Errorf("invalid observability mode %q (want one of: %s)",
			m, strings.Join(ObservabilityModes(), ", "))
	}
}

func usePerInstanceOverlay(mode ObservabilityMode, sharedReachable bool) bool {
	switch normalizeObservabilityMode(mode) {
	case ObservabilityModePerInstance:
		return true
	case ObservabilityModeShared:
		return false
	default:
		return !sharedReachable
	}
}

const (
	sharedHealthTimeout      = 12 * time.Second
	sharedHealthPollInterval = time.Second
)

func sharedStackReachable(ctx context.Context, logw io.Writer) bool {
	if _, err := EnsureSharedStack(ctx, logw); err != nil {
		return false
	}
	host, port, err := SharedPrometheusEndpoint(ctx)
	if err != nil {
		return false
	}
	return sharedPrometheusHealthy(ctx, fmt.Sprintf("http://%s:%d/-/healthy", host, port))
}

func sharedPrometheusHealthy(ctx context.Context, url string) bool {
	probeCtx, cancel := context.WithTimeout(ctx, sharedHealthTimeout)
	defer cancel()
	for {
		if httpOK(probeCtx, url) {
			return true
		}
		select {
		case <-probeCtx.Done():
			return false
		case <-time.After(sharedHealthPollInterval):
		}
	}
}

func httpOK(ctx context.Context, url string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode == http.StatusOK
}
