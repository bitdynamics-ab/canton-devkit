package darfile

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestReadDARFile_RoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "small.dar")
	want := []byte("not really a DAR but small enough")
	if err := os.WriteFile(path, want, 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	got, err := ReadDARFile(path)
	if err != nil {
		t.Fatalf("ReadDARFile: %v", err)
	}
	if string(got) != string(want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestReadDARFile_RejectsOversize(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "small.dar")
	if err := os.WriteFile(path, []byte("hi"), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	_, err := readWithCap(path, 1)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !errors.Is(err, ErrDARTooLarge) {
		t.Errorf("got error %v, want ErrDARTooLarge", err)
	}
}

func TestReadDARFile_NonexistentFile(t *testing.T) {
	_, err := ReadDARFile("/nonexistent/path/to/nowhere.dar")
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if errors.Is(err, ErrDARTooLarge) {
		t.Error("missing file misidentified as ErrDARTooLarge")
	}
}

func TestReadDARFile_BoundedReaderTOCTOU(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ten.bin")
	if err := os.WriteFile(path, []byte("0123456789"), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	got, err := readWithCap(path, 10)
	if err != nil {
		t.Errorf("at-cap read: %v", err)
	}
	if string(got) != "0123456789" {
		t.Errorf("got %q, want %q", got, "0123456789")
	}
}
