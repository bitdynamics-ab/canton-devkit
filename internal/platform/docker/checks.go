package docker

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
)

func checkDockerCLI() CheckResult {
	if _, err := exec.LookPath("docker"); err != nil {
		return CheckResult{
			Name:        "Docker CLI",
			Status:      StatusFail,
			Detail:      "`docker` not found in PATH",
			Remediation: remediationDockerInstall(),
		}
	}
	return CheckResult{Name: "Docker CLI", Status: StatusOK}
}

func CheckDaemon(ctx context.Context) (CheckResult, string) {
	if cli := checkDockerCLI(); cli.Status == StatusFail {
		return cli, ""
	}
	return checkDockerDaemon(ctx)
}

func checkDockerDaemon(ctx context.Context) (CheckResult, string) {
	ctx, cancel := context.WithTimeout(ctx, preflightCheckTimeout)
	defer cancel()

	out, err := exec.CommandContext(ctx, "docker", "version", "--format", "{{.Server.Version}}").CombinedOutput()
	if err != nil {
		combined := strings.ToLower(string(out))
		remediation := remediationDaemonNotRunning()
		if strings.Contains(combined, "permission denied") {
			remediation = remediationDockerPermissions()
		}
		return CheckResult{
			Name:        "Docker daemon",
			Status:      StatusFail,
			Detail:      firstLine(string(out)),
			Remediation: remediation,
		}, ""
	}
	version := strings.TrimSpace(string(out))
	if version == "" {
		return CheckResult{
			Name:        "Docker daemon",
			Status:      StatusFail,
			Detail:      "daemon returned empty version",
			Remediation: remediationDaemonNotRunning(),
		}, ""
	}
	return CheckResult{
		Name:   "Docker daemon",
		Status: StatusOK,
		Detail: "v" + version,
	}, version
}

func checkComposeV2(ctx context.Context) (CheckResult, string) {
	ctx, cancel := context.WithTimeout(ctx, preflightCheckTimeout)
	defer cancel()

	out, err := exec.CommandContext(ctx, "docker", "compose", "version", "--short").CombinedOutput()
	if err != nil {
		return CheckResult{
			Name:        "Docker Compose v2",
			Status:      StatusFail,
			Detail:      firstLine(string(out)),
			Remediation: remediationComposeMissing(),
		}, ""
	}
	version := strings.TrimSpace(string(out))
	return composeVersionResult(version), version
}

var minComposeVersion = composeVersion{2, 24, 4}

type composeVersion struct{ major, minor, patch int }

func (v composeVersion) less(o composeVersion) bool {
	if v.major != o.major {
		return v.major < o.major
	}
	if v.minor != o.minor {
		return v.minor < o.minor
	}
	return v.patch < o.patch
}

func (v composeVersion) String() string {
	return fmt.Sprintf("v%d.%d.%d", v.major, v.minor, v.patch)
}

func composeVersionResult(version string) CheckResult {
	v, err := parseComposeVersion(version)
	if err != nil || v.major < 2 {
		return CheckResult{
			Name:        "Docker Compose v2",
			Status:      StatusFail,
			Detail:      "found version " + version,
			Remediation: remediationComposeMissing(),
		}
	}
	if v.less(minComposeVersion) {
		return CheckResult{
			Name:        "Docker Compose v2",
			Status:      StatusFail,
			Detail:      fmt.Sprintf("found %s; %s or later is required for the !override tag in DevKit's overlays", v, minComposeVersion),
			Remediation: remediationComposeOutdated(minComposeVersion.String()),
		}
	}
	return CheckResult{
		Name:   "Docker Compose v2",
		Status: StatusOK,
		Detail: "v" + strings.TrimPrefix(version, "v"),
	}
}

func parseComposeVersion(version string) (composeVersion, error) {
	v := strings.TrimPrefix(strings.TrimSpace(version), "v")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	parts := strings.Split(v, ".")
	if len(parts) > 3 {
		return composeVersion{}, fmt.Errorf("unrecognised compose version %q", version)
	}
	var nums [3]int
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return composeVersion{}, fmt.Errorf("unrecognised compose version %q", version)
		}
		nums[i] = n
	}
	return composeVersion{nums[0], nums[1], nums[2]}, nil
}

// memoryTolerance is the margin we allow below the stated minimum
// before failing the check. Docker Desktop's Linux VM kernel reserves
// a small amount of the configured memory, so MemTotal is always
// slightly less than what the user set. 100 MB matches Docker
// Desktop's smallest slider increment (0.1 GB) — a user who sets
// exactly the required amount should never be failed by overhead
// alone.
const memoryTolerance uint64 = 100_000_000

// checkDockerMemory verifies the Docker daemon has enough memory.
// This check exists primarily for macOS (and Windows), where Docker
// Desktop runs containers inside a Linux VM with a user-configured
// memory cap. On native Linux the daemon sees all host RAM and this
// check is rarely the bottleneck. Thresholds use decimal GB to match
// the unit Docker Desktop's Preferences → Resources → Memory uses.
func checkDockerMemory(ctx context.Context, minBytes, recommendedBytes uint64) CheckResult {
	if minBytes == 0 {
		return CheckResult{Name: "Docker memory", Status: StatusSkipped, Detail: "no minimum set"}
	}
	ctx, cancel := context.WithTimeout(ctx, preflightCheckTimeout)
	defer cancel()

	out, err := exec.CommandContext(ctx, "docker", "info", "--format", "{{.MemTotal}}").Output()
	if err != nil {
		return CheckResult{
			Name:        "Docker memory",
			Status:      StatusWarn,
			Detail:      "could not query daemon memory",
			Remediation: remediationMemoryUnknown(),
		}
	}
	raw := strings.TrimSpace(string(out))
	mem, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || mem == 0 {
		return CheckResult{
			Name:        "Docker memory",
			Status:      StatusWarn,
			Detail:      "unparseable MemTotal: " + raw,
			Remediation: remediationMemoryUnknown(),
		}
	}
	if mem+memoryTolerance < minBytes {
		return CheckResult{
			Name:        "Docker memory",
			Status:      StatusFail,
			Detail:      fmt.Sprintf("%s available, %s required", humanBytes(mem), humanBytes(minBytes)),
			Remediation: remediationMemoryLow(),
		}
	}
	if recommendedBytes > minBytes && mem+memoryTolerance < recommendedBytes {
		return CheckResult{
			Name:        "Docker memory",
			Status:      StatusWarn,
			Detail:      fmt.Sprintf("%s available, %s recommended for this version", humanBytes(mem), humanBytes(recommendedBytes)),
			Remediation: remediationMemoryLow(),
		}
	}
	return CheckResult{
		Name:   "Docker memory",
		Status: StatusOK,
		Detail: humanBytes(mem) + " available",
	}
}

func checkDiskSpace(path string, minBytes uint64) CheckResult {
	avail, err := availableDiskBytes(path)
	if err != nil {
		return CheckResult{
			Name:        "Disk space",
			Status:      StatusWarn,
			Detail:      "could not stat " + path + ": " + err.Error(),
			Remediation: remediationDiskUnknown(),
		}
	}
	if avail < minBytes {
		return CheckResult{
			Name:        "Disk space",
			Status:      StatusFail,
			Detail:      fmt.Sprintf("%s free at %s, %s recommended", humanBytes(avail), path, humanBytes(minBytes)),
			Remediation: remediationDiskLow(),
		}
	}
	return CheckResult{
		Name:   "Disk space",
		Status: StatusOK,
		Detail: humanBytes(avail) + " free at " + path,
	}
}

func checkHostPrereqs() CheckResult {
	name := "Host prerequisites (" + runtime.GOOS + ")"
	switch runtime.GOOS {
	case "linux":
		return CheckResult{Name: name, Status: StatusOK, Detail: "ensure user is in `docker` group if daemon access fails"}
	case "darwin", "windows":
		return CheckResult{Name: name, Status: StatusOK, Detail: "Docker Desktop must be running"}
	default:
		return CheckResult{Name: name, Status: StatusWarn, Detail: "unsupported OS"}
	}
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// humanBytes formats a byte count as a human-readable string using
// decimal SI units (1 GB = 10^9 bytes). We use decimal rather than
// binary units because the primary audience is macOS users running
// Docker Desktop, which is the only platform where memory limits
// must be configured explicitly — and its UI displays memory in
// decimal GB.
func humanBytes(n uint64) string {
	const (
		KB = 1_000
		MB = 1_000 * KB
		GB = 1_000 * MB
	)
	switch {
	case n >= GB:
		return fmt.Sprintf("%.2f GB", float64(n)/float64(GB))
	case n >= MB:
		return fmt.Sprintf("%.0f MB", float64(n)/float64(MB))
	case n >= KB:
		return fmt.Sprintf("%.0f KB", float64(n)/float64(KB))
	}
	return fmt.Sprintf("%d B", n)
}
