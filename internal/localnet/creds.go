package localnet

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
)

// CredsOptions captures `localnet creds` flags.
type CredsOptions struct {
	Name   string
	Role   string // empty = all
	Format string // "table" (default), "env", "json", "raw"
}

// ValidateCredsOptions enforces the format whitelist + the raw-needs-role
// rule. Called by the Cobra builder after flag parsing.
func ValidateCredsOptions(opts *CredsOptions) error {
	if err := ValidateFormat(opts.Format, "table", "env", "json", "raw"); err != nil {
		return err
	}
	if opts.Format == "raw" && opts.Role == "" {
		return fmt.Errorf("--format raw requires --participant")
	}
	return nil
}

// RunCreds prints captured JWTs for the named instance. Exit codes:
//   - 0 success
//   - 1 invalid args, instance not registered, no creds captured, or invalid role
func RunCreds(out io.Writer, errw io.Writer, opts *CredsOptions) int {
	state, err := registry.Read(opts.Name)
	if err == registry.ErrNotFound {
		_, _ = fmt.Fprintf(errw, "No instance named %q is registered.\n", opts.Name)
		return ExitUserError
	}
	if err != nil {
		_, _ = fmt.Fprintf(errw, "Failed to read state: %s\n", err)
		return ExitRuntimeFailure
	}
	if opts.Role != "" {
		if err := participants.Validate(state, opts.Role); err != nil {
			_, _ = fmt.Fprintln(errw, err)
			return ExitUserError
		}
	}
	captured := capturedCredentials(state)
	if len(captured) == 0 {
		_, _ = fmt.Fprintf(errw, "No credentials captured for instance %q.\n", opts.Name)
		_, _ = fmt.Fprintln(errw, "(JWT capture runs at `localnet up` time — re-run if the instance pre-dates this feature.)")
		return ExitUserError
	}

	selected := filterCredentials(captured, opts.Role)
	if len(selected) == 0 {
		_, _ = fmt.Fprintf(errw, "No credentials for role %q on instance %q.\n", opts.Role, opts.Name)
		return ExitUserError
	}

	switch opts.Format {
	case "json":
		printCredsJSON(out, selected)
	case "env":
		printCredsEnv(out, selected)
	case "raw":
		// Single role guaranteed by ValidateCredsOptions.
		for _, c := range selected {
			_, _ = fmt.Fprintln(out, c.JWT)
		}
	default:
		printCredsTable(out, selected)
	}
	return ExitSuccess
}

func capturedCredentials(state *registry.State) []registry.Credential {
	var out []registry.Credential
	for _, p := range participants.List(state) {
		if p.Auth.JWT == "" {
			continue
		}
		out = append(out, registry.Credential{Role: p.Name, User: p.Auth.User, Audience: p.Auth.Audience, JWT: p.Auth.JWT})
	}
	return out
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
		// Stable env var name: AUTH_<UPPER_ROLE>_TOKEN, with hyphens
		// becoming underscores. Matches Splice's own console
		// entrypoint naming.
		envName := "AUTH_" + participants.EnvSegment(c.Role) + "_TOKEN"
		_, _ = fmt.Fprintf(out, "export %s=%q\n", envName, c.JWT)
	}
}

func printCredsJSON(out io.Writer, creds []registry.Credential) {
	shared := make([]types.Credential, 0, len(creds))
	for _, c := range creds {
		shared = append(shared, types.Credential{Role: c.Role, Participant: c.Role, User: c.User, Audience: c.Audience, JWT: c.JWT})
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	_ = enc.Encode(shared)
}
