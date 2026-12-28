package sessions

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"

	"github.com/kayushkin/llm-bridge-server/internal/harness"
	sessionlogserver "github.com/kayushkin/llm-bridge-server/internal/sessionlog/server"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// sessionEventStream writes one session's events to one reader.
type sessionEventStream struct {
	response  http.ResponseWriter
	flusher   http.Flusher
	sessionID string
	// previews sends each event as sessionlogserver.PreviewEvent makes it, and leaves
	// out of the replay what a later event of the same kind replaces.
	previews bool
	// replayed is the events the replay sent that may still arrive live as well.
	replayed map[int64]bool
}

// streamsPreviews reads the stream's `payload` parameter, which means what it means on
// a messages page: absent or full sends every event as it was stored.
func streamsPreviews(r *http.Request) (bool, error) {
	switch payload := r.URL.Query().Get("payload"); payload {
	case "", "full":
		return false, nil
	case "preview":
		return true, nil
	default:
		return false, fmt.Errorf("payload must be full or preview, got %q", payload)
	}
}

// storedEventsToReplay is what a new connection is sent before live events: the events
// after the reader's cursor, or the current turn for a reader without one.
func (s *Service) storedEventsToReplay(sessionID string, lastRowID int) ([]store.EventWithID, error) {
	events := s.Harness.SessionEvents()
	// A cursor numbered by the store the session log replaced names no
	// event here, so the stream starts as a new connection does.
	if lastRowID > 0 && !events.StreamCursorFromEarlierNumbering(int64(lastRowID)) {
		return events.ListEventsSinceID(sessionID, lastRowID)
	}
	return events.ListCurrentTurnEventsWithIDs(sessionID)
}

// replay sends stored events, oldest first.
func (stream *sessionEventStream) replay(events []store.EventWithID) {
	types := make([]msg.EventType, len(events))
	newestOf := map[msg.EventType]int{}
	for i, event := range events {
		var typed struct {
			Type msg.EventType `json:"type"`
		}
		if err := json.Unmarshal(event.Data, &typed); err != nil {
			log.Printf("[session-events] %s: stored event %d does not parse: %v", stream.sessionID, event.RowID, err)
			continue
		}
		types[i] = typed.Type
		newestOf[typed.Type] = i
	}
	for i, event := range events {
		if types[i] == "" {
			continue
		}
		stream.replayed[int64(event.RowID)] = true
		if stream.previews && holdsWholeState(types[i]) && newestOf[types[i]] != i {
			continue
		}
		stream.send(int64(event.RowID), types[i], event.Data)
	}
	stream.flusher.Flush()
}

// holdsWholeState says each event of a type replaces the one before it, so a reader
// catching up needs only the newest. On 2026-12-28 a replayed turn held up to several
// hundred of them, a session_info alone being some 50 KB.
func holdsWholeState(eventType msg.EventType) bool {
	return eventType == msg.EventSessionStatus || eventType == msg.EventSessionInfo
}

// sendLive sends an event as it happens, unless the replay already did.
func (stream *sessionEventStream) sendLive(stored harness.StoredEvent) {
	if stream.replayed[stored.RowID] {
		delete(stream.replayed, stored.RowID)
		return
	}
	data, err := json.Marshal(stored.Event)
	if err != nil {
		log.Printf("[session-events] %s: write event %d: %v", stream.sessionID, stored.RowID, err)
		return
	}
	stream.send(stored.RowID, stored.Type, data)
	stream.flusher.Flush()
}

func (stream *sessionEventStream) send(rowID int64, eventType msg.EventType, data json.RawMessage) {
	if stream.previews {
		preview, err := sessionlogserver.PreviewEvent(data)
		if errors.Is(err, sessionlogserver.ErrNothingToPreview) {
			return
		}
		if err != nil {
			// The event is real whatever its shape, so the reader gets it whole.
			log.Printf("[session-events] %s: preview event %d: %v", stream.sessionID, rowID, err)
		} else {
			data = preview
		}
	}
	fmt.Fprintf(stream.response, "id: %d\nevent: %s\ndata: %s\n\n", rowID, eventType, data)
}
