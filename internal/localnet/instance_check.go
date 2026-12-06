package localnet

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/buildinfo"
	"github.com/bitdynamics-ab/canton-devkit/internal/docker"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/check"
	"github.com/bitdynamics-ab/canton-devkit/internal/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/telemetry"
)

type CheckRequest struct {
	Only           []string
	Skip           []string
	StrictBalances bool
	StrictVetting  bool
}

type CheckOptions struct {
	CheckRequest
	Name   string
	Format string
	Wait   time.Duration
	Strict bool
}

const checkRetryInterval = 5 * time.Second

type containerRow struct {
	Service  string
	State    string
	Health   string
	ExitCode int
}

type instanceProbes struct {
	daemon   func(ctx context.Context) (string, error)
	services func(ctx context.Context, s *registry.State) ([]string, error)
	ps       func(ctx context.Context, s *registry.State) ([]containerRow, error)
	dial     func(ctx context.Context, addr string) error
	http     *http.Client
	ui       func(ctx context.Context, s *registry.State, endpoints []types.Endpoint)
}

var checkProbes = instanceProbes{
	daemon:   dockerDaemonVersion,
	services: composeModelServices,
	ps:       listContainerRows,
	dial:     dialTCP,
	http:     &http.Client{Timeout: 10 * time.Second},
	ui:       probeUIEndpoints,
}

func dockerDaemonVersion(ctx context.Context) (string, error) {
	res, version := docker.CheckDaemon(ctx)
	if res.Status != docker.StatusOK {
		return "", errors.New(res.Detail)
	}
	return version, nil
}

func modelRunner(s *registry.State) *docker.ComposeRunner {
	_, envFiles, _ := composeContext(s)
	return &docker.ComposeRunner{
		ProjectName:     s.ComposeProject,
		ComposeFiles:    s.ComposeFiles,
		EnvFiles:        envFiles,
		WorkDir:         s.ProjectDir,
		Profiles:        composeProfiles(s),
		OneShotServices: OneShotServicesFor(s),
	}
}

func composeModelServices(ctx context.Context, s *registry.State) ([]string, error) {
	return modelRunner(s).Services(ctx)
}

func listContainerRows(ctx context.Context, s *registry.State) ([]containerRow, error) {
	out, err := (&docker.ComposeRunner{ProjectName: s.ComposeProject, WorkDir: s.ProjectDir}).Ps(ctx)
	if err != nil {
		return nil, err
	}
	var rows []containerRow
	scanner := bufio.NewScanner(strings.NewReader(string(out)))
	for scanner.Scan() {
		parts := strings.Split(strings.TrimRight(scanner.Text(), "\r"), "\t")
		if len(parts) < 6 {
			continue
		}
		code, _ := strconv.Atoi(stringAt(parts, 6))
		rows = append(rows, containerRow{Service: parts[5], State: parts[1], Health: strings.TrimSpace(parts[2]), ExitCode: code})
	}
	return rows, nil
}

func dialTCP(ctx context.Context, addr string) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	return conn.Close()
}

func CollectCheck(ctx context.Context, name string, req CheckRequest) (types.CheckReport, error) {
	s, err := registry.Read(name)
	if errors.Is(err, registry.ErrNotFound) {
		return types.CheckReport{}, err
	}
	providers, done, perr := declaredProviders(s, req)
	if perr != nil {
		return types.CheckReport{}, perr
	}
	defer done()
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
	checks, cerr := check.Collect(ctx, instanceChecks(s, err, checkProbes), providers...)
	if cerr != nil {
		return report, cerr
	}
	return check.Run(ctx, report, checks, check.Options{Only: req.Only, Skip: req.Skip})
}

func instanceChecks(s *registry.State, readErr error, p instanceProbes) []check.Check {
	checks := []check.Check{
		{ID: "host.docker", Suite: "host", Name: "Docker", Run: func(ctx context.Context) check.Outcome { return checkDocker(ctx, p) }},
		{ID: "registry.state", Suite: "registry", Name: "Instance record", Run: func(context.Context) check.Outcome { return checkRecord(s, readErr) }},
	}
	if s == nil {
		return checks
	}
	base := []string{"host.docker", "registry.state"}
	checks = append(checks,
		check.Check{ID: "containers.present", Suite: "containers", Name: "Containers present", Needs: base, Run: func(ctx context.Context) check.Outcome { return checkPresent(ctx, s, p) }},
		check.Check{ID: "containers.healthy", Suite: "containers", Name: "Containers healthy", Needs: []string{"containers.present"}, Run: func(ctx context.Context) check.Outcome { return checkHealthy(ctx, s, p) }},
		check.Check{ID: "ports.published", Suite: "ports", Name: "Published ports", Needs: base, Run: func(ctx context.Context) check.Outcome { return checkPorts(ctx, s, p) }},
	)
	for _, part := range participants.List(s) {
		checks = append(checks, participantChecks(s, part, p, base)...)
	}
	for _, e := range endpointsFromPorts(s.Name, s.Ports, participants.List(s)) {
		if e.Scheme != "http" || !slices.Contains(uiProbePortKeys, e.Key) {
			continue
		}
		checks = append(checks, check.Check{
			ID: "ui." + e.Key, Suite: "ui", Name: e.Label, Needs: base,
			Run: func(ctx context.Context) check.Outcome { return checkUI(ctx, s, e, p) },
		})
	}
	return checks
}

func participantChecks(s *registry.State, part registry.Participant, p instanceProbes, base []string) []check.Check {
	prefix := "participant." + part.Name
	ledger := prefix + ".ledger"
	checks := []check.Check{
		{ID: ledger, Suite: "participant", Name: part.Name + " Ledger API", Needs: base, Run: func(ctx context.Context) check.Outcome { return checkLedger(ctx, s, part, p) }},
		{ID: prefix + ".auth", Suite: "participant", Name: part.Name + " authentication", Needs: []string{ledger}, Run: func(ctx context.Context) check.Outcome { return checkAuth(ctx, s, part, p) }},
		{ID: prefix + ".synchronizers", Suite: "participant", Name: part.Name + " synchronizers", Needs: []string{ledger}, Run: func(ctx context.Context) check.Outcome { return checkSynchronizers(ctx, s, part, p) }},
	}
	if part.Ports[registry.PortValidatorAdmin] > 0 {
		checks = append(checks, check.Check{
			ID: "validator." + part.Name + ".readyz", Suite: "validator", Name: part.Name + " validator", Needs: base,
			Run: func(ctx context.Context) check.Outcome { return checkReadyz(ctx, s, part, p) },
		})
	}
	return checks
}

func checkDocker(ctx context.Context, p instanceProbes) check.Outcome {
	version, err := p.daemon(ctx)
	if err != nil {
		return check.Fail("Docker is not reachable").WithDetail(err.Error()).WithRemediation("Start Docker Desktop or the Docker daemon, then run the check again.")
	}
	return check.Pass("Docker %s is running", version).WithEvidence("docker_version", version)
}

func checkRecord(s *registry.State, readErr error) check.Outcome {
	if readErr != nil {
		return check.Fail("the instance record cannot be read").WithDetail(readErr.Error())
	}
	switch s.Status {
	case registry.StatusRunning:
	case registry.StatusStopped:
		return check.Fail("the instance is stopped").WithRemediation("canton-devkit localnet start " + s.Name)
	case registry.StatusPaused:
		return check.Fail("the instance is paused").WithRemediation("canton-devkit localnet resume " + s.Name)
	default:
		return check.Fail("the instance is %s", s.Status).WithRemediation("canton-devkit localnet up " + s.Name)
	}
	if drift := changedGeneratedFiles(s); len(drift) > 0 {
		return check.Warn("%d generated %s changed since up", len(drift), plural(len(drift), "file", "files")).
			WithDetail(strings.Join(drift, "\n")).
			WithRemediation("canton-devkit localnet up " + s.Name + " writes them again")
	}
	return check.Pass("running, schema %d", s.SchemaVersion)
}

func changedGeneratedFiles(s *registry.State) []string {
	var out []string
	for _, f := range s.GeneratedFiles {
		data, err := os.ReadFile(filepath.Join(s.DataDir, filepath.FromSlash(f.Path)))
		if err != nil {
			out = append(out, f.Path+": missing")
			continue
		}
		sum := sha256.Sum256(data)
		if "sha256:"+hex.EncodeToString(sum[:]) != f.SHA256 {
			out = append(out, f.Path+": edited")
		}
	}
	return out
}

func checkPresent(ctx context.Context, s *registry.State, p instanceProbes) check.Outcome {
	want, err := p.services(ctx, s)
	if err != nil {
		return check.Fail("the compose model cannot be read").WithDetail(err.Error()).WithRemediation("canton-devkit localnet up " + s.Name)
	}
	rows, err := p.ps(ctx, s)
	if err != nil {
		return check.Fail("the containers cannot be listed").WithDetail(err.Error())
	}
	var missing []string
	for _, svc := range want {
		if !slices.ContainsFunc(rows, func(r containerRow) bool { return r.Service == svc }) {
			missing = append(missing, svc)
		}
	}
	if len(missing) > 0 {
		return check.Fail("%d of %d services have no container", len(missing), len(want)).
			WithDetail(strings.Join(missing, "\n")).
			WithRemediation("canton-devkit localnet up " + s.Name)
	}
	return check.Pass("%d services, each with a container", len(want))
}

func checkHealthy(ctx context.Context, s *registry.State, p instanceProbes) check.Outcome {
	rows, err := p.ps(ctx, s)
	if err != nil {
		return check.Fail("the containers cannot be listed").WithDetail(err.Error())
	}
	oneShot := oneShotSet(s)
	var bad []string
	for _, r := range rows {
		verdict := docker.ClassifyContainer(r.State, r.Health, r.ExitCode, oneShot[r.Service])
		if verdict.Healthy() {
			continue
		}
		state := r.State
		if r.Health != "" {
			state += ", " + r.Health
		}
		if r.State == "exited" {
			state += fmt.Sprintf(", exit %d", r.ExitCode)
		}
		bad = append(bad, fmt.Sprintf("%s: %s (%s)", r.Service, verdict, state))
	}
	if len(bad) > 0 {
		out := check.Fail("%d of %d containers are not healthy", len(bad), len(rows)).WithDetail(strings.Join(bad, "\n"))
		first, _, _ := strings.Cut(bad[0], ":")
		return out.WithRemediation("canton-devkit localnet logs " + s.Name + " --service " + first)
	}
	return check.Pass("%d containers ready or completed", len(rows))
}

func checkHost(s *registry.State) string {
	if s.HostBinding != nil && s.HostBinding.Mode == registry.HostBindingIP && s.HostBinding.IP != "" {
		return s.HostBinding.IP
	}
	return "127.0.0.1"
}

func checkPorts(ctx context.Context, s *registry.State, p instanceProbes) check.Outcome {
	host := checkHost(s)
	endpoints := endpointsFromPorts(s.Name, s.Ports, participants.List(s))
	var closed []string
	for _, e := range endpoints {
		if err := p.dial(ctx, net.JoinHostPort(host, strconv.Itoa(e.Port))); err != nil {
			closed = append(closed, fmt.Sprintf("%s (%s) on %d: %v", e.Key, e.Label, e.Port, err))
		}
	}
	if len(endpoints) == 0 {
		return check.Fail("no host ports were captured").WithRemediation("canton-devkit localnet up " + s.Name)
	}
	if len(closed) > 0 {
		return check.Fail("%d of %d published ports refuse connections", len(closed), len(endpoints)).WithDetail(strings.Join(closed, "\n"))
	}
	return check.Pass("%d ports accept connections on %s", len(endpoints), host)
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
		return &httpStatusError{Code: resp.StatusCode, Body: strings.TrimSpace(firstLineOf(string(body)))}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(body, out)
}

func firstLineOf(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	if len(line) > 300 {
		line = line[:300] + "…"
	}
	return line
}

func jsonAPI(s *registry.State, part registry.Participant, path string) (string, string, error) {
	port := part.Ports[registry.PortJSON]
	if port == 0 {
		return "", "", fmt.Errorf("the JSON Ledger API port of %s was not captured", part.Name)
	}
	token, err := participants.Token(s, part)
	if err != nil {
		return "", "", fmt.Errorf("sign a token for %s: %w", part.Name, err)
	}
	return "http://" + net.JoinHostPort(checkHost(s), strconv.Itoa(port)) + path, token, nil
}

func checkLedger(ctx context.Context, s *registry.State, part registry.Participant, p instanceProbes) check.Outcome {
	url, token, err := jsonAPI(s, part, "/v2/version")
	if err != nil {
		return check.Fail("cannot reach the JSON Ledger API").WithDetail(redactLedgerJWTs(err).Error())
	}
	var v struct {
		Version string `json:"version"`
	}
	if err := getJSON(ctx, p.http, url, token, &v); err != nil {
		return check.Fail("the JSON Ledger API does not answer").WithDetail(err.Error()).WithEvidence("url", url)
	}
	return check.Pass("Ledger API %s", v.Version).WithEvidence("ledger_api_version", v.Version)
}

func checkAuth(ctx context.Context, s *registry.State, part registry.Participant, p instanceProbes) check.Outcome {
	url, token, err := jsonAPI(s, part, "/v2/authenticated-user")
	if err != nil {
		return check.Fail("cannot authenticate").WithDetail(redactLedgerJWTs(err).Error())
	}
	var res struct {
		User struct {
			ID string `json:"id"`
		} `json:"user"`
	}
	if err := getJSON(ctx, p.http, url, token, &res); err != nil {
		out := check.Fail("the participant rejects the instance's token").WithDetail(err.Error())
		return out.WithRemediation("canton-devkit localnet creds " + s.Name + " --participant " + part.Name)
	}
	return check.Pass("authenticated as %s", res.User.ID).WithEvidence("user", res.User.ID)
}

func checkSynchronizers(ctx context.Context, s *registry.State, part registry.Participant, p instanceProbes) check.Outcome {
	url, token, err := jsonAPI(s, part, "/v2/state/connected-synchronizers")
	if err != nil {
		return check.Fail("cannot list connected synchronizers").WithDetail(redactLedgerJWTs(err).Error())
	}
	var res struct {
		ConnectedSynchronizers []struct {
			Alias string `json:"synchronizerAlias"`
			ID    string `json:"synchronizerId"`
		} `json:"connectedSynchronizers"`
	}
	if err := getJSON(ctx, p.http, url, token, &res); err != nil {
		return check.Fail("cannot list connected synchronizers").WithDetail(err.Error())
	}
	connected := make([]string, 0, len(res.ConnectedSynchronizers))
	for _, c := range res.ConnectedSynchronizers {
		connected = append(connected, c.Alias)
	}
	want := part.Synchronizers
	if len(want) == 0 {
		want = []string{registry.GlobalSynchronizerAlias}
	}
	var missing []string
	for _, alias := range want {
		if !slices.Contains(connected, alias) {
			missing = append(missing, alias)
		}
	}
	slices.Sort(connected)
	if len(missing) > 0 {
		return check.Fail("not connected to %s", strings.Join(missing, ", ")).
			WithDetail("connected: "+strings.Join(connected, ", ")).
			WithEvidence("connected", strings.Join(connected, ","))
	}
	return check.Pass("connected to %s", strings.Join(connected, ", ")).WithEvidence("connected", strings.Join(connected, ","))
}

func checkReadyz(ctx context.Context, s *registry.State, part registry.Participant, p instanceProbes) check.Outcome {
	port := part.Ports[registry.PortValidatorAdmin]
	url := "http://" + net.JoinHostPort(checkHost(s), strconv.Itoa(port)) + "/api/validator/readyz"
	if err := getJSON(ctx, p.http, url, "", nil); err != nil {
		return check.Fail("the validator app is not ready").WithDetail(err.Error()).WithEvidence("url", url)
	}
	return check.Pass("ready")
}

func checkUI(ctx context.Context, s *registry.State, e types.Endpoint, p instanceProbes) check.Outcome {
	probe := []types.Endpoint{e}
	p.ui(ctx, s, probe)
	switch probe[0].Reachability {
	case types.ReachabilityOK:
		return check.Pass("%s answers", probe[0].URL)
	case types.ReachabilityUnreachable:
		return check.Warn("%s does not answer", probe[0].URL).WithDetail(probe[0].ReachabilityDetail)
	}
	return check.Skip("not probed")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func RunCheck(ctx context.Context, out, errw io.Writer, opts CheckOptions) int {
	name, err := resolveInstanceName(opts.Name)
	if err != nil {
		_, _ = fmt.Fprintln(errw, err)
		return ExitUserError
	}
	deadline := time.Now().Add(opts.Wait)
	for {
		report, err := CollectCheck(ctx, name, opts.CheckRequest)
		var unknown *check.UnknownSelectorError
		switch {
		case errors.Is(err, registry.ErrNotFound):
			_, _ = fmt.Fprintf(errw, "instance %q not registered\n", name)
			return ExitUserError
		case errors.As(err, &unknown):
			_, _ = fmt.Fprintln(errw, err)
			return ExitUserError
		case err != nil:
			_, _ = fmt.Fprintln(errw, err)
			return ExitRuntimeFailure
		}
		failed := check.Failed(report, opts.Strict)
		if !failed || opts.Wait <= 0 || !time.Now().Before(deadline) {
			if werr := check.Write(out, opts.Format, report); werr != nil {
				_, _ = fmt.Fprintln(errw, werr)
				return ExitRuntimeFailure
			}
			recordCheckFailures(report)
			switch {
			case !failed:
				return ExitSuccess
			case opts.Wait > 0:
				return ExitTimeout
			}
			return ExitCheckFailed
		}
		_, _ = fmt.Fprintf(errw, "%s: %d failed, retrying until %s\n", name, report.Summary.Failed, deadline.Format(time.TimeOnly))
		select {
		case <-ctx.Done():
			_, _ = fmt.Fprintln(errw, ctx.Err())
			return ExitTimeout
		case <-time.After(checkRetryInterval):
		}
	}
}

func recordCheckFailures(r types.CheckReport) {
	for _, res := range r.Results {
		if res.Status == types.CheckFail {
			telemetry.Inc("dpm/check_fail", TelemetryCheckID(res.ID))
		}
	}
}

func TelemetryCheckID(id string) string {
	parts := strings.Split(id, ".")
	switch {
	case len(parts) <= 2:
		return id
	case parts[0] == "participant" || parts[0] == "validator":
		return parts[0] + "." + parts[len(parts)-1]
	}
	return parts[0] + "." + parts[1]
}
