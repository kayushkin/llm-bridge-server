package repos

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
)

// HomeMachineCheck says why machineID cannot be a repository's home, or
// answers nil when it can. The server passes harness-store's answer: the
// machine must exist and be one sessions can start on.
type HomeMachineCheck func(machineID string) error

// ErrNotAHomeMachine wraps the reason a HomeMachineCheck refuses a machine.
var ErrNotAHomeMachine = errors.New("not a machine sessions can start on")

// RegisterHomeMachineHandlers wires PUT /repos/{id}/home-machine onto mux. It
// is separate from RegisterHandlers because only the server knows which
// machines exist.
func RegisterHomeMachineHandlers(mux *http.ServeMux, s *Store, check HomeMachineCheck) {
	h := &homeMachineHandler{s: s, check: check}
	mux.HandleFunc("PUT /repos/{id}/home-machine", h.setHomeMachine)
}

type homeMachineHandler struct {
	s     *Store
	check HomeMachineCheck
}

// homeMachineRequest is the body of PUT /repos/{id}/home-machine. MachineID
// is required, so a body that forgot it cannot clear a home by accident; send
// "" to make this server's own machine the home again.
type homeMachineRequest struct {
	MachineID *string `json:"machine_id"`
}

func (h *homeMachineHandler) setHomeMachine(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var body homeMachineRequest
	if err := decoder.Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	if body.MachineID == nil {
		writeErr(w, http.StatusBadRequest, `machine_id is required: a harness-store machine id, or "" for this server's own machine`)
		return
	}
	if *body.MachineID != "" {
		if err := h.check(*body.MachineID); err != nil {
			if errors.Is(err, ErrNotAHomeMachine) {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
			writeErr(w, http.StatusBadGateway, fmt.Sprintf("could not check machine %s: %v", *body.MachineID, err))
			return
		}
	}
	repo, err := h.s.SetHomeMachine(id, *body.MachineID)
	if err != nil {
		respondLookup(w, err)
		return
	}
	writeJSON(w, http.StatusOK, repo)
}
