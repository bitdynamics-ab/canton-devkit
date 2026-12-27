package main

import (
	"slices"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/e2e/harness"
)

func TestPlan(t *testing.T) {
	versions := []harness.CatalogueVersion{{Tag: "0.7.5"}, {Tag: "0.8.4"}, {Tag: "0.11.0"}}
	for from, want := range map[string][]string{
		"": {"lifecycle-cli", "lifecycle-web", "observability-shared", "dar", "dpm-project"},
		"0.8": {"lifecycle-cli", "lifecycle-web", "observability-shared", "dar",
			"lifecycle-cli-0.8.4", "lifecycle-web-0.8.4", "observability-shared-0.8.4", "dar-0.8.4", "dpm-project"},
	} {
		jobs, err := plan(versions, from)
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
			t.Errorf("from %q: %q, want %q", from, names, want)
		}
	}
	if jobs, err := plan(versions, "0.12"); err == nil {
		t.Errorf("a line without releases planned %v", jobs)
	}
}
