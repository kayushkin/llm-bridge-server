package sessionsubscriptions

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"

	"github.com/kayushkin/llm-bridge-server/internal/access/requestcaller"
	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
)

// The server mounts these on POST /sessions/{id}/subscriptions, GET
// /sessions/{id}/subscriptions and POST
// /sessions/{id}/subscriptions/{subscription_id}/end; its route rules let in
// the session's owner and the session's own agent, by its posting token.

// HandleCreate makes a subscription for the session.
func (service *Service) HandleCreate(w http.ResponseWriter, r *http.Request) {
	session, err := service.dependencies.ReadSession(r.PathValue("id"))
	if err != nil {
		httpjson.WriteSessionReadError(w, r.PathValue("id"), err)
		return
	}
	var request Request
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_subscription", "body is not a subscription: "+err.Error())
		return
	}
	subscription, err := service.Create(r.Context(), session, request, requestedBy(r))
	if writeError(w, err) {
		return
	}
	log.Printf("[session-subscriptions] %s: session %s waits for %s (%d conditions), at most %d, until %s: %s",
		subscription.ID, subscription.SessionID, subscription.MessageKind, len(subscription.Conditions), subscription.MaximumDeliveries, subscription.ExpiresAt.Format("2006-01-02 15:04 MST"), subscription.Note)
	httpjson.WriteJSON(w, subscription)
}

// HandleList answers the session's subscriptions, open and ended, newest
// first.
func (service *Service) HandleList(w http.ResponseWriter, r *http.Request) {
	subscriptions, err := service.List(r.Context(), r.PathValue("id"))
	if writeError(w, err) {
		return
	}
	httpjson.WriteJSON(w, subscriptions)
}

// HandleEnd ends one of the session's subscriptions.
func (service *Service) HandleEnd(w http.ResponseWriter, r *http.Request) {
	subscription, err := service.End(r.Context(), r.PathValue("id"), r.PathValue("subscription_id"), requestedBy(r))
	if writeError(w, err) {
		return
	}
	log.Printf("[session-subscriptions] %s of session %s ended by %s", subscription.ID, subscription.SessionID, requestedBy(r))
	httpjson.WriteJSON(w, subscription)
}

// requestedBy names who made the request, as a subscription records it: the
// session's own agent as session:<id>, else the principal.
func requestedBy(r *http.Request) string {
	caller, _ := requestcaller.FromRequest(r)
	switch {
	case caller.PostingAgentOfSessionID != "":
		return "session:" + caller.PostingAgentOfSessionID
	case caller.PrincipalID != "":
		return caller.PrincipalID
	}
	return "service"
}

// writeError answers err, when there is one, and reports whether it did.
func writeError(w http.ResponseWriter, err error) bool {
	var refused refusal
	switch {
	case err == nil:
		return false
	case errors.As(err, &refused):
		httpjson.WriteJSONError(w, refused.status, refused.code, refused.message)
	case errors.Is(err, ErrNotFound):
		httpjson.WriteJSONError(w, http.StatusNotFound, "subscription_not_found", "this session holds no such subscription")
	default:
		log.Printf("[session-subscriptions] ERROR %v", err)
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "store_failed", err.Error())
	}
	return true
}
