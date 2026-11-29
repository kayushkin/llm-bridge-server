package api

import (
	"net/http"

	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/eventtriggers"
)

// eventTriggerMessageKind is one kind of incoming message a job's
// event_trigger may name, with the fields its conditions and its prompt
// template may use. An editor reads this rather than keeping its own copy of
// the field list.
type eventTriggerMessageKind struct {
	MessageKind      string                `json:"message_kind"`
	Description      string                `json:"description"`
	IdempotencyField string                `json:"idempotency_field"`
	Fields           []eventtriggers.Field `json:"fields"`
}

func (s *Server) handleEventTriggerMessageKinds(w http.ResponseWriter, r *http.Request) {
	kinds := make([]eventTriggerMessageKind, 0, len(eventtriggers.MessageKinds))
	for _, kind := range eventtriggers.MessageKinds {
		kinds = append(kinds, eventTriggerMessageKind{
			MessageKind:      kind.Name,
			Description:      kind.Description,
			IdempotencyField: kind.IdempotencyField,
			Fields:           kind.Fields(),
		})
	}
	writeJSON(w, kinds)
}
