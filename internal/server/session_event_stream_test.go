package server

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// streamedFrame is one server-sent event as it came over the wire.
type streamedFrame struct {
	id, event, data string
}

// openStream connects to an event stream and returns its frames as they come.
func openStream(t *testing.T, url, lastEventID string) <-chan streamedFrame {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if lastEventID != "" {
		request.Header.Set("Last-Event-ID", lastEventID)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { response.Body.Close() })
	if response.StatusCode != http.StatusOK {
		t.Fatalf("GET %s = %d", url, response.StatusCode)
	}
	frames := make(chan streamedFrame)
	go func() {
		defer close(frames)
		lines := bufio.NewScanner(response.Body)
		lines.Buffer(nil, 1<<22)
		var frame streamedFrame
		for lines.Scan() {
			name, value, _ := strings.Cut(lines.Text(), ": ")
			switch name {
			case "id":
				frame.id = value
			case "event":
				frame.event = value
			case "data":
				frame.data = value
			case "":
				if frame.data == "" {
					continue
				}
				select {
				case frames <- frame:
				case <-ctx.Done():
					return
				}
				frame = streamedFrame{}
			}
		}
	}()
	return frames
}

// framesThrough reads frames up to and including the one with an id.
func framesThrough(t *testing.T, frames <-chan streamedFrame, id int64) []streamedFrame {
	t.Helper()
	var read []streamedFrame
	for {
		select {
		case frame, open := <-frames:
			if !open {
				t.Fatalf("the stream ended before event %d: %+v", id, read)
			}
			read = append(read, frame)
			if frame.id == fmt.Sprint(id) {
				return read
			}
		case <-time.After(30 * time.Second):
			t.Fatalf("no event %d within 30s: %+v", id, read)
		}
	}
}

func eventTypes(frames []streamedFrame) []string {
	types := make([]string, len(frames))
	for i, frame := range frames {
		types[i] = frame.event
	}
	return types
}

func serverWithOneSession(t *testing.T, sessionID string) (*Server, *store.Store, *httptest.Server) {
	t.Helper()
	srv, st, instanceID := testServerWithInstance(t, msg.HarnessClaudeCode)
	if err := st.CreateSession(&store.Session{SessionID: sessionID, Harness: msg.HarnessClaudeCode, InstanceID: instanceID, State: "idle"}); err != nil {
		t.Fatal(err)
	}
	listener := httptest.NewServer(asInternalService(srv))
	t.Cleanup(listener.Close)
	return srv, st, listener
}

func TestAChatStreamOfPreviewsReplaysOnlyWhatAChatDraws(t *testing.T) {
	const sessionID = "br_streamed"
	srv, st, listener := serverWithOneSession(t, sessionID)
	long := strings.Repeat("x", 5000)
	storeEvent := func(event string) int64 {
		return storeTestEvent(t, st, sessionID, []byte(event))
	}
	storeEvent(`{"type":"user_message","turn_id":"t","result":{"text":"go"}}`)
	storeEvent(`{"type":"session_status","status":{"state":"running"}}`)
	storeEvent(`{"type":"session_info","info":{"model":"first"}}`)
	storeEvent(`{"type":"system","system":{"subtype":"thinking_tokens"}}`)
	storeEvent(`{"type":"tool_result","turn_id":"t","tool_result":{"tool_id":"a","name":"Bash","output":"` + long + `"},"raw":{"again":"` + long + `"}}`)
	newestStatus := storeEvent(`{"type":"session_status","status":{"state":"idle"}}`)
	newest := storeEvent(`{"type":"session_info","info":{"model":"second"}}`)

	url := listener.URL + "/sessions/" + sessionID + "/events"
	whole := framesThrough(t, openStream(t, url, ""), newest)
	if want := []string{"session_status", "session_info", "system", "tool_result", "session_status", "session_info"}; !slices.Equal(eventTypes(whole), want) {
		t.Fatalf("a stream that asks for nothing special gets every event: %v, want %v", eventTypes(whole), want)
	}
	if !strings.Contains(whole[3].data, `"again"`) {
		t.Fatalf("and gets it as stored: %.300s", whole[3].data)
	}

	previews := openStream(t, url+"?payload=preview", "")
	replayed := framesThrough(t, previews, newest)
	if want := []string{"tool_result", "session_status", "session_info"}; !slices.Equal(eventTypes(replayed), want) {
		t.Fatalf("replayed %v, want %v", eventTypes(replayed), want)
	}
	if replayed[1].id != fmt.Sprint(newestStatus) || !strings.Contains(replayed[2].data, "second") {
		t.Fatalf("the newest status and info are the ones sent: %+v", replayed[1:])
	}
	if strings.Contains(replayed[0].data, `"again"`) || !strings.Contains(replayed[0].data, `"output_bytes":5000`) {
		t.Fatalf("the tool result is a preview: %.300s", replayed[0].data)
	}

	// Live events are previews too, and none that the replay sent comes twice.
	if _, err := srv.harness.BroadcastEvent(&msg.Event{Type: msg.EventSystem, Harness: msg.HarnessClaudeCode, BridgeSessionID: sessionID, System: &msg.SystemEvent{Subtype: "thinking_tokens"}}); err != nil {
		t.Fatal(err)
	}
	live, err := srv.harness.BroadcastEvent(&msg.Event{Type: msg.EventToolCall, Harness: msg.HarnessClaudeCode, BridgeSessionID: sessionID,
		ToolCall: &msg.ToolCallEvent{ToolID: "b", Name: "Bash", Input: json.RawMessage(`{"command":"` + long + `"}`)}, Raw: json.RawMessage(`{"again":true}`)})
	if err != nil {
		t.Fatal(err)
	}
	arrived := framesThrough(t, previews, live)
	call := arrived[len(arrived)-1]
	if strings.Contains(call.data, `"again"`) || !strings.Contains(call.data, `"input_truncated":true`) {
		t.Fatalf("a live tool call is a preview: %.300s", call.data)
	}
	if slices.Contains(eventTypes(arrived), "system") {
		t.Fatalf("a live token count reached a stream of previews: %v", eventTypes(arrived))
	}

	resumed := framesThrough(t, openStream(t, url+"?payload=preview", fmt.Sprint(newestStatus)), live)
	if resumed[0].id != fmt.Sprint(newest) {
		t.Fatalf("a reader resumes after its cursor: %+v", resumed[0])
	}
}

func TestAChatStreamRefusesAPayloadItDoesNotKnow(t *testing.T) {
	_, _, listener := serverWithOneSession(t, "br_streamed")
	response, err := http.Get(listener.URL + "/sessions/br_streamed/events?payload=tiny")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", response.StatusCode)
	}
}

// The session list draws nothing from Info, which is most of a session's row.
func TestTheListStreamLeavesOutSessionInfo(t *testing.T) {
	const sessionID = "br_listed"
	_, st, listener := serverWithOneSession(t, sessionID)
	frames := openStream(t, listener.URL+"/session-events", "")
	if hello := <-frames; hello.event != "hello" {
		t.Fatalf("first frame %+v", hello)
	}
	if err := st.SetSessionInfo(sessionID, &msg.SessionInfo{Model: "some-model", AppendSystemPrompt: "a long prompt"}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateSessionDisplayName(sessionID, "a new name"); err != nil {
		t.Fatal(err)
	}
	for frame := range frames {
		if frame.event != "upsert" {
			continue
		}
		if strings.Contains(frame.data, "a long prompt") {
			t.Fatalf("the frame carries the session's info: %.300s", frame.data)
		}
		if strings.Contains(frame.data, `"a new name"`) {
			break
		}
	}
	held, err := st.GetSession(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if held.Info == nil || held.Info.Model != "some-model" {
		t.Fatalf("the stored session keeps its info: %+v", held.Info)
	}
}
