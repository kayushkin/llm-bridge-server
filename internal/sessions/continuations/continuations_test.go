package continuations

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge-server/internal/store/storetest"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/projects"
	"github.com/kayushkin/llm-bridge/msg"
)

// recordedMessages is PersonMessages over a list, whose ids are their places.
// A message whose SummaryKind is sessionWritten turned out to be another session's.
type recordedMessages []projects.PersonResponse

const sessionWritten = "another session wrote it"

func (m *recordedMessages) PersonResponses(filter projects.PersonResponseFilter) ([]projects.PersonResponse, error) {
	return slices.DeleteFunc(slices.Clone(*m), func(message projects.PersonResponse) bool {
		return message.SessionID != filter.SessionID || message.SummaryKind == sessionWritten
	}), nil
}

func (m *recordedMessages) EventIDsOfSessionWrittenResponses(context.Context) ([]int64, error) {
	var eventIDs []int64
	for _, message := range *m {
		if message.SummaryKind == sessionWritten {
			eventIDs = append(eventIDs, message.EventID)
		}
	}
	return eventIDs, nil
}

func (m *recordedMessages) add(sessionID, text string) {
	*m = append(*m, projects.PersonResponse{ID: string(rune('a' + len(*m))), SessionID: sessionID, EventID: int64(100 + len(*m)), Text: text})
}

func (m *recordedMessages) PersonResponsesRecordedAfter(_ context.Context, responseID string, _ int) ([]projects.PersonResponse, error) {
	for i, message := range *m {
		if message.ID > responseID {
			return (*m)[i:min(i+2, len(*m))], nil // two at a time, so a pass reads more than once
		}
	}
	return nil, nil
}

const (
	kilnChat   = "br_1700000000000000001"
	secondKiln = "br_1700000000000000002"
	thirdKiln  = "br_1700000000000000003"
	laterChat  = "br_1700000000000000004"
	latestChat = "br_1700000000000000005"
)

// newService holds five chats, each begun after the one before.
func newService(t *testing.T) *Service {
	t.Helper()
	service := &Service{Store: storetest.NewDatabase(t).OpenStore()}
	for _, session := range []store.Session{
		{SessionID: kilnChat, DisplayName: "The kiln's glaze"},
		{SessionID: secondKiln, DisplayName: "Fire the kiln"},
		{SessionID: thirdKiln, DisplayName: "Fire the kiln"},
		{SessionID: laterChat, DisplayName: "Later"},
		{SessionID: latestChat, DisplayName: "Latest chat of all", PrincipalID: "principal_000002"},
	} {
		session.Harness, session.State, session.Type = "claude_code", "idle", msg.SessionTypeInteractive
		if err := service.Store.CreateSession(&session); err != nil {
			t.Fatal(err)
		}
	}
	return service
}

func (s *Service) mustRead(t *testing.T, sessionID string) ContinuationsOfSession {
	t.Helper()
	mux := http.NewServeMux()
	s.Mount(mux)
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/sessions/"+sessionID+"/continuations", nil))
	var answer ContinuationsOfSession
	if err := json.Unmarshal(recorder.Body.Bytes(), &answer); err != nil || recorder.Code != http.StatusOK {
		t.Fatalf("continuations of %s: %d %s", sessionID, recorder.Code, recorder.Body)
	}
	return answer
}

func TestAnEarlierChatNamedByIDOrQuotedTitleIsRecorded(t *testing.T) {
	service := newService(t)
	for _, test := range []struct{ name, text, wantEarlier, wantBasis string }{
		{"an id", "go on from " + kilnChat + ".", kilnChat, store.ContinuesAsNamedByID},
		{"a title in straight quotes, with an apostrophe", "see 'The kiln's glaze' for more", kilnChat, store.ContinuesAsNamedByTitle},
		{"a title in curly quotes, in another case", "see “the KILN'S glaze”", kilnChat, store.ContinuesAsNamedByTitle},
		{"a title without quotes", "The kiln's glaze is dry", "", ""},
		{"a title two earlier chats have", "see \"Fire the kiln\"", "", ""},
		{"a later chat", "I will go on in " + latestChat, "", ""},
		{"itself", "this is " + laterChat, "", ""},
		{"a listing", strings.Join([]string{kilnChat, secondKiln, thirdKiln, "br_1700000000000000011", "br_1700000000000000012", "br_1700000000000000013"}, " "), "", ""},
	} {
		messages := &recordedMessages{}
		messages.add(laterChat, test.text)
		named, err := service.chatsNamedIn(context.Background(), *messages)
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case test.wantEarlier == "" && len(named) != 0:
			t.Errorf("%s: named %+v, want nothing", test.name, named)
		case test.wantEarlier != "" && (len(named) != 1 || named[0].EarlierSessionID != test.wantEarlier || named[0].Basis != test.wantBasis || named[0].EventID != 100):
			t.Errorf("%s: named %+v, want %s %s", test.name, named, test.wantEarlier, test.wantBasis)
		}
	}
}

func TestAPassReadsOnFromTheLastAndBothChatsShowTheLink(t *testing.T) {
	service := newService(t)
	messages := &recordedMessages{}
	messages.add(laterChat, "hello")
	messages.add(laterChat, "go on from "+kilnChat)
	messages.add(laterChat, "as "+kilnChat+" said")
	for pass, want := range []int{2, 0} {
		recorded, err := service.RecordNamedChats(context.Background(), messages)
		if err != nil || recorded != want {
			t.Fatalf("pass %d named %d chats, %v; want %d", pass, recorded, err, want)
		}
	}
	later := service.mustRead(t, laterChat)
	if len(later.Continues) != 1 || later.Continues[0] != (Continuation{SessionID: kilnChat, Basis: store.ContinuesAsNamedByID, EventID: 101}) || len(later.ContinuedBy) != 0 {
		t.Errorf("the later chat = %+v, want it to continue %s by the first message that named it", later, kilnChat)
	}
	earlier := service.mustRead(t, kilnChat)
	if len(earlier.ContinuedBy) != 1 || earlier.ContinuedBy[0].SessionID != laterChat || len(earlier.Continues) != 0 {
		t.Errorf("the earlier chat = %+v, want it continued by %s", earlier, laterChat)
	}
}

// A link only another session's message made goes once the message is marked;
// one the person's own message makes as well stays, by their message.
func TestALinkAnotherSessionsMessageMadeIsTakenBack(t *testing.T) {
	service := newService(t)
	messages := &recordedMessages{}
	messages.add(laterChat, "The session "+kilnChat+" manages you.")
	messages.add(laterChat, "The session "+secondKiln+" manages you too.")
	messages.add(laterChat, "go on from "+secondKiln)
	if _, err := service.RecordNamedChats(context.Background(), messages); err != nil {
		t.Fatal(err)
	}
	if before := service.mustRead(t, laterChat); len(before.Continues) != 2 {
		t.Fatalf("before the marks: %+v, want two links", before)
	}
	(*messages)[0].SummaryKind, (*messages)[1].SummaryKind = sessionWritten, sessionWritten
	for range 2 {
		if _, err := service.RecordNamedChats(context.Background(), messages); err != nil {
			t.Fatal(err)
		}
		if after := service.mustRead(t, laterChat); len(after.Continues) != 1 || after.Continues[0] != (Continuation{SessionID: secondKiln, Basis: store.ContinuesAsNamedByID, EventID: 102}) {
			t.Errorf("after the marks: %+v, want only %s, by the person's own message", after, secondKiln)
		}
	}
}

// A fork and a chat a button started are read from the records that made
// them, and a link two ways shows once.
func TestAForkAndAButtonsChatContinueWhereTheyCameFrom(t *testing.T) {
	service := newService(t)
	fork := store.Session{SessionID: "br_1700000000000000006", DisplayName: "Fork", Harness: "claude_code", State: "idle",
		Type: msg.SessionTypeInteractive, ForkedFromSessionID: kilnChat}
	if err := service.Store.CreateSession(&fork); err != nil {
		t.Fatal(err)
	}
	messages := &recordedMessages{}
	messages.add(fork.SessionID, "you were forked from "+kilnChat)
	if _, err := service.RecordNamedChats(context.Background(), messages); err != nil {
		t.Fatal(err)
	}
	if answer := service.mustRead(t, fork.SessionID); len(answer.Continues) != 1 || answer.Continues[0].Basis != store.ContinuesAsFork {
		t.Errorf("a fork that names its parent = %+v, want one link, forked", answer)
	}

	action := store.SessionAction{SessionID: secondKiln, State: msg.SessionActionRunning, OfferedAt: time.Date(2026, 6, 4, 12, 0, 0, 0, time.UTC),
		Offer: msg.SessionActionOffer{Type: msg.SessionActionNewSessionAndSend, Label: "Start", Message: "go"}}
	if err := service.Store.InsertSessionAction(&action); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Store.SetSessionActionResultSession(secondKiln, action.ActionID, laterChat); err != nil {
		t.Fatal(err)
	}
	if answer := service.mustRead(t, laterChat); len(answer.Continues) != 1 || answer.Continues[0] != (Continuation{SessionID: secondKiln, Basis: store.ContinuesFromButton}) {
		t.Errorf("a button's chat = %+v, want it to continue the chat that offered the button", answer)
	}
}
