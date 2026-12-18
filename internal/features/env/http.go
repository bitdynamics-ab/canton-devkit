package env

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"

	apitypes "github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
)

func Mount(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/instances/{name}/jwt", handleIssueJWT)
	mux.HandleFunc("GET /api/instances/{name}/app-config", handleAppConfig)
}

type jwtRequest struct {
	Role        string `json:"role,omitempty"`
	Participant string `json:"participant,omitempty"`
	TTLSeconds  int    `json:"ttl_seconds,omitempty"`
	Audience    string `json:"audience,omitempty"`
}

type jwtResponse struct {
	SchemaVersion int    `json:"schema_version"`
	Token         string `json:"token"`
	Party         string `json:"party"`
	Audience      string `json:"audience"`
	Role          string `json:"role"`
	Participant   string `json:"participant"`
	WarningDev    string `json:"warning_dev_secret"`
	ExpiresInSec  int    `json:"expires_in_seconds,omitempty"`
}

const maxAuthBodyBytes = 4 * 1024

func handleIssueJWT(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := registry.ValidateName(name); err != nil {
		httpjson.WriteError(w, http.StatusBadRequest, "invalid instance name", err)
		return
	}
	s, err := registry.Read(name)
	if err != nil {
		if errors.Is(err, registry.ErrNotFound) {
			httpjson.WriteError(w, http.StatusNotFound, "instance not registered", err)
			return
		}
		httpjson.WriteError(w, http.StatusInternalServerError, "read state", err)
		return
	}

	var req jwtRequest
	r.Body = http.MaxBytesReader(w, r.Body, maxAuthBodyBytes)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && err != io.EOF {
		httpjson.WriteError(w, http.StatusBadRequest, "invalid request body", err)
		return
	}
	requested, ok := participants.Pick(w, req.Participant, req.Role)
	if !ok {
		return
	}
	p, err := participants.Resolve(s, requested)
	if err != nil {
		httpjson.WriteError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	role := p.Name

	audience := req.Audience
	if audience == "" {
		audience = "https://canton.network.global"
	}

	user := role
	if p.Auth.User != "" {
		user = p.Auth.User
	}

	token, err := splice.SignToken(splice.CredentialInputs{
		Participant: role,
		User:        user,
		Audience:    audience,
	})
	if err != nil {
		httpjson.WriteError(w, http.StatusInternalServerError, "sign token", err)
		return
	}

	auditJWTIssued(name, role, user, audience)

	httpjson.WriteJSON(w, http.StatusOK, jwtResponse{
		SchemaVersion: apitypes.SchemaVersion,
		Token:         token,
		Party:         user,
		Audience:      audience,
		Role:          role,
		Participant:   role,
		WarningDev:    splice.DevSecretWarning,
		ExpiresInSec:  req.TTLSeconds,
	})
}

func auditJWTIssued(instance, role, party, audience string) {
	log.Printf("audit: jwt_issued instance=%q role=%q party=%q audience=%q",
		instance, role, party, audience)
}

type appConfigFormat string

const (
	formatEnv  appConfigFormat = "env"
	formatJSON appConfigFormat = "json"
	formatYAML appConfigFormat = "yaml"
)

func handleAppConfig(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := registry.ValidateName(name); err != nil {
		httpjson.WriteError(w, http.StatusBadRequest, "invalid instance name", err)
		return
	}

	format := appConfigFormat(r.URL.Query().Get("format"))
	if format == "" {
		format = formatEnv
	}
	if format != formatEnv && format != formatJSON && format != formatYAML {
		httpjson.WriteError(w, http.StatusBadRequest,
			"format must be one of env|json|yaml", nil)
		return
	}

	ex, err := buildEnvExport(name)
	if err != nil {
		if errors.Is(err, registry.ErrNotFound) {
			httpjson.WriteError(w, http.StatusNotFound, "instance not registered", err)
			return
		}
		httpjson.WriteError(w, http.StatusInternalServerError, "read state", err)
		return
	}

	switch format {
	case formatEnv:
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte(renderEnv(ex)))
	case formatJSON:
		httpjson.WriteJSON(w, http.StatusOK, ex)
	case formatYAML:
		w.Header().Set("Content-Type", "application/yaml")
		_, _ = w.Write([]byte(renderYAML(ex)))
	}
}

func renderEnv(ex apitypes.EnvExport) string {
	var b []byte
	b = append(b, fmt.Sprintf("# %s · splice %s\n", ex.Instance, ex.Vars["CANTON_SPLICE_VERSION"])...)
	for _, k := range sortedKeys(ex.Vars) {
		b = append(b, fmt.Sprintf("%s=%s\n", k, ex.Vars[k])...)
	}
	return string(b)
}

func renderYAML(ex apitypes.EnvExport) string {
	var b []byte
	b = append(b, fmt.Sprintf("instance: %s\n", ex.Instance)...)
	b = append(b, fmt.Sprintf("schema_version: %d\n", ex.SchemaVersion)...)
	b = append(b, "vars:\n"...)
	for _, k := range sortedKeys(ex.Vars) {
		b = append(b, fmt.Sprintf("  %s: %s\n", k, ex.Vars[k])...)
	}
	return string(b)
}
