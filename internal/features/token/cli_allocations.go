package token

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/term"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/validatorflag"
	"github.com/spf13/cobra"
)

func buildAllocations(deps Deps) *cobra.Command {
	var opts ListAllocationsOptions
	var format string
	cmd := &cobra.Command{
		Use:   "allocations",
		Short: "List V2 DvP allocations",
		Long: `List the ready-to-settle V2 allocations visible on this participant,
optionally filtered to one authorizer with --party. Each row is one
finalized Allocation contract: its settlement id, authorizer, leg count,
and whether it is committed (funds locked until the settlement deadline).

--endpoint is optional: empty auto-resolves from the instance, like the
Web UI.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			resolved, err := resolveEndpoint(cmd, deps, opts.Instance, opts.Role, opts.Endpoint)
			if err != nil {
				return err
			}
			opts.Endpoint = resolved.Endpoint
			opts.Role = resolved.Role
			rows, err := RunListAllocations(cmd.Context(), opts)
			if errors.Is(err, ErrNeedsV2LocalNet) {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err.Error())
				return errSilent
			}
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if format == "json" {
				if rows == nil {
					rows = []types.AllocationSummary{}
				}
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(types.AllocationsResponse{
					SchemaVersion:    types.SchemaVersion,
					ResolvedEndpoint: types.ResolvedEndpoint{Endpoint: resolved.Endpoint, Role: resolved.Role, Validator: resolved.Role},
					Allocations:      rows,
					Aliases:          PartyAliasMap(opts.Instance),
				})
			}
			if len(rows) == 0 {
				_, _ = fmt.Fprintln(out, "No allocations.")
				return nil
			}
			cols := []term.Column{
				{Label: "ALLOCATION"},
				{Label: "SETTLEMENT"},
				{Label: "AUTHORIZER"},
				{Label: "LEGS"},
				{Label: "COMMITTED"},
				{Label: "STATUS"},
			}
			body := make([][]string, 0, len(rows))
			for _, a := range rows {
				body = append(body, []string{
					shortParty(a.ContractID),
					a.SettlementID,
					shortParty(a.Authorizer),
					fmt.Sprintf("%d", a.LegCount),
					yesNo(a.Committed),
					string(a.Status),
				})
			}
			_, _ = fmt.Fprintln(out, term.Table(cols, body))
			return nil
		},
	}
	cmd.Flags().StringVar(&opts.Instance, "instance", "", "Instance name. Required.")
	cmd.Flags().StringVar(&opts.Party, "party", "", "Filter to one authorizer party (alias or id). Empty lists all visible.")
	cmd.Flags().StringVar(&opts.Endpoint, "endpoint", "", "Participant gRPC endpoint (host:port). Empty auto-resolves from the instance.")
	cmd.Flags().StringVar(&opts.Token, "token", "", "Bearer JWT. Empty auto-issues a per-participant token.")
	validatorflag.Var(cmd.Flags(), &opts.Role, "", "Validator whose JWT authenticates the scan. Default: the instance's default validator.")
	cmd.Flags().BoolVar(&opts.Insecure, "insecure", true, "Use plaintext gRPC (LocalNet default).")
	cmd.Flags().StringVar(&format, "format", "text", "Output format: text or json.")
	_ = cmd.MarkFlagRequired("instance")

	cmd.AddCommand(buildAllocationAction(deps, "withdraw",
		"Withdraw a V2 allocation (committed: only after its settlement deadline)",
		RunAllocationWithdraw))
	cmd.AddCommand(buildAllocationAction(deps, "cancel",
		"Cancel a V2 allocation",
		RunAllocationCancel))
	return cmd
}

type allocationActionFn func(context.Context, io.Writer, AllocationActionOptions) error

func buildAllocationAction(deps Deps, verb, short string, run allocationActionFn) *cobra.Command {
	var opts AllocationActionOptions
	cmd := &cobra.Command{
		Use:   verb,
		Short: short,
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			resolved, err := resolveEndpoint(cmd, deps, opts.Instance, opts.Role, opts.Endpoint)
			if err != nil {
				return err
			}
			opts.Endpoint = resolved.Endpoint
			opts.Role = resolved.Role
			opts.Endpoints = resolved.Endpoints
			err = run(cmd.Context(), cmd.OutOrStdout(), opts)
			if errors.Is(err, ErrNeedsV2LocalNet) {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err.Error())
				return errSilent
			}
			return err
		},
	}
	cmd.Flags().StringVar(&opts.Instance, "instance", "", "Instance name. Required.")
	cmd.Flags().StringVar(&opts.AllocationID, "allocation", "", "Allocation contract id. Required.")
	cmd.Flags().StringVar(&opts.Party, "party", "", "Party exercising the choice. Defaults to the JWT's first granted party.")
	cmd.Flags().StringVar(&opts.Endpoint, "endpoint", "", "Participant gRPC endpoint (host:port). Empty auto-resolves from the instance.")
	cmd.Flags().StringVar(&opts.Token, "token", "", "Bearer JWT. Empty auto-issues a per-participant token.")
	validatorflag.Var(cmd.Flags(), &opts.Role, "", "Validator to look the allocation up on. The choice is submitted where the acting party is, when that is known. Default: the instance's default validator.")
	cmd.Flags().BoolVar(&opts.Insecure, "insecure", true, "Use plaintext gRPC (LocalNet default).")
	cmd.Flags().StringVar(&opts.RegistryURL, "registry-url", "", "Token registry base URL. Empty auto-derives from the instance's SV UI port.")
	_ = cmd.MarkFlagRequired("instance")
	_ = cmd.MarkFlagRequired("allocation")
	return cmd
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}
