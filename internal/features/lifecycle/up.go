package lifecycle

import (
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

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/buildinfo"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/check"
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
)

var runDockerPreflight = docker.RunPreflight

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

	Profiles      []string
	KnownProfiles []string

	ObservabilityMode ObservabilityMode

	PortBase int

	Config       *localnetconfig.Input
	IgnoreRemote bool
	ApplyRestart bool
	Recreate     bool

	SkipProvision bool
	SkipVerify    bool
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
		IgnoreRemote:      req.IgnoreRemote,
		SkipProvision:     req.SkipProvision,
		SkipVerify:        req.SkipVerify,
	}
	if req.ConfigYAML != "" {
		opts.Config = localnetconfig.RequestInput(req.ConfigYAML, req.ConfigBaseDir)
	}
	return opts
}

func RunUp(ctx context.Context, prog progress.Progress, opts *UpOptions) int {
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := ValidateProfiles(opts.Profiles, opts.KnownProfiles); err != nil {
		prog.FailStep(progress.StepResolveVersion, err.Error(), nil)
		return exitcode.ExitUserError
	}

	startedAt := time.Now()
	masker, _ := prog.(progress.SecretMasker)
	reporter, _ := prog.(progress.ResultReporter)
	timer := newStepTimer(prog)
	prog = timer

	existing, readErr := priorState(opts.Name)
	if readErr != nil && !errors.Is(readErr, registry.ErrNotFound) {
		prog.StartStep(progress.StepResolveVersion, "")
		prog.FailStep(progress.StepResolveVersion, unreadableStateRefusal(opts.Name), readErr)
		return exitcode.ExitUserError
	}
	run, code := loadConfig(prog, opts, existing)
	if code != exitcode.ExitSuccess {
		return code
	}
	prog.StartStep(progress.StepResolveVersion, "")
	req := versionRequestFor(opts, existing)
	if run != nil {
		req = run.versionRequest(opts, existing)
	}
	version, fromUpstream, err := splice.ResolveOrUpstream(ctx, req.tag, req.allowUncurated)
	if err != nil {
		prog.FailStep(progress.StepResolveVersion, err.Error(), nil)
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
		prog.FailStep(progress.StepResolveVersion, err.Error(), nil)
		return exitcode.ExitRuntimeFailure
	}
	resolvedDetail := fmt.Sprintf("splice %s · adapter %s", version.Tag, adapter.MajorVersion())
	if req.reused {
		resolvedDetail += " · kept from the previous up"
	}
	prog.FinishStep(progress.StepResolveVersion, resolvedDetail)
	if existing != nil && run == nil && !req.reused && existing.SpliceVersion != "" && existing.SpliceVersion != version.Tag {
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

	prog.StartStep(progress.StepAcquireLock, "")
	release, err := registry.Lock(opts.Name)
	if err != nil {
		prog.FailStep(progress.StepAcquireLock, err.Error(), nil)
		return exitcode.ExitUserError
	}
	defer release()
	if err := opts.refuseOnRecord(); err != nil {
		prog.FailStep(progress.StepAcquireLock, err.Error(), nil)
		return exitcode.ExitUserError
	}
	prog.FinishStep(progress.StepAcquireLock, "")

	prior, _ := priorState(opts.Name)
	if prior != nil {
		if len(opts.Profiles) == 0 {
			managed := adapter.Profiles()
			if run != nil {
				managed = append(managed, multiSyncProfile)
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

	if code := run.planFor(prog, opts.Name, prior, opts.refuseChanges); code != exitcode.ExitSuccess {
		return code
	}

	if code := opts.refuseClaimedPorts(prog, run, prior); code != exitcode.ExitSuccess {
		return code
	}

	if !opts.SkipPreflight {
		prog.StartStep(progress.StepPreflight, "")
		report := runDockerPreflight(ctx, docker.Options{
			DataDir:                registry.Root(),
			MinDiskBytes:           docker.DefaultMinDiskBytes,
			MinMemoryBytes:         max(splice.MinMemoryFor(version), run.memory().MinBytes),
			RecommendedMemoryBytes: max(splice.RecommendedMemoryFor(version), run.memory().RecommendedBytes),
		})
		telemetry.Inc("dpm/docker_engine", telemetry.NormEngine(report.DockerEngine))
		telemetry.Inc("dpm/compose_version_bucket", telemetry.ComposeBucket(report.ComposeVersion))
		report.Write(prog.Out())
		if !report.OK() {
			prog.FailStep(progress.StepPreflight,
				"\nPreflight failed. Address the items above and re-run.",
				progress.WithCode(fmt.Errorf("preflight failed"), preflight.Code(report)))
			return exitcode.ExitPreflightFail
		}
		prog.FinishStep(progress.StepPreflight, "")
	}

	prog.StartStep(progress.StepFetchSplice, "")
	cacheRoot := splice.CacheRoot()
	fetch := opts.FetchFn
	if fetch == nil {
		fetch = splice.Fetch
	}
	projectDir, err := fetch(ctx, version, cacheRoot, prog.Out())
	if err != nil {
		if ctx.Err() != nil {
			prog.FailStep(progress.StepFetchSplice, "Interrupted while fetching Splice LocalNet", nil)
			return exitcode.ExitTimeout
		}
		prog.FailStep(progress.StepFetchSplice,
			fmt.Sprintf("Failed to fetch Splice LocalNet %s", version.Tag), err)
		return exitcode.ExitRuntimeFailure
	}
	prog.FinishStep(progress.StepFetchSplice, "")

	prog.StartStep(progress.StepPersistState, "")
	var priorPorts map[string]int
	var priorImageDigests map[string]string
	var priorParties map[string]registry.PartyRef
	var priorTokens map[string]registry.TokenRef
	var priorIdentity string
	var recreateContainers bool
	if _, err := removeLoaders(ctx, "canton-"+opts.Name); err != nil {
		return failTakeDown(ctx, prog, fmt.Sprintf("Cannot start on the database of %q", opts.Name), err)
	}
	if prior != nil {
		if !opts.ApplyRestart && !opts.startsOver(prior) && (prior.Status == registry.StatusRunning || runsDespitePartial(ctx, prior)) {
			live, probeErr := liveContainersExist(ctx, prior.ComposeProject, listProjectContainers)
			if probeErr != nil || live {
				prog.FailStep(progress.StepPersistState, fmt.Sprintf(
					"instance %q is already running — stop it first with "+
						"`localnet down %s`, or bounce it with `localnet restart %s`",
					opts.Name, opts.Name, opts.Name), probeErr)
				return exitcode.ExitUserError
			}
			prog.Warn(fmt.Sprintf(
				"registry says %q is running, but Docker has no running containers "+
					"for project %s; treating it as stopped",
				opts.Name, prior.ComposeProject))
		}
		if opts.startsOver(prior) {
			forgetLedger(prior)
		} else if opts.ApplyRestart || unfinished(prior.Status) {
			if code := opts.stopFirst(ctx, prog, prior); code != exitcode.ExitSuccess {
				return code
			}
		}
		priorPorts = prior.Ports
		priorParties = prior.Parties
		priorTokens = prior.Tokens
		priorIdentity = prior.Identity
		recreateContainers = prior.RecreateContainers
		if prior.SpliceVersion == version.Tag {
			priorImageDigests = prior.ImageDigests
		}
	}

	dataDir := registry.DataDirFor(opts.Name)
	containerPrefix := opts.Name + "-"
	enabledProfiles := append(adapter.Profiles(), opts.Profiles...)
	topology := registry.BuiltinTopology(version.Tag, enabledProfiles, nil, nil)
	if run != nil {
		if err := run.materialize(dataDir, projectDir); err != nil {
			prog.FailStep(progress.StepPersistState, "Failed to write the files of the LocalNet config", err)
			return exitcode.ExitRuntimeFailure
		}
		enabledProfiles = run.profiles(opts.Profiles)
		topology = run.registryTopology(enabledProfiles, prior)
	}
	hostBinding := &registry.HostBinding{Mode: registry.HostBindingLoopback}
	bindIP, err := hostBindIP(hostBinding)
	if err != nil {
		prog.FailStep(progress.StepPersistState, "Invalid host binding", err)
		return exitcode.ExitUserError
	}
	overlayPath, err := WriteContainerRenameOverlay(dataDir, containerPrefix, composeLabels(opts.Name, topology.Fingerprint), topology.Participants)
	if err != nil {
		prog.FailStep(progress.StepPersistState, "Failed to write container-rename overlay", err)
		return exitcode.ExitRuntimeFailure
	}

	composeFiles := append([]string(nil), adapter.ComposeFiles()...)
	composeFiles = append(composeFiles, overlayPath)

	loopbackPath, err := WriteLoopbackPortsOverlay(dataDir, topology.Participants, bindIP)
	if err != nil {
		prog.FailStep(progress.StepPersistState, "Failed to write loopback-ports overlay", err)
		return exitcode.ExitRuntimeFailure
	}
	composeFiles = append(composeFiles, loopbackPath)

	nginxPath, err := WriteNginxVhostOverlay(dataDir, opts.Name, topology.Participants, prog.Err())
	if err != nil {
		prog.FailStep(progress.StepPersistState, "Failed to write nginx-vhost overlay", err)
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
				prog.FailStep(progress.StepPersistState,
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
			prog.FailStep(progress.StepPersistState,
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
	state.Identity = priorIdentity
	state.RecreateContainers = recreateContainers
	state.Tokens = priorTokens
	if priorParties != nil {
		state.Parties = priorParties
	}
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
	maps.Copy(state.Ports, priorPorts)
	state.AlphaProtocolEnabled = adapter.SupportsAlphaProtocol()
	state.Topology = topology
	state.HostBinding = hostBinding
	state.DevKitVersion = buildinfo.Version()
	state.RemovalPending = prior != nil && opts.startsOver(prior)
	state.Status = registry.StatusCreating
	if err := registry.Write(state); err != nil {
		prog.FailStep(progress.StepPersistState, "Failed to write registry state", err)
		return exitcode.ExitRuntimeFailure
	}
	if state.RemovalPending {
		if code := opts.removeFirst(ctx, prog, state); code != exitcode.ExitSuccess {
			return code
		}
	}

	portEnvVars := uiPortEnvVars(wantPrometheus, wantGrafana)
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
		markFailed(state, prog.Err())
		var conflict *PortBaseConflict
		if errors.Is(err, ErrPortBusy) || errors.As(err, &conflict) {
			prog.FailStep(progress.StepPersistState,
				fmt.Sprintf("%s\nFree the conflicting process (lsof -i :<port>), pick a different %s, or tear down the "+
					"other instance and re-run `%s`.", err, portBaseSetting, opts.command()),
				progress.WithCode(err, ErrCodePortsInUse))
			return exitcode.ExitPreflightFail
		}
		prog.FailStep(progress.StepPersistState, "Failed to allocate UI ports", err)
		return exitcode.ExitRuntimeFailure
	}
	state.Ports = adapter.EndpointMap()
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
	if err := registry.Write(state); err != nil {
		prog.FailStep(progress.StepPersistState, "Failed to write registry state", err)
		return exitcode.ExitRuntimeFailure
	}
	prog.FinishStep(progress.StepPersistState, "")

	params := splice.InstanceParams{
		Name:            opts.Name,
		Identity:        state.Identity,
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
		prog.FailStep(progress.StepPersistState, "Failed to write overlay env", err)
		return exitcode.ExitRuntimeFailure
	}

	envFiles := append(adapter.EnvFiles(), overlayEnvPath)

	state.OneShotServices = oneShotServicesFor(state)
	bootstrapOnly := bootstrapServices(enabledProfiles)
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
			NotAwaited:   bootstrapOnly,
		}
		state.OneShotServices = detectOneShotServices(ctx, cr, state, prog)
		cr.OneShotServices = state.OneShotServices
		runner = cr
	}

	startServices := runner.Up
	if len(bootstrapOnly) > 0 {
		startServices = func(ctx context.Context) error { return runner.UpExcept(ctx, bootstrapOnly...) }
	}
	prog.StartStep(progress.StepStartServices, "")
	if code := run.recordStart(prog, state); code != exitcode.ExitSuccess {
		return code
	}
	if err := startServices(ctx); err != nil {
		markFailed(state, prog.Err())
		if ctx.Err() != nil {
			prog.FailStep(progress.StepStartServices, "Interrupted while starting services", nil)
			return exitcode.ExitTimeout
		}
		prog.FailStep(progress.StepStartServices, "Failed to start services", err)
		return exitcode.ExitRuntimeFailure
	}
	if state.RecreateContainers {
		state.RecreateContainers = false
		if err := registry.Write(state); err != nil {
			prog.Warn(fmt.Sprintf("services started but registry write failed: %s", err))
		}
	}
	prog.FinishStep(progress.StepStartServices, "")

	prog.StartStep(progress.StepWaitHealthy, "")
	if err := runner.WaitForHealthy(ctx); err != nil {
		markFailed(state, prog.Err())
		if ctx.Err() != nil {
			prog.FailStep(progress.StepWaitHealthy, "Timed out waiting for services", nil)
			return exitcode.ExitTimeout
		}
		diagCtx, cancelDiag := context.WithTimeout(ctx, 15*time.Second)
		code := diagnoseUnhealthy(diagCtx, state.ComposeProject)
		cancelDiag()
		if code == "" {
			code = ErrCodeContainerUnhealthy
		}
		prog.FailStep(progress.StepWaitHealthy, "Services failed health check",
			progress.WithCode(err, code))
		return exitcode.ExitRuntimeFailure
	}
	prog.FinishStep(progress.StepWaitHealthy, "")

	if len(bootstrapOnly) > 0 {
		prog.StartStep(progress.StepBootstrapSynchronizers, "")
		if err := bootstrapSynchronizers(ctx, runner); err != nil {
			markFailed(state, prog.Err())
			if ctx.Err() != nil {
				prog.FailStep(progress.StepBootstrapSynchronizers, "Interrupted while bootstrapping synchronizers", nil)
				return exitcode.ExitTimeout
			}
			prog.FailStep(progress.StepBootstrapSynchronizers, "The synchronizer bootstrap failed",
				progress.WithCode(err, ErrCodeSynchronizerBootstrap))
			if errors.Is(err, context.DeadlineExceeded) {
				return exitcode.ExitTimeout
			}
			return exitcode.ExitRuntimeFailure
		}
		state.SynchronizersBootstrapped = true
		prog.FinishStep(progress.StepBootstrapSynchronizers, "")
	}

	maps.Copy(state.Ports, CaptureInstancePorts(ctx, state))

	if digests := CaptureImageDigests(ctx, state.ComposeProject); len(digests) > 0 {
		if changed := DiffImageDigests(priorImageDigests, digests); len(changed) > 0 {
			prog.Warn(fmt.Sprintf(
				"Splice image digest(s) changed since the last up of %q — a mutable ghcr tag was republished; "+
					"verify this is expected: %s",
				version.Tag, strings.Join(changed, ", ")))
		}
		state.ImageDigests = digests
	}

	prog.StartStep(progress.StepCaptureJWTs, "")
	if creds := captureCredentials(state, prog.Err()); creds != nil {
		state.Credentials = creds
	}
	if masker != nil {
		for _, c := range state.Credentials {
			masker.Mask(c.JWT)
		}
	}
	provisioning := run.provisions(opts)
	if !provisioning {
		if err := run.markRunning(state); err != nil {
			return failSavedPlan(prog, progress.StepCaptureJWTs, state, err)
		}
	}
	prog.FinishStep(progress.StepCaptureJWTs, "")
	if run.declaresItems() && opts.SkipProvision {
		prog.Warn("skipped provisioning and verifying the parties, users, wallets, Amulet balances and packages of the LocalNet config (--skip-provision)")
	}
	state.GeneratedFiles = recordGeneratedFiles(dataDir, append(slices.Clone(composeFiles), overlayEnvPath))
	state.LastUpTimings = timer.Timings()
	if err := registry.Write(state); err != nil {
		prog.Warn(fmt.Sprintf("services healthy but registry write failed: %s", err))
	}

	if provisioning {
		if code := run.provisionStep(ctx, prog, state); code != exitcode.ExitSuccess {
			return code
		}
		state.LastUpTimings = timer.Timings()
		if err := registry.Write(state); err != nil {
			prog.Warn(fmt.Sprintf("provisioned but registry write failed: %s", err))
		}
	}

	if hasObservabilityProfile {
		if _, err := RegisterInstanceAndEnsureStack(ctx, state, prog.Err()); err != nil {
			prog.Warn("shared observability: " + err.Error())
		}
	}

	if run.verifies(opts) {
		if code := verifyStep(ctx, prog, opts.Name, check.Request{StrictBalances: true}); code != exitcode.ExitSuccess {
			return code
		}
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
		_, url := endpointURL(e.key, e.scheme, name, state.Ports, participants.List(state))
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

func unfinished(s registry.Status) bool {
	switch s {
	case registry.StatusCreating, registry.StatusFailed, registry.StatusPartial, registry.StatusStopping:
		return true
	}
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
