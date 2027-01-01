package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge/msg"
)

// A chat's later titles are judged from what the person wrote in it: reports
// and other sessions' messages are not shown, and the title stays until the
// person's aim has changed.
func TestATitleFollowsThePersonNotTheSessionsThatWriteToIt(t *testing.T) {
	srv, st, instanceID := testServerWithInstance(t, msg.HarnessClaudeCode)
	created := decodeJSON[msg.ManagedSession](t, doJSON(t, srv, "POST", "/sessions", msg.CreateSessionRequest{
		Type: msg.SessionTypeInteractive, Purpose: msg.PurposeChat, Origin: "test", Harness: "claude_code", InstanceID: instanceID}))
	if response := doJSON(t, srv, "PUT", "/settings/"+config.SettingSessionRenamerModelRole, map[string]string{"value": "efficient"}); response.StatusCode != http.StatusOK {
		t.Fatalf("set the renamer's role: %s", response.Status)
	}
	prompts := make(chan string, 4)
	answer := map[string]any{"aim_changed": true, "title": "Garden gate"}
	srv.oneShotRouter = routerAnsweringEveryCall(t, srv, instanceID, func(request msg.OneShotRequest) (msg.OneShotResponse, error) {
		title, _ := json.Marshal(answer)
		prompts <- request.Prompt
		return msg.OneShotResponse{Parsed: title}, nil
	})
	turn := func(name string, message msg.Event) {
		t.Helper()
		message.Type, message.TurnID = msg.EventUserMessage, name
		for _, event := range []msg.Event{message, {Type: msg.EventResult, TurnID: name, Result: &msg.ResultEvent{Text: "done " + name}}} {
			event.BridgeSessionID, event.Timestamp = created.SessionID, time.Now()
			if _, err := srv.harness.BroadcastEvent(&event); err != nil {
				t.Fatal(err)
			}
		}
	}
	titleIs := func(want string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			row, err := st.GetSession(created.SessionID)
			if err != nil {
				t.Fatal(err)
			}
			if _, _, inFlight, err := st.RenamerState(created.SessionID); err != nil {
				t.Fatal(err)
			} else if row.DisplayName == want && inFlight == "" {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("title = %q, want %q", row.DisplayName, want)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	said := func(text string) msg.Event {
		return msg.Event{SenderPrincipalID: "principal_000001", Result: &msg.ResultEvent{Text: text}}
	}
	turn("one", said("mend the garden gate"))
	if prompt := <-prompts; !strings.Contains(prompt, "mend the garden gate") || !strings.Contains(prompt, "done one") {
		t.Errorf("the first title's prompt:\n%s", prompt)
	}
	titleIs("Garden gate")

	answer = map[string]any{"aim_changed": false, "title": "Hinge delivery"}
	fromASession := said("the hinge has arrived")
	fromASession.SenderSessionID = "br_hinge"
	turn("two", fromASession)
	turn("three", said(`<bridge-report kind="deploy">the shed is live</bridge-report>`))
	turn("four", said("paint it green"))
	turn("five", fromASession)
	turn("six", fromASession)
	prompt := <-prompts
	if !strings.Contains(prompt, `Current title: "Garden gate"`) || !strings.Contains(prompt, "paint it green") {
		t.Errorf("the later title's prompt:\n%s", prompt)
	}
	if strings.Contains(prompt, "the hinge has arrived") || strings.Contains(prompt, "the shed is live") {
		t.Errorf("the later title was asked for from words the person did not write:\n%s", prompt)
	}
	titleIs("Garden gate")
}
