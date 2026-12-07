package splice

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	localnetSubdirSuffix = "cluster/compose/localnet"
	downloadTimeout      = 5 * time.Minute
)

// We pin to the COMMIT SHA, not the tag. A tag can be force-pushed
// (`git push --force origin refs/tags/X`) to point at a different
// commit; using the commit URL means the upstream content is bound to
// the exact bytes that were reviewed when the catalogue entry was
// added.
var tarballURL = func(v Version) string {
	return fmt.Sprintf("https://github.com/canton-network/splice/archive/%s.tar.gz", v.Commit)
}

const contentSHAMarker = ".content-sha"

func Fetch(ctx context.Context, v Version, cacheRoot string, progress io.Writer) (string, error) {
	projectDir := ProjectDir(cacheRoot, v)
	if _, err := os.Stat(filepath.Join(projectDir, "compose.yaml")); err == nil {
		if cacheHitIsValid(projectDir, v.ContentSHA) {
			return projectDir, nil
		}
		if progress != nil {
			_, _ = fmt.Fprintf(progress,
				"Cached Splice %s failed content re-verification — re-fetching\n", v.Tag)
		}
		_ = os.RemoveAll(projectDir)
	}

	if err := os.MkdirAll(cacheRoot, 0o755); err != nil {
		return "", fmt.Errorf("create cache root %s: %w", cacheRoot, err)
	}

	stagingDir, err := os.MkdirTemp(cacheRoot, "splice-stage-")
	if err != nil {
		return "", fmt.Errorf("create staging dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(stagingDir) }()

	if progress != nil {
		_, _ = fmt.Fprintf(progress, "Fetching Splice LocalNet %s (~%d MB)...\n",
			v.Tag, v.Size/(1024*1024))
	}

	url := tarballURL(v)
	maxBytes := v.Size * 4
	if maxBytes <= 0 {
		maxBytes = 512 * 1024 * 1024
	}
	gotSHA, err := downloadAndExtract(ctx, url, v.ContentSHA, maxBytes, stagingDir)
	if err != nil {
		return "", err
	}

	if _, err := os.Stat(filepath.Join(stagingDir, "compose.yaml")); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("tarball %s missing %s/compose.yaml",
				url, localnetSubdirSuffix)
		}
		return "", fmt.Errorf("stat staged compose.yaml: %w", err)
	}

	if err := os.WriteFile(filepath.Join(stagingDir, contentSHAMarker), []byte(gotSHA), 0o644); err != nil {
		return "", fmt.Errorf("write content-sha marker: %w", err)
	}

	if err := os.Rename(stagingDir, projectDir); err != nil {
		if _, statErr := os.Stat(filepath.Join(projectDir, "compose.yaml")); statErr == nil {
			return projectDir, nil
		}
		return "", fmt.Errorf("install cache: %w", err)
	}

	if v.ContentSHA == "" && gotSHA != "" {
		recordTOFUContentSHA(v.Tag, gotSHA)
	}

	if progress != nil {
		_, _ = fmt.Fprintf(progress, "Cached at %s\n", projectDir)
	}
	return projectDir, nil
}

func cacheHitIsValid(projectDir, wantContentSHA string) bool {
	marker, err := os.ReadFile(filepath.Join(projectDir, contentSHAMarker))
	if err != nil {
		return wantContentSHA == ""
	}
	got := strings.TrimSpace(string(marker))
	if wantContentSHA == "" {
		return got != ""
	}
	return strings.EqualFold(got, wantContentSHA)
}

func recordTOFUContentSHA(tag, contentSHA string) {
	cache, err := ReadResolvedCache()
	if err != nil || cache == nil {
		return
	}
	hit, ok := cache.LookupResolved(tag)
	if !ok || hit.ContentSHA == contentSHA {
		return
	}
	hit.ContentSHA = contentSHA
	cache.Upsert(hit)
	_ = WriteResolvedCache(cache)
}

func downloadAndExtract(ctx context.Context, url, wantContentSHA string, maxBytes int64, destDir string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, downloadTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", fmt.Errorf("build request: %w", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("download %s: %w", url, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download %s: HTTP %d", url, resp.StatusCode)
	}

	limited := &cappedReader{r: io.LimitReader(resp.Body, maxBytes+1), max: maxBytes}

	gzr, err := gzip.NewReader(limited)
	if err != nil {
		return "", fmt.Errorf("gunzip: %w", err)
	}
	defer func() { _ = gzr.Close() }()

	if err := extractLocalNet(tar.NewReader(gzr), destDir); err != nil {
		return "", err
	}

	if _, err := io.Copy(io.Discard, limited); err != nil {
		return "", fmt.Errorf("drain tarball: %w", err)
	}
	if limited.overflow {
		return "", fmt.Errorf("download %s: response exceeded %d-byte cap", url, maxBytes)
	}

	gotContentSHA, err := computeTreeSHA(destDir)
	if err != nil {
		return "", fmt.Errorf("compute content hash: %w", err)
	}
	if wantContentSHA != "" && !strings.EqualFold(gotContentSHA, wantContentSHA) {
		return "", fmt.Errorf("content hash mismatch for %s: extracted tree hashed to %s, want %s",
			url, gotContentSHA, wantContentSHA)
	}
	return gotContentSHA, nil
}

func computeTreeSHA(root string) (string, error) {
	var entries []string
	if err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		entries = append(entries, filepath.ToSlash(rel))
		return nil
	}); err != nil {
		return "", err
	}
	sort.Strings(entries)

	h := sha256.New()
	for _, rel := range entries {
		fp := filepath.Join(root, filepath.FromSlash(rel))
		st, err := os.Stat(fp)
		if err != nil {
			return "", err
		}
		_, _ = fmt.Fprintf(h, "%s\x00%d\x00", rel, st.Size())
		f, err := os.Open(fp)
		if err != nil {
			return "", err
		}
		if _, err := io.Copy(h, f); err != nil {
			_ = f.Close()
			return "", err
		}
		if err := f.Close(); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

type cappedReader struct {
	r        io.Reader
	max      int64
	read     int64
	overflow bool
}

func (c *cappedReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.read += int64(n)
	if c.read > c.max {
		c.overflow = true
	}
	return n, err
}

func extractLocalNet(tr *tar.Reader, destDir string) error {
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read tar: %w", err)
		}

		rel, ok := stripArchivePrefix(hdr.Name)
		if !ok {
			continue
		}

		target, err := safeJoin(destDir, rel)
		if err != nil {
			return err
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return fmt.Errorf("mkdir %s: %w", target, err)
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return fmt.Errorf("mkdir parent of %s: %w", target, err)
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(hdr.Mode)&0o777)
			if err != nil {
				return fmt.Errorf("create %s: %w", target, err)
			}
			if _, err := io.Copy(f, tr); err != nil {
				_ = f.Close()
				return fmt.Errorf("write %s: %w", target, err)
			}
			if err := f.Close(); err != nil {
				return fmt.Errorf("close %s: %w", target, err)
			}
		default:
		}
	}
}

func stripArchivePrefix(name string) (string, bool) {
	// GitHub source archives use forward slashes regardless of host OS.
	parts := strings.SplitN(name, "/", 2)
	if len(parts) != 2 {
		return "", false
	}
	rest := parts[1]
	const prefix = localnetSubdirSuffix + "/"
	if !strings.HasPrefix(rest, prefix) {
		return "", false
	}
	return rest[len(prefix):], true
}

func safeJoin(base, rel string) (string, error) {
	full := filepath.Join(base, rel)
	cleanedBase := filepath.Clean(base) + string(os.PathSeparator)
	if !strings.HasPrefix(full+string(os.PathSeparator), cleanedBase) {
		return "", fmt.Errorf("refusing path traversal in tar entry: %s", rel)
	}
	return full, nil
}
