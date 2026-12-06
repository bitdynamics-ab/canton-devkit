package provision

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/topology"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protowire"
)

type fakeBuilder struct {
	calls []string
	err   error
}

func (b *fakeBuilder) build(_ context.Context, dir string, all bool) error {
	b.calls = append(b.calls, dir+" all="+map[bool]string{true: "yes", false: "no"}[all])
	if b.err != nil {
		return b.err
	}
	dars, err := topology.DiscoverDARs(dir)
	if err != nil {
		return err
	}
	for _, d := range dars {
		if err := os.MkdirAll(filepath.Dir(d.Path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(d.Path, []byte("dar"), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func fakeOpenDAR(path string) (DAR, error) {
	if _, err := os.Stat(path); err != nil {
		return DAR{}, err
	}
	name := darName(path)
	return DAR{Name: name, Path: path, Main: "main-" + name, Packages: []string{"main-" + name, "stdlib"}, Bytes: []byte("main-" + name + ",stdlib")}, nil
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func damlProject(t *testing.T, dir, name string) {
	t.Helper()
	writeFile(t, filepath.Join(dir, "daml.yaml"), "name: "+name+"\nversion: 1.0.0\n")
	writeFile(t, filepath.Join(dir, "daml", "Main.daml"), "module Main where\n")
	past := time.Now().Add(-time.Hour)
	for _, p := range []string{filepath.Join(dir, "daml.yaml"), filepath.Join(dir, "daml", "Main.daml")} {
		if err := os.Chtimes(p, past, past); err != nil {
			t.Fatal(err)
		}
	}
}

func packagedLab(source, path string) *types.TopologyPlan {
	plan := labPlan()
	plan.Packages = []types.TopologyPackagePlan{{Name: "assets", Source: source, Path: path, UploadTo: []string{"alpha", "beta"}}}
	plan.Vetting = []types.TopologyVetCell{
		{Package: "assets", Node: "alpha", Synchronizer: "global"},
		{Package: "assets", Node: "alpha", Synchronizer: "settlement"},
		{Package: "assets", Node: "beta", Synchronizer: "global"},
	}
	return plan
}

func packageOptions(b *fakeBuilder) Options {
	return Options{Instance: "lab", RunID: "r", Retry: fastRetry, Build: b.build, OpenDAR: fakeOpenDAR}
}

func TestProvision_BuildsUploadsAndVetsADamlProject(t *testing.T) {
	dir := t.TempDir()
	damlProject(t, dir, "assets")
	c := labClients()
	b := &fakeBuilder{}
	plan := packagedLab(topology.PackageSourceDaml, dir)
	report, err := Provision(context.Background(), plan, c, packageOptions(b))
	if err != nil {
		t.Fatal(err)
	}
	if len(b.calls) != 1 || b.calls[0] != dir+" all=no" {
		t.Fatalf("builds %v", b.calls)
	}
	alpha, beta := c["alpha"], c["beta"]
	if len(alpha.uploads) != 1 || len(beta.uploads) != 1 {
		t.Fatalf("uploads: alpha %d, beta %d", len(alpha.uploads), len(beta.uploads))
	}
	if up := alpha.uploads[0]; up.GetVettingChange() != adminv2.UploadDarFileRequest_VETTING_CHANGE_DONT_VET_ANY_PACKAGES || string(up.GetDarFile()) != "main-assets-1.0.0,stdlib" {
		t.Fatalf("upload %v", up)
	}
	for _, cell := range []struct {
		f    *fakeParticipant
		sync string
	}{{alpha, "global::sync"}, {alpha, "settle::sync"}, {beta, "global::sync"}} {
		if !cell.f.vetted[cell.sync]["main-assets-1.0.0"] || !cell.f.vetted[cell.sync]["stdlib"] {
			t.Errorf("%s: not vetted on %s: %v", cell.f.name, cell.sync, cell.f.vetted)
		}
	}
	if beta.vetted["settle::sync"] != nil {
		t.Error("beta vetted on a synchronizer it was not declared for")
	}
	acts := actions(report)
	for _, k := range []string{
		"packages build /assets",
		"packages package alpha/assets-1.0.0",
		"packages package beta/assets-1.0.0",
		"vetting vetting alpha/assets-1.0.0 on global",
		"vetting vetting alpha/assets-1.0.0 on settlement",
		"vetting vetting beta/assets-1.0.0 on global",
	} {
		if acts[k] != ActionCreated {
			t.Errorf("%s: %q", k, acts[k])
		}
	}

	again, err := Provision(context.Background(), plan, c, packageOptions(b))
	if err != nil {
		t.Fatal(err)
	}
	if len(b.calls) != 1 || len(alpha.uploads) != 1 || len(alpha.vetUpdates) != 2 || len(beta.vetUpdates) != 1 {
		t.Fatalf("replay changed something: builds %d, uploads %d, vet updates %d/%d", len(b.calls), len(alpha.uploads), len(alpha.vetUpdates), len(beta.vetUpdates))
	}
	for k, a := range actions(again) {
		if strings.HasPrefix(k, "packages ") || strings.HasPrefix(k, "vetting ") {
			if a != ActionExists {
				t.Errorf("replay %s: %q", k, a)
			}
		}
	}
}

func TestProvision_RebuildsAStaleDAR(t *testing.T) {
	dir := t.TempDir()
	damlProject(t, dir, "assets")
	b := &fakeBuilder{}
	plan := packagedLab(topology.PackageSourceDaml, dir)
	if _, err := Provision(context.Background(), plan, labClients(), packageOptions(b)); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(dir, "daml", "Main.daml"), future, future); err != nil {
		t.Fatal(err)
	}
	if _, err := Provision(context.Background(), plan, labClients(), packageOptions(b)); err != nil {
		t.Fatal(err)
	}
	if len(b.calls) != 2 {
		t.Fatalf("an edited source must rebuild: %v", b.calls)
	}
}

func TestProvision_BuildsAMultiPackageProjectAtOnce(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "multi-package.yaml"), "packages: [./model, ./app]\n")
	damlProject(t, filepath.Join(root, "model"), "model")
	damlProject(t, filepath.Join(root, "app"), "app")
	c := labClients()
	b := &fakeBuilder{}
	if _, err := Provision(context.Background(), packagedLab(topology.PackageSourceDaml, root), c, packageOptions(b)); err != nil {
		t.Fatal(err)
	}
	if len(b.calls) != 1 || b.calls[0] != root+" all=yes" {
		t.Fatalf("builds %v", b.calls)
	}
	if len(c["alpha"].uploads) != 2 || !c["alpha"].vetted["settle::sync"]["main-model-1.0.0"] || !c["alpha"].vetted["settle::sync"]["main-app-1.0.0"] {
		t.Fatalf("alpha uploads %d, vetted %v", len(c["alpha"].uploads), c["alpha"].vetted)
	}
}

func TestProvision_UploadsAPrebuiltDARWithoutBuilding(t *testing.T) {
	path := filepath.Join(t.TempDir(), "assets.dar")
	writeFile(t, path, "dar")
	c := labClients()
	b := &fakeBuilder{}
	if _, err := Provision(context.Background(), packagedLab(topology.PackageSourceDAR, path), c, packageOptions(b)); err != nil {
		t.Fatal(err)
	}
	if len(b.calls) != 0 || len(c["beta"].uploads) != 1 || !c["beta"].vetted["global::sync"]["main-assets"] {
		t.Fatalf("builds %v, beta uploads %d", b.calls, len(c["beta"].uploads))
	}
}

func TestProvision_AFailedBuildFailsProvisioning(t *testing.T) {
	dir := t.TempDir()
	damlProject(t, dir, "assets")
	c := labClients()
	b := &fakeBuilder{err: errors.New("Main.daml:3: parse error")}
	_, err := Provision(context.Background(), packagedLab(topology.PackageSourceDaml, dir), c, packageOptions(b))
	if err == nil || err.Error() != "packages: build assets: Main.daml:3: parse error" {
		t.Fatalf("err = %v", err)
	}
	if len(c["alpha"].uploads) != 0 {
		t.Fatal("uploaded after a failed build")
	}
}

func TestProvision_AFailedUploadFailsProvisioning(t *testing.T) {
	dir := t.TempDir()
	damlProject(t, dir, "assets")
	c := labClients()
	c["alpha"].failures["UploadDarFile"] = []error{status.Error(codes.InvalidArgument, "KNOWN_PACKAGE_VERSION")}
	report, err := Provision(context.Background(), packagedLab(topology.PackageSourceDaml, dir), c, packageOptions(&fakeBuilder{}))
	if err == nil || !strings.Contains(err.Error(), "packages: package assets-1.0.0 on alpha: upload") || !strings.Contains(err.Error(), "KNOWN_PACKAGE_VERSION") {
		t.Fatalf("err = %v", err)
	}
	if acts := actions(report); acts["packages package alpha/assets-1.0.0"] != ActionFailed || len(c["alpha"].vetUpdates) != 0 {
		t.Fatalf("actions %v, vet updates %d", acts, len(c["alpha"].vetUpdates))
	}
}

func TestProvision_AMissingDARFailsProvisioning(t *testing.T) {
	_, err := Provision(context.Background(), packagedLab(topology.PackageSourceDAR, filepath.Join(t.TempDir(), "gone.dar")), labClients(), packageOptions(&fakeBuilder{}))
	if err == nil || !strings.Contains(err.Error(), "packages: dar assets:") {
		t.Fatalf("err = %v", err)
	}
}

func TestProvision_WaitsUntilTheVettingShows(t *testing.T) {
	dir := t.TempDir()
	damlProject(t, dir, "assets")
	c := labClients()
	c["alpha"].vetLag = 3
	if _, err := Provision(context.Background(), packagedLab(topology.PackageSourceDaml, dir), c, packageOptions(&fakeBuilder{})); err != nil {
		t.Fatal(err)
	}
	if n := len(c["alpha"].vetUpdates); n != 2 {
		t.Fatalf("alpha vetted %d times while the change was not visible, want once per synchronizer", n)
	}
}

func archive(lf string) ([]byte, string) {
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

func writeDAR(t *testing.T, path string) (string, string) {
	t.Helper()
	mainRaw, mainID := archive("main")
	depRaw, depID := archive("dep")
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
	writeFile(t, path, buf.String())
	return mainID, depID
}

func TestOpenDAR_ReadsThePackageIDs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "assets-1.0.0.dar")
	mainID, depID := writeDAR(t, path)
	d, err := OpenDAR(path)
	if err != nil {
		t.Fatal(err)
	}
	if d.Name != "assets-1.0.0" || d.Main != mainID || len(d.Packages) != 2 || d.Packages[0] != mainID || d.Packages[1] != depID || len(d.Bytes) == 0 {
		t.Fatalf("OpenDAR = %+v", d)
	}
	if _, err := OpenDAR(filepath.Join(t.TempDir(), "missing.dar")); err == nil {
		t.Fatal("a missing DAR must be an error")
	}
	bad := filepath.Join(t.TempDir(), "bad.dar")
	writeFile(t, bad, "not a zip")
	if _, err := OpenDAR(bad); err == nil {
		t.Fatal("a corrupt DAR must be an error")
	}
}

func TestDeclares_Packages(t *testing.T) {
	if !Declares(&types.TopologyPlan{Packages: []types.TopologyPackagePlan{{Name: "a"}}}) {
		t.Fatal("a topology with only packages still provisions")
	}
}
