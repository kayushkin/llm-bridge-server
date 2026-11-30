package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/messaging/commandlineaccess"
)

// TestTheImporterReadsMultichatAtTheBridgesMessagingPaths serves only the
// routes llm-bridge-server mounts under /messaging, with the bridge
// credential, so a path that still carries the standalone service's /api, or
// a call without the bearer, fails the test.
func TestTheImporterReadsMultichatAtTheBridgesMessagingPaths(t *testing.T) {
	const token = "llm-bridge-service-principal-token-v1.importer-0123456789"
	mux := http.NewServeMux()
	mux.HandleFunc("GET /messaging/contacts/unified", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[{"display_name":"Robin Example","identities":[{"user_id":"@whatsapp_1:chat.example","platform":"whatsapp"}],"platforms":["whatsapp"]}]`))
	})
	mux.HandleFunc("GET /messaging/message-log", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"messages":[{"id":1,"sender_user_id":"@whatsapp_1:chat.example","sent_at":"2026-01-02T03:04:05Z"}]}`))
	})
	mux.HandleFunc("GET /messaging/conversations", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[{"room_id":"!dm:chat.example","last_activity":1767323045000,"direct_message_partner_user_id":"@whatsapp_1:chat.example"}]`))
	})
	bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "no credential", http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	defer bridge.Close()
	multichatURL := commandlineaccess.MultichatURLUnderBridge(bridge.URL)

	contacts, err := fetchUnifiedContacts(multichatURL, token)
	if err != nil || len(contacts) != 1 {
		t.Fatalf("contacts: %v, %v", contacts, err)
	}
	activity, stats, err := gatherActivity(multichatURL, token, map[string]bool{"@whatsapp_1:chat.example": true})
	if err != nil {
		t.Fatal(err)
	}
	if len(activity) != 1 || activity[0].MessageCount != 1 || !activity[0].DirectChat || stats.directChats != 1 {
		t.Fatalf("activity %+v, stats %+v", activity, stats)
	}
}
