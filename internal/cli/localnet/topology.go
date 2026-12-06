package localnet

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/topology"
	"github.com/bitdynamics-ab/canton-devkit/internal/ui/term"
	"github.com/spf13/cobra"
)

func buildTopology() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "topology",
		Short: "Validate, scaffold and describe LocalNet topology files",
		Long: `A topology file declares a LocalNet in YAML: validators, dedicated
synchronizers, parties, users and packages. These commands check a file,
show what it plans, write a starter file and print the JSON Schema that
editors use. For an instance created from a file, verify checks the running
instance against it and status shows it with the last verify result.`,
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
	cmd.AddCommand(buildTopologyPlan())
	cmd.AddCommand(buildTopologySchema())
	cmd.AddCommand(buildTopologyInit())
	cmd.AddCommand(buildTopologyVerify())
	cmd.AddCommand(buildTopologyStatus())
	cmd.AddCommand(buildTopologyApply())
	cmd.AddCommand(buildTopologyExport())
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
	opts.Dirs, opts.Project = topologyDirs(file), topology.CurrentProject()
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

func buildTopologyPlan() *cobra.Command {
	var format, name string
	cmd := &cobra.Command{
		Use:   "plan <file>",
		Short: "Show the nodes, ports, databases and memory a topology file plans",
		Long: `Check a topology file and show what it plans: each validator and synchronizer
with its origin, slot, published ports and connections, the parties, users,
packages and vetting, the databases, and the memory Docker needs.

Generated validators take slots in file order and keep them across plans;
published ports follow basePort, or are chosen when the LocalNet starts.
When the instance (--name, or the file's name) is registered, the plan is
compared with it and each change is classed as provision, restart or
recreate.

Exits 0 when the plan has no errors and 1 otherwise. The Web UI runs the
same plan through POST /api/topology/plan.`,
		Args:          cobra.ExactArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := localnet.ValidateFormat(format, "text", "json"); err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return localnet.AsExitError(localnet.ExitUserError)
			}
			if name != "" {
				if err := registry.ValidateName(name); err != nil {
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "--name %v\n", err)
					return localnet.AsExitError(localnet.ExitUserError)
				}
			}
			return localnet.AsExitError(runTopologyPlan(cmd.OutOrStdout(), cmd.ErrOrStderr(), args[0], format, name))
		},
	}
	cmd.Flags().StringVar(&format, "format", "text", "Output format: text or json.")
	cmd.Flags().StringVar(&name, "name", "", "Instance to plan for and compare with; defaults to the file's name.")
	return cmd
}

func runTopologyPlan(out, errw io.Writer, file, format, name string) int {
	data, err := os.ReadFile(file)
	if err != nil {
		_, _ = fmt.Fprintln(errw, err)
		return localnet.ExitUserError
	}
	dirs := topologyDirs(file)
	report := localnet.TopologyPlanReport(data, name, dirs, topology.CurrentProject())
	if format == "json" {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
	} else {
		for _, issue := range report.Issues {
			_, _ = fmt.Fprintln(out, formatTopologyIssue(file, issue))
		}
		if report.Plan != nil {
			if len(report.Issues) > 0 {
				_, _ = fmt.Fprintln(out)
			}
			printTopologyPlan(out, dirs[0], report.Plan, report.Changes)
		}
	}
	if !report.Valid {
		return localnet.ExitUserError
	}
	return localnet.ExitSuccess
}

func printTopologyPlan(out io.Writer, base string, plan *types.TopologyPlan, changes *types.TopologyChanges) {
	roles := make([]string, 0, len(plan.UpstreamRoles))
	for _, r := range plan.UpstreamRoles {
		state := "off"
		if r.On {
			state = "on"
		}
		roles = append(roles, r.Name+" "+state)
	}
	_, _ = fmt.Fprintf(out, "%s · Splice %s · upstream roles: %s\n\n", cmp.Or(plan.Instance, "unnamed LocalNet"), plan.SpliceVersion, strings.Join(roles, ", "))
	printTable(out, []string{"validator", "origin", "slot", "ledger", "admin", "json", "synchronizers"}, nodeRows(plan.Nodes))
	printTable(out, []string{"synchronizer", "origin", "slot", "sequencer", "mediator", "members"}, syncRows(plan.Synchronizers))
	printTable(out, []string{"party", "validator", "amulets", "synchronizers"}, partyRows(plan.Parties))
	printTable(out, []string{"user", "validator", "primary party", "rights"}, userRows(plan.Users))
	printTable(out, []string{"package", "source", "path", "dars", "upload to"}, packageRows(base, plan.Packages))
	printTable(out, []string{"package", "synchronizer", "vetted by"}, vetRows(plan.Vetting))
	if len(plan.Databases) > 0 {
		_, _ = fmt.Fprintf(out, "Databases: %s\n", strings.Join(plan.Databases, ", "))
	}
	_, _ = fmt.Fprintf(out, "Memory: Docker needs at least %s, %s recommended.\n", gigabytes(plan.Memory.MinBytes), gigabytes(plan.Memory.RecommendedBytes))
	if plan.UpstreamEquivalent {
		_, _ = fmt.Fprintln(out, "The plan matches the built-in LocalNet.")
	}
	_, _ = fmt.Fprintln(out)
	if changes != nil && changes.Basis == topology.BasisInferred {
		_, _ = fmt.Fprintln(out, "Compared with built-in profile; no saved instance plan.")
	}
	switch {
	case changes != nil && len(changes.Items) == 0:
		_, _ = fmt.Fprintf(out, "No changes against instance %s.\n", changes.Instance)
	case changes != nil && changes.Class == topology.ChangeNone:
		_, _ = fmt.Fprintf(out, "Differences from instance %s that need no action:\n", changes.Instance)
		printChanges(out, changes.Items)
	case changes != nil:
		_, _ = fmt.Fprintf(out, "Changes against instance %s (%s):\n", changes.Instance, changes.Class)
		printChanges(out, changes.Items)
	case plan.Instance == "":
		_, _ = fmt.Fprintln(out, "Not compared with an instance: set name in the file or pass --name.")
	default:
		_, _ = fmt.Fprintf(out, "Not compared: no instance named %s is registered.\n", plan.Instance)
	}
}

func printChanges(out io.Writer, items []types.TopologyChange) {
	rows := make([][]string, 0, len(items))
	for _, c := range items {
		rows = append(rows, []string{c.Class, c.Path, c.Reason})
	}
	printTable(out, []string{"class", "path", "reason"}, rows)
}

func printTable(out io.Writer, labels []string, rows [][]string) {
	if len(rows) == 0 {
		return
	}
	cols := make([]term.Column, len(labels))
	for i, l := range labels {
		cols[i] = term.Column{Label: l}
	}
	_, _ = fmt.Fprintf(out, "%s\n\n", term.Table(cols, rows))
}

func gigabytes(b uint64) string {
	return strconv.FormatFloat(math.Ceil(float64(b)/1e8)/10, 'f', 1, 64) + " GB"
}

func portOrAuto(p int) string {
	if p == 0 {
		return "auto"
	}
	return strconv.Itoa(p)
}

func slotOf(origin string, slot int) string {
	if origin != topology.OriginGenerated {
		return "-"
	}
	return strconv.Itoa(slot)
}

func listOr(items []string) string {
	if len(items) == 0 {
		return "-"
	}
	return strings.Join(items, ", ")
}

func nodeRows(nodes []types.TopologyNode) [][]string {
	rows := make([][]string, 0, len(nodes))
	for _, n := range nodes {
		conns := make([]string, 0, len(n.Synchronizers))
		for _, c := range n.Synchronizers {
			if c.Priority != 0 {
				conns = append(conns, fmt.Sprintf("%s (priority %d)", c.Synchronizer, c.Priority))
			} else {
				conns = append(conns, c.Synchronizer)
			}
		}
		rows = append(rows, []string{n.Name, n.Origin, slotOf(n.Origin, n.Slot), portOrAuto(n.HostPorts.Ledger), portOrAuto(n.HostPorts.Admin), portOrAuto(n.HostPorts.JSON), strings.Join(conns, ", ")})
	}
	return rows
}

func syncRows(syncs []types.TopologySynchronizer) [][]string {
	rows := make([][]string, 0, len(syncs))
	for _, s := range syncs {
		rows = append(rows, []string{s.Name, s.Origin, slotOf(s.Origin, s.Slot), cmp.Or(s.Sequencer, "-"), cmp.Or(s.Mediator, "-"), listOr(s.Members)})
	}
	return rows
}

func partyRows(parties []types.TopologyPartyPlan) [][]string {
	rows := make([][]string, 0, len(parties))
	for _, p := range parties {
		rows = append(rows, []string{p.Hint, p.Node, cmp.Or(p.Amulets, "-"), listOr(p.Synchronizers)})
	}
	return rows
}

func userRows(users []types.TopologyUserPlan) [][]string {
	rows := make([][]string, 0, len(users))
	for _, u := range users {
		rights := slices.Clone(u.Rights)
		for _, p := range u.Parties {
			rights = append(rights, p.Hint+": "+listOr(p.Rights))
		}
		rows = append(rows, []string{u.ID, u.Node, cmp.Or(u.PrimaryParty, "-"), listOr(rights)})
	}
	return rows
}

func relativeTo(base, path string) string {
	if rel, err := filepath.Rel(base, path); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return rel
	}
	return path
}

func packageRows(base string, pkgs []types.TopologyPackagePlan) [][]string {
	rows := make([][]string, 0, len(pkgs))
	for _, p := range pkgs {
		dars := make([]string, 0, len(p.DARs))
		for _, d := range p.DARs {
			label := filepath.Base(d.Path)
			if !d.Exists {
				label += " (not built)"
			}
			dars = append(dars, label)
		}
		rows = append(rows, []string{p.Name, p.Source, relativeTo(base, p.Path), listOr(dars), listOr(p.UploadTo)})
	}
	return rows
}

func vetRows(cells []types.TopologyVetCell) [][]string {
	var rows [][]string
	for _, c := range cells {
		if n := len(rows); n > 0 && rows[n-1][0] == c.Package && rows[n-1][1] == c.Synchronizer {
			rows[n-1][2] += ", " + c.Node
			continue
		}
		rows = append(rows, []string{c.Package, c.Synchronizer, c.Node})
	}
	return rows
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
