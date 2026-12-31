package token

import (
	"github.com/spf13/cobra"
)

func Command(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "token",
		Short: "Create and manage Canton Token Standard instruments on LocalNet",
		Long: `Manage Canton Token Standard token instruments on a LocalNet instance.

The subcommands wrap the upstream token-standard flow ([HoldingV2] /
TransferInstructionV2 and their V1/CIP-0056 counterparts) for the
convenience of a local developer: create a fresh issuer-managed
instrument, mint/transfer/burn holdings, fund parties, and query balances —
all by party alias, with no JWTs, ports, or contract ids in your face.

Both token-standard generations are supported and routed per instrument:
V1 / CIP-0056 and V2 / CIP-0112. Read + transfer/faucet work against
either. Creating a NEW on-ledger instrument uses the bundled
splice-test-token-v2 DAR, available in stable Splice 0.6.11 and newer;
no alpha protocol profile is required.

Quick start (on a running instance):
  token create  --instance <i> --endpoint <p> --non-interactive --name … --symbol …
  token mint    --instance <i> --endpoint <p> --instrument <sym> --to <party> --amount …
  token balances --instance <i> --endpoint <p>          # everyone's holdings at a glance
  token party new <alias> --instance <i> --endpoint <p> # name a party once, use it everywhere

[HoldingV2]: https://github.com/hyperledger-labs/splice/blob/0.6.12/token-standard/splice-api-token-holding-v2/daml/Splice/Api/Token/HoldingV2.daml`,
	}
	cmd.AddCommand(buildList(deps))
	cmd.AddCommand(buildCreate(deps))
	cmd.AddCommand(buildDemo(deps))
	cmd.AddCommand(buildMint(deps))
	cmd.AddCommand(buildTransfer(deps))
	cmd.AddCommand(buildBurn(deps))
	cmd.AddCommand(buildBalance(deps))
	cmd.AddCommand(buildBalances(deps))
	cmd.AddCommand(buildSummary(deps))
	cmd.AddCommand(buildActivity(deps))
	cmd.AddCommand(buildParty(deps))
	cmd.AddCommand(buildIdentity())
	cmd.AddCommand(buildFaucet(deps))
	cmd.AddCommand(buildAllocate(deps))
	cmd.AddCommand(buildAllocations(deps))
	cmd.AddCommand(buildTransfers(deps))
	return cmd
}

var errSilent silentError

type silentError struct{}

func (silentError) Error() string { return "" }
