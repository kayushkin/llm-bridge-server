package models

import (
	"encoding/json"
	"fmt"
	"net/http"
)

// Handlers answers the registry's HTTP routes, the ones the standalone `ms
// serve` answered on its own port: the bridge mounts each one under
// /models/ with the same path behind the prefix.
//
//	GET  /api/models               all models with health, by priority then id
//	POST /api/models/toggle        {"model": "<id>", "enabled": bool}
//	POST /api/models/cost          {"model": "<id>", "input_cost": n, "output_cost": n}, per million tokens
//	POST /api/models/priority      {"model": "<id>", "priority": n}
//	POST /api/models/short-name    {"model": "<id>", "short_name": "opus-4.6"}
//	POST /api/sync                 {"providers": [...]} reads each provider's live list, as `ms sync`
//	GET  /api/roles                {"roles":{"best":…}, "models":{"best":[…]}, "canonical":[…]}
//	POST /api/roles                {"role":…,"model":…} makes that the first model and keeps
//	                               the fallbacks; {"role":…,"models":[…]} replaces the whole list
//	GET  /api/roles/{role}         the role's first model, resolved
//	GET  /api/roles/{role}/models  every model in the role's list, in the order to try them
//	GET  /api/health               liveness
//	GET  /api/credentials          410: credentials moved to auth-store
//	POST /api/credentials/toggle   410: credentials moved to auth-store
//	POST /api/models/test          410: live model testing was removed
//
// The three 410 routes answer as the standalone server did, because a caller
// still names them (kayushkin.com's model page relays all three) and should
// read why they are gone rather than a 404 that looks like a wrong address.
type Handlers struct {
	store *Store
	// providerKeys finds each provider's key for a sync: its environment
	// variable, then the aiauth profiles. Read at each sync, so a key added
	// since is used.
	providerKeys func() *AuthProfileStore
}

// NewHandlers returns the route handlers over store.
func NewHandlers(store *Store) *Handlers {
	return &Handlers{store: store, providerKeys: DefaultAuthProfileStore}
}

// decodeStrictBody reads a JSON body into target, refusing a field target
// does not have, and answers 400 itself when it cannot.
func decodeStrictBody(w http.ResponseWriter, r *http.Request, target any) bool {
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		httpError(w, "invalid body: "+err.Error(), http.StatusBadRequest)
		return false
	}
	return true
}

// modelCostChange is the body of POST /api/models/cost.
type modelCostChange struct {
	Model      string   `json:"model"`
	InputCost  *float64 `json:"input_cost"`
	OutputCost *float64 `json:"output_cost"`
}

// SetModelCost answers POST /api/models/cost: a model's list price in USD per
// million input and output tokens, as `ms cost` sets it.
func (h *Handlers) SetModelCost(w http.ResponseWriter, r *http.Request) {
	var change modelCostChange
	if !decodeStrictBody(w, r, &change) {
		return
	}
	if change.Model == "" || change.InputCost == nil || change.OutputCost == nil || *change.InputCost < 0 || *change.OutputCost < 0 {
		httpError(w, "model, input_cost and output_cost are required, and neither cost may be below 0", http.StatusBadRequest)
		return
	}
	if err := h.store.SetCost(change.Model, *change.InputCost, *change.OutputCost); err != nil {
		httpError(w, err.Error(), http.StatusBadRequest)
		return
	}
	jsonResponse(w, change)
}

// modelPriorityChange is the body of POST /api/models/priority.
type modelPriorityChange struct {
	Model    string `json:"model"`
	Priority *int   `json:"priority"`
}

// SetModelPriority answers POST /api/models/priority: where a model sits in
// failover, lower first, as `ms priority` sets it.
func (h *Handlers) SetModelPriority(w http.ResponseWriter, r *http.Request) {
	var change modelPriorityChange
	if !decodeStrictBody(w, r, &change) {
		return
	}
	if change.Model == "" || change.Priority == nil {
		httpError(w, "model and priority are required", http.StatusBadRequest)
		return
	}
	if err := h.store.SetPriority(change.Model, *change.Priority); err != nil {
		httpError(w, err.Error(), http.StatusBadRequest)
		return
	}
	jsonResponse(w, change)
}

// modelShortNameChange is the body of POST /api/models/short-name. An empty
// short name takes the model's away, so an absent one must be told apart.
type modelShortNameChange struct {
	Model     string  `json:"model"`
	ShortName *string `json:"short_name"`
}

// SetModelShortName answers POST /api/models/short-name: the short label a page
// shows for the model, as `ms shortname` sets it.
func (h *Handlers) SetModelShortName(w http.ResponseWriter, r *http.Request) {
	var change modelShortNameChange
	if !decodeStrictBody(w, r, &change) {
		return
	}
	if change.Model == "" || change.ShortName == nil {
		httpError(w, "model and short_name are required", http.StatusBadRequest)
		return
	}
	if err := h.store.SetShortName(change.Model, *change.ShortName); err != nil {
		httpError(w, err.Error(), http.StatusBadRequest)
		return
	}
	jsonResponse(w, change)
}

// providerSyncRequest is the body of POST /api/sync.
type providerSyncRequest struct {
	Providers []string `json:"providers"`
}

// providerSyncAnswer is the answer of POST /api/sync.
type providerSyncAnswer struct {
	Results []ProviderSync `json:"results"`
}

// SyncProviderModels answers POST /api/sync: each named provider's live model
// list upserted as `ms sync` does it, keeping what a person set, with one
// result per provider. A provider that is skipped or fails is reported in its
// result and does not fail the request; an empty list syncs
// SyncableProviders.
func (h *Handlers) SyncProviderModels(w http.ResponseWriter, r *http.Request) {
	var request providerSyncRequest
	if !decodeStrictBody(w, r, &request) {
		return
	}
	providers := request.Providers
	if len(providers) == 0 {
		providers = SyncableProviders
	}
	jsonResponse(w, providerSyncAnswer{Results: h.store.SyncProviders(providers, h.providerKeys())})
}

// ListModels answers GET /api/models.
func (h *Handlers) ListModels(w http.ResponseWriter, r *http.Request) {
	statuses, err := h.store.AllModelsWithStatus()
	if err != nil {
		httpError(w, fmt.Sprintf("failed to query models: %v", err), http.StatusInternalServerError)
		return
	}
	jsonResponse(w, statuses)
}

// ToggleModel answers POST /api/models/toggle.
func (h *Handlers) ToggleModel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Model   string `json:"model"`
		Enabled bool   `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Model == "" {
		httpError(w, "model required", http.StatusBadRequest)
		return
	}
	if err := h.store.SetEnabled(req.Model, req.Enabled); err != nil {
		httpError(w, err.Error(), http.StatusBadRequest)
		return
	}
	jsonResponse(w, map[string]any{"ok": true, "model": req.Model, "enabled": req.Enabled})
}

// ListRoles answers GET /api/roles: each role's first model, each role's whole
// list, and the canonical role set, so a client never invents it.
func (h *Handlers) ListRoles(w http.ResponseWriter, r *http.Request) {
	roles, err := h.store.Roles()
	if err != nil {
		httpError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	lists, err := h.store.RoleModelLists()
	if err != nil {
		httpError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	jsonResponse(w, map[string]any{"roles": roles, "models": lists, "canonical": CanonicalRoles})
}

// SetRole answers POST /api/roles. Sending both "model" and "models" is a 400.
func (h *Handlers) SetRole(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Role   string   `json:"role"`
		Model  string   `json:"model"`
		Models []string `json:"models"`
	}
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		httpError(w, "invalid body: "+err.Error(), http.StatusBadRequest)
		return
	}
	var err error
	switch {
	case req.Model != "" && req.Models != nil:
		httpError(w, `send "model" or "models", not both`, http.StatusBadRequest)
		return
	case req.Models != nil:
		err = h.store.SetRoleModels(req.Role, req.Models)
	case req.Model != "":
		err = h.store.SetRole(req.Role, req.Model)
	default:
		httpError(w, `"model" or "models" is required`, http.StatusBadRequest)
		return
	}
	if err != nil {
		httpError(w, err.Error(), http.StatusBadRequest)
		return
	}
	list, err := h.store.RoleModelIDs(req.Role)
	if err != nil {
		httpError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	jsonResponse(w, map[string]any{"ok": true, "role": req.Role, "model": list[0], "models": list})
}

// GetRole answers GET /api/roles/{role} with the role's first model, resolved.
func (h *Handlers) GetRole(w http.ResponseWriter, r *http.Request) {
	m, err := h.store.ResolveRole(r.PathValue("role"))
	if err != nil {
		httpError(w, err.Error(), http.StatusNotFound)
		return
	}
	jsonResponse(w, m)
}

// GetRoleModels answers GET /api/roles/{role}/models with every model in the
// role's list, in the order to try them.
func (h *Handlers) GetRoleModels(w http.ResponseWriter, r *http.Request) {
	models, err := h.store.RoleModels(r.PathValue("role"))
	if err != nil {
		httpError(w, err.Error(), http.StatusNotFound)
		return
	}
	jsonResponse(w, models)
}

// Health answers GET /api/health.
func (h *Handlers) Health(w http.ResponseWriter, r *http.Request) {
	jsonResponse(w, map[string]any{"ok": true})
}

// CredentialsGone answers GET /api/credentials and POST
// /api/credentials/toggle with the standalone server's 410.
func (h *Handlers) CredentialsGone(w http.ResponseWriter, r *http.Request) {
	httpError(w, "credentials moved to auth-store on :8303; this route is gone", http.StatusGone)
}

// ModelTestGone answers POST /api/models/test with the standalone server's
// 410.
func (h *Handlers) ModelTestGone(w http.ResponseWriter, r *http.Request) {
	httpError(w, "live model testing was removed with the legacy server; this route is gone", http.StatusGone)
}

// Register mounts every route on mux under prefix, which is "" for a mux of
// the registry's own and "/models" in the bridge.
func (h *Handlers) Register(mux *http.ServeMux, prefix string) {
	mux.HandleFunc("GET "+prefix+"/api/models", h.ListModels)
	mux.HandleFunc("POST "+prefix+"/api/models/toggle", h.ToggleModel)
	mux.HandleFunc("POST "+prefix+"/api/models/cost", h.SetModelCost)
	mux.HandleFunc("POST "+prefix+"/api/models/priority", h.SetModelPriority)
	mux.HandleFunc("POST "+prefix+"/api/models/short-name", h.SetModelShortName)
	mux.HandleFunc("POST "+prefix+"/api/sync", h.SyncProviderModels)
	mux.HandleFunc("GET "+prefix+"/api/roles", h.ListRoles)
	mux.HandleFunc("POST "+prefix+"/api/roles", h.SetRole)
	mux.HandleFunc("GET "+prefix+"/api/roles/{role}", h.GetRole)
	mux.HandleFunc("GET "+prefix+"/api/roles/{role}/models", h.GetRoleModels)
	mux.HandleFunc("GET "+prefix+"/api/health", h.Health)
	mux.HandleFunc("GET "+prefix+"/api/credentials", h.CredentialsGone)
	mux.HandleFunc("POST "+prefix+"/api/credentials/toggle", h.CredentialsGone)
	mux.HandleFunc("POST "+prefix+"/api/models/test", h.ModelTestGone)
}

func httpError(w http.ResponseWriter, message string, code int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": message})
}

func jsonResponse(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}
