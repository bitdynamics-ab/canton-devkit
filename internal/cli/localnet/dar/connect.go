package dar

import (
	"context"
	"fmt"
	"io"

	"github.com/bitdynamics-ab/canton-devkit/internal/canton/admin"
	"github.com/bitdynamics-ab/canton-devkit/internal/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/cli/participantflag"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/darops"
	"github.com/bitdynamics-ab/canton-devkit/internal/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// connectFlags captures the connection-flag shape shared by every
// participant-touching dar subcommand (upload / list / download /
// remove / build-upload / watch). Embedded in each builder's struct
// so all six commands stay consistent.
type connectFlags struct {
	// AdminHost is the participant Admin API target ("host:port").
	// Primary flag; overrides any --instance resolution.
	AdminHost string
	// Token is the bearer JWT. Sent on every RPC.
	Token string
	// Insecure forces plaintext gRPC. Default true because Splice
	// LocalNet is plaintext; production should pass --insecure=false
	// plus --ca-cert.
	Insecure bool
	// CACertFile is a PEM path for the server's CA when not Insecure.
	CACertFile string
	// Instance is the DevKit registry instance name. When set
	// without --admin-host, we look up the admin port from
	// state.json's port map. When state lacks the participant admin
	// port (some Splice LocalNet integrations only record UI ports),
	// the command surfaces a clear error pointing the user at
	// --admin-host.
	Instance string
	Role     string
}

// register adds the connection flags to a cobra command. Centralised
// so every dar-admin command exposes the same surface.
func (f *connectFlags) register(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.AdminHost, "admin-host", "",
		"Participant Admin API target, host:port. Required unless --instance is set.")
	cmd.Flags().StringVar(&f.Token, "token", "",
		"Bearer JWT for the Admin API. For Splice LocalNet, use the per-participant token from `localnet creds`.")
	cmd.Flags().BoolVar(&f.Insecure, "insecure", true,
		"Use plaintext gRPC (Splice LocalNet default). Disable for production.")
	cmd.Flags().StringVar(&f.CACertFile, "ca-cert", "",
		"PEM-encoded CA bundle for TLS verification (when --insecure=false).")
	cmd.Flags().StringVar(&f.Instance, "instance", "",
		"DevKit LocalNet instance name")
	participantflag.Var(cmd.Flags(), &f.Role, "app-provider", "Participant within --instance.")
	// Accept --name as an alias for --instance so the dar verbs take the
	// same instance selector as the rest of the CLI. A normalize alias —
	// not a second flag — so --instance's resolution/validation stays
	// intact. (The `token` verbs keep --instance because there --name is
	// the instrument name; `container` takes the instance positionally.)
	cmd.Flags().SetNormalizeFunc(func(_ *pflag.FlagSet, name string) pflag.NormalizedName {
		if name == "name" {
			name = "instance"
		}
		return pflag.NormalizedName(name)
	})
}

// resolve picks an effective (host, token) pair from the flags. If
// --admin-host is set explicitly it wins. Otherwise we look up
// --instance in the registry. Returns a Config ready to pass to
// admin.Connect.
func (f *connectFlags) resolve() (admin.Config, error) {
	if f.AdminHost != "" {
		return admin.Config{
			Host:       f.AdminHost,
			Token:      f.Token,
			Insecure:   f.Insecure,
			CACertFile: f.CACertFile,
		}, nil
	}
	if f.Instance == "" {
		return admin.Config{}, fmt.Errorf("either --admin-host or --instance is required")
	}

	state, err := registry.Read(f.Instance)
	if err == registry.ErrNotFound {
		return admin.Config{}, fmt.Errorf("instance %q not registered (run `localnet up <name>` first)", f.Instance)
	}
	if err != nil {
		return admin.Config{}, fmt.Errorf("read instance state: %w", err)
	}

	p, err := participants.Resolve(state, f.Role)
	if err != nil {
		return admin.Config{}, err
	}
	port := p.Ports[registry.PortAdmin]
	if port == 0 {
		return admin.Config{}, fmt.Errorf("instance %q has no recorded port for %q. "+
			"Pass --admin-host=localhost:<port> directly. "+
			"For Splice LocalNet on default ports, %s is :%d",
			f.Instance, registry.ParticipantPortKey(registry.PortAdmin, p.Name), p.Name, p.InternalPorts[registry.PortAdmin])
	}

	token := f.Token
	if token == "" {
		token = p.Auth.JWT
	}

	return admin.Config{
		Host:       fmt.Sprintf("localhost:%d", port),
		Token:      token,
		Insecure:   f.Insecure,
		CACertFile: f.CACertFile,
	}, nil
}

// connect is shared by every RunE: resolve config, dial, return a
// closed-when-done Client. Caller is responsible for `defer
// client.Close()`.
func (f *connectFlags) connect(ctx context.Context) (*admin.Client, error) {
	cfg, err := f.resolve()
	if err != nil {
		return nil, err
	}
	return admin.Connect(ctx, cfg)
}

// resolveState returns the registry State for --instance. Used by the
// cross-participant vetting enrichment in `dar list --vetting`, which
// needs to dial every participant (not just the --role target) and so
// can't go through the single-target resolve(). Errors when run in
// --admin-host mode (no instance to read).
func (f *connectFlags) resolveState() (*registry.State, error) {
	if f.Instance == "" {
		return nil, fmt.Errorf("--vetting requires --instance (cross-participant vetting reads the registry)")
	}
	state, err := registry.Read(f.Instance)
	if err == registry.ErrNotFound {
		return nil, fmt.Errorf("instance %q not registered (run `localnet up <name>` first)", f.Instance)
	}
	if err != nil {
		return nil, fmt.Errorf("read instance state: %w", err)
	}
	return state, nil
}

func registerSynchronizerFlag(cmd *cobra.Command, refs *[]string, usage string) {
	cmd.Flags().StringSliceVar(refs, "synchronizer", nil, usage)
}

func (f *connectFlags) participantLabel() string {
	if f.AdminHost != "" {
		return f.AdminHost
	}
	return f.Role
}

func (f *connectFlags) uploadTargets(ctx context.Context, refs []string) ([]ledger.ConnectedSynchronizer, error) {
	if f.AdminHost != "" {
		return darops.SynchronizersByID(refs), nil
	}
	state, err := f.instanceState()
	if err != nil {
		return nil, err
	}
	return darops.UploadTargets(ctx, darops.DialLedger, state, f.Role, refs)
}

func (f *connectFlags) unvetTargets(ctx context.Context, refs []string) ([]ledger.ConnectedSynchronizer, error) {
	if f.AdminHost != "" {
		return darops.SynchronizersByID(refs), nil
	}
	state, err := f.instanceState()
	if err != nil {
		return nil, err
	}
	return darops.UnvetTargets(ctx, darops.DialLedger, state, f.Role, refs)
}

func (f *connectFlags) instanceState() (*registry.State, error) {
	state, err := registry.Read(f.Instance)
	if err == registry.ErrNotFound {
		return nil, fmt.Errorf("instance %q not registered (run `localnet up <name>` first)", f.Instance)
	}
	if err != nil {
		return nil, fmt.Errorf("read instance state: %w", err)
	}
	return state, nil
}

func printUploaded(out io.Writer, prefix, participant string, res darops.UploadResult) {
	for _, id := range res.DarIDs {
		if len(res.Synchronizers) == 0 {
			_, _ = fmt.Fprintf(out, "%suploaded: %s\n", prefix, id)
			continue
		}
		for _, alias := range res.Synchronizers {
			_, _ = fmt.Fprintf(out, "%suploaded %s on %s@%s\n", prefix, id, participant, alias)
		}
	}
}
