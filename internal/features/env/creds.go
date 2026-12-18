package env

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/outputformat"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

type credsOptions struct {
	Name   string
	Role   string
	Format string
}

func validateCredsOptions(opts *credsOptions) error {
	if err := outputformat.ValidateFormat(opts.Format, "table", "env", "json", "raw"); err != nil {
		return err
	}
	if opts.Role != "" && !validCredsRole(opts.Role) {
		return fmt.Errorf("--role must be one of [sv app-provider app-user] (got %q)", opts.Role)
	}
	if opts.Format == "raw" && opts.Role == "" {
		return fmt.Errorf("--format raw requires --role")
	}
	return nil
}

func validCredsRole(role string) bool {
	switch role {
	case "sv", "app-provider", "app-user":
		return true
	default:
		return false
	}
}

func runCreds(out io.Writer, errw io.Writer, opts *credsOptions) int {
	state, err := registry.Read(opts.Name)
	if err == registry.ErrNotFound {
		_, _ = fmt.Fprintf(errw, "No instance named %q is registered.\n", opts.Name)
		return exitcode.ExitUserError
	}
	if err != nil {
		_, _ = fmt.Fprintf(errw, "Failed to read state: %s\n", err)
		return exitcode.ExitRuntimeFailure
	}
	if len(state.Credentials) == 0 {
		_, _ = fmt.Fprintf(errw, "No credentials captured for instance %q.\n", opts.Name)
		_, _ = fmt.Fprintln(errw, "(JWT capture runs at `localnet up` time — re-run if the instance pre-dates this feature.)")
		return exitcode.ExitUserError
	}

	selected := filterCredentials(state.Credentials, opts.Role)
	if len(selected) == 0 {
		_, _ = fmt.Fprintf(errw, "No credentials for role %q on instance %q.\n", opts.Role, opts.Name)
		return exitcode.ExitUserError
	}

	switch opts.Format {
	case "json":
		printCredsJSON(out, selected)
	case "env":
		printCredsEnv(out, selected)
	case "raw":
		for _, c := range selected {
			_, _ = fmt.Fprintln(out, c.JWT)
		}
	default:
		printCredsTable(out, selected)
	}
	return exitcode.ExitSuccess
}

func filterCredentials(in map[string]registry.Credential, role string) []registry.Credential {
	out := make([]registry.Credential, 0, len(in))
	for k, c := range in {
		if role == "" || role == k {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Role < out[j].Role })
	return out
}

func printCredsTable(out io.Writer, creds []registry.Credential) {
	_, _ = fmt.Fprintf(out, "%-15s %-25s %-35s %s\n", "ROLE", "USER", "AUDIENCE", "JWT")
	for _, c := range creds {
		_, _ = fmt.Fprintf(out, "%-15s %-25s %-35s %s\n", c.Role, c.User, c.Audience, c.JWT)
	}
	_, _ = fmt.Fprintln(out)
	_, _ = fmt.Fprintln(out, "Use --format env or --format raw --role <r> for copy-pasteable output.")
}

func printCredsEnv(out io.Writer, creds []registry.Credential) {
	for _, c := range creds {
		envName := "AUTH_" + strings.ReplaceAll(strings.ToUpper(c.Role), "-", "_") + "_TOKEN"
		_, _ = fmt.Fprintf(out, "export %s=%q\n", envName, c.JWT)
	}
}

func printCredsJSON(out io.Writer, creds []registry.Credential) {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	shared := make([]types.Credential, 0, len(creds))
	for _, c := range creds {
		shared = append(shared, types.Credential{Role: c.Role, User: c.User, Audience: c.Audience, JWT: c.JWT})
	}
	_ = enc.Encode(shared)
}
