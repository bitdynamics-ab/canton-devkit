package doctor

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/telemetry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/term"
	"github.com/spf13/cobra"
)

var doctorCollectFn = collectDoctor

func Command(deps Deps) *cobra.Command {
	var format string
	var version string
	var portBase int
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Check host readiness for LocalNet (docker, resources, network)",
		Long: `Runs the same preflight checks ` + "`localnet up`" + ` runs before
bringing up a new instance — Docker CLI, daemon reachability,
Compose v2, disk + memory headroom — but reports them in a
diagnostic format with remediation hints for the failures.

Use this before filing a bug or after a fresh OS reinstall.
Exits 0 on all-pass, 2 on any FAIL (matches localnet up's
ExitPreflightFail semantics).`,
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			switch format {
			case "", "table", "json":
			default:
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(),
					"--format must be table or json (got %q)\n", format)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			rep, err := doctorCollectFn(cmd.Context(), deps, doctorOptions{Version: version, PortBase: portBase})
			if err != nil {
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "%s\n", err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			switch format {
			case "", "table":
				writeDoctorTable(cmd.OutOrStdout(), rep)
			case "json":
				if err := writeDoctorJSON(cmd.OutOrStdout(), rep); err != nil {
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(),
						"write JSON output: %s\n", err)
					return exitcode.AsExitError(exitcode.ExitRuntimeFailure)
				}
			}
			if !rep.OK {
				for _, sec := range rep.Sections {
					for _, ch := range sec.Checks {
						if ch.Result == "fail" {
							telemetry.Inc("dpm/doctor_fail", telemetry.Slug(ch.Label))
						}
					}
				}
				return exitcode.AsExitError(exitcode.ExitPreflightFail)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&format, "format", "table", "Output format: table | json")
	cmd.Flags().StringVar(&version, "version", "latest", "Splice version used for memory thresholds")
	cmd.Flags().IntVar(&portBase, "port-base", 0,
		"Check the FIXED host-port block `up --port-base <N>` would claim (N..N+services) instead of ephemeral-port availability. Use to pre-flight a deterministic-port layout.")
	return cmd
}

func writeDoctorTable(w io.Writer, rep types.PreflightReport) {
	_, _ = fmt.Fprintln(w, term.Dimc("Checking host readiness for Canton LocalNet…"))
	_, _ = fmt.Fprintln(w)

	for _, sec := range rep.Sections {
		rows := make([][]string, 0, len(sec.Checks))
		for _, c := range sec.Checks {
			rows = append(rows, []string{
				stepGlyph(c.Result),
				term.Textc(c.Label),
				term.Dimc(c.Detail),
			})
		}
		body := term.Table([]term.Column{
			{Label: ""},
			{Label: "check"},
			{Label: "detail"},
		}, rows)
		_, _ = fmt.Fprintln(w, term.Section(sec.Title, "", body, 0))
		_, _ = fmt.Fprintln(w)
	}

	type remediationBlock struct {
		label string
		steps []string
	}
	var remediations []remediationBlock
	worstKind := term.BoxBrand
	for _, sec := range rep.Sections {
		for _, c := range sec.Checks {
			if len(c.Remediation) == 0 {
				continue
			}
			remediations = append(remediations, remediationBlock{
				label: c.Label,
				steps: c.Remediation,
			})
			switch c.Result {
			case "fail":
				worstKind = term.BoxError
			case "warn":
				if worstKind != term.BoxError {
					worstKind = term.BoxWarn
				}
			}
		}
	}
	if rep.OK && len(remediations) == 0 {
		_, _ = fmt.Fprintln(w, term.Box(term.BoxBrand,
			fmt.Sprintf("%s %s", term.Brandc("✦"), term.Textc(rep.Summary))))
		return
	}
	var body strings.Builder
	body.WriteString(term.Textc(rep.Summary))
	if len(remediations) > 0 {
		body.WriteString("\n\n")
		body.WriteString(term.Dimc("Remediation:"))
		body.WriteString("\n")
		for i, r := range remediations {
			body.WriteString(term.Step(term.StepWarn, r.label, "", ""))
			body.WriteString("\n")

			for j, s := range r.steps {
				body.WriteString("     ")
				body.WriteString(term.Brandc(fmt.Sprintf("%d.", j+1)))
				body.WriteString(" ")
				body.WriteString(term.Textc(s))
				body.WriteString("\n")
			}

			if i < len(remediations)-1 {
				body.WriteString("\n")
			}
		}
	}
	_, _ = fmt.Fprintln(w, term.Box(worstKind, body.String()))
}

func stepGlyph(result string) string {
	switch result {
	case "pass":
		return term.Successc(term.Glyphs.Check)
	case "warn":
		return term.Warnc(term.Glyphs.Warn)
	case "fail":
		return term.Errorc(term.Glyphs.Cross)
	case "skip":
		return term.Dimc(term.Glyphs.Pending)
	}
	return term.Dimc(term.Glyphs.Pending)
}

func writeDoctorJSON(w io.Writer, rep types.PreflightReport) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(rep)
}
