package darfiletest

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
)

func Write(t testing.TB, path string) (mainID, depID string) {
	t.Helper()
	return WriteMain(t, path, "main")
}

func WriteMain(t testing.TB, path, main string) (mainID, depID string) {
	t.Helper()
	mainRaw, mainID := dalf(main)
	depRaw, depID := dalf("dep")
	mainDalf, depDalf := "assets-1.0.0-"+mainID+".dalf", "daml-prim-"+depID+".dalf"
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range map[string][]byte{
		"META-INF/MANIFEST.MF": []byte("Manifest-Version: 1.0\nName: assets-1.0.0\nMain-Dalf: " + mainDalf + "\nDalfs: " + mainDalf + ", " + depDalf + "\nFormat: daml-lf\n"),
		mainDalf:               mainRaw,
		depDalf:                depRaw,
	} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return mainID, depID
}

func dalf(lf string) ([]byte, string) {
	var payload []byte
	payload = protowire.AppendTag(payload, 3, protowire.BytesType)
	payload = protowire.AppendString(payload, "1")
	payload = protowire.AppendTag(payload, 4, protowire.BytesType)
	payload = protowire.AppendBytes(payload, []byte(lf))
	sum := sha256.Sum256(payload)
	id := hex.EncodeToString(sum[:])
	var out []byte
	out = protowire.AppendTag(out, 3, protowire.BytesType)
	out = protowire.AppendBytes(out, payload)
	out = protowire.AppendTag(out, 4, protowire.BytesType)
	out = protowire.AppendString(out, id)
	return out, id
}
