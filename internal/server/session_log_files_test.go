package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/filestorage/files"
	"github.com/kayushkin/llm-bridge/msg"
)

// An image a tool returned is kept in file-store and served to the chat, and
// the event is read, as if it had been stored inside its event.
func TestAnImageInASessionEventIsKeptInFileStoreAndServedFromIt(t *testing.T) {
	gated := newGatedTestServer(t, nil)
	if _, err := gated.server.SessionLogFileKeeper(); err == nil {
		t.Fatal("a server with no file-store offers a place to keep files")
	}
	enableRepositoriesAndReferencesOnTestDatabase(t, gated.server)
	sessionLog := enableTestSessionEvents(t, gated.server, gated.server.store)
	keeper, err := gated.server.SessionLogFileKeeper()
	if err != nil {
		t.Fatal(err)
	}
	sessionLog.Store().SetFileKeeper(keeper)

	image := append([]byte("\x89PNG\x0D\x0A\x1A\x0A"), bytes.Repeat([]byte("made-up pixels "), 1000)...)
	encoded := base64.StdEncoding.EncodeToString(image)
	body, err := json.Marshal(msg.Event{
		Type: msg.EventToolResult, BridgeSessionID: "br_images", TurnID: "turn-1", MessageID: "m1",
		ToolResult: &msg.ToolResultEvent{ToolID: "toolu_1", Content: []msg.ContentBlock{
			{Type: msg.BlockImage, Image: &msg.ImageBlock{Source: msg.MediaSource{Kind: msg.MediaBase64, MediaType: "image/png", Data: encoded}}},
		}},
		Raw: json.RawMessage(`{"again":"` + encoded + `"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	eventID := storeTestEvent(t, gated.server.store, "br_images", body)

	module, err := gated.server.fileStoreModuleForCalls()
	if err != nil {
		t.Fatal(err)
	}
	kept, err := module.ListFiles(files.Filter{OwnerService: sessionLogFileOwnerService, OwnerRef: "br_images", Limit: 10})
	if err != nil || len(kept) != 1 || kept[0].SizeBytes != int64(len(image)) || kept[0].ContentType != "image/png" || !strings.HasSuffix(kept[0].Filename, ".png") {
		t.Fatalf("file-store holds %+v, %v; want the image once", kept, err)
	}
	served := gated.requestAsService(t, http.MethodGet, fmt.Sprintf("/session-log/api/v1/sessions/br_images/entries/%d/images/0", eventID))
	if served.Code != http.StatusOK || !bytes.Equal(served.Body.Bytes(), image) || served.Header().Get("Content-Type") != "image/png" {
		t.Errorf("the image is served as %d, %d bytes of %s", served.Code, served.Body.Len(), served.Header().Get("Content-Type"))
	}
	events := gated.requestAsService(t, http.MethodGet, "/session-log/api/v1/sessions/br_images/events")
	if got := strings.Count(events.Body.String(), encoded); events.Code != http.StatusOK || got != 2 {
		t.Errorf("the session's events answer %d with the image %d times, want 200 and 2", events.Code, got)
	}
}
