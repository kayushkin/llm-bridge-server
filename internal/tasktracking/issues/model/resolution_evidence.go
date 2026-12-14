package model

import (
	"encoding/json"
	"errors"
)

const EventResolutionEvidence EventKind = "resolution_evidence"

type ResolutionEvidence struct {
	MoveEventID   string `json:"move_event_id"`
	SourceEventID string `json:"source_event_id"`
}

// ResolutionMove checks both ends of the link against this card's own history.
func ResolutionMove(events []CardEvent, evidence CardEvent) (CardEvent, CardEvent, error) {
	var link ResolutionEvidence
	if err := json.Unmarshal(evidence.Detail, &link); err != nil {
		return CardEvent{}, CardEvent{}, err
	}
	var move, source CardEvent
	for _, event := range events {
		switch event.ID {
		case link.MoveEventID:
			move = event
		case link.SourceEventID:
			source = event
		}
	}
	if move.BoardID == "" || move.BoardID != evidence.BoardID || move.Kind != EventCardMoved ||
		move.LifecycleState != TicketLifecycleResolved || move.ToColumnID == "" {
		return CardEvent{}, CardEvent{}, errors.New("move_event_id must identify a move to Resolved on this board")
	}
	if source.Kind != EventEmailReceived && source.Kind != EventEmailSent ||
		!source.OccurredAt.Equal(evidence.OccurredAt) || source.OccurredAt.After(move.OccurredAt) {
		return CardEvent{}, CardEvent{}, errors.New("source_event_id must identify the closing email at occurred_at, no later than the move")
	}
	for _, event := range events {
		if event.SupersedesEventID == source.ID {
			return CardEvent{}, CardEvent{}, errors.New("source_event_id names a corrected email; use its replacement")
		}
	}
	return source, move, nil
}

// ResolutionSources indexes the move by the event that actually finished the work.
// The original move and the import remain on the timeline at their recorded times.
func ResolutionSources(events []CardEvent) map[string]CardEvent {
	var sources map[string]CardEvent
	for _, event := range events {
		if event.Kind != EventResolutionEvidence {
			continue
		}
		source, move, err := ResolutionMove(events, event)
		if err != nil {
			// A point-in-time read can exclude a move that was recorded later.
			continue
		}
		if sources == nil {
			sources = make(map[string]CardEvent)
		}
		sources[source.ID] = move
	}
	return sources
}
