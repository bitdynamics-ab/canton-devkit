package check

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/check"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/instancename"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

const (
	reportTitle   = "canton-devkit check"
	retryInterval = 5 * time.Second
)

type options struct {
	check.Request
	Name      string
	Format    string
	JUnitFile string
	Wait      time.Duration
	Strict    bool
}

func run(ctx context.Context, out, errw io.Writer, deps Deps, opts options) int {
	name, err := instancename.ResolveDefault(opts.Name)
	if err != nil {
		_, _ = fmt.Fprintln(errw, err)
		return exitcode.ExitUserError
	}
	deadline := time.Now().Add(opts.Wait)
	for {
		report, err := deps.CollectCheck(ctx, name, opts.Request)
		switch {
		case errors.Is(err, registry.ErrNotFound):
			_, _ = fmt.Fprintf(errw, "No instance named %q is registered.\n", name)
			return exitcode.ExitUserError
		case check.BadSelection(err):
			_, _ = fmt.Fprintln(errw, err)
			return exitcode.ExitUserError
		case ctx.Err() != nil:
			_, _ = fmt.Fprintln(errw, ctx.Err())
			return exitcode.ExitTimeout
		case err != nil:
			_, _ = fmt.Fprintln(errw, err)
			return exitcode.ExitRuntimeFailure
		}
		failed := check.Failed(report, opts.Strict)
		if !failed || !time.Now().Before(deadline) {
			return finish(out, errw, report, opts, failed)
		}
		_, _ = fmt.Fprintf(errw, "%s: %d failed, retrying until %s\n", name, notPassed(report, opts.Strict), deadline.Format(time.TimeOnly))
		select {
		case <-ctx.Done():
			_, _ = fmt.Fprintln(errw, ctx.Err())
			return exitcode.ExitTimeout
		case <-time.After(min(retryInterval, time.Until(deadline))):
		}
	}
}

func finish(out, errw io.Writer, report types.CheckReport, opts options, failed bool) int {
	if err := check.WriteReport(out, opts.Format, opts.JUnitFile, report, check.Output{Title: reportTitle, Strict: opts.Strict}); err != nil {
		_, _ = fmt.Fprintln(errw, err)
		return exitcode.ExitRuntimeFailure
	}
	check.RecordFailures(report)
	switch {
	case !failed:
		return exitcode.ExitSuccess
	case opts.Wait > 0:
		return exitcode.ExitTimeout
	}
	return exitcode.ExitCheckFailed
}

func notPassed(r types.CheckReport, strict bool) int {
	if strict {
		return r.Summary.Failed + r.Summary.Warned
	}
	return r.Summary.Failed
}
