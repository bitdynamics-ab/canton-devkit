package darfile

import (
	"archive/zip"
	"bytes"
	"errors"
	"strconv"
	"strings"
	"testing"
)

func zipWithEntry(t *testing.T, name string, size int) ([]byte, *zip.File) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(name)
	if err != nil {
		t.Fatalf("zip create: %v", err)
	}
	if _, err := w.Write(make([]byte, size)); err != nil {
		t.Fatalf("zip write: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	raw := buf.Bytes()
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatalf("zip open: %v", err)
	}
	for _, f := range zr.File {
		if f.Name == name {
			return raw, f
		}
	}
	t.Fatalf("entry %q not found in built zip", name)
	return nil, nil
}

func TestReadZipEntry_RejectsOverCapEntry(t *testing.T) {
	raw, f := zipWithEntry(t, "bomb.dalf", 4<<20)
	if int64(len(raw)) >= 4<<20 {
		t.Fatalf("fixture did not compress (raw=%d bytes) — test premise broken", len(raw))
	}
	_, err := readZipEntry(f, 64<<10)
	if err == nil {
		t.Fatal("expected ErrDARBomb for an entry that decompresses past the cap, got nil")
	}
	if !errors.Is(err, ErrDARBomb) {
		t.Errorf("got %v, want ErrDARBomb", err)
	}
}

func TestReadZipEntry_AllowsUnderCapEntry(t *testing.T) {
	_, f := zipWithEntry(t, "ok.dalf", 4096)
	data, err := readZipEntry(f, 64<<10)
	if err != nil {
		t.Fatalf("under-cap read: %v", err)
	}
	if len(data) != 4096 {
		t.Errorf("got %d bytes, want 4096", len(data))
	}
}

func TestReadZipEntry_AtCapBoundary(t *testing.T) {
	_, f := zipWithEntry(t, "edge.dalf", 8192)
	if _, err := readZipEntry(f, 8192); err != nil {
		t.Errorf("exactly-at-cap read should succeed, got %v", err)
	}
	if _, err := readZipEntry(f, 8191); !errors.Is(err, ErrDARBomb) {
		t.Errorf("one-byte-over read should be ErrDARBomb, got %v", err)
	}
}

func TestReadZipEntry_RejectsCumulativeOverflow(t *testing.T) {
	const entrySize = 6 << 20
	if int64(entrySize) >= MaxEntryDecompressedBytes {
		t.Fatalf("entrySize %d must stay under the per-entry cap %d — test premise broken",
			entrySize, MaxEntryDecompressedBytes)
	}

	totalBudget := int64(entrySize + entrySize/2)

	_, first := zipWithEntry(t, "first.dalf", entrySize)
	_, second := zipWithEntry(t, "second.dalf", entrySize)

	remaining := totalBudget

	got, err := readZipEntry(first, entryCap(remaining))
	if err != nil {
		t.Fatalf("first entry should fit the cumulative budget, got %v", err)
	}
	remaining -= int64(len(got))
	if remaining >= int64(entrySize) {
		t.Fatalf("budget %d still admits a full second entry — fixture sizing broken", remaining)
	}

	if _, err := readZipEntry(second, entryCap(remaining)); !errors.Is(err, ErrDARBomb) {
		t.Errorf("second entry overruns the cumulative budget; got %v, want ErrDARBomb", err)
	}
}

func TestEntryCap_ClampsToRemainingBudget(t *testing.T) {
	if got := entryCap(MaxTotalDecompressedBytes); got != MaxEntryDecompressedBytes {
		t.Errorf("ample budget should clamp to the per-entry cap %d, got %d",
			MaxEntryDecompressedBytes, got)
	}
	if got := entryCap(1024); got != 1024 {
		t.Errorf("budget below the per-entry cap should clamp to the budget, got %d", got)
	}
	if got := entryCap(0); got != 0 {
		t.Errorf("exhausted budget should clamp to 0, got %d", got)
	}
	if got := entryCap(-1); got != 0 {
		t.Errorf("overshot budget must never go negative, got %d", got)
	}
}

func TestParseManifest_RejectsTooManyLines(t *testing.T) {
	var b strings.Builder
	b.WriteString("Manifest-Version: 1.0\n")
	for i := 0; i < maxManifestLogicalLines+10; i++ {
		b.WriteString("X-Pad-")
		b.WriteString(strconv.Itoa(i))
		b.WriteString(": y\n")
	}
	_, err := parseManifest(strings.NewReader(b.String()))
	if err == nil {
		t.Fatal("expected error for manifest exceeding the logical-line cap, got nil")
	}
	if !strings.Contains(err.Error(), "header lines") {
		t.Errorf("error %q should mention the header-line cap", err)
	}
}
