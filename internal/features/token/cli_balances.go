package token

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/term"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/validatorflag"
	"github.com/spf13/cobra"
)

func buildBalances(deps Deps) *cobra.Command {
	var opts BalanceOptions
	var format string
	cmd := &cobra.Command{
		Use:   "balances",
		Short: "Show the party × instrument balance matrix for the instance",
		Long: `Scan the live ACS once and print every party's balance of every
instrument as a matrix (rows = parties, columns = instruments). The
god-mode reconciliation view — only the parties the role's JWT can read
are included.

--endpoint defaults to the instance's captured ledger port, so
--instance alone is enough on a running LocalNet.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			found, err := findEndpoint(cmd, deps, opts.Instance, opts.Role, opts.Endpoint)
			if err != nil {
				return err
			}
			opts.Endpoint, opts.Role = found.Endpoint, found.Role
			m, err := RunBalanceMatrix(cmd.Context(), opts)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if format == "json" {
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(m)
			}

			syms := make([]string, 0, len(m.Instruments))
			symByInst := map[string]string{}
			for _, in := range m.Instruments {
				syms = append(syms, in.Symbol)
				symByInst[in.InstrumentID] = in.Symbol
			}
			amt := map[string]map[string]string{}
			for _, c := range m.Cells {
				if amt[c.Party] == nil {
					amt[c.Party] = map[string]string{}
				}
				amt[c.Party][symByInst[c.InstrumentID]] = c.Amount
			}
			cols := []term.Column{{Label: "PARTY"}}
			for _, s := range syms {
				cols = append(cols, term.Column{Label: s})
			}
			parties := append([]string{}, m.Parties...)
			sort.Strings(parties)
			body := make([][]string, 0, len(parties)+1)
			for _, p := range parties {
				row := []string{shortParty(p)}
				for _, s := range syms {
					v := amt[p][s]
					if v == "" {
						v = "·"
					}
					row = append(row, v)
				}
				body = append(body, row)
			}
			totByInst := map[string]string{}
			for _, t := range m.Totals {
				totByInst[symByInst[t.InstrumentID]] = t.Amount
			}
			totRow := []string{"Σ total"}
			for _, s := range syms {
				totRow = append(totRow, totByInst[s])
			}
			body = append(body, totRow)
			_, _ = fmt.Fprintln(out, term.Table(cols, body))
			return nil
		},
	}
	cmd.Flags().StringVar(&opts.Instance, "instance", "", "Instance name. Required.")
	cmd.Flags().StringVar(&opts.Endpoint, "endpoint", "", "Participant gRPC endpoint (host:port). Defaults to the instance's captured ledger port; set to override which participant the matrix scan dials.")
	cmd.Flags().StringVar(&opts.Token, "token", "", "Bearer JWT. Empty auto-issues a per-participant token.")
	validatorflag.Var(cmd.Flags(), &opts.Role, "", "Validator whose JWT authenticates the scan. Default: the instance's default validator.")
	cmd.Flags().BoolVar(&opts.Insecure, "insecure", true, "Use plaintext gRPC (LocalNet default).")
	cmd.Flags().StringVar(&format, "format", "text", "Output format: text or json.")
	_ = cmd.MarkFlagRequired("instance")
	return cmd
}

func shortParty(p string) string {
	if i := strings.Index(p, "::"); i >= 0 {
		return p[:i]
	}
	return p
}
