package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/access/login"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	issuesdb "github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/db"
	issuesmodel "github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/model"
	itemsmodel "github.com/kayushkin/llm-bridge-server/internal/tasktracking/items/model"
	"github.com/kayushkin/llm-bridge/msg"
)

// proposedSuggestion stores a summary suggestion written from the card's
// content as it is now, as a finished operation would leave it.
func (test *kanbanTestServer) proposedSuggestion(t *testing.T, cardID, boardID, text string) *issuesmodel.Suggestion {
	t.Helper()
	item, err := test.notes.GetItem(cardID)
	if err != nil {
		t.Fatal(err)
	}
	generating, err := test.kanban.CreateGeneratingSuggestion(issuesdb.NewSuggestion{CardID: cardID, BoardID: boardID,
		Kind: issuesmodel.SuggestionSummary, RequestedBy: accessTestAdministratorID, SourceItemUpdatedAt: item.UpdatedAt})
	if err != nil {
		t.Fatal(err)
	}
	proposal, err := json.Marshal(issuesmodel.SummaryProposal{Text: text})
	if err != nil {
		t.Fatal(err)
	}
	proposed, err := test.kanban.ProposeSuggestion(generating.ID, proposal)
	if err != nil {
		t.Fatal(err)
	}
	return proposed
}

func suggestionErrorCode(t *testing.T, response *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode %s: %v", response.Body, err)
	}
	return body.Code
}

// No model role is stored for suggestions on a new server, so nothing asks a
// model for one until an administrator names a role.
func TestIssuesSuggestionsAreOffOnANewServer(t *testing.T) {
	test := newKanbanTestServer(t)
	response := test.call(t, callerAdministratorThroughDash, "POST", "/issues/cards/"+test.seenCardID+"/suggestions", `{"kind":"summary"}`)
	if response.Code != http.StatusServiceUnavailable || suggestionErrorCode(t, response) != "suggestion_generation_off" {
		t.Fatalf("asking for a suggestion on a new server = %d %s, want 503 suggestion_generation_off", response.Code, response.Body)
	}
	listed, err := test.kanban.ListSuggestionsForCard(test.seenCardID, issuesdb.SuggestionFilter{}, 10)
	if err != nil || len(listed) != 0 {
		t.Fatalf("suggestions after the refused request: %+v, %v", listed, err)
	}
	// The vocabulary is read by anyone signed in, and the list by whoever may
	// see the card.
	if response := test.call(t, callerMemberThroughDash, "GET", "/issues/suggestion-kinds", ""); response.Code != http.StatusOK {
		t.Fatalf("GET /issues/suggestion-kinds as the member = %d %s", response.Code, response.Body)
	}
	if response := test.call(t, callerMemberThroughDash, "GET", "/issues/cards/"+test.seenCardID+"/suggestions", ""); response.Code != http.StatusOK {
		t.Fatalf("the member lists a seen card's suggestions = %d %s", response.Code, response.Body)
	}
	if response := test.call(t, callerMemberThroughDash, "GET", "/issues/cards/"+test.unseenCardID+"/suggestions", ""); response.Code != http.StatusNotFound {
		t.Fatalf("the member lists an unseen card's suggestions = %d %s, want 404", response.Code, response.Body)
	}
}

// An acceptance through the server reads the card's real content row, in the
// acceptance's own transaction, and refuses once that content has changed.
func TestAcceptingASuggestionIsHeldToTheCardsStoredContent(t *testing.T) {
	test := newKanbanTestServer(t)
	suggestion := test.proposedSuggestion(t, test.seenCardID, test.seenBoardID, "The printer is jammed.")
	path := "/issues/suggestions/" + suggestion.ID

	// The member only views the board: reads, and decides nothing.
	if response := test.call(t, callerMemberThroughDash, "GET", path, ""); response.Code != http.StatusOK {
		t.Fatalf("the member reads the suggestion = %d %s", response.Code, response.Body)
	}
	if response := test.call(t, callerMemberThroughDash, "POST", path+"/accept", `{}`); response.Code != http.StatusForbidden {
		t.Fatalf("a viewer accepts = %d %s, want 403", response.Code, response.Body)
	}
	// The service token naming nobody is not a person.
	if response := test.call(t, callerServiceTokenAlone, "POST", path+"/accept", `{}`); response.Code != http.StatusForbidden || suggestionErrorCode(t, response) != "person_required" {
		t.Fatalf("the service accepts = %d %s, want 403 person_required", response.Code, response.Body)
	}

	response := test.call(t, callerAdministratorThroughDash, "POST", path+"/accept", `{"note":"right"}`)
	var accepted issuesmodel.Suggestion
	test.mustDecode(t, response, http.StatusCreated, &accepted)
	notes, err := test.kanban.ListCardNotes(test.seenCardID, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if accepted.State != issuesmodel.SuggestionAccepted || accepted.DecidedBy != accessTestAdministratorID ||
		len(notes) != 1 || notes[0].Body != "The printer is jammed." || notes[0].Kind != "summary" || notes[0].Actor != accessTestAdministratorID {
		t.Fatalf("after the acceptance: %+v, notes %+v", accepted, notes)
	}

	// A second suggestion, then an edit of the card: the acceptance is refused
	// and shown the content as it is.
	stale := test.proposedSuggestion(t, test.seenCardID, test.seenBoardID, "Still jammed.")
	title := "printer replaced"
	if _, err := test.notes.UpdateItem(test.seenCardID, &itemsmodel.UpdateItemRequest{Title: &title}); err != nil {
		t.Fatal(err)
	}
	response = test.call(t, callerAdministratorThroughDash, "POST", "/issues/suggestions/"+stale.ID+"/accept", `{}`)
	var refused issuesmodel.SuggestionStaleResponse
	test.mustDecode(t, response, http.StatusPreconditionFailed, &refused)
	if refused.Code != "card_content_changed" || refused.Current["title"] != title || refused.Suggestion.State != issuesmodel.SuggestionProposed {
		t.Fatalf("the stale answer: %s", response.Body)
	}
	if notes, err := test.kanban.ListCardNotes(test.seenCardID, "", ""); err != nil || len(notes) != 1 {
		t.Fatalf("notes after the refused acceptance: %+v, %v", notes, err)
	}
}

// The agent of a session carries a token that acts as the session's
// principal. It reads a suggestion as that person, and is not that person
// when a suggestion is decided.
func TestASessionsAgentCannotDecideASuggestionAsItsPrincipal(t *testing.T) {
	test := newKanbanTestServer(t)
	suggestion := test.proposedSuggestion(t, test.seenCardID, test.seenBoardID, "For a person to judge.")

	body, err := json.Marshal(msg.CreateSessionRequest{Type: msg.SessionTypeInteractive, Purpose: msg.PurposeChat, Origin: "test",
		Harness: msg.HarnessMock, InstanceID: test.instanceID})
	if err != nil {
		t.Fatal(err)
	}
	var session store.Session
	test.mustDecode(t, test.call(t, callerAdministratorWithLoginCookie, "POST", "/sessions", string(body)), http.StatusCreated, &session)
	test.server.cfg.PublicURL = gatedTestServerPublicURL
	environment, err := test.server.login.SessionAgentEnvironment(&session)
	if err != nil {
		t.Fatal(err)
	}
	token := ""
	for _, entry := range environment {
		if value, found := strings.CutPrefix(entry, login.PrincipalTokenEnvironmentVariable+"="); found {
			token = value
		}
	}
	if token == "" {
		t.Fatalf("no %s in the session agent's environment", login.PrincipalTokenEnvironmentVariable)
	}
	asAgent := accessTestCaller{"the session's agent", func(_ *accessTestServer, request *http.Request) {
		request.Header.Set("Authorization", "Bearer "+token)
	}}

	path := "/issues/suggestions/" + suggestion.ID
	if response := test.call(t, asAgent, "GET", path, ""); response.Code != http.StatusOK {
		t.Fatalf("the agent reads the suggestion = %d %s", response.Code, response.Body)
	}
	for _, decision := range []string{"accept", "dismiss"} {
		response := test.call(t, asAgent, "POST", path+"/"+decision, `{}`)
		if response.Code != http.StatusForbidden || suggestionErrorCode(t, response) != "person_required" || !strings.Contains(response.Body.String(), session.SessionID) {
			t.Fatalf("the agent's %s = %d %s, want 403 person_required naming the session", decision, response.Code, response.Body)
		}
	}
	stored, err := test.kanban.GetSuggestion(suggestion.ID)
	if err != nil || stored.State != issuesmodel.SuggestionProposed {
		t.Fatalf("the suggestion after the agent's attempts: %+v, %v", stored, err)
	}
	// The same person, signed in themselves, decides it.
	if response := test.call(t, callerAdministratorWithLoginCookie, "POST", path+"/dismiss", `{}`); response.Code != http.StatusCreated {
		t.Fatalf("the person dismisses = %d %s", response.Code, response.Body)
	}
}
