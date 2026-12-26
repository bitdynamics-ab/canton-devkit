package validators

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/instancename"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/term"
)

type options struct {
	Name   string
	Format string
}

func report(state *registry.State) types.ValidatorsResponse {
	def := participants.Default(state)
	list := participants.List(state)
	out := types.ValidatorsResponse{
		SchemaVersion:    types.SchemaVersion,
		Instance:         state.Name,
		DefaultValidator: def,
		Validators:       make([]types.ValidatorInfo, 0, len(list)),
	}
	for _, p := range list {
		ports := make(map[string]int, len(p.Ports))
		for key, port := range p.Ports {
			if port > 0 {
				ports[key] = port
			}
		}
		info := types.ValidatorInfo{
			Name:          p.Name,
			Kind:          p.Kind,
			Builtin:       p.Builtin,
			Default:       p.Name == def,
			ParticipantID: p.ParticipantID,
			Ports:         ports,
			UIPortKey:     p.UIPortKey,
			HasWalletUI:   p.HasWalletUI,
			HasANS:        p.HasANS,
			Synchronizers: slices.Clone(p.Synchronizers),
		}
		if p.UIPortKey != "" {
			info.UIPort = state.Ports[p.UIPortKey]
		}
		out.Validators = append(out.Validators, info)
	}
	return out
}

func run(out, errw io.Writer, opts options) int {
	name, err := instancename.ResolveDefault(opts.Name)
	if err != nil {
		_, _ = fmt.Fprintln(errw, err)
		return exitcode.ExitUserError
	}
	state, err := registry.Read(name)
	if errors.Is(err, registry.ErrNotFound) {
		_, _ = fmt.Fprintf(errw, "No instance named %q is registered.\n", name)
		return exitcode.ExitUserError
	}
	if err != nil {
		_, _ = fmt.Fprintf(errw, "Failed to read state: %s\n", err)
		return exitcode.ExitRuntimeFailure
	}
	rep := report(state)
	if opts.Format == "json" {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			_, _ = fmt.Fprintf(errw, "encode validators: %s\n", err)
			return exitcode.ExitRuntimeFailure
		}
		return exitcode.ExitSuccess
	}
	rows := make([][]string, 0, len(rep.Validators))
	for _, p := range rep.Validators {
		def := ""
		if p.Default {
			def = "*"
		}
		wallet := "-"
		if p.HasWalletUI {
			wallet = portCell(p.UIPort)
		}
		rows = append(rows, []string{
			term.Bold(p.Name),
			p.Kind,
			def,
			portCell(p.Ports[registry.PortLedger]),
			portCell(p.Ports[registry.PortAdmin]),
			portCell(p.Ports[registry.PortJSON]),
			wallet,
		})
	}
	_, _ = fmt.Fprintln(out, term.Table([]term.Column{
		{Label: "validator"},
		{Label: "kind"},
		{Label: "default"},
		{Label: "ledger api"},
		{Label: "admin api"},
		{Label: "json api"},
		{Label: "wallet ui"},
	}, rows))
	return exitcode.ExitSuccess
}

func portCell(port int) string {
	if port <= 0 {
		return "-"
	}
	return strconv.Itoa(port)
}
