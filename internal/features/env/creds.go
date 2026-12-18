package env

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/envkey"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/outputformat"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/participants"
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
	if opts.Format == "raw" && opts.Role == "" {
		return fmt.Errorf("--format raw requires --participant")
	}
	return nil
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
	if opts.Role != "" {
		if err := participants.Validate(state, opts.Role); err != nil {
			_, _ = fmt.Fprintln(errw, err)
			return exitcode.ExitUserError
		}
	}
	captured := participants.Credentials(state)
	if len(captured) == 0 {
		_, _ = fmt.Fprintf(errw, "No credentials captured for instance %q.\n", opts.Name)
		_, _ = fmt.Fprintln(errw, "(JWT capture runs at `localnet up` time — re-run if the instance pre-dates this feature.)")
		return exitcode.ExitUserError
	}

	selected := filterCredentials(captured, opts.Role)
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

func filterCredentials(in []registry.Credential, name string) []registry.Credential {
	if name == "" {
		return in
	}
	for _, c := range in {
		if c.Role == name {
			return []registry.Credential{c}
		}
	}
	return nil
}

func printCredsTable(out io.Writer, creds []registry.Credential) {
	_, _ = fmt.Fprintf(out, "%-15s %-25s %-35s %s\n", "ROLE", "USER", "AUDIENCE", "JWT")
	for _, c := range creds {
		_, _ = fmt.Fprintf(out, "%-15s %-25s %-35s %s\n", c.Role, c.User, c.Audience, c.JWT)
	}
	_, _ = fmt.Fprintln(out)
	_, _ = fmt.Fprintln(out, "Use --format env or --format raw --participant <p> for copy-pasteable output.")
}

func printCredsEnv(out io.Writer, creds []registry.Credential) {
	for _, c := range creds {
		envName := "AUTH_" + envkey.Segment(c.Role) + "_TOKEN"
		_, _ = fmt.Fprintf(out, "export %s=%q\n", envName, c.JWT)
	}
}

func printCredsJSON(out io.Writer, creds []registry.Credential) {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	shared := make([]types.Credential, 0, len(creds))
	for _, c := range creds {
		shared = append(shared, types.Credential{Role: c.Role, Participant: c.Role, User: c.User, Audience: c.Audience, JWT: c.JWT})
	}
	_ = enc.Encode(shared)
}
