package main

import (
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/e2e/harness"
)

func TestRenderCountsOnlyVerifiedItemsFromPassingJourneys(t *testing.T) {
	var out strings.Builder
	err := render(&out, []string{"failed", "missing", "used", "verified"}, []harness.Report{
		{Journey: "good", Passed: true, Items: map[string][]string{"verified": {"works"}, "used": {}}},
		{Journey: "bad", Passed: false, Items: map[string][]string{"failed": {"works"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"**1 of 4 commands and routes verified.**",
		"- `verified`: works",
		"- `failed`\n- `missing`\n- `used`",
		"| bad |  | failed, not counted |",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}
}

func TestRenderFailsWithoutReports(t *testing.T) {
	if err := render(&strings.Builder{}, []string{"a"}, nil); err == nil {
		t.Error("no reports must not look like a result")
	}
}
