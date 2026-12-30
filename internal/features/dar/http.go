package dar

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/admin"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/darops"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	adminproto "github.com/digital-asset/dazl-client/v8/go/api/com/digitalasset/canton/admin/participant/v30"
)

const darRequestTimeout = 8 * time.Second

func Mount(mux *http.ServeMux, hub watchHub) {
	mux.HandleFunc("GET /api/instances/{name}/dar", handleDARList)
	mux.HandleFunc("POST /api/instances/{name}/dar", handleDARUpload)

	mux.HandleFunc("GET /api/instances/{name}/dar/{id}/inspect", handleDARInspect)
	mux.HandleFunc("GET /api/instances/{name}/dar/diff", handleDARDiff)
	mux.HandleFunc("GET /api/instances/{name}/dar/{id}/vetting", handleDARVettingList)
	mux.HandleFunc("POST /api/instances/{name}/dar/{id}/vetting/{role}", handleDARVettingToggle)

	if hub != nil {
		mux.Handle("POST /api/dar/watch/publish", handleDARWatchPublish(hub))
		mux.Handle("GET /api/dar/watch/events", handleDARWatchEvents(hub))
	}
}

const darUploadMax = 64 << 20

func handleDARList(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := registry.ValidateName(name); err != nil {
		httpjson.WriteError(w, http.StatusBadRequest, "invalid instance name", err)
		return
	}
	role, ok := participants.Query(w, r)
	if !ok {
		return
	}

	state, err := registry.Read(name)
	if err != nil {
		if errors.Is(err, registry.ErrNotFound) {
			httpjson.WriteErrorWithCode(w, http.StatusNotFound,
				httpjson.ErrCodeNotFound,
				"instance "+name+" not registered")
			return
		}
		httpjson.WriteError(w, http.StatusInternalServerError, "read state", err)
		return
	}
	p, ok := participants.Require(w, state, role)
	if !ok {
		return
	}
	role = p.Name

	cfg, ok := requireParticipantAccess(w, state, name, role)
	if !ok {
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), darRequestTimeout)
	defer cancel()

	client, err := admin.Connect(ctx, cfg)
	if err != nil {
		httpjson.WriteError(w, http.StatusBadGateway, "dial canton admin", err)
		return
	}
	defer func() { _ = client.Close() }()

	resp, err := client.Package.ListDars(ctx, &adminproto.ListDarsRequest{})
	if err != nil {
		httpjson.WriteError(w, http.StatusBadGateway, "list dars", err)
		return
	}

	rows := make([]types.DARRow, 0, len(resp.GetDars()))
	for _, d := range resp.GetDars() {
		rows = append(rows, types.DARRow{
			Main:        d.GetMain(),
			Name:        d.GetName(),
			Version:     d.GetVersion(),
			Description: d.GetDescription(),
		})
	}

	httpjson.WriteJSON(w, http.StatusOK, types.DARListResponse{
		SchemaVersion: types.SchemaVersion,
		Instance:      name,
		Role:          role,
		Validator:     role,
		Dars:          rows,
	})
}

func handleDARUpload(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := registry.ValidateName(name); err != nil {
		httpjson.WriteError(w, http.StatusBadRequest, "invalid instance name", err)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, darUploadMax)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			httpjson.WriteErrorWithCode(w, http.StatusRequestEntityTooLarge,
				httpjson.ErrCodeRequestTooLarge,
				fmt.Sprintf("upload exceeds %d MiB cap", darUploadMax>>20))
			return
		}
		httpjson.WriteError(w, http.StatusBadRequest, "parse multipart", err)
		return
	}

	rawRoles := r.MultipartForm.Value["validators"]
	if legacy := r.MultipartForm.Value["roles"]; len(legacy) > 0 {
		if len(rawRoles) > 0 && !slices.Equal(rawRoles, legacy) {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				"validators and roles disagree",
				"send the target validators in one field")
			return
		}
		rawRoles = legacy
	}
	useDefault := false
	if len(rawRoles) == 0 {
		single, ok := participants.Pick(w, strings.TrimSpace(r.FormValue("validator")), strings.TrimSpace(r.FormValue("role")))
		if !ok {
			return
		}
		useDefault = single == ""
		rawRoles = []string{single}
	}
	seen := map[string]bool{}
	roles := make([]string, 0, len(rawRoles))
	for _, raw := range rawRoles {
		for _, v := range strings.Split(raw, ",") {
			v = strings.TrimSpace(v)
			if v == "" || seen[v] {
				continue
			}
			seen[v] = true
			roles = append(roles, v)
		}
	}
	if len(roles) == 0 && !useDefault {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
			httpjson.ErrCodeInvalidRequest,
			"no target validators selected",
			"pass `validators` (repeated) or `validator` with a validator name")
		return
	}

	files := r.MultipartForm.File["file"]
	if len(files) == 0 {
		httpjson.WriteError(w, http.StatusBadRequest, "no file uploaded", nil)
		return
	}

	state, err := registry.Read(name)
	if err != nil {
		if errors.Is(err, registry.ErrNotFound) {
			httpjson.WriteErrorWithCode(w, http.StatusNotFound,
				httpjson.ErrCodeNotFound,
				"instance "+name+" not registered")
			return
		}
		httpjson.WriteError(w, http.StatusInternalServerError, "read state", err)
		return
	}
	if useDefault {
		roles = []string{participants.Default(state)}
	}
	for _, v := range roles {
		if err := participants.Validate(state, v); err != nil {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				"invalid role: "+v,
				err.Error())
			return
		}
	}
	sort.Strings(roles)

	uploads := make([]*adminproto.UploadDarRequest_UploadDarData, 0, len(files))
	for _, fh := range files {
		f, err := fh.Open()
		if err != nil {
			httpjson.WriteError(w, http.StatusInternalServerError, "open uploaded file", err)
			return
		}
		body, err := io.ReadAll(f)
		_ = f.Close()
		if err != nil {
			httpjson.WriteError(w, http.StatusInternalServerError, "read uploaded file", err)
			return
		}
		desc := fh.Filename
		uploads = append(uploads, &adminproto.UploadDarRequest_UploadDarData{
			Bytes:       body,
			Description: &desc,
		})
	}

	ctx, cancel := context.WithTimeout(r.Context(), darUploadTimeout)
	defer cancel()

	results := make([]types.DARUploadRoleResult, len(roles))
	var wg sync.WaitGroup
	for i, role := range roles {
		wg.Add(1)
		go func(i int, role string) {
			defer wg.Done()
			res := types.DARUploadRoleResult{Role: role, Validator: role}
			cfg, err := darops.ResolveParticipant(state, role, "", true)
			if err != nil {
				res.Error = err.Error()
				results[i] = res
				return
			}
			client, err := admin.Connect(ctx, cfg)
			if err != nil {
				res.Error = "dial canton admin: " + err.Error()
				results[i] = res
				return
			}
			defer func() { _ = client.Close() }()
			ids, err := darops.Upload(ctx, client.Package, &adminproto.UploadDarRequest{
				Dars:               uploads,
				VetAllPackages:     true,
				SynchronizeVetting: true,
			}, darops.SynchronizersOf(state, role, ""))
			res.DarIDs = ids
			if err != nil {
				res.Error = "upload dar: " + err.Error()
				results[i] = res
				return
			}
			res.OK = true
			res.Count = len(res.DarIDs)
			results[i] = res
		}(i, role)
	}
	wg.Wait()

	total := 0
	for _, r := range results {
		if r.OK {
			total += r.Count
		}
	}

	httpjson.WriteJSON(w, http.StatusOK, types.DARUploadResponse{
		SchemaVersion: types.SchemaVersion,
		Instance:      name,
		Results:       results,
		TotalUploaded: total,
	})
}

const darUploadTimeout = time.Minute
