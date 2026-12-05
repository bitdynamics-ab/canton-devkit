package localnet

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/ui/term"
)

type ParticipantsOptions struct {
	Name   string
	Format string
}

func ParticipantsReport(state *registry.State) types.ParticipantsResponse {
	def := participants.Default(state)
	list := participants.List(state)
	out := types.ParticipantsResponse{
		SchemaVersion:      types.SchemaVersion,
		Instance:           state.Name,
		DefaultParticipant: def,
		Participants:       make([]types.ParticipantInfo, 0, len(list)),
	}
	for _, p := range list {
		ports := make(map[string]int, len(p.Ports))
		for key, port := range p.Ports {
			if port > 0 {
				ports[key] = port
			}
		}
		info := types.ParticipantInfo{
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
		out.Participants = append(out.Participants, info)
	}
	return out
}

func RunParticipants(out, errw io.Writer, opts ParticipantsOptions) int {
	name, err := resolveInstanceName(opts.Name)
	if err != nil {
		_, _ = fmt.Fprintln(errw, err)
		return ExitUserError
	}
	state, err := registry.Read(name)
	if errors.Is(err, registry.ErrNotFound) {
		_, _ = fmt.Fprintf(errw, "No instance named %q is registered.\n", name)
		return ExitUserError
	}
	if err != nil {
		_, _ = fmt.Fprintf(errw, "Failed to read state: %s\n", err)
		return ExitRuntimeFailure
	}
	report := ParticipantsReport(state)
	if opts.Format == "json" {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			_, _ = fmt.Fprintf(errw, "encode participants: %s\n", err)
			return ExitRuntimeFailure
		}
		return ExitSuccess
	}
	rows := make([][]string, 0, len(report.Participants))
	for _, p := range report.Participants {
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
		{Label: "participant"},
		{Label: "kind"},
		{Label: "default"},
		{Label: "ledger api"},
		{Label: "admin api"},
		{Label: "json api"},
		{Label: "wallet ui"},
	}, rows))
	return ExitSuccess
}

func portCell(port int) string {
	if port <= 0 {
		return "-"
	}
	return strconv.Itoa(port)
}
