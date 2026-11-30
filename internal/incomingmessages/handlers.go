package incomingmessages

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
)

// Handlers answers the route that reads what was kept.
type Handlers struct {
	Feed *Feed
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
