package sessions

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge/msg"
)

func TestTheNewButtonPlacementIsKeptUntilAnInstanceIsPicked(t *testing.T) {
	prefs := NewBridgePrefsStore(filepath.Join(t.TempDir(), "bridge-prefs.json"))

	prefs.set(BridgePrefs{LastHarness: "claude_code", NewChatPlacement: msg.NewChatPlacementFirstMessage})
	if got := prefs.Get().NewChatPlacement; got != msg.NewChatPlacementFirstMessage {
		t.Fatalf("after choosing first-message placement: %q", got)
	}

	// A write of something else leaves the choice alone.
	prefs.set(BridgePrefs{LastSession: map[string]string{"claude_code": "br_1"}})
	if got := prefs.Get().NewChatPlacement; got != msg.NewChatPlacementFirstMessage {
		t.Fatalf("after an unrelated write: %q", got)
	}

	// A page that knows nothing of the field picks an instance: that ends it.
	prefs.set(BridgePrefs{LastInstanceID: "inst_a"})
	if got := prefs.Get().NewChatPlacement; got != msg.NewChatPlacementInstance {
		t.Fatalf("after picking an instance: %q", got)
	}
}

func TestPuttingAnUnknownNewChatPlacementIsRefused(t *testing.T) {
	service := &Service{Dependencies: Dependencies{BridgePrefs: NewBridgePrefsStore(filepath.Join(t.TempDir(), "bridge-prefs.json"))}}
	request := httptest.NewRequest(http.MethodPut, "/bridge-prefs", strings.NewReader(`{"new_chat_placement":"anywhere"}`))
	response := httptest.NewRecorder()
	service.HandlePutBridgePrefs(response, request)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "unknown_new_chat_placement") {
		t.Fatalf("answer %d %s, want 400 unknown_new_chat_placement", response.Code, response.Body.String())
	}
	if got := service.BridgePrefs.Get().NewChatPlacement; got != "" {
		t.Fatalf("stored %q after a refusal", got)
	}
}
