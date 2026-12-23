package provision

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
)

type Phase string

const (
	PhaseParties  Phase = "parties"
	PhaseUsers    Phase = "users"
	PhaseWallets  Phase = "wallets"
	PhaseFunding  Phase = "funding"
	PhasePackages Phase = "packages"
	PhaseVetting  Phase = "vetting"
)

type Action string

const (
	ActionCreated Action = "created"
	ActionUpdated Action = "updated"
	ActionExists  Action = "exists"
	ActionFailed  Action = "failed"
)

type Item struct {
	Kind    string `json:"kind"`
	Node    string `json:"node"`
	Subject string `json:"subject"`
	Action  Action `json:"action"`
	Detail  string `json:"detail,omitempty"`
}

type PhaseReport struct {
	Name  Phase  `json:"name"`
	Items []Item `json:"items"`
}

type Report struct {
	Instance   string        `json:"instance"`
	RunID      string        `json:"run_id"`
	StartedAt  string        `json:"started_at"`
	FinishedAt string        `json:"finished_at,omitempty"`
	Error      string        `json:"error,omitempty"`
	Phases     []PhaseReport `json:"phases"`

	DARs map[string][]localnetconfig.ProvisionedDAR `json:"-"`
}

func (r *Report) Summary() string {
	counts := map[Action]int{}
	for _, ph := range r.Phases {
		for _, it := range ph.Items {
			counts[it.Action]++
		}
	}
	var parts []string
	for _, a := range []Action{ActionCreated, ActionUpdated, ActionExists, ActionFailed} {
		if n := counts[a]; n > 0 {
			label := string(a)
			if a == ActionExists {
				label = "already in place"
			}
			parts = append(parts, fmt.Sprintf("%d %s", n, label))
		}
	}
	if len(parts) == 0 {
		return "nothing to provision"
	}
	return strings.Join(parts, ", ")
}

type Options struct {
	Instance string
	RunID    string
	Retry    RetryPolicy
	Update   func(detail string, pct int)
	Now      func() time.Time
	Build    BuildFunc
	OpenDAR  func(path string) (DAR, error)
	Keep     []string
	Only     Phase
}

func Phases() []Phase {
	return []Phase{PhaseParties, PhaseUsers, PhaseWallets, PhaseFunding, PhasePackages, PhaseVetting}
}

func (o Options) runs(p Phase) bool {
	return o.Only == "" || o.Only == p || o.Only == PhaseVetting && p == PhasePackages
}

func Declares(plan *types.LocalNetConfigPlan) bool {
	return len(plan.Parties) > 0 || len(plan.Users) > 0 || len(plan.Packages) > 0
}

func Provision(ctx context.Context, plan *types.LocalNetConfigPlan, c Clients, o Options) (*Report, error) {
	if o.Retry == (RetryPolicy{}) {
		o.Retry = DefaultRetry
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Build == nil {
		o.Build = BuildWithDPM
	}
	if o.OpenDAR == nil {
		o.OpenDAR = OpenDAR
	}
	r := &run{
		plan:    plan,
		clients: c,
		opts:    o,
		nodes:   map[string]*node{},
		aliases: map[string]string{},
		dars:    map[string][]DAR{},
		report: &Report{Instance: o.Instance, RunID: o.RunID, StartedAt: o.Now().UTC().Format(time.RFC3339), Phases: []PhaseReport{},
			DARs: map[string][]localnetconfig.ProvisionedDAR{}},
	}
	for _, s := range plan.Synchronizers {
		r.aliases[s.Name] = s.Alias
	}
	if err := CheckPhase(string(o.Only)); err != nil {
		return r.report, err
	}
	for p, n := range map[Phase]int{PhaseParties: len(plan.Parties), PhaseUsers: len(plan.Users), PhaseWallets: len(walletUsers(plan)), PhaseFunding: len(fundedParties(plan)), PhasePackages: packageSteps(plan)} {
		if o.runs(p) {
			r.total += n
		}
	}
	for _, step := range []struct {
		phase Phase
		fn    func(context.Context) error
	}{
		{PhaseParties, r.parties},
		{PhaseUsers, r.users},
		{PhaseWallets, r.wallets},
		{PhaseFunding, r.funding},
		{PhasePackages, r.packages},
		{PhaseVetting, r.vetting},
	} {
		if !o.runs(step.phase) {
			continue
		}
		r.report.Phases = append(r.report.Phases, PhaseReport{Name: step.phase, Items: []Item{}})
		r.phase = &r.report.Phases[len(r.report.Phases)-1]
		if err := step.fn(ctx); err != nil {
			r.report.Error = err.Error()
			return r.report, fmt.Errorf("%s: %w", step.phase, err)
		}
	}
	r.report.FinishedAt = o.Now().UTC().Format(time.RFC3339)
	return r.report, nil
}

type run struct {
	plan    *types.LocalNetConfigPlan
	clients Clients
	opts    Options
	report  *Report
	phase   *PhaseReport
	nodes   map[string]*node
	aliases map[string]string
	dars    map[string][]DAR
	total   int
	done    int
}

func (r *run) progress(subject string) {
	if r.opts.Update == nil {
		return
	}
	pct := 100
	if r.total > 0 {
		pct = min(100, r.done*100/r.total)
	}
	r.opts.Update(fmt.Sprintf("%s: %s", r.phase.Name, subject), pct)
}

func (r *run) record(it Item) {
	r.phase.Items = append(r.phase.Items, it)
}

func (r *run) step(subject string) {
	r.progress(subject)
	r.done++
}

func (r *run) fail(it Item, err error) error {
	it.Action = ActionFailed
	it.Detail = err.Error()
	r.record(it)
	if it.Node == "" {
		return fmt.Errorf("%s %s: %w", it.Kind, it.Subject, err)
	}
	return fmt.Errorf("%s %s on %s: %w", it.Kind, it.Subject, it.Node, err)
}

func (r *run) planNode(name string) (*types.LocalNetConfigNode, error) {
	i := slices.IndexFunc(r.plan.Nodes, func(n types.LocalNetConfigNode) bool { return n.Name == name })
	if i < 0 {
		return nil, fmt.Errorf("the plan has no node %q", name)
	}
	return &r.plan.Nodes[i], nil
}

func (r *run) aliasesOf(n *types.LocalNetConfigNode) []string {
	out := make([]string, 0, len(n.Synchronizers))
	for _, c := range n.Synchronizers {
		out = append(out, r.aliases[c.Synchronizer])
	}
	return out
}

func CheckPhase(name string) error {
	if name != "" && !slices.Contains(Phases(), Phase(name)) {
		return fmt.Errorf("unknown provisioning phase %q; use one of %s", name, PhaseNames())
	}
	return nil
}

func PhaseNames() string {
	names := make([]string, 0, len(Phases()))
	for _, p := range Phases() {
		names = append(names, string(p))
	}
	return strings.Join(names, ", ")
}
