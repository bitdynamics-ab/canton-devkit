package snapshotfile

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

const (
	SchemaVersion       = 4
	ConfigSchemaVersion = 5

	maxDump = 64 << 30

	headerName = "snapshot.json"
	stateName  = "state.json"
	dumpName   = "database/dumpall.sql"
)

var errEmptyDump = errors.New("the database dump in the archive is empty")

type Reader struct {
	Header *types.Snapshot
	Config *ConfigFiles
	file   *os.File
	gz     *gzip.Reader
	tar    *tar.Reader
}

func Open(src Source) (*Reader, error) {
	f, err := os.Open(src.Path)
	if err != nil {
		var pathErr *fs.PathError
		if errors.As(err, &pathErr) {
			err = pathErr.Err
		}
		return nil, fmt.Errorf("open %s: %w", src, err)
	}
	gz, err := gzip.NewReader(f)
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("gzip %s: %w", src, err)
	}
	r := &Reader{file: f, gz: gz, tar: tar.NewReader(gz)}
	if r.Header, err = readHeader(r.tar); err != nil {
		r.Close()
		return nil, err
	}
	return r, nil
}

func (r *Reader) Close() {
	_ = r.gz.Close()
	_ = r.file.Close()
}

func readHeader(tr *tar.Reader) (*types.Snapshot, error) {
	hdr, err := tr.Next()
	if err != nil {
		return nil, fmt.Errorf("read header: %w", err)
	}
	if hdr.Name != headerName {
		return nil, fmt.Errorf("archive does not start with %s (got %q)", headerName, hdr.Name)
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
	if meta.SchemaVersion > ConfigSchemaVersion {
		return nil, fmt.Errorf(
			"snapshot schema_version %d is newer than this DevKit's %d — upgrade", meta.SchemaVersion, ConfigSchemaVersion)
	}
	if meta.Database == nil {
		return nil, errors.New("unsupported snapshot: this archive predates the database-dump format. " +
			"Re-capture with this DevKit version")
	}
	if _, err := DataMount(meta.Database); err != nil {
		return nil, err
	}
	return &meta, nil
}

func (r *Reader) State() (*registry.State, error) {
	hdr, err := r.tar.Next()
	if err != nil {
		return nil, fmt.Errorf("read state entry: %w", err)
	}
	if hdr.Name != stateName {
		return nil, fmt.Errorf("archive second entry must be %s (got %q)", stateName, hdr.Name)
	}
	if hdr.Size > 1<<20 {
		return nil, fmt.Errorf("embedded state.json oversized: %d bytes", hdr.Size)
	}
	buf, err := io.ReadAll(io.LimitReader(r.tar, hdr.Size))
	if err != nil {
		return nil, fmt.Errorf("read state body: %w", err)
	}
	var s registry.State
	if err := json.Unmarshal(buf, &s); err != nil {
		return nil, fmt.Errorf("parse embedded state.json: %w", err)
	}
	if s.SchemaVersion > registry.SchemaVersion {
		return nil, fmt.Errorf(
			"embedded state.json schema_version %d is newer than this DevKit's registry schema %d — upgrade",
			s.SchemaVersion, registry.SchemaVersion)
	}
	if r.Header.SpliceVersion != s.SpliceVersion {
		return nil, fmt.Errorf(
			"corrupt archive: snapshot.json reports Splice %s but embedded state.json reports %s",
			r.Header.SpliceVersion, s.SpliceVersion)
	}
	if err := r.readConfig(&s); err != nil {
		return nil, err
	}
	return &s, nil
}

type Dump struct {
	Size int64

	body io.Reader
	hash hash.Hash
	want string
}

func (r *Reader) Dump() (*Dump, error) {
	hdr, err := r.tar.Next()
	if err != nil {
		return nil, fmt.Errorf("read dump entry: %w", err)
	}
	if !validDumpPath(hdr.Name) {
		position := "third"
		if r.Config != nil {
			position = "fifth"
		}
		return nil, fmt.Errorf("archive %s entry must be %s (got %q)", position, dumpName, hdr.Name)
	}
	if hdr.Size == 0 {
		return nil, errEmptyDump
	}
	if hdr.Size > maxDump {
		return nil, fmt.Errorf("dump size %d exceeds %d-byte ceiling", hdr.Size, maxDump)
	}
	hasher := sha256.New()
	return &Dump{
		Size: hdr.Size,
		body: io.TeeReader(io.LimitReader(r.tar, hdr.Size), hasher),
		hash: hasher,
		want: r.Header.Database.ContentSHA,
	}, nil
}

func (d *Dump) Read(p []byte) (int, error) { return d.body.Read(p) }

func (d *Dump) Verify() error {
	_, _ = io.Copy(io.Discard, d.body)
	got := "sha256:" + hex.EncodeToString(d.hash.Sum(nil))
	if d.want != "" && got != d.want {
		return fmt.Errorf("dump SHA mismatch: archive reports %s, computed %s", d.want, got)
	}
	return nil
}

func Check(ctx context.Context, src Source) error {
	r, err := Open(src)
	if err != nil {
		return err
	}
	defer r.Close()
	if _, err := r.State(); err != nil {
		return err
	}
	dump, err := r.Dump()
	if err != nil {
		return err
	}
	for _, rest := range []io.Reader{dump, r.gz} {
		if _, err := io.Copy(io.Discard, contextReader{ctx: ctx, Reader: rest}); err != nil {
			return fmt.Errorf("read %s to its end: %w", src, err)
		}
	}
	return dump.Verify()
}

type contextReader struct {
	ctx context.Context
	io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}

func validDumpPath(name string) bool {
	return name == dumpName && path.Clean(name) == name
}

func Write(w io.Writer, header types.Snapshot, state *registry.State, dumpPath string, dumpSize int64) error {
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)

	headerBytes, _ := json.MarshalIndent(header, "", "  ")
	if err := writeTarEntry(tw, headerName, headerBytes); err != nil {
		return fmt.Errorf("write header: %w", err)
	}
	stateBytes, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal state: %w", err)
	}
	if err := writeTarEntry(tw, stateName, stateBytes); err != nil {
		return fmt.Errorf("write state.json: %w", err)
	}
	if header.SchemaVersion >= ConfigSchemaVersion && localnetconfig.FromFile(state) {
		if err := writeConfig(tw, state); err != nil {
			return err
		}
	}
	if err := streamTarEntry(tw, dumpName, dumpPath, dumpSize); err != nil {
		return fmt.Errorf("write dump: %w", err)
	}
	if err := tw.Close(); err != nil {
		return fmt.Errorf("close tar: %w", err)
	}
	if err := gz.Close(); err != nil {
		return fmt.Errorf("close gzip: %w", err)
	}
	return nil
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
