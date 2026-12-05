package localnet

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/topology"
	"github.com/spf13/cobra"
)

func buildTopology() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "topology",
		Short: "Validate, scaffold and describe LocalNet topology files",
		Long: `A topology file declares a LocalNet in YAML: validators, dedicated
synchronizers, parties, users and packages. These commands check a file,
write a starter file and print the JSON Schema that editors use.`,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				_ = cmd.Help()
				return fmt.Errorf("unknown topology command %q", args[0])
			}
			return cmd.Help()
		},
	}
	cmd.AddCommand(buildTopologyValidate())
	cmd.AddCommand(buildTopologySchema())
	cmd.AddCommand(buildTopologyInit())
	return cmd
}

func buildTopologyValidate() *cobra.Command {
	var (
		format string
		opts   topology.CheckOptions
	)
	cmd := &cobra.Command{
		Use:   "validate <file>",
		Short: "Check a topology file and report each problem with its line and column",
		Long: `Check a topology file: YAML syntax, unknown keys, value types, names and
limits, references between validators, synchronizers, upload targets and
vetting lists, the Splice version, and that each DAR file and Daml project
exists. Relative paths are looked up next to the file, then in the current
directory.

Exits 0 when the file has no errors, even with warnings, and 1 otherwise.
With --strict, warnings also fail. The Web UI runs the same check through
POST /api/topology/validate.`,
		Args:          cobra.ExactArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := localnet.ValidateFormat(format, "text", "json"); err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return localnet.AsExitError(localnet.ExitUserError)
			}
			return localnet.AsExitError(runTopologyValidate(cmd.OutOrStdout(), cmd.ErrOrStderr(), args[0], format, opts))
		},
	}
	cmd.Flags().StringVar(&format, "format", "text", "Output format: text or json.")
	cmd.Flags().BoolVar(&opts.Strict, "strict", false, "Fail on warnings as well as errors.")
	cmd.Flags().StringVar(&opts.SpliceVersion, "splice", "", "Check the file as if its spliceVersion were this Splice release.")
	return cmd
}

func runTopologyValidate(out, errw io.Writer, file, format string, opts topology.CheckOptions) int {
	data, err := os.ReadFile(file)
	if err != nil {
		_, _ = fmt.Fprintln(errw, err)
		return localnet.ExitUserError
	}
	opts.Dirs = topologyDirs(file)
	report := topology.Check(data, opts)
	if format == "json" {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
	} else {
		for _, issue := range report.Issues {
			_, _ = fmt.Fprintln(out, formatTopologyIssue(file, issue))
		}
		_, _ = fmt.Fprintf(out, "%s, %s\n", countOf(report.Errors, "error"), countOf(report.Warnings, "warning"))
	}
	if !report.Valid {
		return localnet.ExitUserError
	}
	return localnet.ExitSuccess
}

func topologyDirs(file string) []string {
	abs, _ := filepath.Abs(file)
	dirs := []string{filepath.Dir(abs)}
	if cwd, err := os.Getwd(); err == nil && cwd != dirs[0] {
		dirs = append(dirs, cwd)
	}
	return dirs
}

func formatTopologyIssue(file string, issue types.TopologyIssue) string {
	loc := file
	if issue.Line > 0 {
		loc = fmt.Sprintf("%s:%d:%d", file, issue.Line, issue.Column)
	}
	msg := issue.Message
	if issue.Path != "" {
		msg = issue.Path + ": " + msg
	}
	return fmt.Sprintf("%s: %s: %s", loc, issue.Severity, msg)
}

func countOf(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

func buildTopologySchema() *cobra.Command {
	return &cobra.Command{
		Use:   "schema",
		Short: "Print the JSON Schema for topology files",
		Long: `Print the JSON Schema (draft-07) for version 1 topology files. Editors with
JSON Schema support use it to complete and check topology files; files from
topology init point at the copy published with the DevKit source. The Web UI
reads the same schema from GET /api/topology/schema.`,
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := cmd.OutOrStdout().Write(topology.JSONSchema())
			return err
		},
	}
}

func buildTopologyInit() *cobra.Command {
	var (
		profile string
		out     string
		force   bool
	)
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Write a starter topology file",
		Long: `Write a starter topology file from a built-in profile:

  default      app-provider and app-user on the Global synchronizer
  multi-sync   the same validators, also connected to app-synchronizer

The file's first line points editors at the JSON Schema. An existing file is
kept unless --force is set; --out - writes to standard output. The Web UI
lists the same files from GET /api/topology/builtins.`,
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return localnet.AsExitError(runTopologyInit(cmd.OutOrStdout(), cmd.ErrOrStderr(), profile, out, force))
		},
	}
	cmd.Flags().StringVar(&profile, "profile", "default", "Built-in profile: default or multi-sync.")
	cmd.Flags().StringVar(&out, "out", "localnet.yaml", "File to write, or - for standard output.")
	cmd.Flags().BoolVar(&force, "force", false, "Overwrite the file if it exists.")
	return cmd
}

func runTopologyInit(stdout, errw io.Writer, profile, out string, force bool) int {
	data, err := topology.InitYAML(profile)
	if err != nil {
		_, _ = fmt.Fprintln(errw, err)
		return localnet.ExitUserError
	}
	if out == "-" {
		_, _ = stdout.Write(data)
		return localnet.ExitSuccess
	}
	err = writeNewFile(out, data, force)
	switch {
	case errors.Is(err, fs.ErrExist):
		_, _ = fmt.Fprintf(errw, "%s already exists; pass --force to overwrite it\n", out)
		return localnet.ExitUserError
	case err != nil:
		_, _ = fmt.Fprintln(errw, err)
		return localnet.ExitUserError
	}
	_, _ = fmt.Fprintf(stdout, "Wrote %s from the %s profile.\n", out, profile)
	return localnet.ExitSuccess
}

func writeNewFile(path string, data []byte, force bool) error {
	flags := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	if !force {
		flags |= os.O_EXCL
	}
	f, err := os.OpenFile(path, flags, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Close())
}
