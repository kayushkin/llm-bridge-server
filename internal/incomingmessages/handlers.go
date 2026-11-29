package incomingmessages

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
)

// maximumBodyBytes bounds one message's body. A chat message carries its
// files as links, so a body is a few kilobytes.
const maximumBodyBytes = 1 << 20

// DeliveryRefusal is why a caller may not deliver a kind.
type DeliveryRefusal struct {
	Status  int
	Code    string
	Message string
}

// Handlers answers the routes. AuthorizeDelivery decides whether the request's
// caller may deliver messages of the kind, and names the principal it acts
// as ("" for the service token); the server builds it from the caller in the
// request context and its grants.
type Handlers struct {
	Feed              *Feed
	AuthorizeDelivery func(r *http.Request, kind string) (deliveredBy string, refusal *DeliveryRefusal)
}

// Deliver is POST /incoming-messages/{kind}: the body is one message, as JSON.
// It answers 200 with the message's position, and repeat true when the sender
// delivered it before.
func (handlers *Handlers) Deliver(w http.ResponseWriter, r *http.Request) {
	kind := r.PathValue("kind")
	if _, known := FindKind(kind); !known {
		httpjson.WriteJSONError(w, http.StatusNotFound, "unknown_kind", "this server takes no incoming message of kind "+strconv.Quote(kind))
		return
	}
	deliveredBy, refusal := handlers.AuthorizeDelivery(r, kind)
	if refusal != nil {
		httpjson.WriteJSONError(w, refusal.Status, refusal.Code, refusal.Message)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maximumBodyBytes))
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_body", "reading the body: "+err.Error())
		return
	}
	acceptance, err := handlers.Feed.Accept(r.Context(), kind, body, deliveredBy)
	switch {
	case errors.Is(err, ErrInvalidBody):
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_message", err.Error())
		return
	case err != nil:
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "store_failed", err.Error())
		return
	}
	httpjson.WriteJSON(w, acceptance)
}

// listedMessage is one message as GET answers it, its body as the sender sent
// it.
type listedMessage struct {
	Message
	Body json.RawMessage `json:"body"`
}

// List is GET /incoming-messages/{kind}?after=&limit=: the messages after a
// position, oldest first, at most limit (100 when it is not given, 1000 at
// most).
func (handlers *Handlers) List(w http.ResponseWriter, r *http.Request) {
	kind := r.PathValue("kind")
	if _, known := FindKind(kind); !known {
		httpjson.WriteJSONError(w, http.StatusNotFound, "unknown_kind", "this server takes no incoming message of kind "+strconv.Quote(kind))
		return
	}
	after, limit := int64(0), 100
	if value := r.URL.Query().Get("after"); value != "" {
		parsed, err := strconv.ParseInt(value, 10, 64)
		if err != nil || parsed < 0 {
			httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_after", "after is a position, a whole number of 0 or more")
			return
		}
		after = parsed
	}
	if value := r.URL.Query().Get("limit"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 1 || parsed > 1000 {
			httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_limit", "limit is a whole number from 1 to 1000")
			return
		}
		limit = parsed
	}
	messages, err := handlers.Feed.ReadAfter(r.Context(), kind, after, limit)
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "store_failed", err.Error())
		return
	}
	listed := make([]listedMessage, 0, len(messages))
	for _, message := range messages {
		listed = append(listed, listedMessage{Message: message, Body: message.Body})
	}
	httpjson.WriteJSON(w, listed)
}
