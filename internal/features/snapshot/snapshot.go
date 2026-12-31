package snapshot

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/invocation"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/buildinfo"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/term"
)

const (
	snapshotSchemaVersion = 3

	archiveHeaderName = "snapshot.json"
	archiveStateName  = "state.json"
	archiveDumpName   = "database/dumpall.sql"

	maxDump = 64 << 30
)

type pgInfo struct {
	Container    string
	User         string
	Image        string
	VolumeSuffix string
	DataMount    string
}

type pgArchiver interface {
	ResolvePostgres(ctx context.Context, composeProject string) (pgInfo, error)
	AnyContainerRunning(ctx context.Context, composeProject string) (bool, error)
	Quiesce(ctx context.Context, composeProject, pgContainer string) (resume func(), err error)
	DumpAll(ctx context.Context, container, user string, w io.Writer) error
	CountDatabases(ctx context.Context, container, user string) int
	RestoreInto(ctx context.Context, image, volume, dataMount, user string, r io.Reader) error
	VolumeStorageAvailableBytes(ctx context.Context) (uint64, error)
}

var archiverFn pgArchiver = dockerPgArchiver{}

func setArchiverForTest(a pgArchiver) (restore func()) {
	prev := archiverFn
	archiverFn = a
	return func() { archiverFn = prev }
}

type fakeArchiver struct {
	Image, User    string
	Dump           []byte
	DumpErr        error
	DBCount        int
	Running        bool
	RestoreErr     error
	Restored       []byte
	RestoredVolume string
	RestoredMount  string
	Quiesced       bool
	Resumed        bool
}

func (f *fakeArchiver) Quiesce(context.Context, string, string) (func(), error) {
	f.Quiesced = true
	return func() { f.Resumed = true }, nil
}

func (f *fakeArchiver) ResolvePostgres(_ context.Context, project string) (pgInfo, error) {
	user := f.User
	if user == "" {
		user = "cnadmin"
	}
	image := f.Image
	if image == "" {
		image = "postgres:14"
	}
	return pgInfo{Container: project + "-postgres", User: user, Image: image,
		VolumeSuffix: "postgres", DataMount: postgresDataMount(image)}, nil
}

func (f *fakeArchiver) AnyContainerRunning(context.Context, string) (bool, error) {
	return f.Running, nil
}

func (f *fakeArchiver) DumpAll(_ context.Context, _, _ string, w io.Writer) error {
	if f.DumpErr != nil {
		return f.DumpErr
	}
	body := f.Dump
	if body == nil {
		body = []byte("-- pg_dumpall\n")
	}
	_, err := w.Write(body)
	return err
}

func (f *fakeArchiver) CountDatabases(context.Context, string, string) int { return f.DBCount }

func (f *fakeArchiver) RestoreInto(_ context.Context, _, volume, dataMount, _ string, r io.Reader) error {
	if f.RestoreErr != nil {
		return f.RestoreErr
	}
	b, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	f.Restored = b
	f.RestoredVolume = volume
	f.RestoredMount = dataMount
	return nil
}

func (f *fakeArchiver) VolumeStorageAvailableBytes(context.Context) (uint64, error) {
	return 1 << 50, nil
}

func runSnapshot(ctx context.Context, out io.Writer, errw io.Writer, deps Deps, name, dest string) int {
	return runSnapshotWithProgress(ctx, progress.NewOperationTextProgress(out, errw), deps, name, dest)
}

func runSnapshotWithProgress(ctx context.Context, prog progress.Progress, deps Deps, name, dest string) int {
	out := prog.Out()
	steps := progress.NewOperationSteps(prog)
	steps.Start(progress.StepPreflight, name)
	release, lockErr := registry.Lock(name)
	if lockErr != nil {
		return steps.Exit(exitcode.ExitUserError, lockErr)
	}
	defer release()

	state, err := deps.LiveState(ctx, name)
	if err != nil {
		if errors.Is(err, registry.ErrNotFound) {
			return steps.Exit(exitcode.ExitUserError, fmt.Errorf("no LocalNet instance named %q", name))
		}
		return steps.Exit(exitcode.ExitRuntimeFailure, fmt.Errorf("check instance: %w", err))
	}

	if state.Status != registry.StatusRunning {
		return steps.Exitf(exitcode.ExitUserError,
			"instance %q is not running — a database snapshot reads from a live Postgres. "+
				"Run `localnet up %s` first.", name, name)
	}

	steps.Start(stepQuiesce, state.ComposeProject)
	pg, err := archiverFn.ResolvePostgres(ctx, state.ComposeProject)
	if err != nil {
		return steps.Exit(exitcode.ExitRuntimeFailure, fmt.Errorf("locate Postgres for %q: %w", state.ComposeProject, err))
	}

	_, _ = fmt.Fprintln(out, term.Prompt("", "", "", fmt.Sprintf(
		invocation.Name()+" localnet snapshot %s %s %s",
		name, term.Amberc("--to"), dest)))
	_, _ = fmt.Fprintln(out, term.Step(term.StepCheck, "Reading registry state", state.ComposeProject, ""))

	resume, qErr := archiverFn.Quiesce(ctx, state.ComposeProject, pg.Container)
	if qErr != nil {
		return steps.Exit(exitcode.ExitRuntimeFailure, fmt.Errorf("quiesce writers: %w", qErr))
	}
	defer resume()
	_, _ = fmt.Fprintln(out, term.Step(term.StepCheck, "Paused writers", "consistent capture", ""))
	_, _ = fmt.Fprintln(out, term.Step(term.StepBusy, "Dumping Postgres", pg.Container, ""))
	steps.Start(stepDumpDatabase, pg.Container)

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

	dumpPath, written, sum, err := streamDumpToTemp(ctx, pg, filepath.Dir(tmp))
	if err != nil {
		_ = f.Close()
		return steps.Exit(exitcode.ExitRuntimeFailure, fmt.Errorf("dump database: %w", err))
	}
	resume()
	defer func() { _ = os.Remove(dumpPath) }()

	header := types.Snapshot{
		SchemaVersion: snapshotSchemaVersion,
		Instance:      name,
		SpliceVersion: state.SpliceVersion,
		CreatedAt:     time.Now().UTC().Format(time.RFC3339),
		DevKitVersion: buildinfo.Version(),
		Database: &types.SnapshotDatabase{
			Engine:        "postgresql",
			PostgresImage: pg.Image,
			PgDataMount:   pg.DataMount,
			User:          pg.User,
			VolumeSuffix:  pg.VolumeSuffix,
			DatabaseCount: archiverFn.CountDatabases(ctx, pg.Container, pg.User),
			SizeBytes:     written,
			ContentSHA:    sum,
		},
	}

	steps.Start(stepWriteArchive, dest)
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)

	headerBytes, _ := json.MarshalIndent(header, "", "  ")
	if err := writeTarEntry(tw, archiveHeaderName, headerBytes); err != nil {
		return steps.Exit(exitcode.ExitRuntimeFailure, fmt.Errorf("write header: %w", err))
	}
	stateBytes, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return steps.Exit(exitcode.ExitRuntimeFailure, fmt.Errorf("marshal state: %w", err))
	}
	if err := writeTarEntry(tw, archiveStateName, stateBytes); err != nil {
		return steps.Exit(exitcode.ExitRuntimeFailure, fmt.Errorf("write state.json: %w", err))
	}
	if err := streamTarEntry(tw, archiveDumpName, dumpPath, written); err != nil {
		return steps.Exit(exitcode.ExitRuntimeFailure, fmt.Errorf("write dump: %w", err))
	}

	if err := tw.Close(); err != nil {
		return steps.Exit(exitcode.ExitRuntimeFailure, fmt.Errorf("close tar: %w", err))
	}
	if err := gz.Close(); err != nil {
		return steps.Exit(exitcode.ExitRuntimeFailure, fmt.Errorf("close gzip: %w", err))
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
				term.Textc(fmt.Sprintf("localnet restore %s --from %s", name, dest)))))))
	if reporter, ok := prog.(progress.ResultReporter); ok {
		reporter.Result(header)
	}
	steps.Done(fmt.Sprintf("Snapshot of %q saved to %s", name, dest))
	return exitcode.ExitSuccess
}

func streamDumpToTemp(ctx context.Context, pg pgInfo, dir string) (string, int64, string, error) {
	dumpFile, err := os.CreateTemp(dir, "snap-dump-*.sql")
	if err != nil {
		return "", 0, "", fmt.Errorf("create dump tmp: %w", err)
	}
	dumpPath := dumpFile.Name()
	hasher := sha256.New()
	capW := newCappedWriter(dumpFile, maxDump)
	mw := io.MultiWriter(capW, hasher)
	if err := archiverFn.DumpAll(ctx, pg.Container, pg.User, mw); err != nil {
		_ = dumpFile.Close()
		_ = os.Remove(dumpPath)
		return "", 0, "", err
	}
	if capW.exceeded {
		_ = dumpFile.Close()
		_ = os.Remove(dumpPath)
		return "", 0, "", fmt.Errorf("dump exceeds %d-byte ceiling", maxDump)
	}
	if err := dumpFile.Close(); err != nil {
		_ = os.Remove(dumpPath)
		return "", 0, "", fmt.Errorf("close dump tmp: %w", err)
	}
	if capW.written == 0 {
		_ = os.Remove(dumpPath)
		return "", 0, "", fmt.Errorf("pg_dumpall produced an empty dump")
	}
	return dumpPath, capW.written, "sha256:" + hex.EncodeToString(hasher.Sum(nil)), nil
}

type restoredDatabase struct {
	state         registry.State
	volume        string
	databaseCount int
}

func runRestore(ctx context.Context, out io.Writer, errw io.Writer, deps Deps, name, src string, force bool) int {
	return runRestoreWithProgress(ctx, progress.NewOperationTextProgress(out, errw), deps, name, src, force)
}

func runRestoreWithProgress(ctx context.Context, prog progress.Progress, deps Deps, name, src string, force bool) int {
	out := prog.Out()
	steps := progress.NewOperationSteps(prog)
	steps.Start(progress.StepPreflight, name)
	var restored *restoredDatabase
	err := deps.RestoreState(name, func() (*registry.State, error) {
		var err error
		if restored, err = restoreDatabase(ctx, steps, prog.Err(), out, name, src, force); err != nil {
			return nil, err
		}
		return &restored.state, nil
	})
	var exit exitcode.ExitCodeError
	switch {
	case errors.As(err, &exit):
		return int(exit)
	case err != nil && restored == nil:
		return steps.Exit(exitcode.ExitUserError, err)
	case err != nil:
		return steps.Exit(exitcode.ExitRuntimeFailure, fmt.Errorf("register restored instance: %w", err))
	}

	steps.Finish(restored.volume)
	_, _ = fmt.Fprintln(out, term.Step(term.StepCheck, "Restored database", restored.volume, ""))
	_, _ = fmt.Fprintln(out)
	_, _ = fmt.Fprintln(out, term.Box(term.BoxBrand,
		fmt.Sprintf("%s Restored %s from %s (%d database(s))\n%s",
			term.Brandc("✦"),
			term.Bold("\""+name+"\""),
			term.Bold(src),
			restored.databaseCount,
			term.Dimc(fmt.Sprintf("Run %s to bring it up.",
				term.Textc(fmt.Sprintf("localnet up %s", name)))))))
	steps.Done(fmt.Sprintf("Restored %q from %s", name, src))
	return exitcode.ExitSuccess
}

func configDigest(state *registry.State) string {
	if state.Topology == nil {
		return ""
	}
	return state.Topology.ConfigDigest
}

func restoreDatabase(ctx context.Context, steps *progress.OperationSteps, errw, out io.Writer, name, src string, force bool) (*restoredDatabase, error) {
	fail := func(code int, err error) (*restoredDatabase, error) {
		return nil, exitcode.ExitCodeError(steps.Exit(code, err))
	}
	failf := func(code int, format string, args ...any) (*restoredDatabase, error) {
		return nil, exitcode.ExitCodeError(steps.Exitf(code, format, args...))
	}
	steps.Start(stepValidateArchive, src)

	f, err := os.Open(src)
	if err != nil {
		return fail(exitcode.ExitUserError, fmt.Errorf("open %s: %w", src, err))
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fail(exitcode.ExitUserError, fmt.Errorf("gzip %s: %w", src, err))
	}
	defer func() { _ = gz.Close() }()
	tr := tar.NewReader(gz)

	meta, err := readSnapshotHeader(tr)
	if err != nil {
		return fail(exitcode.ExitUserError, err)
	}
	if meta.SchemaVersion > snapshotSchemaVersion {
		return fail(exitcode.ExitUserError, fmt.Errorf(
			"snapshot schema_version %d is newer than this DevKit's %d — upgrade", meta.SchemaVersion, snapshotSchemaVersion))
	}
	if meta.Database == nil {
		return failf(exitcode.ExitUserError,
			"unsupported snapshot: this archive predates the database-dump format. "+
				"Re-capture with this DevKit version.")
	}
	dataMount, err := restoreDataMount(meta.Database)
	if err != nil {
		return fail(exitcode.ExitUserError, err)
	}

	embedded, err := readEmbeddedState(tr)
	if err != nil {
		return fail(exitcode.ExitUserError, err)
	}
	if embedded.SchemaVersion > registry.SchemaVersion {
		return fail(exitcode.ExitUserError, fmt.Errorf(
			"embedded state.json schema_version %d is newer than this DevKit's registry schema %d — upgrade",
			embedded.SchemaVersion, registry.SchemaVersion))
	}
	if meta.SpliceVersion != embedded.SpliceVersion {
		return fail(exitcode.ExitUserError, fmt.Errorf(
			"corrupt archive: snapshot.json reports Splice %s but embedded state.json reports %s", meta.SpliceVersion, embedded.SpliceVersion))
	}

	_, _ = fmt.Fprintln(out, term.Prompt("", "", "", fmt.Sprintf(
		invocation.Name()+" localnet restore %s %s %s",
		name, term.Amberc("--from"), src)))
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

	if configDigest(existing) != configDigest(embedded) {
		return failf(exitcode.ExitUserError,
			"instance %q and the snapshot come from different LocalNet config files. "+
				"Restore into an instance with the same name that was created from the same file.", name)
	}

	toWrite := *embedded
	toWrite.Name = name
	toWrite.DataDir = existing.DataDir
	toWrite.Status = registry.StatusStopped
	if embedded.Name != "" && embedded.Name != name {
		_, _ = fmt.Fprintln(errw, term.Warnc(fmt.Sprintf(
			"warning: snapshot's original instance name was %q; restoring as %q. "+
				"Embedded log paths and identifiers still reference the original name.",
			embedded.Name, name)))
		toWrite.ComposeProject = "canton-" + name
		toWrite.DockerNetwork = name
		toWrite.ContainerPrefix = name + "-"
	}

	if running, _ := archiverFn.AnyContainerRunning(ctx, toWrite.ComposeProject); running {
		return fail(exitcode.ExitUserError, fmt.Errorf(
			"instance %q still has running containers — run `localnet down %s` first", name, name))
	}

	volAvail, volAvailErr := archiverFn.VolumeStorageAvailableBytes(ctx)
	if volAvailErr != nil {
		volAvail, _ = availableDiskBytes(filepath.Dir(src))
	}
	if volAvail > 0 {
		need := meta.Database.SizeBytes + meta.Database.SizeBytes/2
		if need > 0 && volAvail < uint64(need) {
			return failf(exitcode.ExitUserError,
				"insufficient disk space to restore: dump is ~%d MiB (needs ~%d MiB with margin) "+
					"but only %d MiB available on Docker's volume storage.",
				meta.Database.SizeBytes/1024/1024, need/1024/1024, volAvail/1024/1024)
		}
	}

	hdr, err := tr.Next()
	if err != nil {
		return fail(exitcode.ExitUserError, fmt.Errorf("read dump entry: %w", err))
	}
	if !validArchiveDumpPath(hdr.Name) {
		return fail(exitcode.ExitUserError, fmt.Errorf(
			"archive third entry must be %s (got %q)", archiveDumpName, hdr.Name))
	}
	if hdr.Size > maxDump {
		return fail(exitcode.ExitRuntimeFailure, fmt.Errorf("dump size %d exceeds %d-byte ceiling", hdr.Size, maxDump))
	}

	volume := toWrite.ComposeProject + "_" + meta.Database.VolumeSuffix
	_, _ = fmt.Fprintln(out, term.Step(term.StepBusy, "Restoring database", volume, ""))
	steps.Start(stepRestoreDatabase, volume)

	hasher := sha256.New()
	tee := io.TeeReader(io.LimitReader(tr, hdr.Size), hasher)
	if err := archiverFn.RestoreInto(ctx, meta.Database.PostgresImage, volume, dataMount, meta.Database.User, tee); err != nil {
		return fail(exitcode.ExitRuntimeFailure, fmt.Errorf("restore database: %w", err))
	}
	_, _ = io.Copy(io.Discard, tee)
	got := "sha256:" + hex.EncodeToString(hasher.Sum(nil))
	if meta.Database.ContentSHA != "" && got != meta.Database.ContentSHA {
		return fail(exitcode.ExitRuntimeFailure, fmt.Errorf(
			"dump SHA mismatch: archive reports %s, computed %s — restore may be incomplete", meta.Database.ContentSHA, got))
	}

	return &restoredDatabase{state: toWrite, volume: volume, databaseCount: meta.Database.DatabaseCount}, nil
}

func readSnapshotHeader(tr *tar.Reader) (*types.Snapshot, error) {
	hdr, err := tr.Next()
	if err != nil {
		return nil, fmt.Errorf("read header: %w", err)
	}
	if hdr.Name != archiveHeaderName {
		return nil, fmt.Errorf("archive does not start with %s (got %q)", archiveHeaderName, hdr.Name)
	}
	if hdr.Size > 1<<20 {
		return nil, fmt.Errorf("header oversized: %d bytes", hdr.Size)
	}
	buf, err := io.ReadAll(io.LimitReader(tr, hdr.Size))
	if err != nil {
		return nil, fmt.Errorf("read header body: %w", err)
	}
	var meta types.Snapshot
	if err := json.Unmarshal(buf, &meta); err != nil {
		return nil, fmt.Errorf("parse header: %w", err)
	}
	return &meta, nil
}

func readEmbeddedState(tr *tar.Reader) (*registry.State, error) {
	hdr, err := tr.Next()
	if err != nil {
		return nil, fmt.Errorf("read state entry: %w", err)
	}
	if hdr.Name != archiveStateName {
		return nil, fmt.Errorf("archive second entry must be %s (got %q)", archiveStateName, hdr.Name)
	}
	if hdr.Size > 1<<20 {
		return nil, fmt.Errorf("embedded state.json oversized: %d bytes", hdr.Size)
	}
	buf, err := io.ReadAll(io.LimitReader(tr, hdr.Size))
	if err != nil {
		return nil, fmt.Errorf("read state body: %w", err)
	}
	var s registry.State
	if err := json.Unmarshal(buf, &s); err != nil {
		return nil, fmt.Errorf("parse embedded state.json: %w", err)
	}
	return &s, nil
}

func validArchiveDumpPath(name string) bool {
	return name == archiveDumpName && path.Clean(name) == name
}

func streamTarEntry(tw *tar.Writer, name, bodyPath string, size int64) error {
	if err := tw.WriteHeader(&tar.Header{
		Name: name, Size: size, Mode: 0o600, ModTime: time.Now().UTC(),
	}); err != nil {
		return err
	}
	f, err := os.Open(bodyPath)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	_, err = io.Copy(tw, f)
	return err
}

func writeTarEntry(tw *tar.Writer, name string, body []byte) error {
	if err := tw.WriteHeader(&tar.Header{
		Name: name, Size: int64(len(body)), Mode: 0o600, ModTime: time.Now().UTC(),
	}); err != nil {
		return err
	}
	_, err := tw.Write(body)
	return err
}

type cappedWriter struct {
	inner    io.Writer
	max      int64
	written  int64
	exceeded bool
}

func newCappedWriter(w io.Writer, maxBytes int64) *cappedWriter {
	return &cappedWriter{inner: w, max: maxBytes}
}

func (c *cappedWriter) Write(p []byte) (int, error) {
	if c.exceeded || c.written+int64(len(p)) > c.max {
		c.exceeded = true
		return 0, fmt.Errorf("entry size ceiling %d bytes exceeded", c.max)
	}
	n, err := c.inner.Write(p)
	c.written += int64(n)
	return n, err
}

type dockerPgArchiver struct{}

func (dockerPgArchiver) ResolvePostgres(ctx context.Context, composeProject string) (pgInfo, error) {
	name, err := exec.CommandContext(ctx, "docker", "ps",
		"--filter", "label=com.docker.compose.project="+composeProject,
		"--filter", "label=com.docker.compose.service=postgres",
		"--format", "{{.Names}}").Output()
	container := strings.TrimSpace(string(err2nil(name, err)))
	if container == "" {
		return pgInfo{}, fmt.Errorf("no running postgres container for project %q", composeProject)
	}
	if i := strings.IndexByte(container, '\n'); i >= 0 {
		container = container[:i]
	}

	user := dockerExecOut(ctx, container, "printenv", "POSTGRES_USER")
	if user == "" {
		user = "postgres"
	}
	image := strings.TrimSpace(string(err2nil(
		exec.CommandContext(ctx, "docker", "inspect", "-f", "{{.Config.Image}}", container).Output())))

	mounts := parseContainerMounts(string(err2nil(exec.CommandContext(ctx, "docker", "inspect", "-f",
		`{{range .Mounts}}{{.Type}}|{{.Destination}}|{{.Name}}{{"\n"}}{{end}}`, container).Output())))
	volume, dataMount, found := pickDataVolume(mounts, image)
	if !found {
		volume, dataMount = composeProject+"_postgres", postgresDataMount(image)
	}
	suffix := strings.TrimPrefix(volume, composeProject+"_")

	return pgInfo{Container: container, User: user, Image: image, VolumeSuffix: suffix, DataMount: dataMount}, nil
}

func (dockerPgArchiver) AnyContainerRunning(ctx context.Context, composeProject string) (bool, error) {
	out, err := exec.CommandContext(ctx, "docker", "ps", "-q",
		"--filter", "label=com.docker.compose.project="+composeProject).Output()
	if err != nil {
		return false, fmt.Errorf("docker ps: %w", err)
	}
	return strings.TrimSpace(string(out)) != "", nil
}

func (dockerPgArchiver) Quiesce(ctx context.Context, composeProject, pgContainer string) (func(), error) {
	out, err := exec.CommandContext(ctx, "docker", "ps", "--format", "{{.Names}}",
		"--filter", "label=com.docker.compose.project="+composeProject).Output()
	if err != nil {
		return func() {}, fmt.Errorf("list containers: %w", err)
	}
	var nodes []string
	for _, n := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if n = strings.TrimSpace(n); n != "" && n != pgContainer {
			nodes = append(nodes, n)
		}
	}
	if len(nodes) == 0 {
		return func() {}, nil
	}
	if err := exec.CommandContext(ctx, "docker", append([]string{"pause"}, nodes...)...).Run(); err != nil {
		_ = exec.Command("docker", append([]string{"unpause"}, nodes...)...).Run()
		return func() {}, fmt.Errorf("pause node containers: %w", err)
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			_ = exec.Command("docker", append([]string{"unpause"}, nodes...)...).Run()
		})
	}, nil
}

func (dockerPgArchiver) DumpAll(ctx context.Context, container, user string, w io.Writer) error {
	var errBuf bytes.Buffer
	cmd := exec.CommandContext(ctx, "docker", "exec", container,
		"pg_dumpall", "-U", user, "--clean", "--if-exists")
	cmd.Stdout = w
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("pg_dumpall: %w: %s", err, strings.TrimSpace(errBuf.String()))
	}
	return nil
}

func (dockerPgArchiver) CountDatabases(ctx context.Context, container, user string) int {
	out := dockerExecOut(ctx, container, "psql", "-U", user, "-d", "postgres", "-At", "-c",
		"select count(*) from pg_database where datname not in ('template0','template1','postgres')")
	n, _ := strconv.Atoi(strings.TrimSpace(out))
	return n
}

func (dockerPgArchiver) RestoreInto(ctx context.Context, image, volume, dataMount, user string, r io.Reader) error {
	if image == "" || volume == "" || dataMount == "" || user == "" {
		return fmt.Errorf("incomplete restore target (image=%q volume=%q mount=%q user=%q)", image, volume, dataMount, user)
	}
	tmpName := "dpm-restore-pg-" + sanitizeContainerName(volume)
	_ = exec.CommandContext(ctx, "docker", "rm", "-f", tmpName).Run()

	if err := exec.CommandContext(ctx, "docker", "run", "-d", "--name", tmpName,
		"-v", volume+":"+dataMount,
		"-e", "POSTGRES_USER="+user,
		"-e", "POSTGRES_HOST_AUTH_METHOD=trust",
		image).Run(); err != nil {
		return fmt.Errorf("start restore container: %w", err)
	}
	defer func() { _ = exec.Command("docker", "rm", "-f", tmpName).Run() }()

	ready := false
	for i := 0; i < 60; i++ {
		if exec.CommandContext(ctx, "docker", "exec", tmpName, "pg_isready", "-U", user).Run() == nil {
			ready = true
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	if !ready {
		return fmt.Errorf("restore Postgres did not become ready")
	}

	var errBuf bytes.Buffer
	cmd := exec.CommandContext(ctx, "docker", "exec", "-i", tmpName,
		"psql", "-U", user, "-d", "postgres", "-v", "ON_ERROR_STOP=0")
	cmd.Stdin = r
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("psql restore: %w: %s", err, firstLines(errBuf.String(), 3))
	}
	if bad := nonIgnorableRestoreErrors(errBuf.String(), user); len(bad) > 0 {
		return fmt.Errorf("psql restore reported %d error(s), e.g.: %s",
			len(bad), strings.Join(bad[:min(len(bad), 3)], " | "))
	}
	return nil
}

func nonIgnorableRestoreErrors(stderr, user string) []string {
	roleExists := `role "` + user + `" already exists`
	var bad []string
	sc := bufio.NewScanner(strings.NewReader(stderr))
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if !strings.Contains(line, "ERROR") && !strings.Contains(line, "FATAL") {
			continue
		}
		if strings.Contains(line, "current user cannot be dropped") ||
			strings.Contains(line, roleExists) {
			continue
		}
		bad = append(bad, strings.TrimSpace(line))
	}
	return bad
}

func (dockerPgArchiver) VolumeStorageAvailableBytes(ctx context.Context) (uint64, error) {
	out, err := exec.CommandContext(ctx, "docker", "run", "--rm",
		"-v", "/probe",
		"alpine:3.20", "df", "-Pk", "/probe").Output()
	if err != nil {
		return 0, fmt.Errorf("probe docker volume storage: %w", err)
	}
	return parseDfAvailableKB(string(out))
}

func parseDfAvailableKB(dfOut string) (uint64, error) {
	for _, line := range strings.Split(strings.TrimSpace(dfOut), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		availKB, err := strconv.ParseUint(fields[3], 10, 64)
		if err != nil {
			continue
		}
		return availKB * 1024, nil
	}
	return 0, fmt.Errorf("df output not parseable: %q", dfOut)
}

func dockerExecOut(ctx context.Context, container string, args ...string) string {
	full := append([]string{"exec", container}, args...)
	out, err := exec.CommandContext(ctx, "docker", full...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func sanitizeContainerName(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '.', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	return b.String()
}

func firstLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[:n]
	}
	return strings.Join(lines, " | ")
}

func err2nil(out []byte, err error) []byte {
	if err != nil {
		return nil
	}
	return out
}

type containerMount struct {
	Type        string
	Destination string
	Name        string
}

func parseContainerMounts(out string) []containerMount {
	var mounts []containerMount
	for _, line := range strings.Split(out, "\n") {
		parts := strings.SplitN(strings.TrimSpace(line), "|", 3)
		if len(parts) != 3 {
			continue
		}
		mounts = append(mounts, containerMount{Type: parts[0], Destination: parts[1], Name: parts[2]})
	}
	return mounts
}

func pickDataVolume(mounts []containerMount, image string) (volume, dataMount string, found bool) {
	preferred := postgresDataMount(image)
	for _, want := range []string{preferred, pgDataMountMajor18, pgDataMountLegacy} {
		for _, m := range mounts {
			if m.Type == "volume" && m.Name != "" && m.Destination == want {
				return m.Name, m.Destination, true
			}
		}
	}
	return "", "", false
}

func restoreDataMount(db *types.SnapshotDatabase) (string, error) {
	switch db.PgDataMount {
	case "":
		return postgresDataMount(db.PostgresImage), nil
	case pgDataMountMajor18, pgDataMountLegacy:
		return db.PgDataMount, nil
	default:
		return "", fmt.Errorf("unsupported snapshot: pg_data_mount %q is not %s or %s",
			db.PgDataMount, pgDataMountMajor18, pgDataMountLegacy)
	}
}
