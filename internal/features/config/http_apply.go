package config

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/provision"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/stream"
)

const applyJobTimeout = 30 * time.Minute

func handleApply(hub *stream.Hub, deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if hub == nil {
			httpjson.WriteError(w, http.StatusServiceUnavailable, "applying a LocalNet config needs the progress stream, which is disabled", nil)
			return
		}
		name, ok := instanceName(w, r)
		if !ok {
			return
		}
		opts, ok := applyOptions(w, r)
		if !ok {
			return
		}
		if deps.JobActive(name) {
			httpjson.WriteErrorWithCode(w, http.StatusConflict, "INSTANCE_CREATING",
				"instance "+name+" has another operation running",
				"open /api/instances/"+name+"/events to watch the existing run")
			return
		}
		if err := deps.RefuseApply(name, opts); err != nil {
			if code := progress.CodeOf(err); code != "" {
				httpjson.WriteErrorWithCode(w, http.StatusConflict, code, err.Error())
				return
			}
			writeInstanceError(w, name, "apply the LocalNet config", err)
			return
		}
		op := types.OperationApply
		if opts.Replaces() {
			op = types.OperationUp
		}
		deps.StartJob(w, hub, name, op, "config apply", applyJobTimeout, func(ctx context.Context, prog progress.Progress) int {
			return deps.ApplyConfig(ctx, prog, name, opts)
		})
	}
}

func applyOptions(w http.ResponseWriter, r *http.Request) (localnetconfig.ApplyOptions, bool) {
	var req types.LocalNetConfigApplyRequest
	if r.ContentLength != 0 && !decodeRequest(w, r, &req) {
		return localnetconfig.ApplyOptions{}, false
	}
	if _, ok := baseDirs(w, req.BaseDir); !ok {
		return localnetconfig.ApplyOptions{}, false
	}
	opts := localnetconfig.ApplyOptions{Phase: req.Phase, ApplyRestart: req.ApplyRestart, Recreate: req.Recreate}
	if err := applyConflicts(req, opts); err != nil {
		httpjson.WriteError(w, http.StatusBadRequest, err.Error(), nil)
		return opts, false
	}
	if req.YAML != "" {
		opts.Input = localnetconfig.RequestInput(req.YAML, req.BaseDir)
	}
	return opts, true
}

func applyConflicts(req types.LocalNetConfigApplyRequest, opts localnetconfig.ApplyOptions) error {
	switch {
	case req.ApplyRestart && req.Recreate:
		return errors.New("apply_restart and recreate exclude each other")
	case req.Phase != "" && opts.Replaces():
		return errors.New("phase cannot be combined with apply_restart or recreate, which provision everything")
	case req.YAML == "" && req.BaseDir != "":
		return errors.New("base_dir is the folder of the file in yaml, and yaml is empty")
	case req.BaseDir == "":
		if path := localnetconfig.RelativePackagePath([]byte(req.YAML)); path != "" {
			return errors.New("packages: " + path + " is relative, and the request names no folder that it starts from; send the folder of the file as base_dir, or use an absolute path")
		}
	}
	return provision.CheckPhase(opts.Phase)
}
