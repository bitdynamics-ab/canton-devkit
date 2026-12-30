package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/bitdynamics-ab/canton-devkit/e2e/harness"
)

type job struct {
	Name   string `json:"name"`
	Suite  string `json:"suite"`
	Test   string `json:"test"`
	Splice string `json:"splice"`
}

var localNetJourneys = []job{
	{Name: "lifecycle-cli", Suite: "lifecycle", Test: "TestLifecycleCLI"},
	{Name: "lifecycle-web", Suite: "lifecycle", Test: "TestLifecycleWeb"},
	{Name: "observability-shared", Suite: "observability", Test: "TestObservabilityShared"},
	{Name: "dar", Suite: "dar", Test: "TestDAR"},
	{Name: "token", Suite: "token", Test: "TestToken"},
	{Name: "config", Suite: "config", Test: "TestConfigFile"},
}

var otherJourneys = []job{
	{Name: "dpm-project", Suite: "dpm", Test: "TestDPMProject"},
}

func main() {
	path := flag.String("catalogue", "internal/platform/splice/versions.json", "Splice version catalogue")
	lines := flag.Int("lines", 1, "how many of the newest release lines to cover")
	flag.Parse()
	if err := run(*path, *lines); err != nil {
		fmt.Fprintln(os.Stderr, "matrix:", err)
		os.Exit(1)
	}
}

func run(path string, lines int) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var catalogue struct {
		Versions []harness.CatalogueVersion `json:"versions"`
	}
	if err := json.Unmarshal(data, &catalogue); err != nil {
		return err
	}
	jobs, err := plan(catalogue.Versions, lines)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(map[string][]job{"include": jobs})
}

func plan(versions []harness.CatalogueVersion, lines int) ([]job, error) {
	releases, err := harness.NewestPerLine(versions, lines)
	if err != nil {
		return nil, err
	}
	var jobs []job
	for _, release := range releases {
		for _, j := range localNetJourneys {
			j.Splice = release
			if release != releases[0] {
				j.Name += "-" + release
			}
			jobs = append(jobs, j)
		}
	}
	return append(jobs, otherJourneys...), nil
}
