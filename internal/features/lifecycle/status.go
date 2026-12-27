package lifecycle

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/invocation"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/docker"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/term"
)

type StatusOptions struct {
	Name   string
	Format string
	NoLive bool
}

type runtimeView struct {
	status      registry.Status
	live        string
	services    []types.ServiceStatus
	cantonPorts map[int]int
}

var statusProberFn = defaultStatusProber

func probeRuntime(ctx context.Context, s *registry.State) (runtimeView, error) {
	ctx, cancel := context.WithTimeout(ctx, reconcilePerInstanceTimeout)
	defer cancel()
	view, err := statusProberFn(ctx, s)
	if err != nil {
		return runtimeView{status: s.Status, live: "?"}, err
	}
	return view, nil
}

func inspectRuntime(ctx context.Context, s *registry.State) (runtimeView, error) {
	view, err := probeRuntime(ctx, s)
	if err != nil {
		return view, err
	}
	release, lockErr := registry.Lock(s.Name)
	if lockErr == nil {
		release()
	}
	if lockErr != nil || s.Status == registry.StatusCreating || s.Status == registry.StatusStopping || jobs.Active(s.Name) {
		view.status = s.Status
	}
	return view, nil
}

func LiveState(ctx context.Context, name string) (*registry.State, error) {
	s, err := registry.Read(name)
	if err != nil {
		return nil, err
	}
	if s.Status == registry.StatusCreating || s.Status == registry.StatusStopping {
		return nil, fmt.Errorf("instance %q is %s", name, s.Status)
	}
	view, err := probeRuntime(ctx, s)
	if err != nil {
		return nil, fmt.Errorf("inspect instance %q: %w", name, err)
	}
	s.Status = view.status
	if s.Ports == nil {
		s.Ports = map[string]int{}
	}
	for key, internal := range cantonParticipantPorts(participants.List(s)) {
		if port := view.cantonPorts[internal]; port > 0 {
			s.Ports[key] = port
		} else {
			delete(s.Ports, key)
		}
	}
	return s, nil
}

func RunStatus(ctx context.Context, out io.Writer, errw io.Writer, opts *StatusOptions) int {
	inst, err := CollectStatus(ctx, opts.Name, !opts.NoLive)
	if err != nil {
		if errors.Is(err, registry.ErrNotFound) {
			_, _ = fmt.Fprintf(errw, "no LocalNet instance named %q\nRun `"+invocation.Name()+" localnet list` to see available instances.\n", opts.Name)
			return exitcode.ExitUserError
		}
		_, _ = fmt.Fprintf(errw, "%s\n", err)
		return exitcode.ExitRuntimeFailure
	}

	switch {
	case opts.NoLive:
		_, _ = fmt.Fprintln(errw, term.Warnc("warning: --no-live skips docker; service health and live ports may be stale"))
	case inst.LiveProbeFailed:
		_, _ = fmt.Fprintln(errw, term.Warnc("warning: docker compose ps failed; live service health unavailable, showing registry view only"))
	}

	switch opts.Format {
	case "", "table":
		writeStatusTable(out, inst)
	case "json":
		if err := writeStatusJSON(out, inst); err != nil {
			_, _ = fmt.Fprintf(errw, "%s\n", err)
			return exitcode.ExitRuntimeFailure
		}
	default:
		_, _ = fmt.Fprintf(errw, "--format must be table or json (got %q)\n", opts.Format)
		return exitcode.ExitUserError
	}
	return exitcode.ExitSuccess
}

func CollectStatus(ctx context.Context, name string, live bool) (types.Instance, error) {
	s, err := registry.Read(name)
	if err != nil {
		return types.Instance{}, err
	}

	inst := types.Instance{
		SchemaVersion:   types.SchemaVersion,
		Name:            s.Name,
		SpliceVersion:   s.SpliceVersion,
		Status:          string(s.Status),
		CreatedAt:       s.CreatedAt,
		Uptime:          uptimeSince(s.CreatedAt, s.Status),
		ComposeProject:  s.ComposeProject,
		DockerNetwork:   s.DockerNetwork,
		ContainerPrefix: s.ContainerPrefix,
		ProjectDir:      s.ProjectDir,
		DataDir:         s.DataDir,
		Endpoints:       endpointsFromPorts(s.Name, s.Ports, participants.List(s)),
		Credentials:     credentialsFor(participants.Credentials(s)),
		Topology:        topologyFor(s.Topology),
		DevKitVersion:   s.DevKitVersion,
	}
	if s.HostBinding != nil {
		inst.HostBinding = &types.HostBinding{Mode: s.HostBinding.Mode, IP: s.HostBinding.IP}
	}

	if live {
		view, err := inspectRuntime(ctx, s)
		if err != nil {
			inst.LiveProbeFailed = true
		} else {
			inst.Services = view.services
			inst.Status = string(view.status)
			inst.Uptime = uptimeSince(s.CreatedAt, view.status)
			if view.status == registry.StatusRunning {
				probeUIEndpoints(ctx, s, inst.Endpoints)
			}
		}
	}

	return inst, nil
}

func defaultStatusProber(ctx context.Context, s *registry.State) (runtimeView, error) {
	runner := &docker.ComposeRunner{
		ProjectName: s.ComposeProject,
		WorkDir:     s.ProjectDir,
		Profiles:    composeProfiles(s),
	}
	if len(s.ComposeFiles) > 0 {
		env, files, err := composeContext(s)
		if err != nil {
			return runtimeView{}, err
		}
		runner.ComposeFiles, runner.EnvFiles, runner.Env = s.ComposeFiles, files, env
	}
	out, err := runner.Ps(ctx)
	if err != nil {
		return runtimeView{}, err
	}
	return parseRuntime(s, string(out))
}

func parseRuntime(s *registry.State, out string) (runtimeView, error) {
	view := runtimeView{live: "no"}
	var containers []ContainerHealth
	oneShot := oneShotSet(s)
	scanner := bufio.NewScanner(strings.NewReader(out))
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 7 || parts[1] == "" || parts[5] == "" {
			return runtimeView{}, fmt.Errorf("invalid docker compose ps row")
		}
		exitCode, err := strconv.Atoi(parts[6])
		if err != nil {
			return runtimeView{}, fmt.Errorf("invalid compose exit code: %w", err)
		}
		c := ContainerHealth{Service: parts[5], State: parts[1], Health: parts[2], ExitCode: exitCode, OneShot: oneShot[parts[5]]}
		containers = append(containers, c)
		if c.Service == "canton" {
			view.cantonPorts = publishedPorts(parts[4])
		}
		switch c.State {
		case "running", "paused", "restarting":
			view.live = "yes"
		}
		view.services = append(view.services, types.ServiceStatus{
			Name:  trimContainerPrefix(parts[0], s.ContainerPrefix),
			State: serviceState(c.State, c.Health, c.ExitCode, c.OneShot),
			Image: parts[3],
			Ports: formatPublishedPorts(parts[4]),
		})
	}
	if err := scanner.Err(); err != nil {
		return runtimeView{}, err
	}
	sort.Slice(view.services, func(i, j int) bool { return view.services[i].Name < view.services[j].Name })
	view.status = liveStatus(s, containers)
	return view, nil
}

type portPublisher struct {
	TargetPort    int `json:"TargetPort"`
	PublishedPort int `json:"PublishedPort"`
}

func parsePublishers(publishersJSON string) []portPublisher {
	var publishers []portPublisher
	if err := json.Unmarshal([]byte(publishersJSON), &publishers); err != nil {
		return nil
	}
	return publishers
}

func publishedPorts(publishersJSON string) map[int]int {
	out := map[int]int{}
	for _, p := range parsePublishers(publishersJSON) {
		if p.PublishedPort > 0 {
			out[p.TargetPort] = p.PublishedPort
		}
	}
	return out
}

func formatPublishedPorts(publishersJSON string) string {
	var ports []int
	for _, p := range parsePublishers(publishersJSON) {
		if p.PublishedPort > 0 && !slices.Contains(ports, p.PublishedPort) {
			ports = append(ports, p.PublishedPort)
		}
	}
	slices.Sort(ports)
	out := make([]string, len(ports))
	for i, p := range ports {
		out[i] = strconv.Itoa(p)
	}
	return strings.Join(out, ", ")
}

func serviceState(state, health string, exitCode int, oneShot bool) string {
	if docker.ClassifyContainer(state, health, exitCode, oneShot) == docker.VerdictCompleted {
		return stateCompleted
	}
	return collapseState(state, health)
}

func collapseState(state, health string) string {
	switch state {
	case "running":
		switch health {
		case "healthy", "":
			return "healthy"
		case "starting":
			return "syncing"
		case "unhealthy":
			return "unhealthy"
		default:
			return health
		}
	case "paused":
		return "paused"
	case "exited", "dead", "removing":
		return "exited"
	default:
		return state
	}
}

func endpointsFromPorts(instance string, ports map[string]int, ps []registry.Participant) []types.Endpoint {
	if len(ports) == 0 {
		return nil
	}
	type meta struct{ label, scheme string }
	known := map[string]meta{
		"swagger_ui":          {"Swagger · JSON API", "http"},
		"postgres":            {"Postgres", "postgresql"},
		"app_user_ledger":     {"Ledger API · app-user", "grpc"},
		"app_provider_ledger": {"Ledger API · app-provider", "grpc"},
		"sv_ledger":           {"Ledger API · sv", "grpc"},
	}
	for _, p := range ps {
		if p.UIPortKey != "" {
			known[p.UIPortKey] = meta{"Wallet · " + p.Name, "http"}
		}
	}
	logicalNames := make([]string, 0, len(ports))
	for k := range ports {
		logicalNames = append(logicalNames, k)
	}
	sort.Strings(logicalNames)

	out := make([]types.Endpoint, 0, len(ports))
	for _, k := range logicalNames {
		p := ports[k]
		if p == 0 || !portServed(k, ps) {
			continue
		}
		m, ok := known[k]
		if !ok {
			m = meta{label: k, scheme: "tcp"}
		}
		scheme, url := endpointURL(k, m.scheme, instance, ports, ps)
		out = append(out, types.Endpoint{
			Key:    k,
			Label:  m.label,
			Port:   p,
			Scheme: scheme,
			URL:    url,
		})
	}
	return out
}

func credentialsFor(in []registry.Credential) map[string]types.Credential {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]types.Credential, len(in))
	for _, v := range in {
		out[v.Role] = types.Credential{Role: v.Role, Validator: v.Role, User: v.User, Audience: v.Audience, JWT: v.JWT}
	}
	return out
}

func uptimeSince(createdAt string, status registry.Status) string {
	if status != registry.StatusRunning || createdAt == "" {
		return ""
	}
	t, err := time.Parse(time.RFC3339, createdAt)
	if err != nil {
		return ""
	}
	d := time.Since(t)
	if d < 0 {
		return ""
	}
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		h := int(d.Hours())
		m := int(d.Minutes()) - h*60
		return fmt.Sprintf("%dh %dm", h, m)
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

func trimContainerPrefix(containerName, prefix string) string {
	if prefix == "" {
		return containerName
	}
	return strings.TrimPrefix(containerName, prefix)
}

func writeStatusTable(w io.Writer, inst types.Instance) {
	_, _ = fmt.Fprintln(w)
	_, _ = fmt.Fprintln(w, headerLine(inst))
	_, _ = fmt.Fprintln(w)

	if inst.Services == nil {
		right := "registry view only"
		body := term.Dimc("(live data skipped; run without --no-live to query docker)")
		if inst.LiveProbeFailed {
			right = "docker query failed — registry view follows"
			body = term.Dimc("(no live data; run `docker info` to diagnose)")
		}
		_, _ = fmt.Fprintln(w, term.Section("Services", right, body, 0))
	} else if len(inst.Services) == 0 {
		_, _ = fmt.Fprintln(w, term.Section("Services", "",
			term.Dimc("(no running containers for this project)"), 0))
	} else {
		rows := make([][]string, 0, len(inst.Services))
		for _, s := range inst.Services {
			rows = append(rows, []string{term.Bold(s.Name), stateGlyph(s.State), s.Image, s.Ports})
		}
		_, _ = fmt.Fprintln(w, term.Section("Services", "", term.Table(
			[]term.Column{{Label: "service"}, {Label: "state"}, {Label: "image"}, {Label: "ports"}}, rows), 0))
	}

	if len(inst.Endpoints) > 0 {
		var endpointBody strings.Builder
		for i, e := range inst.Endpoints {
			value := term.Brandc(e.URL)
			if e.Reachability == types.ReachabilityUnreachable {
				value += " " + term.Errorc(term.Glyphs.Cross+" unreachable")
			}
			endpointBody.WriteString(term.KV(e.Label, value, 28))
			if i < len(inst.Endpoints)-1 {
				endpointBody.WriteString("\n")
			}
		}
		_, _ = fmt.Fprintln(w)
		_, _ = fmt.Fprintln(w, term.Section("Endpoints", "", endpointBody.String(), 0))
	}

	if len(inst.Credentials) > 0 {
		var idBody strings.Builder
		roles := make([]string, 0, len(inst.Credentials))
		for r := range inst.Credentials {
			roles = append(roles, r)
		}
		sort.Strings(roles)
		for i, r := range roles {
			cred := inst.Credentials[r]
			idBody.WriteString(term.KV(r, fmt.Sprintf("%s %s %s", term.Textc(cred.User), term.Dimc("· "+cred.Audience), term.Dimc("· "+cred.JWT)), 16))
			if i < len(roles)-1 {
				idBody.WriteString("\n")
			}
		}
		_, _ = fmt.Fprintln(w)
		_, _ = fmt.Fprintln(w, term.Section("Identities", "", idBody.String(), 0))
	}

	writeUIReachabilityWarning(w, inst)
}

func writeUIReachabilityWarning(w io.Writer, inst types.Instance) {
	var broken []types.Endpoint
	for _, e := range inst.Endpoints {
		if e.Reachability == types.ReachabilityUnreachable {
			broken = append(broken, e)
		}
	}
	if len(broken) == 0 {
		return
	}
	var body strings.Builder
	body.WriteString(term.Textc(fmt.Sprintf("%d UI endpoint%s not serving HTTP:",
		len(broken), pluralS(len(broken)))))
	for _, e := range broken {
		body.WriteString("\n  ")
		body.WriteString(term.Errorc(term.Glyphs.Cross))
		body.WriteString(" ")
		body.WriteString(term.Textc(e.Label))
		if e.ReachabilityDetail != "" {
			body.WriteString(term.Dimc(" — " + e.ReachabilityDetail))
		}
	}
	body.WriteString("\n\n")
	body.WriteString(term.Dimc("Usually a stale port overlay generated by an older DevKit.\n"))
	body.WriteString(term.Textc(fmt.Sprintf(
		"Re-run `"+invocation.Name()+" localnet up %s` (or Recreate in the Web UI) to regenerate the instance's overlays.",
		inst.Name)))
	_, _ = fmt.Fprintln(w)
	_, _ = fmt.Fprintln(w, term.Box(term.BoxWarn, body.String()))
}

func headerLine(inst types.Instance) string {
	var b strings.Builder
	b.WriteString(term.Dimc("Name      "))
	b.WriteString(term.Bold(inst.Name))
	b.WriteString("   ")
	b.WriteString(term.Dimc("Splice "))
	b.WriteString(term.Brandc(inst.SpliceVersion))
	if inst.Uptime != "" {
		b.WriteString("   ")
		b.WriteString(term.Dimc("Uptime "))
		b.WriteString(term.Textc(inst.Uptime))
	}
	b.WriteString("   ")
	b.WriteString(term.Dimc("State "))
	b.WriteString(stateGlyph(inst.Status))
	return b.String()
}

func stateGlyph(state string) string {
	switch state {
	case "healthy", string(registry.StatusRunning):
		return term.Successc("● healthy")
	case string(registry.StatusCreating):
		return term.Brandc("◐ creating")
	case "syncing":
		return term.Warnc("◐ syncing")
	case "unhealthy":
		return term.Errorc("◯ unhealthy")
	case "paused":
		return term.Warnc("◐ paused")
	case "exited", string(registry.StatusFailed):
		return term.Errorc("⊗ exited")
	case "disabled", string(registry.StatusStopped):
		return term.Dimc("○ stopped")
	case string(registry.StatusPartial):
		return term.Warnc("◐ partial")
	case stateCompleted:
		return term.Successc("✓ completed")
	default:
		return term.Dimc(state)
	}
}

func writeStatusJSON(w io.Writer, inst types.Instance) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(inst)
}

func pluralS(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func topologyFor(t *registry.Topology) *types.Topology {
	if t == nil {
		return nil
	}
	out := &types.Topology{
		Profile:            t.Profile,
		Participants:       t.ParticipantNames(),
		DefaultParticipant: t.DefaultParticipant,
		Fingerprint:        t.Fingerprint,
	}
	for _, s := range t.Synchronizers {
		out.Synchronizers = append(out.Synchronizers, types.SynchronizerRef{Alias: s.Alias, ID: s.ID, Kind: s.Kind})
	}
	return out
}
