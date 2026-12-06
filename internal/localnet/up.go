package localnet

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/buildinfo"
	"github.com/bitdynamics-ab/canton-devkit/internal/docker"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/containers"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/provision"
	"github.com/bitdynamics-ab/canton-devkit/internal/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/splice"
	"github.com/bitdynamics-ab/canton-devkit/internal/telemetry"
	"github.com/bitdynamics-ab/canton-devkit/internal/topology"
	"github.com/bitdynamics-ab/canton-devkit/internal/ui/term"
)

// Exit codes. Stable across releases — scripts can depend on them.
const (
	ExitSuccess        = 0
	ExitUserError      = 1
	ExitPreflightFail  = 2
	ExitTimeout        = 3
	ExitRuntimeFailure = 4
	ExitCheckFailed    = 5
)

type ExitCodeError int

func (e ExitCodeError) Error() string { return fmt.Sprintf("exit code %d", int(e)) }

func AsExitError(code int) error {
	if code == 0 {
		return nil
	}
	return ExitCodeError(code)
}

type composeOps interface {
	Up(ctx context.Context) error
	UpExcept(ctx context.Context, excluded ...string) error
	WaitForHealthy(ctx context.Context) error
	synchronizerBootstrapper
}

type UpOptions struct {
	Name    string
	Version string

	AllowUncurated bool

	Profiles []string

	ObservabilityMode ObservabilityMode

	PortBase int

	Topology *TopologyInput

	SkipProvision bool

	SkipVerify bool

	ApplyRestart bool

	Recreate bool

	IgnoreRemote bool

	SkipPreflight bool

	FetchFn   func(ctx context.Context, v splice.Version, cacheRoot string, out io.Writer) (string, error)
	NewRunner func(projectName string, composeFiles, envFiles, env []string, workDir string, logw io.Writer) composeOps
}

func UpOptionsFromRequest(req types.CreateInstanceRequest) *UpOptions {
	opts := &UpOptions{
		Name:              req.Name,
		Version:           req.Version,
		AllowUncurated:    req.AllowUncurated,
		Profiles:          req.Profiles,
		PortBase:          req.PortBase,
		ObservabilityMode: ObservabilityMode(req.ObservabilityMode),
		SkipProvision:     req.SkipProvision,
		SkipVerify:        req.SkipVerify,
		IgnoreRemote:      req.IgnoreRemote,
	}
	if req.TopologyYAML != "" {
		opts.Topology = &TopologyInput{YAML: []byte(req.TopologyYAML), Project: topology.CurrentProject()}
		if req.TopologyBaseDir != "" {
			opts.Topology.Dirs = []string{req.TopologyBaseDir}
		}
	}
	return opts
}

func ValidateName(name string) error {
	if name == "" {
		return fmt.Errorf("--name is required")
	}
	if err := registry.ValidateName(name); err != nil {
		return fmt.Errorf("--name %w", err)
	}
	return nil
}

func RunUp(ctx context.Context, prog Progress, opts *UpOptions) int {
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := ValidateProfiles(opts.Profiles); err != nil {
		prog.FailStep(StepResolveVersion, err.Error(), nil)
		return ExitUserError
	}

	startedAt := time.Now()
	masker, _ := prog.(SecretMasker)
	reporter, _ := prog.(ResultReporter)
	timer := newStepTimer(prog)
	prog = timer

	existing, readErr := registry.Read(opts.Name)
	if readErr != nil && !errors.Is(readErr, registry.ErrNotFound) {
		prog.StartStep(StepResolveVersion, "")
		prog.FailStep(StepResolveVersion, fmt.Sprintf(
			"cannot read the registry entry for %q, so up will not overwrite it", opts.Name), readErr)
		return ExitUserError
	}
	run, code := loadTopology(prog, opts, existing)
	if code != ExitSuccess {
		return code
	}
	if err := topologyFlags(opts, run); err != nil {
		prog.StartStep(StepPlan, "")
		prog.FailStep(StepPlan, "Invalid up request", err)
		return ExitUserError
	}

	prog.StartStep(StepResolveVersion, "")
	req := versionRequestFor(opts, existing)
	if run != nil {
		req = run.versionRequest(opts, existing)
	}
	version, fromUpstream, err := splice.ResolveOrUpstream(ctx, req.tag, req.allowUncurated)
	if err != nil {
		prog.FailStep(StepResolveVersion, err.Error(), nil)
		return ExitUserError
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
		prog.FailStep(StepResolveVersion, err.Error(), nil)
		return ExitRuntimeFailure
	}
	resolvedDetail := fmt.Sprintf("splice %s · adapter %s", version.Tag, adapter.MajorVersion())
	if req.reused {
		resolvedDetail += " · kept from the previous up"
	}
	prog.FinishStep(StepResolveVersion, resolvedDetail)
	if existing != nil && !req.reused && existing.SpliceVersion != "" && existing.SpliceVersion != version.Tag {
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

	prog.StartStep(StepAcquireLock, "")
	release, err := registry.Lock(opts.Name)
	if err != nil {
		prog.FailStep(StepAcquireLock, err.Error(), nil)
		return ExitUserError
	}
	defer release()
	prog.FinishStep(StepAcquireLock, "")

	prior, _ := registry.Read(opts.Name)
	if prior != nil {
		if len(opts.Profiles) == 0 {
			managed := adapter.Profiles()
			if run != nil {
				managed = append(managed, MultiSyncProfileName)
			}
			if optIns := subtractProfiles(prior.Profiles, managed); len(optIns) > 0 {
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

	if run != nil {
		if code := run.planFor(prog, opts, prior); code != ExitSuccess {
			return code
		}
	}

	if IsMultiSync(opts.Profiles) && !adapter.SupportsMultiSync() {
		prog.StartStep(StepPreflight, "")
		prog.FailStep(StepPreflight, fmt.Sprintf(
			"the %s profile needs Splice 0.8 or later; %q uses Splice %s",
			MultiSyncProfileName, opts.Name, version.Tag), nil)
		return ExitUserError
	}

	if !opts.SkipPreflight {
		prog.StartStep(StepPreflight, "")
		report := docker.RunPreflight(ctx, docker.Options{
			DataDir:                registry.Root(),
			MinDiskBytes:           docker.DefaultMinDiskBytes,
			MinMemoryBytes:         max(splice.MinMemoryFor(version), run.memory().MinBytes),
			RecommendedMemoryBytes: max(splice.RecommendedMemoryFor(version), run.memory().RecommendedBytes),
		})
		telemetry.Inc("dpm/docker_engine", telemetry.NormEngine(report.DockerEngine))
		telemetry.Inc("dpm/compose_version_bucket", telemetry.ComposeBucket(report.ComposeVersion))
		report.Write(prog.Out())
		if !report.OK() {
			prog.FailStep(StepPreflight,
				"\nPreflight failed. Address the items above and re-run.",
				WithCode(fmt.Errorf("preflight failed"), PreflightCodeFromReport(report)))
			return ExitPreflightFail
		}
		prog.FinishStep(StepPreflight, "")
	}

	prog.StartStep(StepFetchSplice, "")
	cacheRoot := splice.CacheRoot()
	fetch := opts.FetchFn
	if fetch == nil {
		fetch = splice.Fetch
	}
	projectDir, err := fetch(ctx, version, cacheRoot, prog.Out())
	if err != nil {
		if ctx.Err() != nil {
			prog.FailStep(StepFetchSplice, "Interrupted while fetching Splice LocalNet", nil)
			return ExitTimeout
		}
		prog.FailStep(StepFetchSplice,
			fmt.Sprintf("Failed to fetch Splice LocalNet %s", version.Tag), err)
		return ExitRuntimeFailure
	}
	prog.FinishStep(StepFetchSplice, "")

	prog.StartStep(StepPersistState, "")
	var priorPorts map[string]int
	var priorImageDigests map[string]string
	if prior != nil {
		if prior.Status == registry.StatusRunning && !opts.ApplyRestart && !opts.Recreate {
			live, probeErr := LiveContainersExist(ctx, prior.ComposeProject, listProjectContainers)
			if probeErr != nil || live {
				prog.FailStep(StepPersistState, fmt.Sprintf(
					"instance %q is already running — stop it first with "+
						"`localnet down %s`, or bounce it with `localnet restart %s`",
					opts.Name, opts.Name, opts.Name), probeErr)
				return ExitUserError
			}
			prog.Warn(fmt.Sprintf(
				"registry says %q is running, but Docker has no running containers "+
					"for project %s; treating it as stopped",
				opts.Name, prior.ComposeProject))
		}
		if opts.Recreate {
			prog.Warn(fmt.Sprintf("--recreate: removing the containers and volumes of %q, including its ledger data", opts.Name))
			if err := removeProject(ctx, prior.ComposeProject); err != nil {
				prog.FailStep(StepPersistState, fmt.Sprintf("Failed to remove the containers and volumes of %q", opts.Name), err)
				return ExitRuntimeFailure
			}
		} else if opts.ApplyRestart || unfinished(prior.Status) {
			if live, _ := LiveContainersExist(ctx, prior.ComposeProject, listProjectContainers); live {
				why := fmt.Sprintf("the last operation on %q did not finish", opts.Name)
				if opts.ApplyRestart {
					why = "--apply-restart recreates the containers"
				}
				prog.Warn(why + "; stopping them before starting again (volumes are kept)")
				if err := stopProjectContainers(ctx, prior.ComposeProject); err != nil {
					prog.FailStep(StepPersistState, fmt.Sprintf("Failed to stop the containers left by the last operation on %q", opts.Name), err)
					return ExitRuntimeFailure
				}
			}
		}
		priorPorts = prior.Ports
		if prior.SpliceVersion == version.Tag {
			priorImageDigests = prior.ImageDigests
		}
	}

	dataDir := registry.DataDirFor(opts.Name)
	containerPrefix := opts.Name + "-"
	enabledProfiles := append(adapter.Profiles(), opts.Profiles...)
	var topology *registry.Topology
	if run != nil {
		if err := run.materialize(dataDir, projectDir); err != nil {
			prog.FailStep(StepPersistState, "Failed to render the topology", err)
			return ExitRuntimeFailure
		}
		enabledProfiles = run.profiles(opts.Profiles)
		topology = run.registryTopology(enabledProfiles)
		if prior != nil && prior.Topology != nil {
			topology.Applied = prior.Topology.Applied
		}
	} else {
		topology = registry.BuiltinTopology(version.Tag, enabledProfiles, nil, nil)
	}
	hostBinding := &registry.HostBinding{Mode: registry.HostBindingLoopback}
	bindIP, err := BindIP(hostBinding)
	if err != nil {
		prog.FailStep(StepPersistState, "Invalid host binding", err)
		return ExitUserError
	}
	overlayPath, err := WriteContainerRenameOverlay(dataDir, containerPrefix, ComposeLabels(opts.Name, topology.Fingerprint), topology.Participants)
	if err != nil {
		prog.FailStep(StepPersistState, "Failed to write container-rename overlay", err)
		return ExitRuntimeFailure
	}

	composeFiles := append([]string(nil), adapter.ComposeFiles()...)
	composeFiles = append(composeFiles, overlayPath)

	loopbackPath, err := WriteLoopbackPortsOverlay(dataDir, topology.Participants, bindIP)
	if err != nil {
		prog.FailStep(StepPersistState, "Failed to write loopback-ports overlay", err)
		return ExitRuntimeFailure
	}
	composeFiles = append(composeFiles, loopbackPath)

	nginxPath, err := WriteNginxVhostOverlay(dataDir, opts.Name, topology.Participants, prog.Err())
	if err != nil {
		prog.FailStep(StepPersistState, "Failed to write nginx-vhost overlay", err)
		return ExitRuntimeFailure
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
				prog.FailStep(StepPersistState,
					"Failed to extract observability overlay", err)
				return ExitRuntimeFailure
			}
			composeFiles = append(composeFiles, overlay)
		}
	}

	hasTokensV2Profile := slices.Contains(opts.Profiles, TokensV2ProfileName)
	if hasTokensV2Profile {
		overlay, err := MaterializeTokensV2Overlay(dataDir, prog.Err())
		if err != nil {
			prog.FailStep(StepPersistState,
				"Failed to extract tokens-v2 overlay", err)
			return ExitRuntimeFailure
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
	state.DevKitVersion = buildinfo.Version()
	state.Status = registry.StatusCreating
	if err := registry.Write(state); err != nil {
		prog.FailStep(StepPersistState, "Failed to write registry state", err)
		return ExitRuntimeFailure
	}

	// Pre-allocate UI host ports. Splice's nginx/swagger/postgres
	// services don't honor TEST_PORT — they only consume the per-service
	// env vars (APP_USER_UI_PORT etc).
	portEnvVars := UIPortEnvVars()
	if wantPrometheus {
		portEnvVars = append(portEnvVars, "PROMETHEUS_HOST_PORT")
	}
	if wantGrafana {
		portEnvVars = append(portEnvVars, "GRAFANA_HOST_PORT")
	}
	var uiOverrides map[string]int
	portBase, portBaseSetting := opts.PortBase, "--port-base"
	if run != nil {
		portBase, portBaseSetting = run.plan.BasePort, "basePort"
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
		var conflict *PortBaseConflict
		if errors.Is(err, ErrPortBusy) || errors.As(err, &conflict) {
			prog.FailStep(StepPersistState,
				fmt.Sprintf("%s\nFree the conflicting process (lsof -i :<port>), pick a different %s, or tear down the "+
					"other instance and re-run `localnet up %s`.", err, portBaseSetting, opts.Name),
				WithCode(err, ErrCodePortsInUse))
			return ExitPreflightFail
		}
		prog.FailStep(StepPersistState, "Failed to allocate UI ports", err)
		return ExitRuntimeFailure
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
	prog.FinishStep(StepPersistState, "")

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
		prog.FailStep(StepPersistState, "Failed to write overlay env", err)
		return ExitRuntimeFailure
	}

	envFiles := append(adapter.EnvFiles(), overlayEnvPath)

	state.OneShotServices = OneShotServicesFor(state)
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
			// docker compose v5 treats CLI --profile as REPLACING (not
			// augmenting) COMPOSE_PROFILES from the env, so an
			// `up --profile tokens-v2` invocation activates only
			// tokens-v2 and every base service (sv / app-provider /
			// app-user / swagger-ui) is filtered out → "no service
			// selected". Merge the adapter's base profiles with the
			// user's opt-ins on the CLI so the union is what docker
			// compose sees. Persisted as state.Profiles above so
			// restart/pause/status replay the identical set.
			Profiles: enabledProfiles,
		}
		state.OneShotServices = detectOneShotServices(ctx, cr, state, prog)
		cr.OneShotServices = state.OneShotServices
		runner = cr
	}

	multiSync := IsMultiSync(enabledProfiles)
	startServices := runner.Up
	if multiSync {
		startServices = func(ctx context.Context) error { return runner.UpExcept(ctx, MultiSyncOneShots()...) }
	}
	prog.StartStep(StepStartServices, "")
	if err := startServices(ctx); err != nil {
		markFailed(state, prog.Err())
		if ctx.Err() != nil {
			prog.FailStep(StepStartServices, "Interrupted while starting services", nil)
			return ExitTimeout
		}
		prog.FailStep(StepStartServices, "Failed to start services", err)
		return ExitRuntimeFailure
	}
	prog.FinishStep(StepStartServices, "")

	prog.StartStep(StepWaitHealthy, "")
	if err := runner.WaitForHealthy(ctx); err != nil {
		markFailed(state, prog.Err())
		if ctx.Err() != nil {
			prog.FailStep(StepWaitHealthy, "Timed out waiting for services", nil)
			return ExitTimeout
		}
		diagCtx, cancelDiag := context.WithTimeout(ctx, 15*time.Second)
		code := diagnoseUnhealthy(diagCtx, state.ComposeProject)
		cancelDiag()
		if code == "" {
			code = ErrCodeContainerUnhealthy
		}
		prog.FailStep(StepWaitHealthy, "Services failed health check",
			WithCode(err, code))
		return ExitRuntimeFailure
	}
	prog.FinishStep(StepWaitHealthy, "")

	if multiSync {
		prog.StartStep(StepBootstrapSynchronizers, "")
		if err := bootstrapSynchronizers(ctx, runner); err != nil {
			markFailed(state, prog.Err())
			if ctx.Err() != nil {
				prog.FailStep(StepBootstrapSynchronizers, "Interrupted while bootstrapping synchronizers", nil)
				return ExitTimeout
			}
			prog.FailStep(StepBootstrapSynchronizers, "The synchronizer bootstrap failed",
				WithCode(err, ErrCodeSynchronizerBootstrap))
			if errors.Is(err, context.DeadlineExceeded) {
				return ExitTimeout
			}
			return ExitRuntimeFailure
		}
		prog.FinishStep(StepBootstrapSynchronizers, "")
	}

	for key, port := range CaptureCantonPorts(ctx, state.ComposeProject, participants.List(state)) {
		state.Ports[key] = port
	}
	if run != nil {
		for key, port := range CaptureValidatorPorts(ctx, state.ComposeProject, participants.List(state)) {
			state.Ports[key] = port
		}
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

	prog.StartStep(StepCaptureJWTs, "")
	if creds := captureCredentials(state, prog.Err()); creds != nil {
		state.Credentials = creds
	}
	if masker != nil {
		for _, c := range state.Credentials {
			masker.Mask(c.JWT)
		}
	}
	provisioning := run != nil && run.provisions(opts)
	skippedDeclared := run != nil && opts.SkipProvision && provision.Declares(run.plan)
	if skippedDeclared {
		prog.Warn("skipped provisioning and verifying the topology's parties, users, wallets, funding and packages (--skip-provision)")
	}
	state.GeneratedFiles = RecordGeneratedFiles(dataDir, append(slices.Clone(composeFiles), overlayEnvPath))
	if !provisioning {
		if err := markRunning(state, run); err != nil {
			markFailed(state, prog.Err())
			prog.FailStep(StepCaptureJWTs, "Could not save the topology plan", WithCode(err, ErrCodeSaveTopology))
			return ExitRuntimeFailure
		}
	}
	state.LastUpTimings = timer.Timings()
	if err := registry.Write(state); err != nil {
		prog.Warn(fmt.Sprintf("services healthy but registry write failed: %s", err))
	}
	prog.FinishStep(StepCaptureJWTs, "")

	if provisioning {
		prog.StartStep(StepProvision, "")
		report, err := run.provision(ctx, prog, state, "")
		if err != nil {
			markFailed(state, prog.Err())
			if ctx.Err() != nil {
				prog.FailStep(StepProvision, "Interrupted while provisioning the topology", nil)
				return ExitTimeout
			}
			prog.FailStep(StepProvision, "Provisioning the topology failed", WithCode(err, ErrCodeProvision))
			return ExitRuntimeFailure
		}
		if err := markRunning(state, run); err != nil {
			markFailed(state, prog.Err())
			prog.FailStep(StepProvision, "Could not save the topology plan", WithCode(err, ErrCodeSaveTopology))
			return ExitRuntimeFailure
		}
		state.LastUpTimings = timer.Timings()
		if err := registry.Write(state); err != nil {
			prog.Warn(fmt.Sprintf("provisioned but registry write failed: %s", err))
		}
		prog.FinishStep(StepProvision, report.Summary())
		_, _ = fmt.Fprintf(prog.Out(), "Provisioned the topology: %s. Report: %s\n", report.Summary(), filepath.Join(run.output.Dir, TopologyProvisionFile))
	}

	if run != nil && !opts.SkipVerify && !skippedDeclared {
		if code := verifyAfterUp(ctx, prog, opts.Name, CheckRequest{StrictBalances: true}); code != ExitSuccess {
			return code
		}
	}

	if hasObservabilityProfile {
		if _, err := RegisterInstanceAndEnsureStack(ctx, state, prog.Err()); err != nil {
			prog.Warn("shared observability: " + err.Error())
		}
	}

	renderWelcome(prog.Out(), opts.Name, version.Tag, state, time.Since(startedAt))

	if reporter != nil {
		if inst, err := CollectStatus(ctx, opts.Name, false); err == nil {
			reporter.Result(inst)
		}
	}
	prog.Done("")
	return ExitSuccess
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

func markRunning(state *registry.State, run *topologyRun) error {
	if run != nil {
		if err := run.saveBaseline(); err != nil {
			return fmt.Errorf("%w; the services are up, but run up again so DevKit records what it applied", err)
		}
		state.Topology.Applied = run.plan.Digest
	}
	state.Status = registry.StatusRunning
	return nil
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
		port, ok := state.Ports[e.key]
		if !ok || !portServed(e.key, ps) {
			continue
		}
		host := "localhost"
		if vh := walletVHostForKey(e.key, name, ps); vh != "" {
			host = vh
		}
		url := fmt.Sprintf("%s://%s:%d", e.scheme, host, port)
		endpoints = append(endpoints, term.Endpoint{
			Category: e.category,
			Label:    e.label,
			URL:      url,
			External: e.external,
		})
	}

	tryNext := []term.NextStep{
		{Label: "Status", Command: fmt.Sprintf("canton-devkit localnet status %s", name)},
		{Label: "Env", Command: fmt.Sprintf("eval $(canton-devkit localnet env %s)", name)},
		{Label: "Live ACS", Command: fmt.Sprintf("canton-devkit localnet contracts watch --name %s", name)},
		{Label: "Upload DAR", Command: fmt.Sprintf("canton-devkit localnet dar upload <path> --name %s", name)},
		{Label: "Stop", Command: fmt.Sprintf("canton-devkit localnet down %s", name)},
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

// The JVM logs that warning on EVERY startup of a memory-tight
// canton container — it's a JVM config-time advisory, not an OOM
// event. Pattern-matching it would false-positive on every boot
// of a 4 GiB Docker Desktop, AND would false-negative when canton
// actually OOM-kills (the kernel kills the JVM before it can log
// anything; the container restarts and the new JVM's startup log
// has no OOM trace).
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

func PreflightCodeFromReport(r *docker.Report) string {
	for _, c := range r.Results {
		if c.Status != docker.StatusFail {
			continue
		}
		switch c.Name {
		case "Docker CLI":
			return ErrCodeDockerNotInstalled
		case "Docker daemon":
			return ErrCodeDockerDown
		case "Docker Compose v2":
			return ErrCodeComposeMissing
		case "Docker memory":
			return ErrCodeMemoryLow
		case "Disk space":
			return ErrCodeDiskLow
		}
	}
	return ErrCodePreflightFailed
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

type ContainerLister func(ctx context.Context, project string) ([]containers.Info, error)

func LiveContainersExist(ctx context.Context, project string, list ContainerLister) (bool, error) {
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

var removeProject = func(ctx context.Context, project string) error {
	return (&docker.ComposeRunner{ProjectName: project}).Stop(ctx, true)
}

func unfinished(s registry.Status) bool {
	switch s {
	case registry.StatusCreating, registry.StatusFailed, registry.StatusPartial, registry.StatusStopping:
		return true
	}
	return false
}
