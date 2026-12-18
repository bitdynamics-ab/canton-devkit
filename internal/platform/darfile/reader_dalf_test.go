package darfile

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
)

func buildFakeArchive(t *testing.T, lfMajor int, minor string) (raw []byte, expectedPkgID string) {
	t.Helper()

	var payload []byte
	payload = protowire.AppendTag(payload, 3, protowire.BytesType)
	payload = protowire.AppendString(payload, minor)
	lfField := lfMajor
	if lfMajor == 2 {
		lfField = 4
	}
	payload = protowire.AppendTag(payload, protowire.Number(lfField), protowire.BytesType)
	payload = protowire.AppendBytes(payload, []byte{0xde, 0xad, 0xbe, 0xef})

	hash := sha256.Sum256(payload)
	pkgID := hex.EncodeToString(hash[:])

	var out []byte
	out = protowire.AppendTag(out, archiveFieldPayload, protowire.BytesType)
	out = protowire.AppendBytes(out, payload)
	out = protowire.AppendTag(out, archiveFieldHash, protowire.BytesType)
	out = protowire.AppendString(out, pkgID)

	return out, pkgID
}

func TestDecodeArchiveEnvelope_LF2(t *testing.T) {
	raw, expectedPkgID := buildFakeArchive(t, 2, "1")
	id, major, minor, err := decodeArchiveEnvelope(raw)
	if err != nil {
		t.Fatal(err)
	}
	if id != expectedPkgID {
		t.Errorf("package id = %q, want %q", id, expectedPkgID)
	}
	if major != "2" {
		t.Errorf("LFMajor = %q, want \"2\"", major)
	}
	if minor != "1" {
		t.Errorf("LFMinor = %q, want \"1\"", minor)
	}
}

func TestDecodeArchiveEnvelope_LF1(t *testing.T) {
	raw, _ := buildFakeArchive(t, 1, "14")
	_, major, minor, err := decodeArchiveEnvelope(raw)
	if err != nil {
		t.Fatal(err)
	}
	if major != "1" {
		t.Errorf("LFMajor = %q, want \"1\"", major)
	}
	if minor != "14" {
		t.Errorf("LFMinor = %q, want \"14\"", minor)
	}
}

func TestDecodeArchiveEnvelope_UnknownFieldsSkipped(t *testing.T) {
	raw, expectedPkgID := buildFakeArchive(t, 2, "1")
	raw = append(raw, byte(9<<3))
	raw = append(raw, 0x2a)

	id, major, _, err := decodeArchiveEnvelope(raw)
	if err != nil {
		t.Fatalf("unknown fields should be skipped silently, got: %v", err)
	}
	if id != expectedPkgID || major != "2" {
		t.Errorf("envelope decode lost data: id=%q major=%q", id, major)
	}
}

func TestDecodeArchiveEnvelope_Empty(t *testing.T) {
	id, major, minor, err := decodeArchiveEnvelope(nil)
	if err != nil {
		t.Fatal(err)
	}
	if id != "" || major != "" || minor != "" {
		t.Errorf("expected zero values for empty input, got %q/%q/%q", id, major, minor)
	}
}

func TestIsHex(t *testing.T) {
	if !isHex("4ded6b668cb3b64f7a88a30874cd41c75829f5e064b3fbbadf41ec7e8363354f") {
		t.Error("real package id should be hex")
	}
	if isHex("not-hex-z") {
		t.Error("trailing 'z' is not hex")
	}
	_ = isHex("")
}

func TestPackageMetaLFVersion(t *testing.T) {
	cases := []struct {
		major, minor, want string
	}{
		{"2", "1", "2.1"},
		{"1", "14", "1.14"},
		{"2", "dev", "2.dev"},
		{"", "", "?"},
		{"2", "", "2"},
	}
	for _, c := range cases {
		p := &PackageMeta{LFMajor: c.major, LFMinor: c.minor}
		if got := p.LFVersion(); got != c.want {
			t.Errorf("LFVersion(%q,%q) = %q, want %q", c.major, c.minor, got, c.want)
		}
	}
}

func TestPackageIDMismatchDetected(t *testing.T) {
	raw, _ := buildFakeArchive(t, 2, "1")

	gotID, _, _, err := decodeArchiveEnvelope(raw)
	if err != nil {
		t.Fatal(err)
	}
	if gotID == "" {
		t.Fatal("expected non-empty package id from fake envelope")
	}

	num, _, n := protowire.ConsumeTag(raw)
	if n < 0 || num != archiveFieldPayload {
		t.Fatalf("first field should be payload (3), got %d", num)
	}
	pl, _ := protowire.ConsumeBytes(raw[n:])
	hash := sha256.Sum256(pl)
	if !bytes.Equal([]byte(gotID), []byte(hex.EncodeToString(hash[:]))) {
		t.Errorf("envelope hash %q does not match payload hash %x", gotID, hash)
	}
}
