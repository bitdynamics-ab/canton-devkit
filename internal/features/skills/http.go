package skills

import (
	"encoding/json"
	"net/http"

	api "github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/skills"
)

func Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/skills", handleSkillsList)
	mux.HandleFunc("POST /api/skills/install", handleSkillsInstall)
}

func handleSkillsList(w http.ResponseWriter, _ *http.Request) {
	list, err := skills.List()
	if err != nil {
		httpjson.WriteError(w, http.StatusInternalServerError, "list skills", err)
		return
	}
	httpjson.WriteJSON(w, http.StatusOK, api.SkillsListResponse{
		SchemaVersion: api.SchemaVersion,
		Skills:        list,
	})
}

type skillsInstallRequest struct {
	Target string `json:"target"`
	Dir    string `json:"dir,omitempty"`
	Force  bool   `json:"force,omitempty"`
}

func handleSkillsInstall(w http.ResponseWriter, r *http.Request) {
	var req skillsInstallRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
			httpjson.ErrCodeInvalidRequest,
			"invalid request body",
			`expected {"target":"claude"|"codex","dir"?:"...","force"?:true}`)
		return
	}
	if req.Target == "" {
		req.Target = string(skills.TargetClaude)
	}
	dest, err := skills.TargetDir(skills.Target(req.Target), req.Dir)
	if err != nil {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
			httpjson.ErrCodeInvalidRequest,
			"invalid skills target",
			err.Error())
		return
	}
	res, err := skills.Install(dest, req.Force)
	if err != nil {
		httpjson.WriteError(w, http.StatusInternalServerError, "install skills", err)
		return
	}
	httpjson.WriteJSON(w, http.StatusOK, api.SkillsInstallResponse{
		SchemaVersion: api.SchemaVersion,
		Target:        req.Target,
		Dir:           dest,
		Installed:     res.Written,
		Count:         len(res.Written),
		Skipped:       res.Skipped,
	})
}
