package env

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/invocation"

	apitypes "github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/instancename"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/spf13/cobra"
)

func Command() *cobra.Command {
	var (
		name   string
		format string
	)
	cmd := &cobra.Command{
		Use:   "env [name]",
		Short: "Export LocalNet endpoints and credentials as env vars",
		Long: `Prints an exported KEY=value block summarising the named LocalNet
instance -- every host port from the Ports map (Ledger / JSON /
admin APIs per role, wallet UIs, scan UI, postgres) plus the
user/audience for each captured credential, the participant names
(CANTON_PARTICIPANTS, CANTON_DEFAULT_PARTICIPANT) and the real on-ledger
party ids. Use with:

  eval "$(` + invocation.Name() + ` localnet env hubble)"

Formats:

  shell       POSIX single-quoted export KEY='value'  (default; eval-safe)
  dotenv      double-quoted KEY="value" with $/\/" escapes (dotenv spec)
  github-env  bare KEY=value lines for the GitHub Actions environment file:
                ` + invocation.Name() + ` localnet env ci --format github-env >> "$GITHUB_ENV"
              (shell/dotenv carry comments + quotes that $GITHUB_ENV rejects)
  json        machine-readable shape; matches the Web UI handler

JWT variables contain the captured LocalNet credentials. LocalNet uses
dev-only credentials and is intended for loopback development.`,
		Args:          cobra.MaximumNArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			resolved, err := instancename.ResolveName(cmd, args)
			if err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			name = resolved
			if err := instancename.ValidateName(name); err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			ex, err := buildEnvExport(name)
			if err != nil {
				if errors.Is(err, registry.ErrNotFound) {
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "no LocalNet instance named %q\n", name)
					return exitcode.AsExitError(exitcode.ExitUserError)
				}
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "%s\n", err)
				return exitcode.AsExitError(exitcode.ExitRuntimeFailure)
			}
			switch format {
			case "", "shell":
				return writeEnvShell(cmd.OutOrStdout(), ex)
			case "dotenv":
				return writeEnvDotenv(cmd.OutOrStdout(), ex)
			case "github-env":
				return writeEnvGithub(cmd.OutOrStdout(), ex)
			case "json":
				return writeEnvJSON(cmd.OutOrStdout(), ex)
			default:
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(),
					"--format must be shell, dotenv, github-env, or json (got %q)\n", format)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
		},
	}
	cmd.Flags().StringVar(&name, "name", "",
		"Identifier of the LocalNet instance to export. Can also be passed as a positional argument.")
	cmd.Flags().StringVar(&format, "format", "shell",
		"Output format: shell | dotenv | github-env | json")
	return cmd
}

func writeEnvShell(w io.Writer, ex apitypes.EnvExport) error {
	if _, err := fmt.Fprintf(w, "# Canton DevKit · localnet %s\n", shellQuote(ex.Instance)); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(w, "# Source these in your app or CI step:"); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "#   eval \"$("+invocation.Name()+" localnet env %s)\"\n", shellQuote(ex.Instance)); err != nil {
		return err
	}
	for _, k := range sortedKeys(ex.Vars) {
		if _, err := fmt.Fprintf(w, "export %s=%s\n", k, shellQuote(ex.Vars[k])); err != nil {
			return err
		}
	}
	return nil
}

func writeEnvDotenv(w io.Writer, ex apitypes.EnvExport) error {
	if _, err := fmt.Fprintf(w, "# Canton DevKit · localnet %s\n", ex.Instance); err != nil {
		return err
	}
	for _, k := range sortedKeys(ex.Vars) {
		if _, err := fmt.Fprintf(w, "%s=%s\n", k, dotenvQuote(ex.Vars[k])); err != nil {
			return err
		}
	}
	return nil
}

func writeEnvGithub(w io.Writer, ex apitypes.EnvExport) error {
	for _, k := range sortedKeys(ex.Vars) {
		v := ex.Vars[k]
		if !strings.ContainsAny(v, "\r\n") {
			if _, err := fmt.Fprintf(w, "%s=%s\n", k, v); err != nil {
				return err
			}
			continue
		}
		delim := githubEnvDelimiter(v)
		if _, err := fmt.Fprintf(w, "%s<<%s\n%s\n%s\n", k, delim, v, delim); err != nil {
			return err
		}
	}
	return nil
}

func githubEnvDelimiter(value string) string {
	delim := "CANTON_DEVKIT_EOF"
	for strings.Contains(value, delim) {
		delim += "_"
	}
	return delim
}

func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func dotenvQuote(s string) string {
	r := strings.NewReplacer(
		`\`, `\\`,
		`"`, `\"`,
		`$`, `\$`,
		"`", "\\`",
	)
	return `"` + r.Replace(s) + `"`
}

func writeEnvJSON(w io.Writer, ex apitypes.EnvExport) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(ex)
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
