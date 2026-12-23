package localnetconfig

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

const provisionedLab = "version: 1\nname: lab\ndedicatedSynchronizers: {s1: {}}\nvalidators: [{name: alpha, synchronizers: [{name: s1}]}, {name: beta}]\n"

func provisionedInstance(t *testing.T, packages string) (*registry.State, string) {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "app", damlProjectFile), "name: app\nversion: 1.0.0\n")
	writeFile(t, filepath.Join(dir, "deps", "token.dar"), "dar")
	yaml := provisionedLab + packages
	f, _ := Parse([]byte(yaml))
	plan, issues := NewPlan(f, PlanInput{Instance: "lab", Dirs: []string{dir}})
	if HasErrors(issues) {
		t.Fatal(issues)
	}
	names := make([]string, 0, len(plan.Packages))
	for _, p := range plan.Packages {
		names = append(names, p.Name)
	}
	data, err := EncodeSavedPlan(plan, names, map[string][]ProvisionedDAR{"app": {{Name: "app-1.0.0", MainPackageID: "main", PackageIDs: []string{"main", "dep"}}}})
	if err != nil {
		t.Fatal(err)
	}
	s := registry.NewState("lab", "0.10.4")
	s.DataDir = t.TempDir()
	s.Topology = &registry.Topology{Digest: plan.Digest, Applied: plan.Digest, Dirs: []string{dir}}
	writeFile(t, filepath.Join(s.DataDir, DirName, InputFile), yaml)
	writeFile(t, filepath.Join(s.DataDir, DirName, PlanFile), string(data))
	return s, dir
}

func issuesOf(t *testing.T, s *registry.State, yaml string) []string {
	t.Helper()
	in, err := SavedInput(s)
	if err != nil {
		t.Fatal(err)
	}
	f, _ := Parse([]byte(yaml))
	issues := Validate(f, ValidateEnv{Dirs: in.Dirs, Provisioned: in.Provisioned})
	if !HasErrors(issues) {
		prior, err := SavedPlan(s)
		if err != nil {
			t.Fatal(err)
		}
		_, issues = NewPlan(f, PlanInput{Instance: "lab", Dirs: in.Dirs, Prior: prior, Provisioned: in.Provisioned})
	}
	out := []string{}
	for _, i := range issues {
		out = append(out, string(i.Severity)+" "+i.Path+": "+i.Message)
	}
	return out
}

func TestAProvisionedPackageOutlivesItsSource(t *testing.T) {
	packages := "packages: [{dar: deps/token.dar, uploadTo: [alpha, beta], vet: {global: [alpha]}}, {project: app, uploadTo: [beta]}]\n"
	s, dir := provisionedInstance(t, packages)
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	dar, app := filepath.Join(dir, "deps", "token.dar"), filepath.Join(dir, "app")
	for _, tc := range []struct {
		name, packages string
		want           []string
	}{
		{"as provisioned", packages, []string{
			"warning packages[0]: " + dar + " is gone; package token stays as the last up left it",
			"warning packages[1]: " + app + " is gone; package app stays as the last up left it",
		}},
		{"fewer targets", "packages: [{dar: deps/token.dar, uploadTo: [alpha], vet: {global: [alpha]}}]\n", []string{
			"warning packages[0]: " + dar + " is gone; package token stays as the last up left it",
		}},
		{"another target", "packages: [{project: app, uploadTo: [alpha, beta], vet: {global: [beta]}}]\n", []string{
			"error packages[0]: " + app + " is gone, and DevKit needs it to upload it to alpha and to vet it for alpha on s1",
		}},
		{"more vetting", "packages: [{dar: deps/token.dar, uploadTo: [alpha, beta], vet: {global: [alpha, beta]}}]\n", []string{
			"error packages[0]: " + dar + " is gone, and DevKit needs it to vet it for beta on global",
		}},
		{"another package", "packages: [{dar: deps/other.dar, uploadTo: [beta]}]\n", []string{
			"error packages[0].dar: deps/other.dar not found (looked in " + dir + ")",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := issuesOf(t, s, provisionedLab+tc.packages); !slices.Equal(got, tc.want) {
				t.Errorf("issues:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(tc.want, "\n  "))
			}
		})
	}
}

func TestProvisionedPackagesOfAPlanSavedWithoutThem(t *testing.T) {
	s := fileInstance(t, savedLab)
	if got, err := ProvisionedPackages(s); len(got) != 0 || err != nil {
		t.Errorf("provisioned %v, %v", got, err)
	}
	if got, err := ProvisionedPackages(nil); got != nil || err != nil {
		t.Errorf("provisioned %v, %v", got, err)
	}
	if got, err := ProvisionedDARs(s); len(got) != 0 || err != nil {
		t.Errorf("DARs %v, %v", got, err)
	}
}

func TestProvisionedDARsKeepTheirPackageIDs(t *testing.T) {
	s, _ := provisionedInstance(t, "packages: [{project: app, uploadTo: [beta]}]\n")
	got, err := ProvisionedDARs(s)
	if err != nil {
		t.Fatal(err)
	}
	if dars := got["app"]; len(dars) != 1 || dars[0].MainPackageID != "main" || !slices.Equal(dars[0].PackageIDs, []string{"main", "dep"}) {
		t.Errorf("DARs %+v", got)
	}
}
