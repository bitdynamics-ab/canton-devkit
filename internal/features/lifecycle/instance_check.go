package lifecycle

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/buildinfo"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/check"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/docker"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/provision"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

const (
	checkDocker     = "host.docker"
	checkRecord     = "registry.state"
	checkConfig     = "registry.config"
	checkPresent    = "containers.present"
	checkHealthy    = "containers.healthy"
	checkPorts      = "ports.published"
	redactedToken   = "[redacted-token]"
	maxErrorBody    = 300
	dialPortTimeout = 2 * time.Second
)

type instanceProbes struct {
	daemon      func(ctx context.Context) (docker.CheckResult, string)
	services    func(ctx context.Context, s *registry.State) ([]string, error)
	containers  func(ctx context.Context, project string) ([]ContainerHealth, error)
	spliceReady func(ctx context.Context, container string) bool
	dial        func(ctx context.Context, addr string) error
	page        func(ctx context.Context, url, host string) (int, error)
	http        *http.Client
}

var checkProbes = instanceProbes{
	daemon:      docker.CheckDaemon,
	services:    composeModelServices,
	containers:  containersList,
	spliceReady: (&docker.ComposeRunner{}).SpliceReady,
	dial:        dialTCP,
	page:        uiPageStatus,
	http:        &http.Client{Timeout: 10 * time.Second},
}

func composeModelServices(ctx context.Context, s *registry.State) ([]string, error) {
	_, envFiles, err := composeContext(s)
	if err != nil {
		return nil, err
	}
	services, err := (&docker.ComposeRunner{
		ProjectName:  s.ComposeProject,
		ComposeFiles: s.ComposeFiles,
		EnvFiles:     envFiles,
		WorkDir:      s.ProjectDir,
		Profiles:     composeProfiles(s),
	}).Services(ctx)
	var exit *exec.ExitError
	if errors.As(err, &exit) && len(exit.Stderr) > 0 {
		return nil, fmt.Errorf("%w: %s", err, strings.TrimSpace(string(exit.Stderr)))
	}
	return services, err
}

func dialTCP(ctx context.Context, addr string) error {
	ctx, cancel := context.WithTimeout(ctx, dialPortTimeout)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	return conn.Close()
}

type instanceCheck struct {
	name       string
	state      *registry.State
	readErr    error
	inputErr   error
	planErr    error
	probes     instanceProbes
	busy       func() bool
	services   func(ctx context.Context) ([]string, error)
	containers func(ctx context.Context) ([]ContainerHealth, error)
	published  func(ctx context.Context) map[string]int
}

func readOnce[T any](read func(context.Context) (T, error)) func(context.Context) (T, error) {
	var (
		once  sync.Once
		value T
		err   error
	)
	return func(ctx context.Context) (T, error) {
		once.Do(func() { value, err = read(ctx) })
		return value, err
	}
}

func once[T any](read func(context.Context) T) func(context.Context) T {
	both := readOnce(func(ctx context.Context) (T, error) { return read(ctx), nil })
	return func(ctx context.Context) T {
		value, _ := both(ctx)
		return value
	}
}

func newInstanceCheck(name string, s *registry.State, readErr error, probes instanceProbes) *instanceCheck {
	c := &instanceCheck{name: name, state: s, readErr: readErr, probes: probes}
	c.busy = sync.OnceValue(func() bool { return instanceBusy(name) })
	if s == nil {
		return c
	}
	s.DataDir = registry.DataDirFor(name)
	if localnetconfig.FromFile(s) {
		c.inputErr = refusedByUp(nil, s)
		_, _, c.planErr = localnetconfig.PlanOf(s)
	}
	c.services = readOnce(func(ctx context.Context) ([]string, error) { return probes.services(ctx, s) })
	c.containers = readOnce(func(ctx context.Context) ([]ContainerHealth, error) {
		health, err := probes.containers(ctx, s.ComposeProject)
		annotateOneShots(health, s)
		return health, err
	})
	c.published = once(func(ctx context.Context) map[string]int { return CaptureInstancePorts(ctx, s) })
	return c
}

func CollectCheck(ctx context.Context, name string, req check.Request) (types.CheckReport, error) {
	return runInstanceChecks(ctx, name, req, checkRun{busy: instanceBusy})
}

type checkRun struct {
	busy   func(name string) bool
	wait   provision.RetryPolicy
	settle provision.RetryPolicy
}

func runInstanceChecks(ctx context.Context, name string, req check.Request, run checkRun) (types.CheckReport, error) {
	s, err := registry.Read(name)
	if errors.Is(err, registry.ErrNotFound) {
		return types.CheckReport{}, err
	}
	report := types.CheckReport{
		Target:        types.CheckTarget{Kind: registry.HostKindLocal, Name: name},
		DevKitVersion: buildinfo.Version(),
	}
	if s != nil {
		report.SpliceVersion = s.SpliceVersion
		if s.Topology != nil {
			report.Fingerprint = s.Topology.Fingerprint
		}
	}
	c := newInstanceCheck(name, s, err, checkProbes)
	c.busy = sync.OnceValue(func() bool { return run.busy(name) })
	declared, done := c.declaredProviders(req, run)
	defer done()
	checks, err := check.Collect(ctx, c.checks(), declared...)
	if err != nil {
		return report, err
	}
	checked, err := check.Run(ctx, report, checks, check.Options{Request: req, CheckTimeout: check.DefaultCheckTimeout + run.wait.Budget + run.settle.Budget})
	if s == nil && check.BadSelection(err) {
		return check.Run(ctx, report, checks, check.Options{})
	}
	return checked, err
}

func (c *instanceCheck) checks() []check.Check {
	checks := []check.Check{
		{ID: checkDocker, Suite: "host", Name: "Docker", Run: c.docker},
		{ID: checkRecord, Suite: "registry", Name: "Instance record", Run: c.record},
	}
	if c.state == nil {
		return checks
	}
	if localnetconfig.FromFile(c.state) {
		checks = append(checks, check.Check{ID: checkConfig, Suite: "registry", Name: "LocalNet config", Run: c.config})
	}
	base := []string{checkDocker, checkRecord}
	checks = append(checks,
		check.Check{ID: checkPresent, Suite: "containers", Name: "Containers present", Needs: base, Run: c.present},
		check.Check{ID: checkHealthy, Suite: "containers", Name: "Containers healthy", Needs: []string{checkPresent}, Run: c.healthy},
		check.Check{ID: checkPorts, Suite: "ports", Name: "Published ports", Needs: base, Run: c.ports},
	)
	for _, p := range participants.List(c.state) {
		checks = append(checks, c.participant(p, base)...)
	}
	for _, p := range participants.List(c.state) {
		if p.UIPortKey == "" {
			continue
		}
		checks = append(checks, check.Check{
			ID: "ui." + p.UIPortKey, Suite: "ui", Name: "Wallet · " + p.Name, Needs: base,
			Run: func(ctx context.Context) check.Outcome { return c.ui(ctx, p) },
		})
	}
	return checks
}

func (c *instanceCheck) participant(p registry.Participant, base []string) []check.Check {
	prefix := "participant." + p.Name
	ledgerAPI := prefix + ".ledger"
	checks := []check.Check{
		{ID: ledgerAPI, Suite: "participant", Name: p.Name + " Ledger API", Needs: base, Run: func(ctx context.Context) check.Outcome { return c.ledger(ctx, p) }},
		{ID: prefix + ".auth", Suite: "participant", Name: p.Name + " authentication", Needs: []string{ledgerAPI}, Run: func(ctx context.Context) check.Outcome { return c.auth(ctx, p) }},
		{ID: prefix + ".synchronizers", Suite: "participant", Name: p.Name + " synchronizers", Needs: []string{ledgerAPI}, Run: func(ctx context.Context) check.Outcome { return c.synchronizers(ctx, p) }},
	}
	if p.Ports[registry.PortValidatorAdmin] > 0 || (localnetconfig.FromFile(c.state) && p.InternalPorts[registry.PortValidatorAdmin] > 0) {
		checks = append(checks, check.Check{
			ID: "validator." + p.Name + ".readyz", Suite: "validator", Name: p.Name + " validator", Needs: base,
			Run: func(ctx context.Context) check.Outcome { return c.readyz(ctx, p) },
		})
	}
	return checks
}

func (c *instanceCheck) docker(ctx context.Context) check.Outcome {
	res, version := c.probes.daemon(ctx)
	if res.Status != docker.StatusOK {
		return check.Fail("Docker is not reachable").WithDetail(res.Detail).
			WithRemediation(strings.Split(res.Remediation, "\n")...).
			WithRemediation("canton-devkit localnet doctor")
	}
	return check.Pass("Docker %s is running", version).WithEvidence("docker_version", version)
}

func (c *instanceCheck) present(ctx context.Context) check.Outcome {
	want, err := c.services(ctx)
	if err != nil {
		return check.Fail("the compose model cannot be read").WithDetail(err.Error()).WithRemediation(c.repair(ctx, c.bringUp(ctx)...)...)
	}
	health, err := c.containers(ctx)
	if err != nil {
		return unlistedContainers(err)
	}
	var missing []string
	for _, service := range want {
		if !slices.ContainsFunc(health, func(h ContainerHealth) bool { return h.Service == service }) {
			missing = append(missing, service)
		}
	}
	if len(missing) > 0 {
		return check.Fail("%d of %d services have no container", len(missing), len(want)).
			WithDetail(strings.Join(missing, "\n")).
			WithRemediation(c.repair(ctx, c.bringUp(ctx)...)...)
	}
	return check.Pass("%d services, each with a container", len(want))
}

func unlistedContainers(err error) check.Outcome {
	return check.Fail("the containers cannot be listed").WithDetail(err.Error()).WithRemediation("canton-devkit localnet doctor")
}

func (c *instanceCheck) healthy(ctx context.Context) check.Outcome {
	health, err := c.containers(ctx)
	if err != nil {
		return unlistedContainers(err)
	}
	if len(health) == 0 {
		return check.Fail("the instance has no containers").WithRemediation(c.repair(ctx, c.bringUp(ctx)...)...)
	}
	bad := slices.DeleteFunc(unhealthyContainers(health), func(h ContainerHealth) bool {
		return h.Service == "splice" && starting(h) && c.probes.spliceReady(ctx, h.Name)
	})
	if len(bad) == 0 {
		return check.Pass("%d containers ready or completed", len(health))
	}
	if !slices.ContainsFunc(bad, func(h ContainerHealth) bool { return !starting(h) }) {
		return check.Fail("%d of %d containers are still starting", len(bad), len(health)).
			WithDetail(describeContainers(bad)).
			WithRemediation(c.repair(ctx, c.waitCommand())...)
	}
	return check.Fail("%d of %d containers are not healthy", len(bad), len(health)).
		WithDetail(describeContainers(bad)).
		WithRemediation(c.repair(ctx, c.logsCommand(bad[0].Service), c.command("restart"))...)
}

func starting(h ContainerHealth) bool { return h.State == "running" && h.Health == "starting" }

func unhealthyContainers(health []ContainerHealth) []ContainerHealth {
	return slices.DeleteFunc(slices.Clone(health), func(h ContainerHealth) bool { return h.Verdict.Healthy() })
}

func describeContainers(health []ContainerHealth) string {
	lines := make([]string, 0, len(health))
	for _, h := range health {
		state := h.State
		if h.Health != "" {
			state += ", " + h.Health
		}
		if h.State == "exited" {
			state += fmt.Sprintf(", exit %d", h.ExitCode)
		}
		lines = append(lines, fmt.Sprintf("%s: %s (%s)", h.Service, h.Verdict, state))
	}
	return strings.Join(lines, "\n")
}

func (c *instanceCheck) endpoints() []types.Endpoint {
	return endpointsFromPorts(c.state.Name, c.state.Ports, participants.List(c.state))
}

func (c *instanceCheck) host() string {
	if b := c.state.HostBinding; b != nil && b.Mode == registry.HostBindingIP && b.IP != "" {
		return b.IP
	}
	return "127.0.0.1"
}

func (c *instanceCheck) address(port int) string {
	return net.JoinHostPort(c.host(), strconv.Itoa(port))
}

func (c *instanceCheck) ports(ctx context.Context) check.Outcome {
	endpoints := c.endpoints()
	if len(endpoints) == 0 {
		return check.Fail("no host ports were captured").WithRemediation(c.repair(ctx, c.bringUp(ctx)...)...)
	}
	if moved := c.movedPorts(ctx); len(moved) > 0 {
		return check.Fail("%d of %d recorded ports are not the ones that Docker publishes", len(moved), len(endpoints)).
			WithDetail(strings.Join(moved, "\n")).
			WithRemediation(c.repair(ctx, c.refreshCommand())...)
	}
	var closed []string
	for _, e := range endpoints {
		if err := c.probes.dial(ctx, c.address(e.Port)); err != nil {
			closed = append(closed, fmt.Sprintf("%s (%s) on %d: %v", e.Key, e.Label, e.Port, err))
		}
	}
	if len(closed) > 0 {
		return check.Fail("%d of %d published ports refuse connections", len(closed), len(endpoints)).
			WithDetail(strings.Join(closed, "\n")).
			WithRemediation(c.repair(ctx, c.command("restart"))...)
	}
	return check.Pass("%d ports accept connections on %s", len(endpoints), c.host())
}

func (c *instanceCheck) movedPort(ctx context.Context, key string) string {
	recorded, published := c.state.Ports[key], c.published(ctx)[key]
	if recorded == 0 || published == 0 || recorded == published {
		return ""
	}
	return fmt.Sprintf("%s: the record says %d, Docker publishes %d", key, recorded, published)
}

func (c *instanceCheck) movedPorts(ctx context.Context) []string {
	var moved []string
	for _, key := range slices.Sorted(maps.Keys(c.state.Ports)) {
		if m := c.movedPort(ctx, key); m != "" {
			moved = append(moved, m)
		}
	}
	return moved
}

func (c *instanceCheck) portOf(ctx context.Context, p registry.Participant, api, name, failure string) (int, *check.Outcome) {
	key := registry.ParticipantPortKey(api, p.Name)
	port, step, detail := p.Ports[api], c.refreshCommand(), c.movedPort(ctx, key)
	if port == 0 {
		detail = "the port of the " + name + " was not captured"
		if c.published(ctx)[key] == 0 {
			step = c.command("restart")
		}
	}
	if detail == "" {
		return port, nil
	}
	failed := check.Fail("%s", failure).WithDetail(detail).WithRemediation(c.repair(ctx, step)...)
	return 0, &failed
}

type httpStatusError struct {
	Code int
	Body string
}

func (e *httpStatusError) Error() string {
	if e.Body == "" {
		return "HTTP " + strconv.Itoa(e.Code)
	}
	return "HTTP " + strconv.Itoa(e.Code) + ": " + e.Body
}

func getJSON(ctx context.Context, client *http.Client, url, token string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		return &httpStatusError{Code: resp.StatusCode, Body: errorBody(redactToken(string(body), token))}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(body, out)
}

func errorBody(body string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(body), "\n")
	if len(line) > maxErrorBody {
		line = strings.ToValidUTF8(line[:maxErrorBody], "") + "…"
	}
	return line
}

func redactToken(text, token string) string {
	if token != "" {
		text = strings.ReplaceAll(text, token, redactedToken)
	}
	return ledger.RedactJWTs(text)
}

func (c *instanceCheck) participantLogs(ctx context.Context) []string {
	return c.repair(ctx, c.logsCommand("canton"), c.command("restart"))
}

func (c *instanceCheck) jsonAPI(ctx context.Context, p registry.Participant, failure, path string, out any) *check.Outcome {
	port, lost := c.portOf(ctx, p, registry.PortJSON, "JSON Ledger API", failure)
	if lost != nil {
		return lost
	}
	token, err := participants.Token(c.state, p)
	if err != nil {
		failed := check.Fail("%s", failure).
			WithDetail("sign a token for " + p.Name + ": " + ledger.RedactJWTs(err.Error())).
			WithRemediation(c.repair(ctx, c.bringUp(ctx)...)...)
		return &failed
	}
	url := "http://" + c.address(port) + path
	err = getJSON(ctx, c.probes.http, url, token, out)
	if err == nil {
		return nil
	}
	failed := check.Fail("%s", failure).WithDetail(err.Error()).WithEvidence("url", url)
	var status *httpStatusError
	if errors.As(err, &status) && (status.Code == http.StatusUnauthorized || status.Code == http.StatusForbidden) {
		failed = failed.WithRemediation(c.repair(ctx, c.bringUp(ctx)...)...)
	} else {
		failed = failed.WithRemediation(c.participantLogs(ctx)...)
	}
	return &failed
}

func (c *instanceCheck) ledger(ctx context.Context, p registry.Participant) check.Outcome {
	var res struct {
		Version string `json:"version"`
	}
	if failed := c.jsonAPI(ctx, p, "the JSON Ledger API does not answer", "/v2/version", &res); failed != nil {
		return *failed
	}
	return check.Pass("Ledger API %s", res.Version).WithEvidence("ledger_api_version", res.Version)
}

func (c *instanceCheck) auth(ctx context.Context, p registry.Participant) check.Outcome {
	var res struct {
		User struct {
			ID string `json:"id"`
		} `json:"user"`
	}
	if failed := c.jsonAPI(ctx, p, "the participant does not accept the instance's token", "/v2/authenticated-user", &res); failed != nil {
		return *failed
	}
	return check.Pass("authenticated as %s", res.User.ID).WithEvidence("user", res.User.ID)
}

func (c *instanceCheck) synchronizers(ctx context.Context, p registry.Participant) check.Outcome {
	var res struct {
		ConnectedSynchronizers []struct {
			Alias string `json:"synchronizerAlias"`
		} `json:"connectedSynchronizers"`
	}
	if failed := c.jsonAPI(ctx, p, "cannot list connected synchronizers", "/v2/state/connected-synchronizers", &res); failed != nil {
		return *failed
	}
	connected := make([]string, 0, len(res.ConnectedSynchronizers))
	for _, s := range res.ConnectedSynchronizers {
		connected = append(connected, s.Alias)
	}
	slices.Sort(connected)
	want := p.Synchronizers
	if len(want) == 0 {
		want = []string{registry.GlobalSynchronizerAlias}
	}
	var missing []string
	for _, alias := range want {
		if !slices.Contains(connected, alias) {
			missing = append(missing, alias)
		}
	}
	if len(missing) > 0 {
		return check.Fail("not connected to %s", strings.Join(missing, ", ")).
			WithDetail("connected: "+cmp.Or(strings.Join(connected, ", "), "none")).
			WithEvidence("connected", strings.Join(connected, ",")).
			WithRemediation(c.participantLogs(ctx)...)
	}
	return check.Pass("connected to %s", strings.Join(connected, ", ")).WithEvidence("connected", strings.Join(connected, ","))
}

func (c *instanceCheck) readyz(ctx context.Context, p registry.Participant) check.Outcome {
	const failure = "the validator app is not ready"
	port, lost := c.portOf(ctx, p, registry.PortValidatorAdmin, "validator app", failure)
	if lost != nil {
		return *lost
	}
	url := "http://" + c.address(port) + "/api/validator/readyz"
	if err := getJSON(ctx, c.probes.http, url, "", nil); err != nil {
		return check.Fail(failure).WithDetail(err.Error()).WithEvidence("url", url).
			WithRemediation(c.repair(ctx, c.logsCommand("splice"), c.command("restart"))...)
	}
	return check.Pass("ready")
}

func (c *instanceCheck) ui(ctx context.Context, p registry.Participant) check.Outcome {
	endpoints := c.endpoints()
	i := slices.IndexFunc(endpoints, func(e types.Endpoint) bool { return e.Key == p.UIPortKey })
	if i < 0 {
		return check.Warn("the port of the wallet was not captured").WithRemediation(c.repair(ctx, c.bringUp(ctx)...)...)
	}
	e := endpoints[i]
	status, err := c.probes.page(ctx, "http://localhost:"+strconv.Itoa(e.Port), walletVHostForKey(e.Key, c.state.Name, participants.List(c.state)))
	steps := []string{c.logsCommand("nginx"), c.command("restart")}
	switch {
	case err != nil:
		detail := uiProbeErrorDetail(err)
		if hasStaleLoopbackOverlay(c.state.DataDir) {
			detail += staleOverlayNote
			steps = c.bringUp(ctx)
		}
		return check.Warn("%s does not answer", e.URL).WithDetail(detail).WithRemediation(c.repair(ctx, steps...)...)
	case status >= http.StatusInternalServerError:
		return check.Warn("%s answers with an error", e.URL).WithDetail("HTTP " + strconv.Itoa(status)).WithRemediation(c.repair(ctx, steps...)...)
	}
	return check.Pass("%s answers", e.URL)
}
