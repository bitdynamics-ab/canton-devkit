package lifecycle

import (
	"fmt"
	"net"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig/render"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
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

func uiPortEnvVars(prometheus, grafana bool) []string {
	out := uiports.EnvVars()
	if prometheus {
		out = append(out, "PROMETHEUS_HOST_PORT")
	}
	if grafana {
		out = append(out, "GRAFANA_HOST_PORT")
	}
	return out
}

type fixedPort struct {
	name string
	port int
}

func validatorHostPorts(ps []registry.Participant) []fixedPort {
	var out []fixedPort
	for _, p := range ps {
		for _, api := range []string{registry.PortLedger, registry.PortAdmin, registry.PortValidatorAdmin, registry.PortJSON} {
			if port := p.HostPorts[api]; port > 0 {
				out = append(out, fixedPort{p.Name + " " + api, port})
			}
		}
	}
	return out
}

func (o *UpOptions) fixedPorts(run *configRun) (wanted []fixedPort, setting string) {
	base, setting := o.PortBase, "--port-base"
	if run != nil {
		base, setting = run.plan.BasePort, "basePort"
	}
	if base == 0 {
		return nil, setting
	}
	for i, ev := range uiPortEnvVars(ExpandObservabilityProfiles(o.Profiles)) {
		wanted = append(wanted, fixedPort{ev, base + i})
	}
	if run != nil {
		wanted = append(wanted, validatorHostPorts(render.Participants(run.plan))...)
	}
	return wanted, setting
}

func keptPorts(s *registry.State) map[int]bool {
	out := map[int]bool{}
	if s == nil {
		return out
	}
	for _, key := range UIPortEnvVarToStateKey {
		if port := s.Ports[key]; port > 0 {
			out[port] = true
		}
	}
	if s.Topology != nil {
		for _, f := range validatorHostPorts(s.Topology.Participants) {
			out[f.port] = true
		}
	}
	return out
}

func portOwners(except string) map[int]string {
	out := map[int]string{}
	idx, err := registry.ReadIndex()
	if err != nil {
		return out
	}
	for _, e := range idx.Entries {
		if e.Name == except {
			continue
		}
		if s, err := registry.Read(e.Name); err == nil {
			for port := range keptPorts(s) {
				out[port] = e.Name
			}
		}
	}
	return out
}

func (o *UpOptions) refuseClaimedPorts(prog progress.Progress, run *configRun, prior *registry.State) int {
	wanted, setting := o.fixedPorts(run)
	if len(wanted) == 0 || prior != nil && prior.RecreateContainers {
		return exitcode.ExitSuccess
	}
	own, owners, owner := keptPorts(prior), portOwners(o.Name), ""
	var claimed []string
	for _, f := range wanted {
		by := owners[f.port]
		if by == "" || own[f.port] || owner != "" && by != owner {
			continue
		}
		owner = by
		claimed = append(claimed, fmt.Sprintf("%s=%d", f.name, f.port))
	}
	if owner == "" {
		return exitcode.ExitSuccess
	}
	prog.StartStep(progress.StepPreflight, "")
	prog.FailStep(progress.StepPreflight, "The ports of this LocalNet are taken", progress.WithCode(fmt.Errorf(
		"%s belong to instance %s, which keeps them while it is stopped; pick a different %s, or remove %s, and re-run `%s`",
		strings.Join(claimed, ", "), owner, setting, owner, o.command()), ErrCodePortsInUse))
	return exitcode.ExitPreflightFail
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
