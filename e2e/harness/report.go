package harness

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

type Report struct {
	Journey       string              `json:"journey"`
	SpliceVersion string              `json:"splice_version"`
	Passed        bool                `json:"passed"`
	Items         map[string][]string `json:"items"`
}

type Call struct {
	items  []string
	checks []string
}

func (c *Call) Verified(check string) { c.checks = append(c.checks, check) }

func (c *Call) Join(others ...*Call) *Call {
	for _, other := range others {
		c.items = append(c.items, other.items...)
	}
	return c
}

func buildReport(journey, version string, passed bool, calls []*Call) Report {
	r := Report{Journey: journey, SpliceVersion: version, Passed: passed, Items: map[string][]string{}}
	for _, c := range calls {
		for _, item := range c.items {
			checks := r.Items[item]
			if checks == nil {
				checks = []string{}
			}
			for _, check := range c.checks {
				if !slices.Contains(checks, check) {
					checks = append(checks, check)
				}
			}
			r.Items[item] = checks
		}
	}
	return r
}

func (r Report) write(dir string) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "coverage-"+r.Journey+"-"+r.SpliceVersion+".json"), append(data, '\n'), 0o644)
}

func ReadReports(dir string) ([]Report, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "coverage-*.json"))
	if err != nil {
		return nil, err
	}
	var reports []Report
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		var r Report
		if err := json.Unmarshal(data, &r); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		reports = append(reports, r)
	}
	return reports, nil
}
