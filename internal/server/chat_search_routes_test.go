package server

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/sessions/chatsearch"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/continuations"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/projects"
	"github.com/kayushkin/llm-bridge-server/postgresstorage/postgrestest"
)

// Search and the continues link read every principal's chats, so each caller's
// answer is narrowed to their own: neither a title nor the id of somebody
// else's chat is in it.
func TestSearchAndContinuationsShowOnlyThePrincipalsChats(t *testing.T) {
	gated := newGatedTestServer(t, nil)
	module, err := projects.Module()
	if err != nil {
		t.Fatal(err)
	}
	messages := projects.New(postgrestest.NewDatabase(t, module).Open(module))
	gated.server.chatSearch.Messages = func() chatsearch.PersonMessages { return messages }
	cookies := map[string]*http.Cookie{}
	created := map[string]*store.Session{}
	for _, principalID := range []string{firstTestPrincipalID, secondTestPrincipalID} {
		cookies[principalID] = loginCookieFrom(t, demoLogin(t, gated.server, principalID))
		created[principalID] = gated.createSessionAs(t, cookies[principalID], "")
		if err := gated.store.UpdateSessionDisplayName(created[principalID].SessionID, "Kiln schedule of "+principalID); err != nil {
			t.Fatal(err)
		}
	}
	first, second := created[firstTestPrincipalID].SessionID, created[secondTestPrincipalID].SessionID
	if err := gated.store.RecordSessionContinuations(t.Context(), []store.SessionContinuation{
		{SessionID: second, EarlierSessionID: first, Basis: store.ContinuesAsNamedByID, EventID: 7},
	}, "person_response_1"); err != nil {
		t.Fatal(err)
	}

	for principalID, session := range created {
		for _, query := range []string{"q=kiln+schedule", "q=" + first, "q=" + second, "since=2020-01-01T00:00:00Z"} {
			for _, hit := range searchHitsIn(t, gated.requestAs(t, cookies[principalID], "GET", "/sessions/search?"+query, nil).Body.Bytes()) {
				if hit.SessionID != session.SessionID {
					t.Errorf("%s searching %s found %s, which is not theirs", principalID, query, hit.SessionID)
				}
			}
		}
		if hits := searchHitsIn(t, gated.requestAs(t, cookies[principalID], "GET", "/sessions/search?q=kiln+schedule", nil).Body.Bytes()); len(hits) != 1 {
			t.Errorf("%s finds %d chats by title, want their own one", principalID, len(hits))
		}
		own := gated.requestAs(t, cookies[principalID], "GET", "/sessions/"+session.SessionID+"/continuations", nil)
		if got := continuationsIn(t, own.Body.Bytes()); len(got.Continues)+len(got.ContinuedBy) != 0 {
			t.Errorf("%s is told of a chat of somebody else's: %s", principalID, own.Body)
		}
	}
	if response := gated.requestAs(t, cookies[firstTestPrincipalID], "GET", "/sessions/"+second+"/continuations", nil); response.Code != http.StatusNotFound {
		t.Errorf("the continuations of somebody else's chat = %d, want 404", response.Code)
	}

	if hits := searchHitsIn(t, gated.requestAsService(t, "GET", "/sessions/search?q=kiln+schedule").Body.Bytes()); len(hits) != 2 {
		t.Errorf("the service token finds %d chats, want both", len(hits))
	}
	all := gated.requestAsService(t, "GET", "/sessions/"+second+"/continuations")
	if got := continuationsIn(t, all.Body.Bytes()); len(got.Continues) != 1 || got.Continues[0].SessionID != first {
		t.Errorf("the service token reads %s, want %s continued", all.Body, first)
	}
}

func searchHitsIn(t *testing.T, body []byte) []chatsearch.Hit {
	t.Helper()
	var hits []chatsearch.Hit
	if err := json.Unmarshal(body, &hits); err != nil {
		t.Fatalf("decode search hits: %v: %s", err, body)
	}
	return hits
}

func continuationsIn(t *testing.T, body []byte) continuations.ContinuationsOfSession {
	t.Helper()
	var answer continuations.ContinuationsOfSession
	if err := json.Unmarshal(body, &answer); err != nil {
		t.Fatalf("decode continuations: %v: %s", err, body)
	}
	return answer
}
