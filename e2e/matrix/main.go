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
}

var otherJourneys = []job{
	{Name: "dpm-project", Suite: "dpm", Test: "TestDPMProject"},
}

func main() {
	path := flag.String("catalogue", "internal/platform/splice/versions.json", "Splice version catalogue")
	from := flag.String("from", "", "oldest release line to cover, such as 0.8; empty covers only the newest release")
	flag.Parse()
	if err := run(*path, *from); err != nil {
		fmt.Fprintln(os.Stderr, "matrix:", err)
		os.Exit(1)
	}
}

func run(path, from string) error {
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
	jobs, err := plan(catalogue.Versions, from)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(map[string][]job{"include": jobs})
}

func plan(versions []harness.CatalogueVersion, from string) ([]job, error) {
	newest, err := harness.NewestStable(versions)
	if err != nil {
		return nil, err
	}
	releases := []string{newest}
	if from != "" {
		if releases, err = harness.NewestPerLine(versions, from); err != nil {
			return nil, err
		}
	}
	var jobs []job
	for _, release := range releases {
		for _, j := range localNetJourneys {
			j.Splice = release
			if release != newest {
				j.Name += "-" + release
			}
			jobs = append(jobs, j)
		}
	}
	return append(jobs, otherJourneys...), nil
}
