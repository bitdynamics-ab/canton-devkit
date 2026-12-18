package telemetry

import (
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
)

var channel = "dev"

func SetChannel(c string) {
	if c != "" {
		channel = c
	}
}

func Channel() string {
	switch channel {
	case "stable", "nightly":
		return channel
	default:
		return "dev"
	}
}

func RecordContext() {
	Inc("dpm/channel", Channel())
	Inc("dpm/os", normOS(runtime.GOOS))
	Inc("dpm/arch", normArch(runtime.GOARCH))
	Inc("dpm/ci", boolStr(detectCI()))
	Inc("dpm/llm_agent", detectAgent())
}

func normOS(goos string) string {
	switch goos {
	case "linux", "darwin", "windows":
		return goos
	default:
		return ""
	}
}

func normArch(goarch string) string {
	switch goarch {
	case "amd64", "arm64":
		return goarch
	default:
		return ""
	}
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func detectCI() bool {
	v := os.Getenv("CI")
	return v != "" && v != "0" && v != "false"
}

func detectAgent() string {
	switch {
	case os.Getenv("CLAUDECODE") != "" || os.Getenv("CLAUDE_CODE") != "":
		return "claude"
	case os.Getenv("CURSOR_TRACE_ID") != "" || os.Getenv("CURSOR") != "":
		return "cursor"
	case os.Getenv("GITHUB_COPILOT") != "" || os.Getenv("COPILOT_AGENT") != "":
		return "copilot"
	case os.Getenv("GEMINI_CLI") != "" || os.Getenv("GEMINI_AGENT") != "":
		return "gemini"
	default:
		return "none"
	}
}

func ComposeBucket(version string) string {
	v := strings.TrimPrefix(strings.TrimSpace(version), "v")
	maj, min, ok := majorMinor(v)
	if !ok || maj < 2 {
		return ""
	}
	switch {
	case maj > 2:
		return "v2.28+"
	case min < 20:
		return "v2.20-"
	case min < 28:
		return "v2.20-v2.27"
	default:
		return "v2.28+"
	}
}

func majorMinor(v string) (int, int, bool) {
	parts := strings.SplitN(v, ".", 3)
	if len(parts) < 2 {
		return 0, 0, false
	}
	maj, e1 := strconv.Atoi(parts[0])
	min, e2 := strconv.Atoi(parts[1])
	if e1 != nil || e2 != nil {
		return 0, 0, false
	}
	return maj, min, true
}

func NormEngine(e string) string {
	switch e {
	case "docker", "colima", "orbstack", "podman", "other":
		return e
	case "":
		return ""
	default:
		return "other"
	}
}

func Slug(label string) string {
	var b strings.Builder
	prevHyphen := false
	for _, r := range strings.ToLower(label) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			prevHyphen = false
		default:
			if !prevHyphen && b.Len() > 0 {
				b.WriteByte('-')
				prevHyphen = true
			}
		}
	}
	return strings.Trim(b.String(), "-")
}

func debugDump(period string, counters map[string]map[string]int) {
	b, _ := json.MarshalIndent(map[string]any{
		"schema_version": SchemaVersion,
		"period":         period,
		"granularity":    string(aggregationPeriod),
		"counters":       counters,
	}, "", "  ")
	_, _ = fmt.Fprintf(os.Stderr, "[telemetry debug] would send:\n%s\n", b)
}
