package lifecycle

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/invocation"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/buildinfo"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/containers"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/docker"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/preflight"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/telemetry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/term"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/uiports"
)

type composeOps interface {
	Up(ctx context.Context) error
	WaitForHealthy(ctx context.Context) error
}

type UpOptions struct {
	Name    string
	Version string

	AllowUncurated bool

	Profiles      []string
	KnownProfiles []string

	ObservabilityMode ObservabilityMode

	PortBase int

	Config *localnetconfig.Input

	SkipPreflight bool

	FetchFn   func(ctx context.Context, v splice.Version, cacheRoot string, out io.Writer) (string, error)
	NewRunner func(projectName string, composeFiles, envFiles, env []string, workDir string, logw io.Writer) composeOps
}

func upOptionsFromRequest(req types.CreateInstanceRequest, knownProfiles []string) *UpOptions {
	opts := &UpOptions{
		Name:              req.Name,
		Version:           req.Version,
		AllowUncurated:    req.AllowUncurated,
		Profiles:          req.Profiles,
		KnownProfiles:     knownProfiles,
		PortBase:          req.PortBase,
		ObservabilityMode: ObservabilityMode(req.ObservabilityMode),
	}
	if req.ConfigYAML != "" {
		opts.Config = &localnetconfig.Input{YAML: []byte(req.ConfigYAML), Project: localnetconfig.CurrentProject()}
		if req.ConfigBaseDir != "" {
			opts.Config.Dirs = []string{req.ConfigBaseDir}
		}
	}
	return opts
}

func RunUp(ctx context.Context, prog progress.Progress, opts *UpOptions) int {
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := ValidateProfiles(opts.Profiles, opts.KnownProfiles); err != nil {
		prog.FailStep(stepResolveVersion, err.Error(), nil)
		return exitcode.ExitUserError
	}

	startedAt := time.Now()
	masker, _ := prog.(progress.SecretMasker)
	reporter, _ := prog.(progress.ResultReporter)
	timer := newStepTimer(prog)
	prog = timer

	prog.StartStep(stepResolveVersion, "")
	existing, readErr := registry.Read(opts.Name)
	if readErr != nil && !errors.Is(readErr, registry.ErrNotFound) {
		prog.FailStep(stepResolveVersion, unreadableStateRefusal(opts.Name), readErr)
		return exitcode.ExitUserError
	}
	run, err := loadConfig(opts, existing)
	if err != nil {
		prog.FailStep(stepResolveVersion, err.Error(), nil)
		return exitcode.ExitUserError
	}
	req := versionRequestFor(opts, existing)
	if run != nil {
		for _, w := range run.warnings {
			prog.Warn(w)
		}
		req = run.versionRequest(opts, existing)
	}
	version, fromUpstream, err := splice.ResolveOrUpstream(ctx, req.tag, req.allowUncurated)
	if err != nil {
		prog.FailStep(stepResolveVersion, err.Error(), nil)
		return exitcode.ExitUserError
	}
	if fromUpstream {
		prog.Warn(fmt.Sprintf(
			"using uncurated Splice tag %q (resolved upstream to commit %s); not tested by DevKit",
			version.Tag, shortSHA(version.Commit)))
	}
	if version.IsAlpha() {
		prog.Warn(fmt.Sprintf(
			"selecting alpha-channel Splice %q (pre-release; expect upstream resets and additional configuration — see docs/versions.md)",
			version.Tag))
	}
	adapter, err := adapterFor(version)
	if err != nil {
		prog.FailStep(stepResolveVersion, err.Error(), nil)
		return exitcode.ExitUserError
	}
	if used := adapter.MajorVersion(); used != version.Major {
		prog.Warn(splice.UnknownLineWarning(version.Major, used))
	}
	resolvedDetail := fmt.Sprintf("splice %s · adapter %s", version.Tag, adapter.MajorVersion())
	if req.reused {
		resolvedDetail += " · kept from the previous up"
	}
	prog.FinishStep(stepResolveVersion, resolvedDetail)
	if existing != nil && !localnetconfig.NeverStarted(existing) && !req.reused && existing.SpliceVersion != "" && existing.SpliceVersion != version.Tag {
		prog.Warn(fmt.Sprintf(
			"%q was created with Splice %s; starting it with Splice %s reuses that instance's database, "+
				"which may not start under a different Postgres or Canton version. "+
				"Run `localnet remove %s` first for a fresh instance",
			opts.Name, existing.SpliceVersion, version.Tag, opts.Name))
	}

	keptNote := ""
	if req.reused {
		keptNote = ", kept from the previous up"
	}
	_, _ = fmt.Fprintf(prog.Out(), "Starting Canton LocalNet %q (Splice %s%s, adapter %s)...\n",
		opts.Name, version.Tag, keptNote, adapter.MajorVersion())

	prog.StartStep(stepAcquireLock, "")
	release, err := registry.Lock(opts.Name)
	if err != nil {
		prog.FailStep(stepAcquireLock, err.Error(), nil)
		return exitcode.ExitUserError
	}
	defer release()
	prior, rerr := registry.Read(opts.Name)
	if run != nil && !sameConfig(existing, prior) {
		prog.FailStep(stepAcquireLock, fmt.Sprintf("instance %q changed while up was starting; run up again", opts.Name), nil)
		return exitcode.ExitUserError
	}
	prog.FinishStep(stepAcquireLock, "")

	if rerr == nil {
		if len(opts.Profiles) == 0 {
			managed := adapter.Profiles()
			if run != nil {
				managed = append(managed, registry.TopologyProfileMultiSync)
			}
			if optIns := subtractProfiles(savedProfiles(prior), managed); len(optIns) > 0 {
				opts.Profiles = optIns
				prog.Warn(fmt.Sprintf(
					"re-enabling profiles from the previous up of %q: %s "+
						"(pass --profile explicitly to change the set)",
					opts.Name, strings.Join(optIns, ", ")))
			}
		}
		if opts.ObservabilityMode == "" && prior.ObservabilityMode != "" {
			opts.ObservabilityMode = ObservabilityMode(prior.ObservabilityMode)
		}
	}

	if !opts.SkipPreflight {
		prog.StartStep(progress.StepPreflight, "")
		report := docker.RunPreflight(ctx, docker.Options{
			DataDir:                registry.Root(),
			MinDiskBytes:           docker.DefaultMinDiskBytes,
			MinMemoryBytes:         max(splice.MinMemoryFor(version), run.memory().MinBytes),
			RecommendedMemoryBytes: max(splice.RecommendedMemoryFor(version), run.memory().RecommendedBytes),
		})
		telemetry.RecordDocker(report.DockerEngine, report.ComposeVersion)
		report.Write(prog.Out())
		if !report.OK() {
			prog.FailStep(progress.StepPreflight,
				"\nPreflight failed. Address the items above and re-run.",
				progress.WithCode(fmt.Errorf("preflight failed"), preflight.Code(report)))
			return exitcode.ExitPreflightFail
		}
		prog.FinishStep(progress.StepPreflight, "")
	}

	if rerr == nil && refuseRunning(ctx, prog, prior) {
		return exitcode.ExitUserError
	}

	if code := run.preparePackages(ctx, prog); code != exitcode.ExitSuccess {
		return code
	}

	prog.StartStep(stepFetchSplice, "")
	cacheRoot := splice.CacheRoot()
	fetch := opts.FetchFn
	if fetch == nil {
		fetch = splice.Fetch
	}
	projectDir, err := fetch(ctx, version, cacheRoot, prog.Out())
	if err != nil {
		if ctx.Err() != nil {
			prog.FailStep(stepFetchSplice, "Interrupted while fetching Splice LocalNet", nil)
			return exitcode.ExitTimeout
		}
		prog.FailStep(stepFetchSplice,
			fmt.Sprintf("Failed to fetch Splice LocalNet %s", version.Tag), err)
		return exitcode.ExitRuntimeFailure
	}
	prog.FinishStep(stepFetchSplice, "")

	prog.StartStep(stepPersistState, "")
	var priorPorts map[string]int
	var priorImageDigests map[string]string
	var priorParties map[string]registry.PartyRef
	var priorTokens map[string]registry.TokenRef
	if prior, err := registry.Read(opts.Name); err == nil {
		if unfinished(prior.Status) {
			if err := stopLeftoverContainers(ctx, prog, prior); err != nil {
				prog.FailStep(stepPersistState, fmt.Sprintf(
					"Could not clear the containers left by the last operation on %q", opts.Name), err)
				return exitcode.ExitRuntimeFailure
			}
		}
		priorPorts = prior.Ports
		priorParties = prior.Parties
		priorTokens = prior.Tokens
		if prior.SpliceVersion == version.Tag {
			priorImageDigests = prior.ImageDigests
		}
	}

	dataDir := registry.DataDirFor(opts.Name)
	containerPrefix := opts.Name + "-"
	enabledProfiles := append(adapter.Profiles(), opts.Profiles...)
	topology := registry.BuiltinTopology(version.Tag, enabledProfiles, nil, nil)
	if run != nil {
		if err := run.write(dataDir, projectDir); err != nil {
			prog.FailStep(stepPersistState, "Failed to write the files of the LocalNet config", err)
			return exitcode.ExitRuntimeFailure
		}
		enabledProfiles = append(slices.Clone(run.output.Profiles), opts.Profiles...)
		topology = run.topology(enabledProfiles, existing)
	}
	hostBinding := &registry.HostBinding{Mode: registry.HostBindingLoopback}
	bindIP, err := hostBindIP(hostBinding)
	if err != nil {
		prog.FailStep(stepPersistState, "Invalid host binding", err)
		return exitcode.ExitUserError
	}
	overlayPath, err := WriteContainerRenameOverlay(dataDir, containerPrefix, composeLabels(opts.Name, topology.Fingerprint), topology.Participants)
	if err != nil {
		prog.FailStep(stepPersistState, "Failed to write container-rename overlay", err)
		return exitcode.ExitRuntimeFailure
	}

	composeFiles := append([]string(nil), adapter.ComposeFiles()...)
	composeFiles = append(composeFiles, overlayPath)

	loopbackPath, err := WriteLoopbackPortsOverlay(dataDir, topology.Participants, bindIP)
	if err != nil {
		prog.FailStep(stepPersistState, "Failed to write loopback-ports overlay", err)
		return exitcode.ExitRuntimeFailure
	}
	composeFiles = append(composeFiles, loopbackPath)

	nginxPath, err := WriteNginxVhostOverlay(dataDir, opts.Name, topology.Participants, prog.Err())
	if err != nil {
		prog.FailStep(stepPersistState, "Failed to write nginx-vhost overlay", err)
		return exitcode.ExitRuntimeFailure
	}
	composeFiles = append(composeFiles, nginxPath)

	wantPrometheus, wantGrafana := ExpandObservabilityProfiles(opts.Profiles)
	hasObservabilityProfile := wantPrometheus || wantGrafana
	if wantGrafana && !wantPrometheus {
		prog.Warn("--profile grafana enabled without --profile prometheus: " +
			"Grafana will start with no bundled data source. Add " +
			"--profile prometheus, or configure an external Prometheus " +
			"manually before relying on the dashboards.")
	}
	perInstanceOverlay := false
	if hasObservabilityProfile {
		mode := normalizeObservabilityMode(opts.ObservabilityMode)
		sharedReachable := false
		if mode != ObservabilityModePerInstance {
			sharedReachable = sharedStackReachable(ctx, prog.Err())
			if mode == ObservabilityModeShared && !sharedReachable {
				prog.Warn("--observability-mode shared: the host-shared " +
					"observability stack is not reachable; metrics stay " +
					"unavailable until it is.")
			}
		}
		perInstanceOverlay = usePerInstanceOverlay(mode, sharedReachable)
		if perInstanceOverlay {
			overlay, err := MaterializeObservabilityOverlay(dataDir, projectDir, prog.Err())
			if err != nil {
				prog.FailStep(stepPersistState,
					"Failed to extract observability overlay", err)
				return exitcode.ExitRuntimeFailure
			}
			composeFiles = append(composeFiles, overlay)
		}
	}

	hasTokensV2Profile := slices.Contains(opts.Profiles, TokensV2ProfileName)
	if hasTokensV2Profile {
		overlay, err := MaterializeTokensV2Overlay(dataDir, prog.Err())
		if err != nil {
			prog.FailStep(stepPersistState,
				"Failed to extract tokens-v2 overlay", err)
			return exitcode.ExitRuntimeFailure
		}
		composeFiles = append(composeFiles, overlay)
	} else if version.IsAlpha() {
		prog.Warn(fmt.Sprintf(
			"alpha Splice %q selected without --profile %s — Canton "+
				"will not enable initial-protocol-version=35; V2 features "+
				"WILL fail. Re-run with --profile %s to inject the alpha-protocol config.",
			version.Tag, TokensV2ProfileName, TokensV2ProfileName))
	}

	if run != nil && run.output.ComposeFile != "" {
		composeFiles = append(composeFiles, run.output.ComposeFile)
	}

	state := registry.NewState(opts.Name, version.Tag)
	state.ComposeProject = "canton-" + opts.Name
	state.ComposeFiles = composeFiles
	state.Profiles = enabledProfiles
	if hasObservabilityProfile {
		state.ObservabilityMode = string(normalizeObservabilityMode(opts.ObservabilityMode))
	}
	state.DockerNetwork = opts.Name
	state.ContainerPrefix = containerPrefix
	state.ProjectDir = projectDir
	state.DataDir = dataDir
	state.Ports = adapter.EndpointMap()
	state.AlphaProtocolEnabled = adapter.SupportsAlphaProtocol()
	state.Topology = topology
	state.HostBinding = hostBinding
	state.Parties = priorParties
	state.Tokens = priorTokens
	state.DevKitVersion = buildinfo.Version()
	state.Status = registry.StatusCreating
	if err := registry.Write(state); err != nil {
		prog.FailStep(stepPersistState, "Failed to write registry state", err)
		return exitcode.ExitRuntimeFailure
	}

	portEnvVars := uiports.EnvVars()
	if wantPrometheus {
		portEnvVars = append(portEnvVars, "PROMETHEUS_HOST_PORT")
	}
	if wantGrafana {
		portEnvVars = append(portEnvVars, "GRAFANA_HOST_PORT")
	}
	var uiOverrides map[string]int
	portBase, portBaseSetting := opts.PortBase, "--port-base"
	if run != nil {
		portBase, portBaseSetting = run.plan.BasePort, "basePort in the file"
	}
	if portBase > 0 {
		uiOverrides, err = DeriveUIPorts(portEnvVars, portBase)
		if err == nil {
			err = hostPortConflicts(topology.Participants)
		}
	} else {
		uiOverrides, err = ReuseOrAllocateUIPorts(portEnvVars, priorPorts)
	}
	if err != nil {
		state.Ports = map[string]int{}
		maps.Copy(state.Ports, priorPorts)
		markFailed(state, prog.Err())
		var conflict *PortBaseConflict
		if errors.Is(err, ErrPortBusy) || errors.As(err, &conflict) {
			prog.FailStep(stepPersistState,
				fmt.Sprintf("%s\nFree the conflicting process (lsof -i :<port>), pick a different %s, or tear down the "+
					"other instance and re-run `localnet up %s`.", err, portBaseSetting, opts.Name),
				progress.WithCode(err, ErrCodePortsInUse))
			return exitcode.ExitPreflightFail
		}
		prog.FailStep(stepPersistState, "Failed to allocate UI ports", err)
		return exitcode.ExitRuntimeFailure
	}
	state.Ports["app_user_ui"] = uiOverrides["APP_USER_UI_PORT"]
	state.Ports["app_provider_ui"] = uiOverrides["APP_PROVIDER_UI_PORT"]
	state.Ports["sv_ui"] = uiOverrides["SV_UI_PORT"]
	state.Ports["swagger_ui"] = uiOverrides["SWAGGER_UI_PORT"]
	state.Ports["postgres"] = uiOverrides["DB_PORT"]
	if wantPrometheus && perInstanceOverlay {
		state.Ports["prometheus_ui"] = uiOverrides["PROMETHEUS_HOST_PORT"]
	}
	if wantGrafana && perInstanceOverlay {
		state.Ports["grafana_ui"] = uiOverrides["GRAFANA_HOST_PORT"]
	}
	prog.FinishStep(stepPersistState, "")

	params := splice.InstanceParams{
		Name:            opts.Name,
		Version:         version,
		ProjectDir:      projectDir,
		Ephemeral:       true,
		UIPortOverrides: uiOverrides,
		HostBindIP:      bindIP,
	}
	overlayVars := adapter.OverlayEnv(params)
	if run != nil {
		maps.Copy(overlayVars, run.output.OverlayEnv)
	}

	overlayEnvPath, err := WriteOverlayEnv(dataDir, overlayVars)
	if err != nil {
		prog.FailStep(stepPersistState, "Failed to write overlay env", err)
		return exitcode.ExitRuntimeFailure
	}

	envFiles := append(adapter.EnvFiles(), overlayEnvPath)

	state.OneShotServices = oneShotServicesFor(state)
	var runner composeOps
	if opts.NewRunner != nil {
		runner = opts.NewRunner(state.ComposeProject, composeFiles, envFiles, nil, projectDir, prog.Out())
	} else {
		cr := &docker.ComposeRunner{
			ProjectName:  state.ComposeProject,
			ComposeFiles: composeFiles,
			EnvFiles:     envFiles,
			WorkDir:      projectDir,
			LogWriter:    prog.Out(),
			Profiles:     enabledProfiles,
			Build:        hasDedicatedSynchronizers(enabledProfiles),
		}
		state.OneShotServices = detectOneShotServices(ctx, cr, state, prog)
		cr.OneShotServices = state.OneShotServices
		runner = cr
	}

	prog.StartStep(stepStartServices, "")
	state.Topology.ConfigStarted = run != nil
	state.Topology.ConfigPending = run.declaresUsage()
	if err := registry.Write(state); err != nil {
		prog.FailStep(stepStartServices, "Failed to write registry state", err)
		return exitcode.ExitRuntimeFailure
	}
	if err := runner.Up(ctx); err != nil {
		markFailed(state, prog.Err())
		if ctx.Err() != nil {
			prog.FailStep(stepStartServices, "Interrupted while starting services", nil)
			return exitcode.ExitTimeout
		}
		prog.FailStep(stepStartServices, "Failed to start services", err)
		return exitcode.ExitRuntimeFailure
	}
	prog.FinishStep(stepStartServices, "")

	prog.StartStep(stepWaitHealthy, "")
	if err := runner.WaitForHealthy(ctx); err != nil {
		markFailed(state, prog.Err())
		if ctx.Err() != nil {
			prog.FailStep(stepWaitHealthy, "Timed out waiting for services", nil)
			return exitcode.ExitTimeout
		}
		diagCtx, cancelDiag := context.WithTimeout(ctx, 15*time.Second)
		code := diagnoseUnhealthy(diagCtx, state.ComposeProject)
		cancelDiag()
		if code == "" {
			code = ErrCodeContainerUnhealthy
		}
		prog.FailStep(stepWaitHealthy, "Services failed health check",
			progress.WithCode(err, code))
		return exitcode.ExitRuntimeFailure
	}
	prog.FinishStep(stepWaitHealthy, "")

	for key, port := range CaptureCantonPorts(ctx, state.ComposeProject, participants.List(state)) {
		state.Ports[key] = port
	}
	for key, port := range CaptureMetricsPorts(ctx, state.ComposeProject) {
		state.Ports[key] = port
	}

	if digests := CaptureImageDigests(ctx, state.ComposeProject); len(digests) > 0 {
		if changed := DiffImageDigests(priorImageDigests, digests); len(changed) > 0 {
			prog.Warn(fmt.Sprintf(
				"Splice image digest(s) changed since the last up of %q — a mutable ghcr tag was republished; "+
					"verify this is expected: %s",
				version.Tag, strings.Join(changed, ", ")))
		}
		state.ImageDigests = digests
	}

	prog.StartStep(stepCaptureJWTs, "")
	if creds := captureCredentials(state, prog.Err()); creds != nil {
		state.Credentials = creds
	}
	if masker != nil {
		for _, c := range state.Credentials {
			masker.Mask(c.JWT)
		}
	}
	prog.FinishStep(stepCaptureJWTs, "")
	if code := run.apply(ctx, prog, state); code != exitcode.ExitSuccess {
		return code
	}
	state.Status = registry.StatusRunning
	state.GeneratedFiles = recordGeneratedFiles(dataDir, append(slices.Clone(composeFiles), overlayEnvPath))
	state.LastUpTimings = timer.Timings()
	if err := registry.Write(state); err != nil {
		prog.Warn(fmt.Sprintf("services healthy but registry write failed: %s", err))
	}

	if hasObservabilityProfile {
		if _, err := RegisterInstanceAndEnsureStack(ctx, state, prog.Err()); err != nil {
			prog.Warn("shared observability: " + err.Error())
		}
	}

	if code := run.verify(ctx, prog, state); code != exitcode.ExitSuccess {
		return code
	}

	renderWelcome(prog.Out(), opts.Name, version.Tag, state, time.Since(startedAt))

	if reporter != nil {
		if inst, err := CollectStatus(ctx, opts.Name, false); err == nil {
			reporter.Result(inst)
		}
	}
	prog.Done("")
	return exitcode.ExitSuccess
}

func captureCredentials(state *registry.State, errw io.Writer) map[string]registry.Credential {
	ps := participants.List(state)
	inputs := make([]splice.CredentialInputs, 0, len(ps))
	for _, p := range ps {
		in, err := participants.CredentialInputs(state, p)
		if err != nil {
			_, _ = fmt.Fprintf(errw, "Warning: could not read auth env files: %s\n", err)
			return nil
		}
		inputs = append(inputs, in)
	}
	if len(inputs) > 0 {
		_, _ = fmt.Fprintln(errw, splice.DevSecretWarning)
	}
	out := make(map[string]registry.Credential, len(inputs))
	for _, in := range inputs {
		jwt, err := splice.SignToken(in)
		if err != nil {
			_, _ = fmt.Fprintf(errw, "Warning: JWT sign failed for %s: %s\n", in.Participant, err)
			continue
		}
		out[in.Participant] = registry.Credential{
			Role:     in.Participant,
			User:     in.User,
			Audience: in.Audience,
			JWT:      jwt,
		}
	}
	return out
}

func markFailed(state *registry.State, errw io.Writer) {
	state.Status = registry.StatusFailed
	if err := registry.Write(state); err != nil {
		_, _ = fmt.Fprintf(errw, "Warning: could not record failure in registry: %s\n", err)
	}
}

func renderWelcome(out io.Writer, name, spliceVersion string, state *registry.State, elapsed time.Duration) {
	endpoints := []term.Endpoint{}
	ps := participants.List(state)
	for _, e := range orderedEndpointKeys() {
		if _, ok := state.Ports[e.key]; !ok || !portServed(e.key, ps) {
			continue
		}
		_, url := endpointURL(e.key, e.scheme, name, state.Ports, ps)
		endpoints = append(endpoints, term.Endpoint{
			Category: e.category,
			Label:    e.label,
			URL:      url,
			External: e.external,
		})
	}

	tryNext := []term.NextStep{
		{Label: "Status", Command: fmt.Sprintf(invocation.Name()+" localnet status %s", name)},
		{Label: "Env", Command: fmt.Sprintf("eval $("+invocation.Name()+" localnet env %s)", name)},
		{Label: "Live ACS", Command: fmt.Sprintf(invocation.Name()+" localnet contracts watch --name %s", name)},
		{Label: "Upload DAR", Command: fmt.Sprintf(invocation.Name()+" localnet dar upload <path> --name %s", name)},
		{Label: "Stop", Command: fmt.Sprintf(invocation.Name()+" localnet down %s", name)},
	}

	term.WelcomeScreen{
		InstanceName:  name,
		SpliceVersion: spliceVersion,
		Elapsed:       elapsed,
		Endpoints:     endpoints,
		TryNext:       tryNext,
		StatePath:     registry.PathFor(state.Name),
	}.Render(out)
}

func diagnoseUnhealthy(ctx context.Context, project string) string {
	infos, err := containers.List(ctx, project)
	if err != nil {
		return ""
	}
	for _, c := range infos {
		obs := containerObs{
			Service: c.Service,
			State:   c.State,
			Health:  c.Health,
			Status:  c.Status,
		}
		if diagnoseFromObs(obs) == "" && !isRestartingOOM(c.Status) {
			continue
		}
		logCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		body, _ := containers.Logs(logCtx, c.Name, containers.LogsOptions{Tail: 80})
		cancel()
		obs.LogTail = body
		if code := diagnoseFromObs(obs); code != "" {
			return code
		}
	}
	return ""
}

func orderedEndpointKeys() []endpointDisplay {
	return []endpointDisplay{
		{key: "app_user_ui", label: "Wallet (username: app-user)", scheme: "http", category: "WEB UIs", external: true},
		{key: "app_provider_ui", label: "Wallet (username: app-provider)", scheme: "http", category: "WEB UIs", external: true},
		{key: "sv_ui", label: "Wallet (username: super-validator)", scheme: "http", category: "WEB UIs", external: true},
		{key: "swagger_ui", label: "Swagger (OpenAPI)", scheme: "http", category: "WEB UIs", external: true},
		{key: "postgres", label: "Postgres", scheme: "postgresql", category: "INFRASTRUCTURE", external: false},
	}
}

type endpointDisplay struct {
	key      string
	label    string
	scheme   string
	category string
	external bool
}

func shortSHA(s string) string {
	if len(s) <= 7 {
		return s
	}
	return s[:7]
}

func liveContainersExist(ctx context.Context, project string, list func(context.Context, string) ([]containers.Info, error)) (bool, error) {
	if project == "" {
		return false, fmt.Errorf("registry entry has no compose project")
	}
	infos, err := list(ctx, project)
	if err != nil {
		return false, err
	}
	for _, c := range infos {
		switch c.State {
		case "running", "restarting", "paused":
			return true, nil
		}
	}
	return false, nil
}

var stopProjectContainers = func(ctx context.Context, project string) error {
	return (&docker.ComposeRunner{ProjectName: project}).Stop(ctx, false)
}

func stopLeftoverContainers(ctx context.Context, prog progress.Progress, prior *registry.State) error {
	project := cmp.Or(prior.ComposeProject, "canton-"+prior.Name)
	live, err := liveContainersExist(ctx, project, listProjectContainers)
	if err != nil {
		return fmt.Errorf("check for running containers: %w", err)
	}
	if !live {
		return nil
	}
	prog.Warn(fmt.Sprintf(
		"the last operation on %q did not finish; stopping its containers before starting again (data is kept)",
		prior.Name))
	return stopProjectContainers(ctx, project)
}

func unfinished(s registry.Status) bool {
	switch s {
	case registry.StatusCreating, registry.StatusFailed, registry.StatusPartial, registry.StatusStopping:
		return true
	}
	return false
}

func refuseRunning(ctx context.Context, prog progress.Progress, prior *registry.State) bool {
	if prior.Status != registry.StatusRunning && !runsDespitePartial(ctx, prior) {
		return false
	}
	live, err := liveContainersExist(ctx, prior.ComposeProject, listProjectContainers)
	if err != nil || live {
		prog.FailStep(stepPersistState, fmt.Sprintf(
			"instance %q is already running — stop it first with "+
				"`localnet down %s`, or bounce it with `localnet restart %s`",
			prior.Name, prior.Name, prior.Name), err)
		return true
	}
	prog.Warn(fmt.Sprintf(
		"registry says %q is running, but Docker has no running containers "+
			"for project %s; treating it as stopped",
		prior.Name, prior.ComposeProject))
	return false
}

func runsDespitePartial(ctx context.Context, s *registry.State) bool {
	if s.Status != registry.StatusPartial {
		return false
	}
	infos, err := listProjectContainers(ctx, s.ComposeProject)
	if err != nil {
		return false
	}
	health := containerHealth(infos)
	annotateOneShots(health, s)
	return liveStatus(s, health) == registry.StatusRunning
}

type versionRequest struct {
	tag            string
	reused         bool
	allowUncurated bool
}

func versionRequestFor(opts *UpOptions, existing *registry.State) versionRequest {
	req := versionRequest{tag: opts.Version, allowUncurated: opts.AllowUncurated}
	if existing == nil || existing.SpliceVersion == "" {
		return req
	}
	if req.tag == "" {
		req.tag = existing.SpliceVersion
		req.reused = true
	}
	if req.tag == existing.SpliceVersion {
		req.allowUncurated = true
	}
	return req
}
