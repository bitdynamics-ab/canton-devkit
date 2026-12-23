package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/e2e/harness"
)

func main() {
	surfacePath := flag.String("surface", "SURFACE.txt", "public surface manifest")
	reports := flag.String("reports", "", "directory with coverage-*.json files")
	flag.Parse()
	surface, err := harness.LoadSurface(*surfacePath)
	if err == nil {
		var found []harness.Report
		if found, err = harness.ReadReports(*reports); err == nil {
			err = render(os.Stdout, surface.Items(), found)
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "coverage:", err)
		os.Exit(1)
	}
}

func render(out io.Writer, items []string, reports []harness.Report) error {
	if len(reports) == 0 {
		return fmt.Errorf("no coverage reports found")
	}
	checks := map[string][]string{}
	var b strings.Builder
	b.WriteString("### E2E coverage (report only)\n\n| Journey | Splice | Result |\n|---|---|---|\n")
	for _, r := range reports {
		result := "failed, not counted"
		if r.Passed {
			result = "passed"
		}
		fmt.Fprintf(&b, "| %s | %s | %s |\n", r.Journey, r.SpliceVersion, result)
		for item, verified := range r.Items {
			if !r.Passed {
				continue
			}
			for _, check := range verified {
				if !slices.Contains(checks[item], check) {
					checks[item] = append(checks[item], check)
				}
			}
		}
	}
	var covered, missing []string
	for _, item := range items {
		if len(checks[item]) > 0 {
			slices.Sort(checks[item])
			covered = append(covered, fmt.Sprintf("- `%s`: %s", item, strings.Join(checks[item], "; ")))
		} else {
			missing = append(missing, "- `"+item+"`")
		}
	}
	fmt.Fprintf(&b, "\n**%d of %d commands and routes verified.**\n", len(covered), len(items))
	for _, section := range []struct {
		title string
		lines []string
	}{{"Verified", covered}, {"Not verified", missing}} {
		fmt.Fprintf(&b, "\n<details><summary>%s (%d)</summary>\n\n%s\n\n</details>\n",
			section.title, len(section.lines), strings.Join(section.lines, "\n"))
	}
	_, err := io.WriteString(out, b.String())
	return err
}
