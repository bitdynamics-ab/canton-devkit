package lifecycle

import (
	"fmt"
	"net"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/uiports"
)

func AllocateUIPorts(envVars []string) (map[string]int, error) {
	out := make(map[string]int, len(envVars))
	for _, ev := range envVars {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, fmt.Errorf("allocate port for %s: %w", ev, err)
		}
		addr := ln.Addr().String()
		_ = ln.Close()
		var port int
		if i := strings.LastIndexByte(addr, ':'); i >= 0 {
			if _, err := fmt.Sscanf(addr[i+1:], "%d", &port); err != nil {
				return nil, fmt.Errorf("parse allocated port %q: %w", addr, err)
			}
		}
		out[ev] = port
	}
	return out, nil
}

var UIPortEnvVarToStateKey = map[string]string{
	"APP_USER_UI_PORT":     "app_user_ui",
	"APP_PROVIDER_UI_PORT": "app_provider_ui",
	"SV_UI_PORT":           "sv_ui",
	"SWAGGER_UI_PORT":      "swagger_ui",
	"DB_PORT":              "postgres",
	"PROMETHEUS_HOST_PORT": "prometheus_ui",
	"GRAFANA_HOST_PORT":    "grafana_ui",
}

var ErrPortBusy = fmt.Errorf("previously allocated host port is busy")

func ReuseOrAllocateUIPorts(envVars []string, prior map[string]int) (map[string]int, error) {
	out := make(map[string]int, len(envVars))
	for _, ev := range envVars {
		key, ok := UIPortEnvVarToStateKey[ev]
		if !ok {
			p, err := allocateOneEphemeral()
			if err != nil {
				return nil, fmt.Errorf("allocate port for %s: %w", ev, err)
			}
			out[ev] = p
			continue
		}
		if prev, present := prior[key]; present && prev > 0 {
			if portIsFree(prev) {
				out[ev] = prev
				continue
			}
			return nil, fmt.Errorf("%w: %s previously bound %d", ErrPortBusy, ev, prev)
		}
		p, err := allocateOneEphemeral()
		if err != nil {
			return nil, fmt.Errorf("allocate port for %s: %w", ev, err)
		}
		out[ev] = p
	}
	return out, nil
}

type PortBaseConflict struct{ Busy []string }

func (e *PortBaseConflict) Error() string {
	return fmt.Sprintf("explicit ports already in use: %s", strings.Join(e.Busy, ", "))
}

func DeriveUIPorts(envVars []string, base int) (map[string]int, error) {
	if base < uiports.MinBase || base+len(envVars) > 65535 {
		return nil, fmt.Errorf("port base %d out of range: must be %d..%d to fit %d consecutive ports",
			base, uiports.MinBase, 65535-len(envVars), len(envVars))
	}
	out := make(map[string]int, len(envVars))
	var busy []string
	for i, ev := range envVars {
		p := base + i
		out[ev] = p
		if !portIsFree(p) {
			busy = append(busy, fmt.Sprintf("%s=%d", ev, p))
		}
	}
	if len(busy) > 0 {
		return nil, &PortBaseConflict{Busy: busy}
	}
	return out, nil
}

func portIsFree(port int) bool {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
}

func allocateOneEphemeral() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	var port int
	if i := strings.LastIndexByte(addr, ':'); i >= 0 {
		if _, err := fmt.Sscanf(addr[i+1:], "%d", &port); err != nil {
			return 0, fmt.Errorf("parse allocated port %q: %w", addr, err)
		}
	}
	return port, nil
}

func ObservabilityPortEnvVars() []string {
	return []string{
		"PROMETHEUS_HOST_PORT",
		"GRAFANA_HOST_PORT",
	}
}
