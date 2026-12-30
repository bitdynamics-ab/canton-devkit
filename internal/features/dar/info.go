package dar

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/darfile"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/outputformat"
	adminproto "github.com/digital-asset/dazl-client/v8/go/api/com/digitalasset/canton/admin/participant/v30"
	"github.com/spf13/cobra"
)

func buildInfo() *cobra.Command {
	var (
		format  string
		verbose bool
		deep    bool
		conn    connectFlags
	)
	cmd := &cobra.Command{
		Use:   "info <dar-path|package-id>",
		Short: "Inspect a local DAR file or an uploaded package on a participant",
		Long: `Inspect a Daml package by package id or local DAR file path.

Routing:
  dar info /path/to/foo.dar          inspect a local DAR file
  dar info <64-hex package id>       inspect a package on a participant

Offline path output:
  - SDK version that built the DAR
  - main package: name, version, package ID, Daml-LF version
  - dependency packages: name, version, ID, LF version, file size
  - SHA256 of the DAR for tamper checks

Participant-query path output:
  - module list
  - language version (Daml-LF) and is_utility_package flag
  - DARs that reference the package

Deep inspection (--deep, offline path): parses the Daml-LF directly to
list each module's templates (with their choices), interfaces (choices +
methods), and data types. JSON output always carries this under each
package's "contents".

Exit codes:
  0  Success
  1  Invalid arguments / file unreadable
  4  Parse failure or RPC failure`,
		Args:          cobra.ExactArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := outputformat.ValidateFormat(format, "text", "json"); err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			arg := args[0]

			if _, err := os.Stat(arg); err == nil {
				return runInfoFile(cmd.OutOrStdout(), cmd.ErrOrStderr(), arg, format, verbose, deep)
			}
			if !looksLikePackageID(arg) {
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(),
					"dar info: %q is neither an existing file nor a 64-hex package id\n", arg)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			return runInfoParticipant(cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr(),
				arg, format, verbose, &conn)
		},
	}
	cmd.Flags().StringVar(&format, "format", "text", "Output format: text or json.")
	cmd.Flags().BoolVarP(&verbose, "verbose", "v", false,
		"Offline path: show every dependency. Participant path: include every referenced DAR.")
	cmd.Flags().BoolVar(&deep, "deep", false,
		"Offline path: list the main package's modules, templates, choices, interfaces, and data types.")
	conn.register(cmd)
	return cmd
}

func looksLikePackageID(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

func runInfoFile(out, errw io.Writer, path, format string, verbose, deep bool) error {
	info, err := darfile.Open(path)
	if err != nil {
		_, _ = fmt.Fprintf(errw, "dar info: %s\n", err)
		return exitcode.AsExitError(exitcode.ExitRuntimeFailure)
	}
	if format == "json" {
		printInfoJSON(out, info)
	} else {
		printInfoText(out, info, verbose)
		if deep {
			printDeep(out, info.MainPackage())
		}
	}
	return nil
}

func printInfoJSON(out io.Writer, info *darfile.Info) {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	_ = enc.Encode(info)
}

func printInfoText(out io.Writer, info *darfile.Info, verbose bool) {
	main := info.MainPackage()

	_, _ = fmt.Fprintf(out, "DAR: %s\n", info.Path)
	if info.Manifest != nil {
		_, _ = fmt.Fprintf(out, "  SDK version:   %s\n", info.Manifest.SdkVersion)
	}
	_, _ = fmt.Fprintf(out, "  File SHA256:   %s\n", info.SHA256)
	_, _ = fmt.Fprintln(out)

	if main != nil {
		_, _ = fmt.Fprintln(out, "Main package:")
		_, _ = fmt.Fprintf(out, "  Name:          %s\n", main.Name)
		if main.Version != "" {
			_, _ = fmt.Fprintf(out, "  Version:       %s\n", main.Version)
		}
		_, _ = fmt.Fprintf(out, "  Package ID:    %s\n", main.PackageID)
		_, _ = fmt.Fprintf(out, "  Daml-LF:       %s\n", main.LFVersion())
		_, _ = fmt.Fprintf(out, "  Size:          %d bytes\n", main.SizeBytes)
		_, _ = fmt.Fprintln(out)
	}

	deps := make([]*darfile.PackageMeta, 0, len(info.Packages))
	for _, p := range info.Packages {
		if !p.IsMain {
			deps = append(deps, p)
		}
	}
	_, _ = fmt.Fprintf(out, "Dependencies: %d package(s)\n", len(deps))

	if verbose {
		_, _ = fmt.Fprintf(out, "  %-50s %-12s %-7s %-10s %s\n", "NAME", "VERSION", "LF", "SIZE", "PACKAGE ID")
		for _, p := range deps {
			ver := p.Version
			if ver == "" {
				ver = "-"
			}
			_, _ = fmt.Fprintf(out, "  %-50s %-12s %-7s %-10d %s\n",
				truncate(p.Name, 50), truncate(ver, 12), p.LFVersion(), p.SizeBytes, p.PackageID)
		}
	} else if len(deps) > 0 {
		lfCounts := map[string]int{}
		for _, p := range deps {
			lfCounts[p.LFVersion()]++
		}
		_, _ = fmt.Fprintf(out, "  LF versions:  ")
		first := true
		for lf, n := range lfCounts {
			if !first {
				_, _ = fmt.Fprint(out, ", ")
			}
			first = false
			_, _ = fmt.Fprintf(out, "%s (%d)", lf, n)
		}
		_, _ = fmt.Fprintln(out)
		_, _ = fmt.Fprintf(out, "  Use --verbose for the full dependency list.\n")
	}
}

func runInfoParticipant(
	ctx context.Context,
	out, errw io.Writer,
	pkgID, format string,
	verbose bool,
	conn *connectFlags,
) error {
	client, err := conn.connect(ctx)
	if err != nil {
		_, _ = fmt.Fprintf(errw, "dar info: %s\n", err)
		return exitcode.AsExitError(exitcode.ExitUserError)
	}
	defer func() { _ = client.Close() }()

	contents, err := client.Package.GetPackageContents(ctx, &adminproto.GetPackageContentsRequest{
		PackageId: pkgID,
	})
	if err != nil {
		_, _ = fmt.Fprintf(errw, "dar info: GetPackageContents: %s\n", err)
		return exitcode.AsExitError(exitcode.ExitRuntimeFailure)
	}
	refs, err := client.Package.GetPackageReferences(ctx, &adminproto.GetPackageReferencesRequest{
		PackageId: pkgID,
	})
	if err != nil {
		_, _ = fmt.Fprintf(errw, "Warning: GetPackageReferences failed: %s\n", err)
	}

	if format == "json" {
		printParticipantInfoJSON(out, pkgID, contents, refs)
	} else {
		printParticipantInfoText(out, pkgID, contents, refs, verbose)
	}
	return nil
}

type participantInfoView struct {
	PackageID        string                         `json:"package_id"`
	Description      *adminproto.PackageDescription `json:"description"`
	LanguageVersion  string                         `json:"language_version"`
	IsUtilityPackage bool                           `json:"is_utility_package"`
	ModuleCount      int                            `json:"module_count"`
	Modules          []string                       `json:"modules"`
	ReferencedByDars []*adminproto.DarDescription   `json:"referenced_by_dars,omitempty"`
}

func toView(pkgID string, contents *adminproto.GetPackageContentsResponse, refs *adminproto.GetPackageReferencesResponse) *participantInfoView {
	v := &participantInfoView{
		PackageID:        pkgID,
		LanguageVersion:  contents.GetLanguageVersion(),
		IsUtilityPackage: contents.GetIsUtilityPackage(),
		Description:      contents.GetDescription(),
		ModuleCount:      len(contents.GetModules()),
	}
	for _, m := range contents.GetModules() {
		v.Modules = append(v.Modules, m.GetName())
	}
	if refs != nil {
		v.ReferencedByDars = refs.GetDars()
	}
	return v
}

func printParticipantInfoJSON(out io.Writer, pkgID string, contents *adminproto.GetPackageContentsResponse, refs *adminproto.GetPackageReferencesResponse) {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	_ = enc.Encode(toView(pkgID, contents, refs))
}

func printParticipantInfoText(out io.Writer, pkgID string, contents *adminproto.GetPackageContentsResponse, refs *adminproto.GetPackageReferencesResponse, verbose bool) {
	v := toView(pkgID, contents, refs)
	_, _ = fmt.Fprintf(out, "Package: %s\n", v.PackageID)
	if v.Description != nil {
		_, _ = fmt.Fprintf(out, "  Name:             %s\n", v.Description.GetName())
		if ver := v.Description.GetVersion(); ver != "" {
			_, _ = fmt.Fprintf(out, "  Version:          %s\n", ver)
		}
		if size := v.Description.GetSize(); size > 0 {
			_, _ = fmt.Fprintf(out, "  Size:             %d bytes\n", size)
		}
		if t := v.Description.GetUploadedAt(); t != nil {
			_, _ = fmt.Fprintf(out, "  Uploaded at:      %s\n", t.AsTime().Format("2006-01-02T15:04:05Z"))
		}
	}
	_, _ = fmt.Fprintf(out, "  Daml-LF version:  %s\n", orDash(v.LanguageVersion))
	_, _ = fmt.Fprintf(out, "  Utility package:  %t\n", v.IsUtilityPackage)
	_, _ = fmt.Fprintf(out, "  Modules:          %d\n", v.ModuleCount)

	if v.ModuleCount > 0 {
		if verbose || v.ModuleCount <= 10 {
			for _, m := range v.Modules {
				_, _ = fmt.Fprintf(out, "    - %s\n", m)
			}
		} else {
			for _, m := range v.Modules[:5] {
				_, _ = fmt.Fprintf(out, "    - %s\n", m)
			}
			_, _ = fmt.Fprintf(out, "    … and %d more (use --verbose to list)\n", v.ModuleCount-5)
		}
	}

	if len(v.ReferencedByDars) > 0 {
		_, _ = fmt.Fprintln(out)
		_, _ = fmt.Fprintf(out, "Referenced by %d DAR(s):\n", len(v.ReferencedByDars))
		for _, d := range v.ReferencedByDars {
			_, _ = fmt.Fprintf(out, "  - %s (%s %s)\n", d.GetMain(), d.GetName(), d.GetVersion())
		}
	}
}

func printDeep(out io.Writer, p *darfile.PackageMeta) {
	if p == nil || p.Contents == nil {
		_, _ = fmt.Fprintln(out, "\nDeep inspection: unavailable (LF1 or unparseable package)")
		return
	}
	_, _ = fmt.Fprintf(out, "\nDeep inspection (%s):\n", p.Name)
	for _, m := range p.Contents.Modules {
		nt, ni, nd := len(m.Templates), len(m.Interfaces), len(m.DataTypes)
		if nt == 0 && ni == 0 && nd == 0 {
			continue
		}
		_, _ = fmt.Fprintf(out, "  module %s\n", m.Name)
		for _, t := range m.Templates {
			_, _ = fmt.Fprintf(out, "    template %s\n", t.Name)
			for _, c := range t.Choices {
				_, _ = fmt.Fprintf(out, "      choice %s\n", c)
			}
		}
		for _, i := range m.Interfaces {
			_, _ = fmt.Fprintf(out, "    interface %s\n", i.Name)
			for _, mth := range i.Methods {
				_, _ = fmt.Fprintf(out, "      method %s\n", mth)
			}
			for _, c := range i.Choices {
				_, _ = fmt.Fprintf(out, "      choice %s\n", c)
			}
		}
		if nd > 0 {
			_, _ = fmt.Fprintf(out, "    data types: %s\n", strings.Join(m.DataTypes, ", "))
		}
	}
}

func truncate(s string, width int) string {
	if len(s) <= width {
		return s
	}
	if width <= 1 {
		return s[:width]
	}
	return s[:width-1] + "…"
}
