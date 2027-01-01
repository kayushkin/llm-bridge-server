package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/agents"
	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/sessions"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// notesByTag is a notes store holding the notes given.
type notesByTag map[string][]sessions.PersonaNote

func (notes notesByTag) NotesWithTag(_ context.Context, tag string) ([]sessions.PersonaNote, error) {
	return notes[tag], nil
}

const (
	testPersonaPrompt  = "You are Pebble, in every chat."
	testNoteOfPerson   = "Likes short answers."
	testMemoryOperator = "Painted a boat on Tuesday."
	testMemoryAnyone   = "The blog is about boats."
)

// personaTestServer is a server whose setting names the character pebble,
// where principal_000001 is an administrator.
func personaTestServer(t *testing.T) (*Server, *store.Store, string, notesByTag) {
	t.Helper()
	srv, st, instanceID := testServerWithInstance(t, msg.HarnessClaudeCode)
	srv.agentStore = contextTestAgentStore(t)
	if err := srv.agentStore.UpsertAgent(&agents.Agent{Slug: "pebble", DisplayName: "Pebble", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	everywhere, err := srv.agentStore.EnsurePromptCollection("context", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.agentStore.CreatePromptSection(everywhere.ID, &agents.PromptSection{Heading: "## Pebble", Body: testPersonaPrompt, Tags: []string{"persona:pebble"}, Enabled: true}, 0, ""); err != nil {
		t.Fatal(err)
	}
	if err := srv.settings.Set(config.SettingSessionsPersonaAgentSlug, "pebble"); err != nil {
		t.Fatal(err)
	}
	notes := notesByTag{
		"pebble-with-principal_000001": {{ID: "note-person", Body: testNoteOfPerson}},
		"pebble-with-principal_000002": {{ID: "note-other-person", Body: "Somebody else's note."}},
		"pebble-memory-for-operator":   {{ID: "note-operator", Body: testMemoryOperator}},
		"pebble-memory-for-anyone":     {{ID: "note-anyone", Body: testMemoryAnyone}},
	}
	srv.sessions.PersonaNotes = func() sessions.PersonaNotes { return notes }
	srv.sessions.PrincipalIsAdministrator = func(_ context.Context, principalID string) (bool, error) {
		return principalID == "principal_000001", nil
	}
	return srv, st, instanceID, notes
}

// storedChat is a chat a person started in the browser, as changed.
func storedChat(t *testing.T, st *store.Store, sessionID string, change func(*store.Session)) *store.Session {
	t.Helper()
	sess := &store.Session{SessionID: sessionID, Harness: msg.HarnessClaudeCode, Type: msg.SessionTypeInteractive, Purpose: msg.PurposeChat,
		Origin: "frontend", PrincipalID: "principal_000001", CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if change != nil {
		change(sess)
	}
	if err := st.CreateSession(sess); err != nil {
		t.Fatal(err)
	}
	return sess
}

func promptGiven(t *testing.T, srv *Server, sess *store.Session) string {
	t.Helper()
	srv.sessions.InjectPromptContext(context.Background(), sess, &msg.Instance{})
	key := "append_system_prompt"
	if sess.Harness == msg.HarnessCodex {
		key = "system_prompt"
	}
	prompt, _ := harnessConfigString(t, sess, key)
	return prompt
}

func wantInPrompt(t *testing.T, name, prompt string, wanted []string, unwanted []string) {
	t.Helper()
	for _, text := range wanted {
		if !strings.Contains(prompt, text) {
			t.Errorf("%s: the prompt leaves out %q:\n%s", name, text, prompt)
		}
	}
	for _, text := range unwanted {
		if strings.Contains(prompt, text) {
			t.Errorf("%s: the prompt holds %q:\n%s", name, text, prompt)
		}
	}
}

// A chat a person talks in starts as the character, on every harness, with
// what the character remembers, and the session says which character it is.
func TestAPersonsChatStartsAsTheCharacterWithItsNotes(t *testing.T) {
	srv, st, _, _ := personaTestServer(t)
	for name, change := range map[string]func(*store.Session){
		"claude": nil,
		"codex":  func(sess *store.Session) { sess.Harness = msg.HarnessCodex },
		"voice":  func(sess *store.Session) { sess.Purpose, sess.Origin = msg.PurposeVoice, "voice-intake" },
	} {
		sess := storedChat(t, st, "br_"+name, change)
		prompt := promptGiven(t, srv, sess)
		wantInPrompt(t, name, prompt, []string{testPersonaPrompt, "# What you already know", testNoteOfPerson, testMemoryOperator, testMemoryAnyone, "note-person"}, []string{"Somebody else's note."})
		stored, err := st.GetSession(sess.SessionID)
		if err != nil {
			t.Fatal(err)
		}
		if stored.PersonaAgentSlug != "pebble" || stored.PersonaName != "Pebble" {
			t.Errorf("%s: stored as %q, %q; want pebble, Pebble", name, stored.PersonaAgentSlug, stored.PersonaName)
		}
		if len(stored.HarnessConfig) != 0 {
			t.Errorf("%s: the notes were stored on the session: %s", name, stored.HarnessConfig)
		}
	}
}

// A session no person talks in, and a conversation that began as nobody,
// start without the character.
func TestOtherSessionsStartWithoutTheCharacter(t *testing.T) {
	srv, st, _, _ := personaTestServer(t)
	for name, change := range map[string]func(*store.Session){
		"scheduled": func(sess *store.Session) {
			sess.Type, sess.Purpose, sess.Origin = msg.SessionTypeAutonomous, "digest", "scheduler"
		},
		"delegate":       func(sess *store.Session) { sess.ManagerSessionID = "br_parent" },
		"subagent":       func(sess *store.Session) { sess.ControlledBy = msg.ControlledByHarness },
		"terminal":       func(sess *store.Session) { sess.Mode = msg.SessionModePTY },
		"no_principal":   func(sess *store.Session) { sess.PrincipalID = "" },
		"program_chat":   func(sess *store.Session) { sess.Origin = "some-program" },
		"already_begun":  func(sess *store.Session) { sess.HarnessSessionID = "a-conversation" },
		"fork_of_nobody": func(sess *store.Session) { sess.ForkedFromSessionID = "br_parent" },
		"its_own_prompt": func(sess *store.Session) {
			sess.HarnessConfig = json.RawMessage(`{"system_prompt":"You are a clock."}`)
		},
	} {
		sess := storedChat(t, st, "br_"+name, change)
		wantInPrompt(t, name, promptGiven(t, srv, sess), nil, []string{testPersonaPrompt, "# What you already know"})
		if stored, err := st.GetSession(sess.SessionID); err != nil || stored.PersonaAgentSlug != "" {
			t.Errorf("%s: stored as %+v, %v; want no character", name, stored, err)
		}
	}
}

// A conversation that began as the character stays it: at a later start of
// its harness, as a fork, and when the setting has changed since.
func TestAConversationKeepsItsCharacter(t *testing.T) {
	srv, st, _, _ := personaTestServer(t)
	if err := srv.settings.Set(config.SettingSessionsPersonaAgentSlug, ""); err != nil {
		t.Fatal(err)
	}
	wantInPrompt(t, "switched off", promptGiven(t, srv, storedChat(t, st, "br_off", nil)), nil, []string{testPersonaPrompt})
	for name, change := range map[string]func(*store.Session){
		"resumed": func(sess *store.Session) { sess.HarnessSessionID = "a-conversation" },
		"forked":  func(sess *store.Session) { sess.ForkedFromSessionID = "br_parent" },
	} {
		sess := storedChat(t, st, "br_"+name, func(sess *store.Session) {
			sess.PersonaAgentSlug, sess.PersonaName = "pebble", "Pebble"
			change(sess)
		})
		wantInPrompt(t, name, promptGiven(t, srv, sess), []string{testPersonaPrompt, testNoteOfPerson}, nil)
	}
}

// The notes about a person and the operator's memory reach only an
// administrator's chat that nobody else hears.
func TestOnlyAnAdministratorsOwnChatHearsThePrivateNotes(t *testing.T) {
	srv, st, _, _ := personaTestServer(t)
	private := []string{testNoteOfPerson, testMemoryOperator, "Somebody else's note."}

	another := storedChat(t, st, "br_another", func(sess *store.Session) { sess.PrincipalID = "principal_000002" })
	wantInPrompt(t, "another person", promptGiven(t, srv, another), []string{testPersonaPrompt, testMemoryAnyone}, private)

	linked := storedChat(t, st, "br_linked", nil)
	link, err := st.CreateChatLink(store.ChatLink{SessionID: linked.SessionID, Platform: "discord", AccountID: "account", ConversationID: "room", CreatedByPrincipalID: "principal_000001", CreatedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	wantInPrompt(t, "linked", promptGiven(t, srv, linked), []string{testPersonaPrompt, testMemoryAnyone}, private)
	if _, err := st.EndChatLink(linked.SessionID, link.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	linked.HarnessConfig = nil
	wantInPrompt(t, "link ended", promptGiven(t, srv, linked), []string{testNoteOfPerson, testMemoryOperator}, nil)

	srv.sessions.PrincipalIsAdministrator = func(context.Context, string) (bool, error) { return false, context.DeadlineExceeded }
	wantInPrompt(t, "unknown listener", promptGiven(t, srv, storedChat(t, st, "br_unknown", nil)), []string{testPersonaPrompt, testMemoryAnyone}, private)
}

// Two notes with one tag are a conflict for a person to settle, and a note
// too long for the limit is cut at a line and says so.
func TestConflictingAndLongNotes(t *testing.T) {
	srv, st, _, notes := personaTestServer(t)
	notes["pebble-with-principal_000001"] = append(notes["pebble-with-principal_000001"], sessions.PersonaNote{ID: "note-second", Body: "Likes long answers."})
	wantInPrompt(t, "two notes", promptGiven(t, srv, storedChat(t, st, "br_two", nil)), []string{testMemoryOperator}, []string{testNoteOfPerson, "Likes long answers."})

	notes["pebble-with-principal_000001"] = []sessions.PersonaNote{{ID: "note-long", Body: "First line.\nSecond line, which is longer."}}
	if err := srv.settings.Set(config.SettingSessionsPersonaNotesMaximumCharacters, "20"); err != nil {
		t.Fatal(err)
	}
	wantInPrompt(t, "long note", promptGiven(t, srv, storedChat(t, st, "br_long", nil)),
		[]string{"First line.", "The other 30 characters of this note are left out. It is note note-long."}, []string{"Second line", testMemoryOperator})
}
