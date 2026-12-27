package doctor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/docker"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/preflight"
)

func installFakeDoctorProber(t *testing.T, fn func(ctx context.Context, opts docker.Options) *docker.Report) {
	t.Helper()
	prev := doctorCollectFn
	doctorCollectFn = func(ctx context.Context, _ Deps, _ doctorOptions) (types.PreflightReport, error) {
		return preflight.FromDocker(fn(ctx, docker.Options{})), nil
	}
	t.Cleanup(func() { doctorCollectFn = prev })
}

func TestDoctor_AllPassExitsZero(t *testing.T) {
	installFakeDoctorProber(t, func(context.Context, docker.Options) *docker.Report {
		return &docker.Report{Results: []docker.CheckResult{
			{Name: "Docker CLI", Status: docker.StatusOK, Detail: "v25.0.5"},
			{Name: "Docker Compose v2", Status: docker.StatusOK, Detail: "v2.30.1"},
			{Name: "Memory available", Status: docker.StatusOK, Detail: "24 GiB"},
		}}
	})

	cmd := Command(Deps{})
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}

	body := out.String()
	for _, want := range []string{"SYSTEM", "RESOURCES", "All checks passed", "Docker CLI", "v25.0.5"} {
		if !strings.Contains(body, want) {
			t.Errorf("output missing %q\nfull:\n%s", want, body)
		}
	}
}

func TestDoctor_AnyFailExitsPreflightCode(t *testing.T) {
	installFakeDoctorProber(t, func(context.Context, docker.Options) *docker.Report {
		return &docker.Report{Results: []docker.CheckResult{
			{Name: "Docker CLI", Status: docker.StatusOK},
			{Name: "Port 65535 free", Status: docker.StatusFail, Detail: "pid 88341",
				Remediation: "Stop the conflicting process\nkill 88341"},
		}}
	})

	cmd := Command(Deps{})
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	cmd.SetArgs([]string{})

	err := cmd.Execute()
	if err == nil {
		t.Fatal("expected non-nil error for FAIL result")
	}
	var ece exitcode.ExitCodeError
	if !errors.As(err, &ece) {
		t.Fatalf("expected ExitCodeError, got %T: %v", err, err)
	}
	if int(ece) != exitcode.ExitPreflightFail {
		t.Errorf("exit code = %d, want ExitPreflightFail (%d)", int(ece), exitcode.ExitPreflightFail)
	}

	if !strings.Contains(out.String(), "Stop the conflicting process") {
		t.Errorf("expected remediation in output, got %q", out.String())
	}
}

func TestDoctor_JSONShape(t *testing.T) {
	installFakeDoctorProber(t, func(context.Context, docker.Options) *docker.Report {
		return &docker.Report{Results: []docker.CheckResult{
			{Name: "Docker CLI", Status: docker.StatusOK, Detail: "v25.0.5"},
			{Name: "Memory available", Status: docker.StatusWarn, Detail: "6 GiB",
				Remediation: "Increase Docker Desktop memory to ≥ 8 GiB"},
		}}
	})

	cmd := Command(Deps{})
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	cmd.SetArgs([]string{"--format=json"})
	_ = cmd.Execute()

	var got types.PreflightReport
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v\nbody=%s", err, out.String())
	}
	if got.SchemaVersion != types.SchemaVersion {
		t.Errorf("SchemaVersion = %d, want %d", got.SchemaVersion, types.SchemaVersion)
	}
	if !got.OK {
		t.Error("OK = false, but no FAIL was present in the fake report")
	}

	var memCheck *types.PreflightCheck
	for i, sec := range got.Sections {
		for j, c := range sec.Checks {
			if c.Label == "Memory available" {
				memCheck = &got.Sections[i].Checks[j]
			}
		}
	}
	if memCheck == nil {
		t.Fatalf("Memory check not found in %+v", got)
	}
	if memCheck.Result != "warn" {
		t.Errorf("Memory.Result = %q, want warn", memCheck.Result)
	}
	if len(memCheck.Remediation) == 0 || !strings.Contains(memCheck.Remediation[0], "Increase Docker") {
		t.Errorf("remediation not propagated: %+v", memCheck.Remediation)
	}
}

func TestDoctor_PassesVersionToCollector(t *testing.T) {
	prev := doctorCollectFn
	var got doctorOptions
	doctorCollectFn = func(_ context.Context, _ Deps, opts doctorOptions) (types.PreflightReport, error) {
		got = opts
		return preflight.FromDocker(&docker.Report{Results: []docker.CheckResult{
			{Name: "Docker CLI", Status: docker.StatusOK},
		}}), nil
	}
	t.Cleanup(func() { doctorCollectFn = prev })

	cmd := Command(Deps{})
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	cmd.SetArgs([]string{"--format=json", "--version=0.6.4"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}

	if got.Version != "0.6.4" {
		t.Errorf("Version = %q, want 0.6.4", got.Version)
	}
}

func TestDoctor_CategoriserUpstreamNames(t *testing.T) {
	installFakeDoctorProber(t, func(context.Context, docker.Options) *docker.Report {
		return &docker.Report{Results: []docker.CheckResult{
			{Name: "Docker CLI", Status: docker.StatusOK},
			{Name: "Docker daemon", Status: docker.StatusOK},
			{Name: "Docker Compose v2", Status: docker.StatusOK},
			{Name: "Docker memory", Status: docker.StatusOK},
			{Name: "Disk space", Status: docker.StatusOK},
			{Name: "Host prerequisites (linux)", Status: docker.StatusOK},
		}}
	})

	cmd := Command(Deps{})
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"--format=json"})
	_ = cmd.Execute()

	var rep types.PreflightReport
	_ = json.Unmarshal(out.Bytes(), &rep)
	bucket := map[string]string{}
	for _, sec := range rep.Sections {
		for _, c := range sec.Checks {
			bucket[string(c.Label)] = sec.Title
		}
	}
	expect := map[string]string{
		"Docker CLI":                 "System",
		"Docker daemon":              "System",
		"Docker Compose v2":          "System",
		"Docker memory":              "Resources",
		"Disk space":                 "Resources",
		"Host prerequisites (linux)": "System",
	}
	for label, wantSec := range expect {
		if bucket[label] != wantSec {
			t.Errorf("real upstream check %q in section %q, want %q",
				label, bucket[label], wantSec)
		}
	}
}

func TestDoctor_CategoriserBuckets(t *testing.T) {
	installFakeDoctorProber(t, func(context.Context, docker.Options) *docker.Report {
		return &docker.Report{Results: []docker.CheckResult{
			{Name: "Docker daemon reachable", Status: docker.StatusOK},
			{Name: "Disk available", Status: docker.StatusOK},
			{Name: "Port 65535 free", Status: docker.StatusOK},
			{Name: "Some new thing", Status: docker.StatusOK},
		}}
	})

	cmd := Command(Deps{})
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"--format=json"})
	_ = cmd.Execute()

	var rep types.PreflightReport
	_ = json.Unmarshal(out.Bytes(), &rep)

	bucket := map[string]string{}
	for _, sec := range rep.Sections {
		for _, c := range sec.Checks {
			bucket[string(c.Label)] = sec.Title
		}
	}
	cases := map[string]string{
		"Docker daemon reachable": "System",
		"Disk available":          "Resources",
		"Port 65535 free":         "Network",
		"Some new thing":          "Other",
	}
	for label, wantSec := range cases {
		if bucket[label] != wantSec {
			t.Errorf("check %q in section %q, want %q", label, bucket[label], wantSec)
		}
	}
}

func TestResultToken(t *testing.T) {
	installFakeDoctorProber(t, func(context.Context, docker.Options) *docker.Report {
		return &docker.Report{Results: []docker.CheckResult{
			{Name: "Docker CLI", Status: docker.StatusOK},
			{Name: "Docker memory", Status: docker.StatusWarn},
			{Name: "Port 65535 free", Status: docker.StatusFail},
			{Name: "Some future check", Status: docker.StatusSkipped},
		}}
	})

	cmd := Command(Deps{})
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	cmd.SetArgs([]string{"--format=json"})
	_ = cmd.Execute()

	var rep types.PreflightReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal: %v\nbody=%s", err, out.String())
	}
	got := map[string]string{}
	for _, sec := range rep.Sections {
		for _, c := range sec.Checks {
			got[string(c.Label)] = c.Result
		}
	}
	want := map[string]string{
		"Docker CLI":        "pass",
		"Docker memory":     "warn",
		"Port 65535 free":   "fail",
		"Some future check": "skip",
	}
	for label, wantResult := range want {
		if got[label] != wantResult {
			t.Errorf("result for %q = %q, want %q", label, got[label], wantResult)
		}
	}
}

const syntheticTestPort = 65535

func TestDoctor_JSONErrorIsSurfacedOnStderr(t *testing.T) {
	installFakeDoctorProber(t, func(context.Context, docker.Options) *docker.Report {
		return &docker.Report{Results: []docker.CheckResult{
			{Name: "Docker daemon reachable", Status: docker.StatusOK},
		}}
	})

	cmd := Command(Deps{})
	var errBuf bytes.Buffer
	cmd.SetOut(&failingWriter{})
	cmd.SetErr(&errBuf)
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	cmd.SetArgs([]string{"--format=json"})
	err := cmd.Execute()
	if err == nil {
		t.Fatal("expected error when stdout Write fails")
	}

	if errBuf.Len() == 0 {
		t.Errorf("stderr empty — JSON encode error was swallowed")
	}
	if !strings.Contains(errBuf.String(), "write JSON output") {
		t.Errorf("stderr should mention 'write JSON output', got %q", errBuf.String())
	}
}

func TestDoctor_InvalidFormatExitsUserError(t *testing.T) {
	called := false
	installFakeDoctorProber(t, func(context.Context, docker.Options) *docker.Report {
		called = true
		return &docker.Report{Results: []docker.CheckResult{
			{Name: "Docker daemon reachable", Status: docker.StatusOK},
		}}
	})

	cmd := Command(Deps{})
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	cmd.SetArgs([]string{"--format=xml"})
	err := cmd.Execute()
	if err == nil {
		t.Fatal("expected error for invalid format")
	}
	var ece exitcode.ExitCodeError
	if !errors.As(err, &ece) {
		t.Fatalf("expected ExitCodeError, got %T: %v", err, err)
	}
	if int(ece) != exitcode.ExitUserError {
		t.Errorf("exit code = %d, want ExitUserError (%d)", int(ece), exitcode.ExitUserError)
	}
	if !strings.Contains(errBuf.String(), "--format must be table or json") {
		t.Errorf("stderr should explain allowed formats, got %q", errBuf.String())
	}
	if out.Len() != 0 {
		t.Errorf("stdout = %q, want empty", out.String())
	}
	if called {
		t.Error("prober was called for invalid --format; want fail-fast validation")
	}
}

func TestDoctor_TableRendersAsAlignedColumns(t *testing.T) {
	installFakeDoctorProber(t, func(context.Context, docker.Options) *docker.Report {
		return &docker.Report{Results: []docker.CheckResult{
			{Name: "Docker daemon reachable", Status: docker.StatusOK, Detail: "v25.0.5"},
			{Name: "Compose v2 plugin", Status: docker.StatusOK, Detail: "v2.27.1"},
		}}
	})
	cmd := Command(Deps{})
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	cmd.SetArgs([]string{})
	_ = cmd.Execute()

	body := out.String()

	stripANSI := func(s string) string {
		var b strings.Builder
		inEsc := false
		for _, r := range s {
			if r == 0x1b {
				inEsc = true
				continue
			}
			if inEsc {
				if r == 'm' {
					inEsc = false
				}
				continue
			}
			b.WriteRune(r)
		}
		return b.String()
	}
	plain := stripANSI(body)
	off := func(line, marker string) int {
		i := strings.Index(line, marker)
		if i < 0 {
			return -1
		}
		return len([]rune(line[:i]))
	}
	var line25, line27 string
	for _, l := range strings.Split(plain, "\n") {
		if strings.Contains(l, "v25.0.5") {
			line25 = l
		}
		if strings.Contains(l, "v2.27.1") {
			line27 = l
		}
	}
	if line25 == "" || line27 == "" {
		t.Fatalf("expected both detail lines in output, got:\n%s", plain)
	}
	if off(line25, "v25.0.5") != off(line27, "v2.27.1") {
		t.Errorf("detail columns misaligned — table flattening regressed:\n  v25 at %d in %q\n  v27 at %d in %q",
			off(line25, "v25.0.5"), line25, off(line27, "v2.27.1"), line27)
	}
}

type failingWriter struct{}

func (failingWriter) Write(p []byte) (int, error) {
	return 0, errors.New("simulated stdout failure")
}

var _ = syntheticTestPort

func TestDoctor_RemediationStepsRenderOnSeparateRows(t *testing.T) {
	installFakeDoctorProber(t, func(context.Context, docker.Options) *docker.Report {
		return &docker.Report{Results: []docker.CheckResult{
			{Name: "Port 65535 free", Status: docker.StatusFail, Detail: "pid 88341",
				Remediation: "Stop the conflicting process\nRetry localnet up\nRun localnet doctor again"},
		}}
	})

	cmd := Command(Deps{})
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	cmd.SetArgs([]string{})
	_ = cmd.Execute()

	body := out.String()

	for _, want := range []string{"1.", "2.", "3."} {
		if !strings.Contains(body, want) {
			t.Errorf("expected numbered prefix %q in remediation output, got:\n%s", want, body)
		}
	}

	for _, want := range []string{
		"Stop the conflicting process",
		"Retry localnet up",
		"Run localnet doctor again",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("remediation step %q missing from output:\n%s", want, body)
		}
	}

	bad := "Stop the conflicting process · Retry localnet up"
	if strings.Contains(body, bad) {
		t.Errorf("remediation steps flattened with ' · ' separator:\n%s", body)
	}
}
