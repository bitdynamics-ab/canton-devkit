package token

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/token"
	"github.com/bitdynamics-ab/canton-devkit/internal/ui/term"
	"github.com/spf13/cobra"
)

func buildIdentity() *cobra.Command {
	var instance, role, format string
	cmd := &cobra.Command{
		Use:   "identity",
		Short: "List act-as identities (roles) for the instance's token commands",
		Long: `Show the roles a LocalNet bring-up issues tokens for — the identities
every token verb can act as via --role. The default identity is app-provider,
matching the per-verb --role default and the Web UI's identity switcher.

Switching identity is done per command with --role; this verb enumerates
the available choices and (with --role) marks the active one.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			identities := token.Identities(instance)
			if role != "" && !slices.Contains(identities, role) {
				return fmt.Errorf("--role must be one of %v (got %q)", identities, role)
			}
			if role == "" {
				role = token.DefaultRole
			}
			out := cmd.OutOrStdout()
			if format == "json" {
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(types.TokenIdentityResponse{
					SchemaVersion:  types.SchemaVersion,
					Instance:       instance,
					AvailableRoles: identities,
					CurrentRole:    role,
				})
			}
			cols := []term.Column{{Label: "ROLE"}, {Label: "ACTIVE"}}
			body := make([][]string, 0, len(identities))
			for _, r := range identities {
				active := ""
				if r == role {
					active = "*"
				}
				body = append(body, []string{r, active})
			}
			_, _ = fmt.Fprintln(out, term.Table(cols, body))
			return nil
		},
	}
	cmd.Flags().StringVar(&instance, "instance", "", "Instance whose participants to list (default: the built-in participants).")
	cmd.Flags().StringVar(&role, "role", "", "Active identity to mark (default app-provider).")
	cmd.Flags().StringVar(&format, "format", "text", "Output format: text or json.")
	return cmd
}
