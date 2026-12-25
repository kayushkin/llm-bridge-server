package googlemessagesweb

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestOneWorkRequestSaysWhetherTheExtensionIsPausedAndHandsAPausedOneNoReplies(t *testing.T) {
	bridge, store, _ := newTestBridge(t)
	ctx := context.Background()
	bridge.IngestMessages(ctx, "c", "Kat", []PageMessage{text("m1", false, "Kat", "hi")})
	conversation, _, _ := store.Conversation("c")
	if err := bridge.QueueOperatorMessage(ctx, conversation.RoomID, "$reply", "m.text", "on my way"); err != nil {
		t.Fatal(err)
	}
	api := &ExtensionAPI{Bridge: bridge, Store: store, Token: "secret", activity: newExtensionActivity()}
	mux := http.NewServeMux()
	api.Register(mux)
	call := func(method, path, body string) map[string]any {
		t.Helper()
		request := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		request.Header.Set("Authorization", "Bearer secret")
		recorder := httptest.NewRecorder()
		mux.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK {
			t.Fatalf("%s %s: %d %s", method, path, recorder.Code, recorder.Body)
		}
		var answer map[string]any
		json.Unmarshal(recorder.Body.Bytes(), &answer)
		return answer
	}

	call("PUT", "/extension/pause", `{"seconds":60}`)
	paused := call("GET", "/extension/work", "")
	if paused["paused_until_ms"].(float64) == 0 || len(paused["outbox"].([]any)) != 0 {
		t.Fatalf("a paused extension was handed work: %v", paused)
	}

	call("PUT", "/extension/pause", `{"seconds":0}`)
	work := call("GET", "/extension/work", "")
	if work["paused_until_ms"].(float64) != 0 || len(work["outbox"].([]any)) != 1 {
		t.Fatalf("want the reply queued while paused: %v", work)
	}
	again := call("GET", "/extension/work", "")
	if len(again["outbox"].([]any)) != 0 {
		t.Fatalf("a claimed reply was handed out twice: %v", again)
	}
}
