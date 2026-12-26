package lifecycle

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"sort"
	"strings"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/invocation"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/term"
)

type ListOptions struct {
	Format string
}

type listRow struct {
	Name          string `json:"name"`
	SpliceVersion string `json:"splice_version"`
	Status        string `json:"status"`
	Live          string `json:"live"`
	Ports         string `json:"ports"`
	StartedAgo    string `json:"started_ago"`
	CreatedAt     string `json:"created_at"`
}

func RunList(ctx context.Context, out io.Writer, errw io.Writer, opts *ListOptions) int {
	if opts == nil {
		opts = &ListOptions{Format: "text"}
	}
	idx, err := registry.ReadIndex()
	if err != nil {
		_, _ = fmt.Fprintf(errw, "Failed to read registry index: %s\n", err)
		return exitcode.ExitRuntimeFailure
	}

	if len(idx.Entries) == 0 {
		if opts.Format == "json" {
			enc := json.NewEncoder(out)
			enc.SetIndent("", "  ")
			_ = enc.Encode(types.ListResponse{
				SchemaVersion: types.SchemaVersion,
				Instances:     []types.InstanceSummary{},
			})
			return exitcode.ExitSuccess
		}
		_, _ = fmt.Fprintln(out, "No LocalNet instances registered.")
		_, _ = fmt.Fprintln(out, "Start one with: "+invocation.Name()+" localnet up <name>")
		return exitcode.ExitSuccess
	}

	rows, resp, warning := collectListRows(ctx, idx)

	if opts.Format == "json" {
		if warning != "" {
			resp.Warning = warning
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		_ = enc.Encode(resp)
		return exitcode.ExitSuccess
	}

	writeListText(out, rows, warning)
	return exitcode.ExitSuccess
}

func collectListRows(ctx context.Context, idx *registry.Index) ([]listRow, types.ListResponse, string) {
	rows := make([]listRow, 0, len(idx.Entries))
	resp := types.ListResponse{
		SchemaVersion: types.SchemaVersion,
		Instances:     make([]types.InstanceSummary, 0, len(idx.Entries)),
	}

	unreadable := make([]string, 0)
	for _, e := range idx.Entries {
		ports := "—"
		status := e.Status
		if s, err := registry.Read(e.Name); err == nil {
			ports = formatPortRange(s.Ports)
			if probed, perr := reconcileContainersList(ctx, s.ComposeProject); perr == nil {
				status = observedStatus(s, probed)
			}
		} else {
			unreadable = append(unreadable, e.Name)
		}

		startedAgo := InstanceStartedAgo(e.CreatedAt, status)
		row := listRow{
			Name:          e.Name,
			SpliceVersion: e.SpliceVersion,
			Status:        string(status),
			Live:          liveContainerCheck(ctx, "canton-"+e.Name),
			Ports:         ports,
			StartedAgo:    startedAgo,
			CreatedAt:     e.CreatedAt,
		}
		rows = append(rows, row)
		resp.Instances = append(resp.Instances, types.InstanceSummary{
			Name:          e.Name,
			Status:        string(status),
			SpliceVersion: e.SpliceVersion,
			Ports:         ports,
			StartedAgo:    startedAgo,
		})
	}

	sort.Slice(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })
	sort.Slice(resp.Instances, func(i, j int) bool { return resp.Instances[i].Name < resp.Instances[j].Name })

	warning := ""
	if len(unreadable) > 0 {
		warning = fmt.Sprintf("warning: %d instance(s) had unreadable state files: %v", len(unreadable), unreadable)
	}
	return rows, resp, warning
}

func writeListText(out io.Writer, rows []listRow, warning string) {
	if len(rows) == 0 {
		_, _ = fmt.Fprintln(out, "No LocalNet instances registered.")
		return
	}

	tableRows := make([][]string, 0, len(rows))
	for _, r := range rows {
		tableRows = append(tableRows, []string{
			term.Bold(r.Name),
			r.SpliceVersion,
			statusGlyph(r.Status),
			r.Live,
			term.Textc(r.Ports),
			term.Dimc(r.StartedAgo),
		})
	}
	_, _ = fmt.Fprintln(out, term.Table([]term.Column{
		{Label: "name"},
		{Label: "splice"},
		{Label: "status"},
		{Label: "live"},
		{Label: "ports"},
		{Label: "started"},
	}, tableRows))
	if warning != "" {
		_, _ = fmt.Fprintln(out, term.Warnc(warning))
	}
}

func statusGlyph(state string) string {
	switch state {
	case string(registry.StatusRunning):
		return term.Successc("● running")
	case string(registry.StatusCreating):
		return term.Brandc("◐ creating")
	case string(registry.StatusStopping):
		return term.Warnc("◐ stopping")
	case string(registry.StatusStopped):
		return term.Dimc("○ stopped")
	case string(registry.StatusFailed):
		return term.Errorc("⊗ failed")
	case string(registry.StatusPartial):
		return term.Warnc("◐ partial")
	default:
		return term.Dimc(state)
	}
}

var portRangeKeys = []string{
	"app_user_ui",
	"app_provider_ui",
	"sv_ui",
	"swagger_ui",
}

func formatPortRange(ports map[string]int) string {
	if len(ports) == 0 {
		return "—"
	}
	var lo, hi int
	first := true
	for _, k := range portRangeKeys {
		p, ok := ports[k]
		if !ok || p <= 0 {
			continue
		}
		if first || p < lo {
			lo = p
		}
		if first || p > hi {
			hi = p
		}
		first = false
	}
	if first {
		return "—"
	}
	if lo == hi {
		return fmt.Sprintf("%d", lo)
	}
	return fmt.Sprintf("%d–%d", lo, hi)
}

func humanSince(ts string) string {
	if ts == "" {
		return ""
	}
	t, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		return ""
	}
	d := time.Since(t)
	if d < 0 {
		return "just now"
	}
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		h := int(d.Hours())
		m := int(d.Minutes()) - h*60
		if m == 0 {
			return fmt.Sprintf("%dh ago", h)
		}
		return fmt.Sprintf("%dh %dm ago", h, m)
	default:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
}

func InstanceStartedAgo(createdAt string, status registry.Status) string {
	if status != registry.StatusRunning {
		return ""
	}
	return humanSince(createdAt)
}

func liveContainerCheck(ctx context.Context, project string) string {
	cmd := exec.CommandContext(ctx, "docker", "ps",
		"--filter", "label=com.docker.compose.project="+project,
		"--format", "{{.ID}}")
	out, err := cmd.Output()
	if err != nil {
		return "?"
	}
	if strings.TrimSpace(string(out)) == "" {
		return "no"
	}
	return "yes"
}
