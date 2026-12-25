package participants

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/invocation"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func Require(w http.ResponseWriter, state *registry.State, name string) (registry.Participant, bool) {
	p, err := Resolve(state, name)
	if err != nil {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
			httpjson.ErrCodeInvalidRequest,
			"invalid role: "+name,
			err.Error())
		return registry.Participant{}, false
	}
	return p, true
}

func ReadInstance(w http.ResponseWriter, instance, name string) (*registry.State, registry.Participant, bool) {
	state, err := registry.Read(instance)
	if err != nil {
		if errors.Is(err, registry.ErrNotFound) {
			httpjson.WriteErrorWithCode(w, http.StatusNotFound,
				httpjson.ErrCodeNotFound,
				"instance "+instance+" not registered")
			return nil, registry.Participant{}, false
		}
		httpjson.WriteError(w, http.StatusInternalServerError, "read state", err)
		return nil, registry.Participant{}, false
	}
	p, ok := Require(w, state, name)
	return state, p, ok
}

func LedgerAccess(w http.ResponseWriter, instance string, p registry.Participant) (string, ledger.TokenSource, bool) {
	port := p.Ports[registry.PortLedger]
	if port == 0 {
		httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable,
			"PARTICIPANT_PORT_NOT_RECORDED",
			"instance "+instance+" was started before participant ports were recorded",
			"restart the instance with `"+invocation.Name()+" localnet down "+instance+
				"` followed by `"+invocation.Name()+" localnet up "+instance+
				"` — the new up flow captures all Canton API ports")
		return "", nil, false
	}
	if p.Auth.JWT == "" {
		httpjson.WriteError(w, http.StatusInternalServerError,
			"no JWT recorded for role "+p.Name,
			errors.New("missing credential for role "+strconv.Quote(p.Name)))
		return "", nil, false
	}
	return "localhost:" + strconv.Itoa(port), ledger.StaticToken(p.Auth.JWT), true
}

func Query(w http.ResponseWriter, r *http.Request) (string, bool) {
	q := r.URL.Query()
	return Pick(w, q.Get("participant"), q.Get("role"))
}

func Pick(w http.ResponseWriter, participant, role string) (string, bool) {
	if participant != "" && role != "" && participant != role {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
			httpjson.ErrCodeInvalidRequest,
			"participant and role disagree",
			fmt.Sprintf("participant %q conflicts with role %q; send one of them", participant, role))
		return "", false
	}
	if participant != "" {
		return participant, true
	}
	return role, true
}

func ReadQuery(w http.ResponseWriter, r *http.Request, instance string) (*registry.State, registry.Participant, bool) {
	name, ok := Query(w, r)
	if !ok {
		return nil, registry.Participant{}, false
	}
	return ReadInstance(w, instance, name)
}
