package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/bitdynamics-ab/canton-devkit/internal/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
)

func requireParticipant(w http.ResponseWriter, state *registry.State, name string) (registry.Participant, bool) {
	p, err := participants.Resolve(state, name)
	if err != nil {
		writeErrorWithCode(w, http.StatusBadRequest,
			ErrCodeInvalidRequest,
			"invalid role: "+name,
			err.Error())
		return registry.Participant{}, false
	}
	return p, true
}

func readInstanceParticipant(w http.ResponseWriter, instance, name string) (*registry.State, registry.Participant, bool) {
	state, err := registry.Read(instance)
	if err != nil {
		if errors.Is(err, registry.ErrNotFound) {
			writeErrorWithCode(w, http.StatusNotFound,
				ErrCodeNotFound,
				"instance "+instance+" not registered")
			return nil, registry.Participant{}, false
		}
		writeError(w, http.StatusInternalServerError, "read state", err)
		return nil, registry.Participant{}, false
	}
	p, ok := requireParticipant(w, state, name)
	return state, p, ok
}

func ledgerAccess(w http.ResponseWriter, instance string, p registry.Participant) (string, ledger.TokenSource, bool) {
	port := p.Ports[registry.PortLedger]
	if port == 0 {
		writeErrorWithCode(w, http.StatusServiceUnavailable,
			"PARTICIPANT_PORT_NOT_RECORDED",
			"instance "+instance+" was started before participant ports were recorded",
			"restart the instance with `dpm localnet down "+instance+
				"` followed by `dpm localnet up "+instance+
				"` — the new up flow captures all Canton API ports")
		return "", nil, false
	}
	if p.Auth.JWT == "" {
		writeError(w, http.StatusInternalServerError,
			"no JWT recorded for role "+p.Name,
			errors.New("missing credential for role "+strconv.Quote(p.Name)))
		return "", nil, false
	}
	return "localhost:" + strconv.Itoa(port), ledger.StaticToken(p.Auth.JWT), true
}

func participantQuery(w http.ResponseWriter, r *http.Request) (string, bool) {
	q := r.URL.Query()
	return pickParticipant(w, q.Get("participant"), q.Get("role"))
}

func pickParticipant(w http.ResponseWriter, participant, role string) (string, bool) {
	if participant != "" && role != "" && participant != role {
		writeErrorWithCode(w, http.StatusBadRequest,
			ErrCodeInvalidRequest,
			"participant and role disagree",
			fmt.Sprintf("participant %q conflicts with role %q; send one of them", participant, role))
		return "", false
	}
	if participant != "" {
		return participant, true
	}
	return role, true
}

func readQueryParticipant(w http.ResponseWriter, r *http.Request, instance string) (*registry.State, registry.Participant, bool) {
	name, ok := participantQuery(w, r)
	if !ok {
		return nil, registry.Participant{}, false
	}
	return readInstanceParticipant(w, instance, name)
}
