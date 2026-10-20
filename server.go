package shortnamestore

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
)

// RegisterHandlers wires all routes onto the mux, rooted at /; dash is what
// puts them under a prefix.
func RegisterHandlers(mux *http.ServeMux, s *Store) {
	h := &handler{s: s}
	mux.HandleFunc("GET /health", h.health)
	mux.HandleFunc("GET /namespaces", h.listNamespaces)
	mux.HandleFunc("GET /namespaces/{name}", h.getNamespace)
	mux.HandleFunc("PUT /namespaces/{name}", h.putNamespace)
	// net/http prefers the literal segment, so "resolve" is never read as an id.
	mux.HandleFunc("GET /short-names", h.listShortNames)
	mux.HandleFunc("GET /short-names/resolve", h.resolve)
	mux.HandleFunc("GET /short-names/{id}", h.getShortName)
	mux.HandleFunc("POST /short-names", h.createShortName)
}

type handler struct{ s *Store }

func (h *handler) health(w http.ResponseWriter, r *http.Request) {
	counts, err := h.s.Counts()
	if respondStoreError(w, err) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "counts": counts})
}

func (h *handler) listNamespaces(w http.ResponseWriter, r *http.Request) {
	namespaces, err := h.s.ListNamespaces()
	if respondStoreError(w, err) {
		return
	}
	writeJSON(w, http.StatusOK, namespaces)
}

func (h *handler) getNamespace(w http.ResponseWriter, r *http.Request) {
	namespace, err := h.s.GetNamespace(r.PathValue("name"))
	if respondStoreError(w, err) {
		return
	}
	writeJSON(w, http.StatusOK, namespace)
}

func (h *handler) putNamespace(w http.ResponseWriter, r *http.Request) {
	var request PutNamespaceRequest
	if !decode(w, r, &request) {
		return
	}
	namespace, created, err := h.s.PutNamespace(r.PathValue("name"), request)
	if respondStoreError(w, err) {
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, namespace)
}

func (h *handler) listShortNames(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	limit, ok := intParameter(w, r, "limit")
	if !ok {
		return
	}
	offset, ok := intParameter(w, r, "offset")
	if !ok {
		return
	}
	includeSuperseded, ok := boolParameter(w, r, "include_superseded")
	if !ok {
		return
	}
	names, err := h.s.ListShortNames(ShortNameFilter{
		Namespace:         query.Get("namespace"),
		EntityType:        query.Get("entity_type"),
		EntityID:          query.Get("entity_id"),
		IncludeSuperseded: includeSuperseded,
		Limit:             limit,
		Offset:            offset,
	})
	if respondStoreError(w, err) {
		return
	}
	writeJSON(w, http.StatusOK, names)
}

func (h *handler) resolve(w http.ResponseWriter, r *http.Request) {
	resolution, err := h.s.Resolve(r.URL.Query().Get("namespace"), r.URL.Query().Get("path"))
	if respondStoreError(w, err) {
		return
	}
	writeJSON(w, http.StatusOK, resolution)
}

func (h *handler) getShortName(w http.ResponseWriter, r *http.Request) {
	name, err := h.s.GetShortName(r.PathValue("id"))
	if respondStoreError(w, err) {
		return
	}
	writeJSON(w, http.StatusOK, name)
}

func (h *handler) createShortName(w http.ResponseWriter, r *http.Request) {
	var request CreateShortNameRequest
	if !decode(w, r, &request) {
		return
	}
	name, created, err := h.s.CreateShortName(request)
	if respondStoreError(w, err) {
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, name)
}

func decode(w http.ResponseWriter, r *http.Request, target any) bool {
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		writeErr(w, http.StatusBadRequest, "bad json: "+err.Error())
		return false
	}
	return true
}

func intParameter(w http.ResponseWriter, r *http.Request, name string) (int, bool) {
	raw := strings.TrimSpace(r.URL.Query().Get(name))
	if raw == "" {
		return 0, true
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 0 {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("%s must be a whole number, got %q", name, raw))
		return 0, false
	}
	return value, true
}

func boolParameter(w http.ResponseWriter, r *http.Request, name string) (bool, bool) {
	raw := strings.TrimSpace(r.URL.Query().Get(name))
	if raw == "" {
		return false, true
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("%s must be true or false, got %q", name, raw))
		return false, false
	}
	return value, true
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		log.Printf("short-name-store: encode response: %v", err)
	}
}

func writeErr(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func respondStoreError(w http.ResponseWriter, err error) bool {
	if err == nil {
		return false
	}
	switch {
	case errors.Is(err, ErrNotFound):
		writeErr(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrInvalid):
		writeErr(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, ErrConflict):
		writeErr(w, http.StatusConflict, err.Error())
	default:
		log.Printf("short-name-store: %v", err)
		writeErr(w, http.StatusInternalServerError, err.Error())
	}
	return true
}
