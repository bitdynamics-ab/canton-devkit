package docker

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

type Verdict string

const (
	VerdictReady     Verdict = "ready"
	VerdictWaiting   Verdict = "waiting"
	VerdictCompleted Verdict = "completed"
	VerdictFailed    Verdict = "failed"
)

func ClassifyContainer(state, health string, exitCode int, oneShot bool) Verdict {
	switch state {
	case "running":
		switch health {
		case "healthy", "":
			return VerdictReady
		default:
			return VerdictWaiting
		}
	case "exited":
		if oneShot && exitCode == 0 {
			return VerdictCompleted
		}
		return VerdictFailed
	case "dead", "removing", "paused":
		return VerdictFailed
	default:
		return VerdictWaiting
	}
}

func (v Verdict) Healthy() bool { return v == VerdictReady || v == VerdictCompleted }

const psRowFormat = "{{.Name}}\t{{.State}}\t{{.Health}}\t{{.Service}}\t{{.ExitCode}}"

type psRow struct {
	Name     string
	State    string
	Health   string
	Service  string
	ExitCode int
}

func parsePsRow(line string) (psRow, bool) {
	parts := strings.Split(strings.TrimRight(line, "\r"), "\t")
	if len(parts) < 3 {
		return psRow{}, false
	}
	row := psRow{Name: parts[0], State: parts[1], Health: strings.TrimSpace(parts[2])}
	if len(parts) > 3 {
		row.Service = strings.TrimSpace(parts[3])
	}
	if len(parts) > 4 {
		row.ExitCode, _ = strconv.Atoi(strings.TrimSpace(parts[4]))
	}
	return row, true
}

type OneShotFailure struct {
	Service  string
	ExitCode int
}

func (e *OneShotFailure) Error() string {
	return fmt.Sprintf("one-shot service %q exited with code %d", e.Service, e.ExitCode)
}

type composeConfig struct {
	Services map[string]struct {
		DependsOn map[string]struct {
			Condition string `json:"condition"`
		} `json:"depends_on"`
	} `json:"services"`
}

func oneShotServicesFromConfig(raw []byte) ([]string, error) {
	var cfg composeConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("parse docker compose config: %w", err)
	}
	seen := map[string]bool{}
	for _, svc := range cfg.Services {
		for dep, d := range svc.DependsOn {
			if d.Condition == "service_completed_successfully" {
				seen[dep] = true
			}
		}
	}
	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	sort.Strings(out)
	return out, nil
}
