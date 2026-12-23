package token

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/participantflag"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/term"
	"github.com/spf13/cobra"
)

func buildList() *cobra.Command {
	var opts BalanceOptions
	var format string
	cmd := &cobra.Command{
		Use:     "ls",
		Aliases: []string{"list", "instruments"},
		Short:   "List the token instruments on the instance",
		Long: `List every token instrument visible on the instance — Amulet plus any
created or minted token. With a live ledger this is on-chain ACS discovery;
offline it falls back to the instruments recorded at create, mirroring the
Web UI instrument list.

--endpoint is optional: empty auto-resolves from the instance.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			out := cmd.OutOrStdout()
			resolved, err := bestEffortEndpoint(opts.Instance, opts.Role, opts.Endpoint)
			if err != nil {
				return err
			}
			opts.Endpoint, opts.Role = resolved.Endpoint, resolved.Role
			resp, err := ListInstruments(cmd.Context(), opts)
			if err != nil {
				return err
			}
			if format == "json" {
				resp.ResolvedEndpoint = types.ResolvedEndpoint{Endpoint: opts.Endpoint, Role: opts.Role, Participant: opts.Role}
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(resp)
			}
			if resp.Instruments != nil {
				return renderInstruments(out, *resp.Instruments)
			}
			if resp.Tokens == nil {
				return fmt.Errorf("instrument list returned neither live nor recorded results")
			}
			return renderRecorded(out, *resp.Tokens)
		},
	}
	cmd.Flags().StringVar(&opts.Instance, "instance", "", "Instance name. Required.")
	cmd.Flags().StringVar(&opts.Endpoint, "endpoint", "", "Participant gRPC endpoint (host:port). Empty auto-resolves from the instance.")
	cmd.Flags().StringVar(&opts.Token, "token", "", "Bearer JWT. Empty auto-issues a per-participant token.")
	participantflag.Var(cmd.Flags(), &opts.Role, "", "Participant whose JWT authenticates the scan (default: the instance's default participant).")
	cmd.Flags().BoolVar(&opts.Insecure, "insecure", true, "Use plaintext gRPC (LocalNet default).")
	cmd.Flags().StringVar(&format, "format", "text", "Output format: text or json.")
	_ = cmd.MarkFlagRequired("instance")
	return cmd
}

func renderInstruments(out io.Writer, insts []types.InstrumentRef) error {
	if len(insts) == 0 {
		_, _ = fmt.Fprintln(out, "No instruments.")
		return nil
	}
	cols := []term.Column{{Label: "SYMBOL"}, {Label: "NAME"}, {Label: "STANDARD"}, {Label: "ADMIN"}, {Label: "ON-LEDGER"}}
	body := make([][]string, 0, len(insts))
	for _, it := range insts {
		sym := it.Symbol
		if sym == "" {
			sym = it.InstrumentID
		}
		body = append(body, []string{sym, it.Name, it.Standard, shortParty(it.Admin), yesNo(it.OnLedger)})
	}
	_, _ = fmt.Fprintln(out, term.Table(cols, body))
	return nil
}

func renderRecorded(out io.Writer, refs []types.TokenRef) error {
	if len(refs) == 0 {
		_, _ = fmt.Fprintln(out, "No instruments. Create one with `token create`.")
		return nil
	}
	cols := []term.Column{{Label: "SYMBOL"}, {Label: "NAME"}, {Label: "STATUS"}, {Label: "DECLARED"}}
	body := make([][]string, 0, len(refs))
	for _, t := range refs {
		body = append(body, []string{t.Symbol, t.Name, t.Status, t.InitialSupply})
	}
	_, _ = fmt.Fprintln(out, term.Table(cols, body))
	return nil
}
