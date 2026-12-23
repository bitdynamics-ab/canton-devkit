package dar

import (
	"context"
	"errors"
	"fmt"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/admin"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/darops"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/participantflag"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

type connectFlags struct {
	AdminHost  string
	Token      string
	Insecure   bool
	CACertFile string
	Instance   string
	Role       string
}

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
	participantflag.Var(cmd.Flags(), &f.Role, "", "Participant within --instance (default: the instance's default participant).")
	cmd.Flags().SetNormalizeFunc(func(_ *pflag.FlagSet, name string) pflag.NormalizedName {
		if name == "name" {
			name = "instance"
		}
		return pflag.NormalizedName(name)
	})
}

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

func (f *connectFlags) connect(ctx context.Context) (*admin.Client, error) {
	cfg, err := f.resolve()
	if err != nil {
		return nil, err
	}
	return admin.Connect(ctx, cfg)
}

func (f *connectFlags) synchronizers(ctx context.Context) ([]ledger.ConnectedSynchronizer, error) {
	if f.AdminHost != "" {
		return nil, errors.New("DevKit reads the synchronizers of a participant only with --instance, not with --admin-host")
	}
	state, err := registry.Read(f.Instance)
	if err != nil {
		return nil, fmt.Errorf("read instance state: %w", err)
	}
	return darops.SynchronizersOf(state, f.Role, f.Token)(ctx)
}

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
