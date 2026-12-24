package snapshot

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/buildinfo"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/darops"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/interrupt"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/snapshotfile"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/term"
)

var (
	archiver   snapshotfile.Archiver = snapshotfile.DockerArchiver{}
	dialLedger darops.LedgerDialer   = darops.DialLedger
)

func runSnapshot(ctx context.Context, out io.Writer, errw io.Writer, name, dest string) int {
	return runSnapshotWithProgress(ctx, progress.NewOperationTextProgress(out, errw), name, dest)
}

func interrupted(ctx context.Context, operation string) error {
	return fmt.Errorf("the %s was interrupted: %w", operation, context.Cause(ctx))
}

type contextWriter struct {
	ctx context.Context
	io.Writer
}

func (w contextWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	return w.Writer.Write(p)
}

func runSnapshotWithProgress(ctx context.Context, prog progress.Progress, name, dest string) int {
	ctx, stop := interrupt.Context(ctx)
	defer stop()
	out := prog.Out()
	steps := progress.NewOperationSteps(prog)
	fail := func(err error) int {
		if ctx.Err() != nil {
			return steps.Exit(exitcode.ExitTimeout, interrupted(ctx, "snapshot"))
		}
		return steps.Exit(exitcode.ExitRuntimeFailure, err)
	}
	steps.Start(progress.StepPreflight, name)
	release, lockErr := registry.Lock(name)
	if lockErr != nil {
		return steps.Exit(exitcode.ExitUserError, lockErr)
	}
	defer release()

	state, err := registry.ReadWithDataDir(name)
	if err != nil {
		if errors.Is(err, registry.ErrNotFound) {
			return steps.Exit(exitcode.ExitUserError, fmt.Errorf("no LocalNet instance named %q", name))
		}
		return steps.Exit(exitcode.ExitRuntimeFailure, fmt.Errorf("read registry: %w", err))
	}

	if state.Status != registry.StatusRunning {
		return steps.Exitf(exitcode.ExitUserError,
			"instance %q is not running — a database snapshot reads from a live Postgres. "+
				"Run `localnet up %s` first.", name, name)
	}
	header := types.Snapshot{
		Instance:      name,
		SpliceVersion: state.SpliceVersion,
		DevKitVersion: buildinfo.Version(),
	}
	if err := snapshotfile.RecordConfig(state, &header); err != nil {
		return steps.Exit(exitcode.ExitUserError, fmt.Errorf("the snapshot has to hold the LocalNet config of %q: %w", name, err))
	}

	steps.Start(progress.StepQuiesce, state.ComposeProject)
	pg, err := archiver.ResolvePostgres(ctx, state.ComposeProject)
	if err != nil {
		return fail(fmt.Errorf("locate Postgres for %q: %w", state.ComposeProject, err))
	}

	_, _ = fmt.Fprintln(out, term.Step(term.StepCheck, "Reading registry state", state.ComposeProject, ""))

	if err := snapshotfile.RecordIdentity(ctx, state, dialLedger, &header); err != nil {
		_, _ = fmt.Fprintln(prog.Err(), term.Warnc(fmt.Sprintf(
			"warning: the snapshot does not record the participant IDs: %s", err)))
	}

	resume, qErr := archiver.Quiesce(ctx, state.ComposeProject, pg.Container)
	if qErr != nil {
		return fail(fmt.Errorf("quiesce writers: %w", qErr))
	}
	defer resume()
	_, _ = fmt.Fprintln(out, term.Step(term.StepCheck, "Paused writers", "consistent capture", ""))
	_, _ = fmt.Fprintln(out, term.Step(term.StepBusy, "Dumping Postgres", pg.Container, ""))
	steps.Start(progress.StepDumpDatabase, pg.Container)

	tmp := dest + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return steps.Exit(exitcode.ExitRuntimeFailure, fmt.Errorf("create %s: %w", tmp, err))
	}
	renamed := false
	defer func() {
		if !renamed {
			_ = os.Remove(tmp)
		}
	}()

	dumpPath, written, sum, err := snapshotfile.DumpToTemp(ctx, archiver, pg, filepath.Dir(tmp))
	if err != nil {
		_ = f.Close()
		return fail(fmt.Errorf("dump database: %w", err))
	}
	resume()
	defer func() { _ = os.Remove(dumpPath) }()

	header.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	header.Database = &types.SnapshotDatabase{
		Engine:        "postgresql",
		PostgresImage: pg.Image,
		PgDataMount:   pg.DataMount,
		User:          pg.User,
		VolumeSuffix:  pg.VolumeSuffix,
		DatabaseCount: archiver.CountDatabases(ctx, pg.Container, pg.User),
		SizeBytes:     written,
		ContentSHA:    sum,
	}

	steps.Start(progress.StepWriteArchive, dest)
	if err := snapshotfile.Write(contextWriter{ctx: ctx, Writer: f}, header, state, dumpPath, written); err != nil {
		_ = f.Close()
		return fail(err)
	}
	if err := f.Close(); err != nil {
		return steps.Exit(exitcode.ExitRuntimeFailure, fmt.Errorf("close file: %w", err))
	}
	if err := os.Rename(tmp, dest); err != nil {
		return steps.Exit(exitcode.ExitRuntimeFailure, fmt.Errorf("rename %s → %s: %w", tmp, dest, err))
	}
	renamed = true
	steps.Finish(dest)

	_, _ = fmt.Fprintln(out, term.Step(term.StepCheck,
		fmt.Sprintf("Captured %d database(s)", header.Database.DatabaseCount),
		fmt.Sprintf("%d MiB dump", written/1024/1024), ""))
	_, _ = fmt.Fprintln(out)
	_, _ = fmt.Fprintln(out, term.Box(term.BoxBrand,
		fmt.Sprintf("%s Snapshot of %s saved to %s\n%s",
			term.Brandc("✦"),
			term.Bold("\""+name+"\""),
			term.Bold(dest),
			term.Dimc(fmt.Sprintf("%s · run %s to restore.",
				header.CreatedAt,
				term.Textc(fmt.Sprintf("localnet restore %s --from %s", name, snapshotfile.Source{Path: dest}.Argument())))))))
	if reporter, ok := prog.(progress.ResultReporter); ok {
		reporter.Result(header)
	}
	steps.Done(fmt.Sprintf("Snapshot of %q saved to %s", name, dest))
	return exitcode.ExitSuccess
}

type restoredDatabase struct {
	state         registry.State
	config        *snapshotfile.ConfigFiles
	hadConfig     bool
	volume        string
	databaseCount int
}

const (
	configRestored = "restored"
	configRemoved  = "removed"
)

func (r *restoredDatabase) configChange() string {
	switch {
	case r.config != nil:
		return configRestored
	case r.hadConfig:
		return configRemoved
	}
	return ""
}

func runRestore(ctx context.Context, out io.Writer, errw io.Writer, deps Deps, name, src string, force bool) int {
	return runRestoreWithProgress(ctx, progress.NewOperationTextProgress(out, errw), deps, name, snapshotfile.Source{Path: src}, force)
}

func runRestoreWithProgress(ctx context.Context, prog progress.Progress, deps Deps, name string, src snapshotfile.Source, force bool) int {
	_, exit := restoreInstance(ctx, prog, deps, name, src, force)
	return exit
}

func restoreInstance(ctx context.Context, prog progress.Progress, deps Deps, name string, src snapshotfile.Source, force bool) (*restoredDatabase, int) {
	ctx, stop := interrupt.Context(ctx)
	defer stop()
	out := prog.Out()
	steps := progress.NewOperationSteps(prog)
	steps.Start(progress.StepPreflight, name)
	var restored *restoredDatabase
	err := deps.RestoreState(name, func(startLoad func() error) (*registry.State, *snapshotfile.ConfigFiles, error) {
		var err error
		if restored, err = restoreDatabase(ctx, steps, out, name, src, force, startLoad); err != nil {
			return nil, nil, err
		}
		return &restored.state, restored.config, nil
	})
	var exit exitcode.ExitCodeError
	switch {
	case errors.As(err, &exit):
		return nil, int(exit)
	case err != nil && restored == nil:
		return nil, steps.Exit(exitcode.ExitUserError, err)
	case err != nil:
		return nil, steps.Exit(exitcode.ExitRuntimeFailure, afterDeletion(name, fmt.Errorf("register restored instance: %w", err)))
	}

	steps.Finish(restored.volume)
	_, _ = fmt.Fprintln(out, term.Step(term.StepCheck, "Restored database", restored.volume, ""))
	switch restored.configChange() {
	case configRestored:
		_, _ = fmt.Fprintln(out, term.Step(term.StepCheck, "Restored LocalNet config", restored.state.Topology.Source, ""))
	case configRemoved:
		_, _ = fmt.Fprintln(out, term.Step(term.StepCheck, "Removed LocalNet config", "the snapshot has none", ""))
	}
	_, _ = fmt.Fprintln(out)
	_, _ = fmt.Fprintln(out, term.Box(term.BoxBrand,
		fmt.Sprintf("%s Restored %s from %s (%d database(s))\n%s",
			term.Brandc("✦"),
			term.Bold("\""+name+"\""),
			term.Bold(src.String()),
			restored.databaseCount,
			term.Dimc(fmt.Sprintf("Run %s to bring it up.",
				term.Textc(fmt.Sprintf("localnet up %s", name)))))))
	steps.Done(fmt.Sprintf("Restored %q from %s", name, src))
	return restored, exitcode.ExitSuccess
}

func afterDeletion(name string, err error) error {
	return fmt.Errorf("%w. The databases %q had are deleted, and %w", err, name, snapshotfile.RestorePending(name))
}

type loadReader struct {
	io.Reader
	start func() error
}

func (r *loadReader) Read(p []byte) (int, error) {
	if r.start != nil {
		if err := r.start(); err != nil {
			return 0, fmt.Errorf("record that the load started: %w", err)
		}
		r.start = nil
	}
	return r.Reader.Read(p)
}

func restoreDatabase(ctx context.Context, steps *progress.OperationSteps, out io.Writer, name string, src snapshotfile.Source, force bool, startLoad func() error) (*restoredDatabase, error) {
	loading := false
	fail := func(code int, err error) (*restoredDatabase, error) {
		if ctx.Err() != nil {
			code, err = exitcode.ExitTimeout, interrupted(ctx, "restore")
		}
		if loading {
			err = afterDeletion(name, err)
		}
		return nil, exitcode.ExitCodeError(steps.Exit(code, err))
	}
	failf := func(code int, format string, args ...any) (*restoredDatabase, error) {
		return fail(code, fmt.Errorf(format, args...))
	}
	steps.Start(progress.StepValidateArchive, src.String())

	archive, err := snapshotfile.Open(src)
	if err != nil {
		return fail(exitcode.ExitUserError, err)
	}
	defer archive.Close()
	meta := archive.Header
	dataMount, err := snapshotfile.DataMount(meta.Database)
	if err != nil {
		return fail(exitcode.ExitUserError, err)
	}
	embedded, err := archive.State()
	if err != nil {
		return fail(exitcode.ExitUserError, err)
	}
	identity, err := archive.Identity(embedded)
	if err != nil {
		return fail(exitcode.ExitUserError, err)
	}

	_, _ = fmt.Fprintln(out, term.Step(term.StepCheck, "Validated header",
		fmt.Sprintf("schema %d · %d database(s) · captured %s",
			meta.SchemaVersion, meta.Database.DatabaseCount, meta.CreatedAt), ""))

	existing, rerr := registry.Read(name)
	if rerr != nil && !errors.Is(rerr, registry.ErrNotFound) {
		return fail(exitcode.ExitRuntimeFailure, fmt.Errorf("read existing registry state for %q: %w", name, rerr))
	}
	if existing == nil {
		return failf(exitcode.ExitUserError,
			"instance %q not found — restore loads into an existing instance's "+
				"data volume. Run `localnet up %s` first, then restore.", name, name)
	}
	if existing.Status == registry.StatusRunning {
		return fail(exitcode.ExitUserError, fmt.Errorf(
			"instance %q is running — run `localnet down %s` first", name, name))
	}
	if existing.SpliceVersion != meta.SpliceVersion && !force {
		return failf(exitcode.ExitUserError,
			"Splice version mismatch: existing instance is %s, snapshot is %s. "+
				"Pass --force to override.", existing.SpliceVersion, meta.SpliceVersion)
	}
	captured := cmp.Or(meta.Fingerprint, snapshotfile.Fingerprint(embedded))
	if have := snapshotfile.Fingerprint(existing); have != captured && !force {
		return failf(exitcode.ExitUserError,
			"topology mismatch: instance %q has topology fingerprint %s, the snapshot %s. "+
				"A restore deletes every database of the instance, also the ones the snapshot does not have. "+
				"Pass --force to override; %q then has the topology and the LocalNet config of the snapshot, "+
				"or no config if the snapshot has none.", name, have, captured, name)
	}

	toWrite := *embedded
	toWrite.Name = name
	toWrite.Identity = identity
	toWrite.Status = registry.StatusStopped
	toWrite.Ports = existing.Ports
	toWrite.ComposeProject = existing.ComposeProject
	toWrite.DockerNetwork = existing.DockerNetwork
	toWrite.ContainerPrefix = existing.ContainerPrefix
	volume, err := snapshotfile.DataVolume(toWrite.ComposeProject, meta.Database)
	if err != nil {
		return fail(exitcode.ExitUserError, err)
	}
	if embedded.Name != "" && embedded.Name != name {
		_, _ = fmt.Fprintf(out, "The snapshot was taken from %q; %q keeps its party hints and participant IDs.\n",
			embedded.Name, name)
	}

	running, err := archiver.AnyContainerRunning(ctx, toWrite.ComposeProject)
	if err != nil {
		return fail(exitcode.ExitRuntimeFailure, fmt.Errorf("cannot tell whether the containers of %q run: %w", name, err))
	}
	if running {
		return fail(exitcode.ExitUserError, fmt.Errorf(
			"instance %q still has running containers — run `localnet down %s` first", name, name))
	}

	dump, err := archive.Dump()
	if err != nil {
		return fail(exitcode.ExitUserError, err)
	}
	volAvail, volAvailErr := archiver.VolumeStorageAvailableBytes(ctx)
	if volAvailErr != nil {
		volAvail, _ = availableDiskBytes(filepath.Dir(src.Path))
	}
	if volAvail > 0 {
		need := dump.Size + dump.Size/2
		if volAvail < uint64(need) {
			return failf(exitcode.ExitUserError,
				"insufficient disk space to restore: dump is ~%d MiB (needs ~%d MiB with margin) "+
					"but only %d MiB available on Docker's volume storage.",
				dump.Size/1024/1024, need/1024/1024, volAvail/1024/1024)
		}
	}
	if err := snapshotfile.Check(ctx, src); err != nil {
		return fail(exitcode.ExitUserError, err)
	}

	_, _ = fmt.Fprintln(out, term.Step(term.StepBusy, "Restoring database", volume, ""))
	steps.Start(progress.StepRestoreDatabase, volume)

	start := func() error {
		if err := startLoad(); err != nil {
			return err
		}
		loading = true
		_, _ = fmt.Fprintf(out, "Deleting all databases of %q; the ones in the snapshot replace them.\n", name)
		return nil
	}
	if err := archiver.RestoreInto(ctx, meta.Database.PostgresImage, volume, dataMount, meta.Database.User, &loadReader{Reader: dump, start: start}); err != nil {
		return fail(exitcode.ExitRuntimeFailure, fmt.Errorf("restore database: %w", err))
	}
	if err := dump.Verify(); err != nil {
		return fail(exitcode.ExitRuntimeFailure, err)
	}

	return &restoredDatabase{
		state: toWrite, config: archive.Config, hadConfig: localnetconfig.FromFile(existing),
		volume: volume, databaseCount: meta.Database.DatabaseCount,
	}, nil
}
