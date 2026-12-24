package snapshotfile

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Postgres struct {
	Container    string
	User         string
	Image        string
	VolumeSuffix string
	DataMount    string
}

type Archiver interface {
	ResolvePostgres(ctx context.Context, composeProject string) (Postgres, error)
	AnyContainerRunning(ctx context.Context, composeProject string) (bool, error)
	Quiesce(ctx context.Context, composeProject, pgContainer string) (resume func(), err error)
	DumpAll(ctx context.Context, container, user string, w io.Writer) error
	CountDatabases(ctx context.Context, container, user string) int
	RestoreInto(ctx context.Context, image, volume, dataMount, user string, r io.Reader) error
	VolumeStorageAvailableBytes(ctx context.Context) (uint64, error)
}

func DumpToTemp(ctx context.Context, archiver Archiver, pg Postgres, dir string) (string, int64, string, error) {
	dumpFile, err := os.CreateTemp(dir, "snap-dump-*.sql")
	if err != nil {
		return "", 0, "", fmt.Errorf("create dump tmp: %w", err)
	}
	dumpPath := dumpFile.Name()
	hasher := sha256.New()
	capW := newCappedWriter(dumpFile, maxDump)
	mw := io.MultiWriter(capW, hasher)
	if err := archiver.DumpAll(ctx, pg.Container, pg.User, mw); err != nil {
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

type DockerArchiver struct{}

func (DockerArchiver) ResolvePostgres(ctx context.Context, composeProject string) (Postgres, error) {
	name, err := exec.CommandContext(ctx, "docker", "ps",
		"--filter", "label=com.docker.compose.project="+composeProject,
		"--filter", "label=com.docker.compose.service=postgres",
		"--format", "{{.Names}}").Output()
	container := strings.TrimSpace(string(err2nil(name, err)))
	if container == "" {
		return Postgres{}, fmt.Errorf("no running postgres container for project %q", composeProject)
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
		volume, dataMount = composeProject+"_postgres", DataMountFor(image)
	}
	suffix := strings.TrimPrefix(volume, composeProject+"_")

	return Postgres{Container: container, User: user, Image: image, VolumeSuffix: suffix, DataMount: dataMount}, nil
}

func (DockerArchiver) AnyContainerRunning(ctx context.Context, composeProject string) (bool, error) {
	out, err := exec.CommandContext(ctx, "docker", "ps", "-q",
		"--filter", "label=com.docker.compose.project="+composeProject).Output()
	if err != nil {
		return false, fmt.Errorf("docker ps: %w", err)
	}
	return strings.TrimSpace(string(out)) != "", nil
}

func (DockerArchiver) Quiesce(ctx context.Context, composeProject, pgContainer string) (func(), error) {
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

func (DockerArchiver) DumpAll(ctx context.Context, container, user string, w io.Writer) error {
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

func (DockerArchiver) CountDatabases(ctx context.Context, container, user string) int {
	out := dockerExecOut(ctx, container, "psql", "-U", user, "-d", "postgres", "-At", "-c",
		"select count(*) from pg_database where datname not in ('template0','template1','postgres')")
	n, _ := strconv.Atoi(strings.TrimSpace(out))
	return n
}

const loaderPrefix = "dpm-restore-pg-"

func containersWith(ctx context.Context, filter string) ([]string, error) {
	out, err := exec.CommandContext(ctx, "docker", "ps", "-a", "--format", "{{.Names}}", "--filter", filter).Output()
	if err != nil {
		return nil, fmt.Errorf("docker ps: %w", err)
	}
	return strings.Fields(string(out)), nil
}

func loadersOf(ctx context.Context, composeProject string) ([]string, error) {
	return containersWith(ctx, "name=^/?"+regexp.QuoteMeta(loaderPrefix+composeProject+"_"))
}

func RemoveLoaders(ctx context.Context, composeProject string) (left []string, err error) {
	loaders, err := loadersOf(ctx, composeProject)
	if err != nil {
		return nil, fmt.Errorf("look for the Postgres of an interrupted restore: %w", err)
	}
	if len(loaders) == 0 {
		return nil, nil
	}
	if out, err := exec.CommandContext(ctx, "docker", append([]string{"rm", "-f"}, loaders...)...).CombinedOutput(); err != nil {
		return loaders, fmt.Errorf("remove %s, which an interrupted restore left running on the database: %w: %s",
			strings.Join(loaders, ", "), err, firstLines(string(out), 3))
	}
	return nil, nil
}

func (DockerArchiver) RestoreInto(ctx context.Context, image, volume, dataMount, user string, r io.Reader) error {
	if image == "" || volume == "" || dataMount == "" || user == "" {
		return fmt.Errorf("incomplete restore target (image=%q volume=%q mount=%q user=%q)", image, volume, dataMount, user)
	}
	tmpName := loaderPrefix + sanitizeContainerName(volume)
	remove := func() { _ = exec.Command("docker", "rm", "-f", tmpName).Run() }
	remove()
	defer remove()

	if err := exec.CommandContext(ctx, "docker", "run", "-d", "--name", tmpName,
		"-v", volume+":"+dataMount,
		"-e", "POSTGRES_USER="+user,
		"-e", "POSTGRES_HOST_AUTH_METHOD=trust",
		image).Run(); err != nil {
		return fmt.Errorf("start restore container: %w", err)
	}
	return loadDump(ctx, tmpName, user, &replacingReader{dump: bufio.NewReader(r)}, "pg_isready", "-U", user)
}

const dropDatabases = `SELECT format('DROP DATABASE %I', datname) FROM pg_database WHERE NOT datistemplate AND datname <> 'postgres' \gexec
`

type replacingReader struct {
	dump *bufio.Reader
	next io.Reader
}

func (r *replacingReader) Read(p []byte) (int, error) {
	if r.next == nil {
		if _, err := r.dump.Peek(1); errors.Is(err, io.EOF) {
			return 0, errEmptyDump
		} else if err != nil {
			return 0, err
		}
		r.next = io.MultiReader(strings.NewReader(dropDatabases), r.dump)
	}
	return r.next.Read(p)
}

func loadDump(ctx context.Context, container, user string, r io.Reader, readyCheck ...string) error {
	ready := false
	for i := 0; i < 60; i++ {
		if exec.CommandContext(ctx, "docker", append([]string{"exec", container}, readyCheck...)...).Run() == nil {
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

	if err := rebuildUnusableSystemDatabases(ctx, container, user); err != nil {
		return err
	}

	var errBuf bytes.Buffer
	cmd := exec.CommandContext(ctx, "docker", "exec", "-i", container,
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

func rebuildUnusableSystemDatabases(ctx context.Context, container, user string) error {
	psql := func(db string, args ...string) ([]byte, error) {
		full := append([]string{"exec", container, "psql", "-U", user, "-d", db}, args...)
		return exec.CommandContext(ctx, "docker", full...).CombinedOutput()
	}
	for _, db := range []struct{ name, via string }{{"postgres", "template1"}, {"template1", "postgres"}} {
		if _, err := psql(db.name, "-c", "SELECT 1"); err == nil {
			continue
		}
		out, err := psql(db.via, "-v", "ON_ERROR_STOP=1",
			"-c", "DROP DATABASE IF EXISTS "+db.name,
			"-c", "CREATE DATABASE "+db.name+" TEMPLATE template0")
		if err != nil {
			return fmt.Errorf("rebuild database %s: %w: %s", db.name, err, firstLines(string(out), 3))
		}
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

func (DockerArchiver) VolumeStorageAvailableBytes(ctx context.Context) (uint64, error) {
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
	preferred := DataMountFor(image)
	for _, want := range []string{preferred, DataMountMajor18, DataMountLegacy} {
		for _, m := range mounts {
			if m.Type == "volume" && m.Name != "" && m.Destination == want {
				return m.Name, m.Destination, true
			}
		}
	}
	return "", "", false
}
