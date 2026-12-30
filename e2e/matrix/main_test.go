package main

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/e2e/harness"
)

func TestPlan(t *testing.T) {
	versions := []harness.CatalogueVersion{{Tag: "0.9.4"}, {Tag: "0.10.6"}, {Tag: "0.11.0"}}
	for lines, want := range map[int][]string{
		1: {"lifecycle-cli", "lifecycle-web", "observability-shared", "dar", "token", "config", "dpm-project"},
		2: {"lifecycle-cli", "lifecycle-web", "observability-shared", "dar", "token", "config",
			"lifecycle-cli-0.10.6", "lifecycle-web-0.10.6", "observability-shared-0.10.6", "dar-0.10.6", "token-0.10.6", "config-0.10.6", "dpm-project"},
	} {
		jobs, err := plan(versions, lines)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, j := range jobs {
			names = append(names, j.Name)
			if (j.Splice == "") != (j.Suite == "dpm") {
				t.Errorf("%s runs on Splice %q", j.Name, j.Splice)
			}
		}
		if !slices.Equal(names, want) {
			t.Errorf("%d lines: %q, want %q", lines, names, want)
		}
	}
	if jobs, err := plan(versions, 4); err == nil {
		t.Errorf("more lines than the catalogue has planned %v", jobs)
	}
}

func TestEveryJourneyIsPlanned(t *testing.T) {
	var planned []string
	for _, j := range slices.Concat(localNetJourneys, otherJourneys) {
		planned = append(planned, j.Suite+"/"+j.Test)
	}
	files, err := filepath.Glob("../*/*_test.go")
	if err != nil {
		t.Fatal(err)
	}
	journey := regexp.MustCompile(`func (Test\w+)\(t \*testing\.T\) \{\n\th := harness\.New\(`)
	var written []string
	for _, file := range files {
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range journey.FindAllStringSubmatch(string(source), -1) {
			written = append(written, filepath.Base(filepath.Dir(file))+"/"+match[1])
		}
	}
	slices.Sort(planned)
	slices.Sort(written)
	if !slices.Equal(planned, written) {
		t.Errorf("journeys in the matrix %q differ from those in e2e/ %q", planned, written)
	}
}
