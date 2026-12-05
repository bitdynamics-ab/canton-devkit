package token

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/cli/participantflag"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/token"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/ui/term"
	"github.com/spf13/cobra"
)

// buildParty is the `token party` command group: the party alias
// registry. On LocalNet you own every party, so the workspace lets you
// allocate one by a readable alias and refer to it everywhere instead of
// pasting 130-char party ids. CLI counterpart of the Web UI party manager.
func buildParty() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "party",
		Short: "Manage party aliases for the instance workspace",
		Long: `Allocate and name parties on the LocalNet instance. An alias (e.g.
"bob") maps to an allocated on-ledger party id and can be used anywhere a
party is accepted (--to / --from / --party). On LocalNet there is no trust
boundary between parties — the dev secret signs for all of them — so this
is a single god-mode workspace, not a wallet-per-party.`,
	}
	cmd.AddCommand(buildPartyNew())
	cmd.AddCommand(buildPartyList())
	cmd.AddCommand(buildPartyRemove())
	return cmd
}

func buildPartyNew() *cobra.Command {
	var opts token.PartyOptions
	var format string
	cmd := &cobra.Command{
		Use:   "new <alias>",
		Short: "Allocate a party and register it under an alias",
		Long: `Allocate a fresh party on the role's participant (party-id hint =
alias), grant the role's user act/read-as rights, and record the alias.
The alias then resolves transparently in token commands and appears in the
balance matrix and activity feed.

--endpoint is optional: empty auto-resolves from the instance, like the
Web UI party manager.

--synchronizer picks the synchronizer the party is allocated on, by alias
(global, app-synchronizer) or by synchronizer id. Repeat it to host the
same party on several synchronizers. It defaults to the Global
Synchronizer when the participant is connected to it.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.Alias = args[0]
			resolved, err := resolveEndpoint(cmd, opts.Instance, opts.Role, opts.Endpoint)
			if err != nil {
				return err
			}
			opts.Endpoint = resolved.Endpoint
			opts.Role = resolved.Role
			ref, err := token.RunPartyNew(cmd.Context(), opts)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if format == "json" {
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(ref)
			}
			_, _ = fmt.Fprintln(out, partyNewSummary(ref))
			return nil
		},
	}
	cmd.Flags().StringVar(&opts.Instance, "instance", "", "Instance name. Required.")
	cmd.Flags().StringVar(&opts.Endpoint, "endpoint", "", "Participant gRPC endpoint (host:port). Empty auto-resolves from the instance.")
	cmd.Flags().StringVar(&opts.Token, "token", "", "Bearer JWT. Empty auto-issues a per-participant token.")
	participantflag.Var(cmd.Flags(), &opts.Role, "app-provider", "Participant that hosts the new party.")
	cmd.Flags().StringSliceVar(&opts.Synchronizers, "synchronizer", nil, "Synchronizer alias or id to allocate the party on; repeatable. Empty picks the Global Synchronizer.")
	cmd.Flags().BoolVar(&opts.Insecure, "insecure", true, "Use plaintext gRPC (LocalNet default).")
	cmd.Flags().StringVar(&format, "format", "text", "Output format: text or json.")
	_ = cmd.MarkFlagRequired("instance")
	return cmd
}

func partyNewSummary(ref *registry.PartyRef) string {
	switch len(ref.Synchronizers) {
	case 0:
		return fmt.Sprintf("Registered party %q → %s (role %s).", ref.Alias, ref.PartyID, ref.Role)
	case 1:
		return fmt.Sprintf("Registered party %q → %s (role %s, synchronizer %s).", ref.Alias, ref.PartyID, ref.Role, ref.Synchronizers[0])
	default:
		return fmt.Sprintf("Registered party %q → %s (role %s, synchronizers %s).", ref.Alias, ref.PartyID, ref.Role, strings.Join(ref.Synchronizers, ", "))
	}
}

func partyTable(parties []registry.PartyRef) ([]term.Column, [][]string) {
	withSync := slices.ContainsFunc(parties, func(p registry.PartyRef) bool { return len(p.Synchronizers) > 0 })
	cols := []term.Column{{Label: "ALIAS"}, {Label: "ROLE"}}
	if withSync {
		cols = append(cols, term.Column{Label: "SYNCHRONIZERS"})
	}
	cols = append(cols, term.Column{Label: "PARTY ID"})
	body := make([][]string, 0, len(parties))
	for _, p := range parties {
		row := []string{p.Alias, p.Role}
		if withSync {
			row = append(row, strings.Join(p.Synchronizers, ", "))
		}
		body = append(body, append(row, p.PartyID))
	}
	return cols, body
}

func buildPartyList() *cobra.Command {
	var opts token.PartyOptions
	var format string
	cmd := &cobra.Command{
		Use:     "ls",
		Aliases: []string{"list"},
		Short:   "List registered party aliases",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// Best-effort endpoint resolution, matching the Web UI (which
			// always supplies a live endpoint so RunPartyList can lazy-seed
			// the role parties). When no port is captured we leave it empty
			// and fall back to the registry-only list. Explicit --endpoint wins.
			opts.Endpoint = bestEffortEndpoint(opts.Instance, opts.Role, opts.Endpoint)
			parties, err := token.RunPartyList(cmd.Context(), opts)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if format == "json" {
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(parties)
			}
			if len(parties) == 0 {
				_, _ = fmt.Fprintln(out, "No registered parties. Add one with `token party new <alias>`.")
				return nil
			}
			cols, body := partyTable(parties)
			_, _ = fmt.Fprintln(out, term.Table(cols, body))
			return nil
		},
	}
	cmd.Flags().StringVar(&opts.Instance, "instance", "", "Instance name. Required.")
	cmd.Flags().StringVar(&opts.Endpoint, "endpoint", "", "Participant gRPC endpoint (host:port). Empty best-effort auto-resolves; seeds role parties when reachable.")
	cmd.Flags().StringVar(&opts.Token, "token", "", "Bearer JWT. Empty auto-issues a per-participant token.")
	participantflag.Var(cmd.Flags(), &opts.Role, "app-provider", "Participant to seed from.")
	cmd.Flags().BoolVar(&opts.Insecure, "insecure", true, "Use plaintext gRPC (LocalNet default).")
	cmd.Flags().StringVar(&format, "format", "text", "Output format: text or json.")
	_ = cmd.MarkFlagRequired("instance")
	return cmd
}

func buildPartyRemove() *cobra.Command {
	var instance string
	cmd := &cobra.Command{
		Use:     "rm <alias>",
		Aliases: []string{"remove"},
		Short:   "Forget a party alias (does not de-allocate the on-ledger party)",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := token.RunPartyRemove(instance, args[0]); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Forgot alias %q.\n", args[0])
			return nil
		},
	}
	cmd.Flags().StringVar(&instance, "instance", "", "Instance name. Required.")
	_ = cmd.MarkFlagRequired("instance")
	return cmd
}
