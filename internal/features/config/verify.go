package config

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/signal"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/instancename"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig/network"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig/verify"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/outputformat"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/spf13/cobra"
)

var verifyRetry = network.RetryPolicy{Initial: 500 * time.Millisecond, Max: 2 * time.Second, Budget: 5 * time.Second, Call: 10 * time.Second}

type notRunningError struct{ status registry.Status }

func (e *notRunningError) Error() string { return fmt.Sprintf("it is %s, not running", e.status) }

type configNetwork interface {
	network.Network
	Close() error
}

var openNetwork = func(s *registry.State) configNetwork { return network.Open(s) }

func verifyInstance(ctx context.Context, name string) (types.LocalNetConfigVerifyResponse, error) {
	state, err := registry.Read(name)
	if err != nil {
		return types.LocalNetConfigVerifyResponse{}, err
	}
	plan, err := localnetconfig.PlanOf(state)
	if err != nil {
		return types.LocalNetConfigVerifyResponse{}, err
	}
	if state.Status == registry.StatusStopped || state.Status == registry.StatusPaused || state.Status == registry.StatusStopping {
		return types.LocalNetConfigVerifyResponse{}, &notRunningError{state.Status}
	}
	net := openNetwork(state)
	defer func() { _ = net.Close() }()
	return verify.Run(ctx, plan, net, verifyRetry), nil
}

func verifyCommand() *cobra.Command {
	var format string
	cmd := &cobra.Command{
		Use:   "verify [name]",
		Short: "Check a running LocalNet against the config file it was started from",
		Long: `Check a running LocalNet against the config file it was started from: each
validator is connected to its synchronizers, and each party, user, balance,
package and vetting entry of the file is in place.

A party that holds less than its declared balance is a warning, because
spending is normal use. So is a package that is vetted where the file does
not list it. Anything declared and missing is a failure.

The instance defaults to the only registered one. localnet up runs the same
check when it starts a LocalNet from a file, and the Web UI's API runs it
through POST /api/instances/{name}/config/verify.

Exit codes:
  0  Everything declared is in place, even with warnings
  1  Unknown instance, not started from a config file, or not running
  3  Interrupted
  4  The instance's files cannot be read
  5  Something declared is missing`,
		Args:          cobra.MaximumNArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			err := outputformat.ValidateFormat(format, "table", "json")
			name := ""
			if len(args) > 0 {
				name = args[0]
			}
			if err == nil {
				name, err = instancename.ResolveDefault(name)
			}
			if err == nil {
				err = instancename.ValidateName(name)
			}
			if err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			return exitcode.AsExitError(runVerify(ctx, cmd.OutOrStdout(), cmd.ErrOrStderr(), name, format))
		},
	}
	cmd.Flags().StringVar(&format, "format", "table", "Output format: table or json.")
	return cmd
}

func userMistake(err error) bool {
	var notRunning *notRunningError
	return errors.Is(err, registry.ErrNotFound) || errors.Is(err, localnetconfig.ErrNotFromFile) || errors.As(err, &notRunning)
}

func runVerify(ctx context.Context, out, errw io.Writer, name, format string) int {
	report, err := verifyInstance(ctx, name)
	switch {
	case ctx.Err() != nil:
		_, _ = fmt.Fprintln(errw, "Interrupted")
		return exitcode.ExitTimeout
	case err != nil:
		_, _ = fmt.Fprintf(errw, "Cannot check %s: %s\n", name, err)
		if userMistake(err) {
			return exitcode.ExitUserError
		}
		return exitcode.ExitRuntimeFailure
	}
	if format == "json" {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
	} else {
		writeReport(out, report)
	}
	if !report.OK {
		return exitcode.ExitCheckFailed
	}
	return exitcode.ExitSuccess
}

func writeReport(out io.Writer, report types.LocalNetConfigVerifyResponse) {
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "STATUS\tCHECK\tVALIDATOR\tNAME\tRESULT")
	for _, c := range report.Checks {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", c.Status, c.Kind, c.Validator, c.Name, c.Message)
	}
	_ = tw.Flush()
	_, _ = fmt.Fprintf(out, "\n%s\n", verify.Summary(report))
}

func handleVerify(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := registry.ValidateName(name); err != nil {
		httpjson.WriteError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	report, err := verifyInstance(r.Context(), name)
	switch {
	case errors.Is(err, registry.ErrNotFound):
		httpjson.WriteError(w, http.StatusNotFound, fmt.Sprintf("no instance named %q", name), nil)
	case userMistake(err):
		httpjson.WriteErrorWithCode(w, http.StatusConflict, "CONFIG_NOT_CHECKABLE", fmt.Sprintf("cannot check %s: %s", name, err))
	case err != nil:
		httpjson.WriteError(w, http.StatusInternalServerError, "cannot check "+name, err)
	default:
		httpjson.WriteJSON(w, http.StatusOK, report)
	}
}
