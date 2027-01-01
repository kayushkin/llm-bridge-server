package projects

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeChat is one session in the fake llm-bridge-server.
type fakeChat struct {
	id, name, origin, manager string
	updatedAgo                time.Duration
	// goal is the brief's overall goal; "" means the chat has no brief.
	goal string
	// goalChangedIn is when the brief recorded a changed goal, as an offset
	// from now; zero means it never did.
	goalChangedIn time.Duration
	// messages are what the person wrote in it, as the recorder kept them.
	messages []string
}

// fakeBridge stands in for llm-bridge-server, work-graph-store and repo-store
// as the session filer calls them. verdicts maps a chat's name to the model's
// answer for it.
type fakeBridge struct {
	lock       sync.Mutex
	chats      []fakeChat
	verdicts   map[string]string
	modelCalls []string
	prompts    map[string]string
	now        time.Time
	// store is where writeMessages records what the person wrote.
	store *Store
	// projectIDsTheModelMayPick is the schema's enum the fake insists on;
	// empty means the two live projects every test starts with.
	projectIDsTheModelMayPick string
}

func (bridge *fakeBridge) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		bridge.lock.Lock()
		defer bridge.lock.Unlock()
		path := request.URL.Path
		if path == "/repos/15" {
			json.NewEncoder(writer).Encode(map[string]any{"id": 15, "name": "dash"})
			return
		}
		if path == "/session-repos" {
			json.NewEncoder(writer).Encode(map[string]any{"session_repos": []map[string]any{
				{"session_id": "br_sure", "repo_store_id": 15, "ref_updates": 3, "last_at_unix_nano": 1},
			}})
			return
		}
		switch {
		case path == "/sessions/summary":
			query := request.URL.Query()
			if query.Get("type") != "interactive" || query.Get("purpose") != "chat" {
				http.Error(writer, "the filer must ask for chats only: "+request.URL.RawQuery, http.StatusBadRequest)
				return
			}
			rows := []map[string]any{}
			for _, chat := range bridge.chats {
				rows = append(rows, map[string]any{"sessionId": chat.id, "displayName": chat.name,
					"updatedAt": bridge.now.Add(-chat.updatedAgo).Format(time.RFC3339), "createdAt": bridge.now.Add(-chat.updatedAgo - time.Hour).Format(time.RFC3339)})
			}
			json.NewEncoder(writer).Encode(map[string]any{"sessions": rows, "next": ""})
		case path == "/session-briefs":
			views := []map[string]any{}
			for _, chat := range bridge.chats {
				if chat.goal != "" {
					views = append(views, bridge.briefView(chat))
				}
			}
			json.NewEncoder(writer).Encode(views)
		case strings.HasPrefix(path, "/sessions/") && strings.HasSuffix(path, "/brief"):
			id := strings.TrimSuffix(strings.TrimPrefix(path, "/sessions/"), "/brief")
			for _, chat := range bridge.chats {
				if chat.id == id {
					if chat.goal == "" {
						writer.Write([]byte(`{"brief":null,"revisions":[],"loose_ends":[]}`))
					} else {
						json.NewEncoder(writer).Encode(bridge.briefView(chat))
					}
					return
				}
			}
			http.NotFound(writer, request)
		case strings.HasPrefix(path, "/sessions/"):
			id := strings.TrimPrefix(path, "/sessions/")
			for _, chat := range bridge.chats {
				if chat.id == id {
					origin := chat.origin
					if origin == "" {
						origin = "frontend"
					}
					json.NewEncoder(writer).Encode(map[string]any{"session_id": chat.id, "display_name": chat.name, "type": "interactive", "purpose": "chat",
						"origin": origin, "manager_session_id": chat.manager, "working_dir": "/work/" + chat.id,
						"updated_at": bridge.now.Add(-chat.updatedAgo).Format(time.RFC3339Nano), "created_at": bridge.now.Add(-chat.updatedAgo - time.Hour).Format(time.RFC3339Nano)})
					return
				}
			}
			http.NotFound(writer, request)
		case path == "/oneshot":
			var oneShot struct {
				Prompt    string `json:"prompt"`
				ModelRole string `json:"model_role"`
				Caller    string `json:"caller"`
				Schema    struct {
					Properties struct {
						ProjectID struct {
							Enum []string `json:"enum"`
						} `json:"project_id"`
					} `json:"properties"`
				} `json:"schema"`
			}
			body, _ := io.ReadAll(request.Body)
			if err := json.Unmarshal(body, &oneShot); err != nil || oneShot.ModelRole != "balanced" || oneShot.Caller != SessionFilerCaller {
				http.Error(writer, "unexpected one-shot request: "+string(body), http.StatusBadRequest)
				return
			}
			wantEnum := bridge.projectIDsTheModelMayPick
			if wantEnum == "" {
				wantEnum = ",project_000001,project_000002"
			}
			if got := strings.Join(oneShot.Schema.Properties.ProjectID.Enum, ","); got != wantEnum {
				http.Error(writer, "the schema must allow exactly the live projects and none: "+got, http.StatusBadRequest)
				return
			}
			for name, verdict := range bridge.verdicts {
				if strings.Contains(oneShot.Prompt, "Name: "+name+"\n") {
					bridge.modelCalls = append(bridge.modelCalls, name)
					bridge.prompts[name] = oneShot.Prompt
					// A verdict that names no kind calls the chat a build.
					var parsed map[string]any
					if err := json.Unmarshal([]byte(verdict), &parsed); err != nil {
						t.Errorf("the verdict for %q: %v", name, err)
					}
					if _, named := parsed["chat_kind"]; !named {
						parsed["chat_kind"] = "build"
					}
					json.NewEncoder(writer).Encode(map[string]any{"model": "model-test", "parsed": parsed})
					return
				}
			}
			http.Error(writer, "no verdict for this prompt: "+oneShot.Prompt, http.StatusBadRequest)
		default:
			t.Errorf("unexpected call: %s %s", request.Method, request.URL)
			http.NotFound(writer, request)
		}
	})
}

func (bridge *fakeBridge) briefView(chat fakeChat) map[string]any {
	revisions := []map[string]any{{"id": "r1", "goal_changed": false, "created_at": bridge.now.Add(-chat.updatedAgo).Format(time.RFC3339)}}
	if chat.goalChangedIn != 0 {
		revisions = append(revisions, map[string]any{"id": "r2", "goal_changed": true, "created_at": bridge.now.Add(chat.goalChangedIn).Format(time.RFC3339)})
	}
	return map[string]any{"brief": map[string]any{"session_id": chat.id, "overall_goal": chat.goal, "current_step": "Working on it."},
		"revisions": revisions, "loose_ends": []any{}}
}

func (bridge *fakeBridge) setChat(id string, change func(*fakeChat)) {
	bridge.lock.Lock()
	defer bridge.lock.Unlock()
	for index := range bridge.chats {
		if bridge.chats[index].id == id {
			change(&bridge.chats[index])
		}
	}
}

// writeMessages records messages the person wrote in a chat, after the ones
// already there.
func (bridge *fakeBridge) writeMessages(t *testing.T, sessionID string, messages ...string) {
	t.Helper()
	position, err := bridge.store.PersonResponseReaderPositionNow()
	if err != nil {
		t.Fatal(err)
	}
	var responses []PersonResponse
	for _, text := range messages {
		position.ReadThroughEventID++
		responses = append(responses, PersonResponse{SessionID: sessionID, EventID: position.ReadThroughEventID, SenderPrincipalID: "principal_000001",
			SenderBasis: PersonResponseSenderRecorded, SentAt: bridge.now.Unix(), Text: text, SummaryKind: PersonResponseSummaryOpening})
	}
	if _, err := bridge.store.RecordPersonResponses(responses, nil, position); err != nil {
		t.Fatal(err)
	}
}

// newSessionFilerClient starts a store with two live projects and an archived
// one, made four hours ago by the store's clock, which the returned pointer sets.
func newSessionFilerClient(t *testing.T, bridge *fakeBridge) (client, *time.Time) {
	t.Helper()
	bridge.now = time.Now()
	bridge.prompts = map[string]string{}
	server := httptest.NewServer(bridge.handler(t))
	t.Cleanup(server.Close)
	store := newTestStore(t)
	storeTime := bridge.now.Add(-4 * time.Hour)
	store.now = func() time.Time { return storeTime }
	bridge.store = store
	for _, chat := range bridge.chats {
		bridge.writeMessages(t, chat.id, chat.messages...)
	}
	fake := httpOwners{client: server.Client(), url: server.URL}
	owners := &Owners{HTTP: server.Client(), Repositories: fake, Bridge: fake}
	filer := &SessionFiler{Store: store, Owners: owners, ModelRole: "balanced", UnsureBelowConfidence: 0.8, QuietBeforeFilingWithoutABrief: time.Hour, Window: 48 * time.Hour, SessionsPerPass: 20}
	mux := http.NewServeMux()
	RegisterHandlers(mux, &Handlers{Store: store, Owners: owners, SessionFiler: filer})
	c := client{t, mux}
	c.do("POST", "/projects", `{"name":"Chat UI","goal":"The chat sidebar and composer."}`, http.StatusCreated)
	c.do("POST", "/projects", `{"name":"Personal","kind":"stream","goal":"Errands: not software."}`, http.StatusCreated)
	c.do("POST", "/projects", `{"name":"Old thing"}`, http.StatusCreated)
	c.do("PATCH", "/projects/project_000003", `{"archived":true}`, http.StatusOK)
	c.do("POST", "/projects/project_000001/links", `{"entity_type":"repo","entity_ref":"15"}`, http.StatusCreated)
	return c, &storeTime
}

func filingsBySession(t *testing.T, c client, query string) map[string]map[string]any {
	t.Helper()
	bySession := map[string]map[string]any{}
	for _, raw := range c.do("GET", "/session-filings"+query, "", http.StatusOK)["session_filings"].([]any) {
		filing := raw.(map[string]any)
		if _, newer := bySession[filing["session_id"].(string)]; !newer {
			bySession[filing["session_id"].(string)] = filing
		}
	}
	return bySession
}

func linksOfSession(c client, sessionID string) []any {
	return c.do("GET", "/links?entity_type=session&entity_ref="+sessionID, "", http.StatusOK)["links"].([]any)
}

func TestAPassFilesEveryChatFromWhatThePersonWroteAndMarksItsGuesses(t *testing.T) {
	bridge := &fakeBridge{
		chats: []fakeChat{
			{id: "br_sure", name: "sidebar counts", goal: "Make the chat sidebar count every filed session.", messages: []string{"the counts in the sidebar are wrong", "yes, deploy it"}, updatedAgo: time.Minute},
			{id: "br_none", name: "dinner", goal: "Pick a restaurant for Friday.", updatedAgo: 2 * time.Minute},
			{id: "br_unsure", name: "phone plan", goal: "Compare phone plans.", messages: []string{"which phone plan is cheapest"}, updatedAgo: 3 * time.Minute},
			{id: "br_by_hand", name: "filed by hand", goal: "Anything.", messages: []string{"why is it slow"}, updatedAgo: 4 * time.Minute},
			{id: "br_first_turn", name: "still in its first turn", messages: []string{"start on this"}, updatedAgo: 5 * time.Minute},
			{id: "br_old_no_brief", name: "composer fix", messages: []string{"the composer eats my text"}, updatedAgo: 3 * time.Hour},
			{id: "br_silent", name: "Voice: ready for speech", updatedAgo: 4 * time.Hour},
			{id: "br_discovered", name: "Reply with exactly: ok", origin: "discovery", updatedAgo: 5 * time.Hour},
			{id: "br_worker", name: "a worker", manager: "br_sure", goal: "Do a part of it.", updatedAgo: 6 * time.Hour},
			{id: "br_before_the_window", name: "long ago", goal: "Old work.", updatedAgo: 72 * time.Hour},
			{id: "br_test_message", name: "pong", goal: "Get the assistant to reply with the single word PONG.", messages: []string{"reply PONG"}, updatedAgo: 7 * time.Hour},
		},
		verdicts: map[string]string{
			"pong":           `{"project_id":"project_000001","nothing_to_file":true,"confidence":0.9,"why":"A test message with no aim."}`,
			"sidebar counts": `{"project_id":"project_000001","runner_up_project_id":"project_000001","confidence":0.95,"chat_kind":"fix","why":"The person says the sidebar's counts are wrong."}`,
			"dinner":         `{"project_id":"","confidence":0.4,"chat_kind":"decide","why":"No project covers choosing a restaurant."}`,
			"phone plan":     `{"project_id":"project_000002","runner_up_project_id":"project_000001","confidence":0.6,"chat_kind":"decide","why":"An errand, but the stream may not take shopping."}`,
			"composer fix":   `{"project_id":"project_000001","confidence":0.3,"chat_kind":"fix","why":"It may be about the chat's composer."}`,
			"filed by hand":  `{"project_id":"project_000001","confidence":0.9,"chat_kind":"find_out","why":"It asks why something is slow."}`,
		},
	}
	c, storeTime := newSessionFilerClient(t, bridge)
	// The first passes happen two hours ago, so a goal can change after them.
	*storeTime = bridge.now.Add(-2 * time.Hour)
	byHand := c.do("POST", "/projects/project_000002/links", `{"entity_type":"session","entity_ref":"br_by_hand","created_by":"bridge-ui session header"}`, http.StatusCreated)

	report := c.do("POST", "/session-filings/run", `{}`, http.StatusOK)
	if report["chat_sessions"] != 10.0 || report["filed_by_others"] != 1.0 || report["waiting_for_a_brief"] != 1.0 || report["remaining"] != 0.0 {
		t.Errorf("report = %v", report)
	}
	skipped := report["skipped"].(map[string]any)
	if len(skipped) != 2 || skipped["ran outside the bridge: a one-shot call or a test run found on disk"] != 1.0 || skipped["started by another session"] != 1.0 {
		t.Errorf("skipped = %v", skipped)
	}
	if judged := report["judged"].([]any); len(judged) != 7 {
		t.Fatalf("judged %d sessions, want 7: %v", len(judged), judged)
	}
	if len(bridge.modelCalls) != 6 {
		t.Errorf("model calls = %v, want one for each of the six chats with something to read", bridge.modelCalls)
	}

	filings := filingsBySession(t, c, "")
	sure := filings["br_sure"]
	if sure["status"] != "filed" || sure["project_id"] != "project_000001" || sure["filed_project_id"] != "project_000001" || sure["evidence"] != "messages_and_brief" ||
		sure["created_by"] != SessionFilerName || sure["model"] != "model-test" || sure["goal"] != "Make the chat sidebar count every filed session." ||
		sure["unsure"] != false || sure["chat_kind"] != "fix" || sure["runner_up_project_id"] != "" || sure["person_message_count"] != 2.0 || fmt.Sprint(sure["repo_store_ids"]) != "[15]" {
		t.Errorf("the sure filing = %v", sure)
	}
	links := linksOfSession(c, "br_sure")
	if len(links) != 1 {
		t.Fatalf("links of the sure session = %v", links)
	}
	link := links[0].(map[string]any)
	if link["project_id"] != "project_000001" || link["created_by"] != SessionFilerName || link["label"] != "sidebar counts" || link["id"] != sure["link_id"] ||
		link["note"] != "The person says the sidebar's counts are wrong. (95% sure, "+sure["id"].(string)+")" {
		t.Errorf("the filer's link = %v", link)
	}
	if judgment := link["session_judgment"].(map[string]any); judgment["session_filing_id"] != sure["id"] || judgment["unsure"] != false || judgment["chat_kind"] != "fix" {
		t.Errorf("what the sure link says of its session = %v", judgment)
	}
	if prompt := bridge.prompts["sidebar counts"]; !strings.Contains(prompt, "Repos it changed, the most changed first: dash\n") ||
		!strings.Contains(prompt, "Goal: Make the chat sidebar count every filed session.") || !strings.Contains(prompt, "Every message the person wrote in it") ||
		!strings.Contains(prompt, "```\nthe counts in the sidebar are wrong\n```\n```\nyes, deploy it\n```\n") ||
		!strings.Contains(prompt, "- project_000002: Personal. Errands: not software.\n") || strings.Contains(prompt, "Old thing") {
		t.Errorf("the prompt for the sure session = %s", prompt)
	}
	if none := filings["br_none"]; none["status"] != "proposed" || none["project_id"] != "" || none["confidence"] != 0.0 || none["link_id"] != 0.0 || none["evidence"] != "brief" {
		t.Errorf("the filing no project covers = %v", none)
	}
	// A guess is filed at once and says it is one.
	unsure := filings["br_unsure"]
	if unsure["status"] != "filed" || unsure["unsure"] != true || unsure["filed_project_id"] != "project_000002" || unsure["runner_up_project_id"] != "project_000001" {
		t.Errorf("the unsure filing = %v", unsure)
	}
	if judgment := linksOfSession(c, "br_unsure")[0].(map[string]any)["session_judgment"].(map[string]any); judgment["unsure"] != true || judgment["confidence"] != 0.6 ||
		judgment["runner_up_project_id"] != "project_000001" || judgment["session_filing_id"] != unsure["id"] {
		t.Errorf("what the unsure link says of its session = %v", judgment)
	}
	if noBrief := filings["br_old_no_brief"]; noBrief["status"] != "filed" || noBrief["unsure"] != true || noBrief["evidence"] != "messages" || noBrief["goal"] != "" {
		t.Errorf("the filing judged without a brief = %v", noBrief)
	}
	if prompt := bridge.prompts["composer fix"]; strings.Contains(prompt, "Goal:") || !strings.Contains(prompt, "the composer eats my text") {
		t.Errorf("the prompt for a chat with no brief = %s", prompt)
	}
	// A chat no person wrote in is never judged by its name.
	if silent := filings["br_silent"]; silent["status"] != "nothing_to_file" || silent["evidence"] != "none" || silent["model"] != "" {
		t.Errorf("the filing of a chat nobody wrote in = %v", silent)
	}
	// A chat the model calls aimless is left unfiled whatever project it names beside that.
	if aimless := filings["br_test_message"]; aimless["status"] != "nothing_to_file" || aimless["project_id"] != "" || aimless["confidence"] != 0.0 || aimless["chat_kind"] != "" {
		t.Errorf("the filing of a test message = %v", aimless)
	}
	// Someone else's filing stands, and the chat still gets its kind.
	if others := filings["br_by_hand"]; others["status"] != "left_as_filed" || others["chat_kind"] != "find_out" || others["project_id"] != "project_000001" || others["link_id"] != 0.0 {
		t.Errorf("the filing of a chat filed by hand = %v", others)
	}
	if links := linksOfSession(c, "br_by_hand"); len(links) != 1 || links[0].(map[string]any)["id"] != byHand["id"] ||
		links[0].(map[string]any)["session_judgment"].(map[string]any)["chat_kind"] != "find_out" {
		t.Errorf("links of the chat filed by hand = %v", links)
	}
	for _, id := range []string{"br_test_message", "br_none", "br_silent", "br_first_turn", "br_discovered", "br_worker", "br_before_the_window"} {
		if links := linksOfSession(c, id); len(links) != 0 {
			t.Errorf("%s was filed: %v", id, links)
		}
	}
	if hidden := fmt.Sprint(c.do("GET", "/session-filings/sessions-with-nothing-to-file", "", http.StatusOK)["session_ids"]); !strings.Contains(hidden, "br_silent") ||
		!strings.Contains(hidden, "br_test_message") || strings.Count(hidden, "br_") != 2 {
		t.Errorf("sessions with nothing to file = %v", hidden)
	}
	if forProject := c.do("GET", "/session-filings?project_id=project_000002&limit=5", "", http.StatusOK)["session_filings"].([]any); len(forProject) != 1 {
		t.Errorf("filings naming project_000002 = %v", forProject)
	}

	// A second pass judges nothing again: nothing changed.
	report = c.do("POST", "/session-filings/run", `{}`, http.StatusOK)
	already := report["already_judged"].(map[string]any)
	if len(report["judged"].([]any)) != 0 || len(bridge.modelCalls) != 6 || already["filed"] != 3.0 || already["proposed"] != 1.0 || already["nothing_to_file"] != 2.0 || already["left_as_filed"] != 1.0 {
		t.Errorf("second pass = %v, model calls %v", report, bridge.modelCalls)
	}

	// The goal of one chat changes, one judged without a brief gets its first,
	// and the person writes more in one that was a guess: all are judged
	// again, the old proposal is superseded, and a link is moved, not added.
	bridge.setChat("br_none", func(chat *fakeChat) { chat.goalChangedIn = -time.Hour })
	*storeTime = bridge.now
	bridge.setChat("br_old_no_brief", func(chat *fakeChat) { chat.goal = "Fix the composer in the chat." })
	bridge.writeMessages(t, "br_unsure", "it is for work, for the app I am building")
	bridge.lock.Lock()
	bridge.verdicts["dinner"] = `{"project_id":"project_000002","confidence":0.9,"why":"The goal is now an errand the stream takes."}`
	bridge.verdicts["composer fix"] = `{"project_id":"project_000001","confidence":0.85,"why":"The goal names the composer."}`
	bridge.verdicts["phone plan"] = `{"project_id":"project_000001","confidence":0.7,"why":"It is for the app."}`
	bridge.lock.Unlock()
	report = c.do("POST", "/session-filings/run", `{}`, http.StatusOK)
	if len(report["judged"].([]any)) != 3 {
		t.Fatalf("third pass judged %v", report["judged"])
	}
	filings = filingsBySession(t, c, "")
	if filings["br_none"]["status"] != "filed" || filings["br_none"]["filed_project_id"] != "project_000002" || filings["br_none"]["unsure"] != false ||
		filings["br_old_no_brief"]["unsure"] != false || filings["br_old_no_brief"]["evidence"] != "messages_and_brief" {
		t.Errorf("after the goals changed: %v and %v", filings["br_none"], filings["br_old_no_brief"])
	}
	if note := linksOfSession(c, "br_old_no_brief")[0].(map[string]any)["note"]; note != "The goal names the composer. (85% sure, "+filings["br_old_no_brief"]["id"].(string)+")" {
		t.Errorf("the note of a link the filer judged again = %v", note)
	}
	if links := linksOfSession(c, "br_unsure"); len(links) != 1 || links[0].(map[string]any)["project_id"] != "project_000001" {
		t.Errorf("links of the guess judged again = %v", links)
	}
	if superseded := c.do("GET", "/session-filings?status=superseded", "", http.StatusOK)["session_filings"].([]any); len(superseded) != 1 {
		t.Errorf("superseded = %v", superseded)
	}

	c.do("POST", "/session-filings/session_filing_000404/dismiss", `{}`, http.StatusNotFound)
	c.do("GET", "/session-filings?status=someday", "", http.StatusBadRequest)
	c.do("GET", "/session-filings?colour=red", "", http.StatusBadRequest)
}

func TestAPersonConfirmsMovesOrUnfilesAGuess(t *testing.T) {
	bridge := &fakeBridge{
		chats: []fakeChat{
			{id: "br_right", name: "chat right", goal: "Something.", updatedAgo: time.Minute},
			{id: "br_moved", name: "chat moved", goal: "Something else.", updatedAgo: time.Minute},
			{id: "br_unfiled", name: "chat unfiled", goal: "A third thing.", updatedAgo: time.Minute},
			{id: "br_by_header", name: "chat by header", goal: "A fourth thing.", updatedAgo: time.Minute},
		},
		verdicts: map[string]string{
			"chat right":     `{"project_id":"project_000001","confidence":0.5,"why":"A weak fit."}`,
			"chat moved":     `{"project_id":"project_000001","confidence":0.5,"why":"A weak fit."}`,
			"chat unfiled":   `{"project_id":"project_000001","confidence":0.5,"why":"A weak fit."}`,
			"chat by header": `{"project_id":"project_000001","confidence":0.5,"why":"A weak fit."}`,
		},
	}
	c, storeTime := newSessionFilerClient(t, bridge)
	c.do("POST", "/session-filings/run", `{}`, http.StatusOK)
	filings := filingsBySession(t, c, "?status=filed")
	if len(filings) != 4 {
		t.Fatalf("filings = %v", filings)
	}
	idOf := func(sessionID string) string { return filings[sessionID]["id"].(string) }
	theOneLink := func(sessionID string) map[string]any {
		t.Helper()
		links := linksOfSession(c, sessionID)
		if len(links) != 1 {
			t.Fatalf("links of %s = %v", sessionID, links)
		}
		return links[0].(map[string]any)
	}

	confirmed := c.do("POST", "/session-filings/"+idOf("br_right")+"/accept", `{"decided_by":"principal_000001"}`, http.StatusOK)
	if filing := confirmed["session_filing"].(map[string]any); filing["status"] != "accepted" || filing["filed_project_id"] != "project_000001" || filing["decided_by"] != "principal_000001" {
		t.Errorf("confirmed = %v", confirmed)
	}
	if link := theOneLink("br_right"); link["project_id"] != "project_000001" || link["created_by"] != "principal_000001" || link["note"] != "accepted "+idOf("br_right") ||
		link["session_judgment"].(map[string]any)["unsure"] != false {
		t.Errorf("the link of a confirmed guess = %v", link)
	}
	c.do("POST", "/session-filings/"+idOf("br_moved")+"/accept", `{"decided_by":"principal_000001","project_id":"project_000002"}`, http.StatusOK)
	if link := theOneLink("br_moved"); link["project_id"] != "project_000002" || link["created_by"] != "principal_000001" {
		t.Errorf("the link of a moved guess = %v", link)
	}
	c.do("POST", "/session-filings/"+idOf("br_unfiled")+"/dismiss", `{"decided_by":"principal_000001"}`, http.StatusOK)
	if links := linksOfSession(c, "br_unfiled"); len(links) != 0 {
		t.Errorf("links of an unfiled guess = %v", links)
	}
	for _, decided := range []string{"br_right", "br_moved", "br_unfiled"} {
		c.do("POST", "/session-filings/"+idOf(decided)+"/accept", `{}`, http.StatusConflict)
		c.do("POST", "/session-filings/"+idOf(decided)+"/dismiss", `{}`, http.StatusConflict)
	}

	// Moving the chat from its header takes the filer's link away; the guess
	// can no longer be decided.
	old := theOneLink("br_by_header")
	c.do("POST", "/projects/project_000002/links", `{"entity_type":"session","entity_ref":"br_by_header","created_by":"bridge-ui session header"}`, http.StatusCreated)
	c.do("DELETE", fmt.Sprintf("/projects/project_000001/links/%v", old["id"]), "", http.StatusNoContent)
	c.do("POST", "/session-filings/"+idOf("br_by_header")+"/accept", `{}`, http.StatusConflict)

	// Judging everything again leaves every decision a person made alone: the
	// two they filed and the one they moved are judged for their kind, and the
	// one they unfiled not at all.
	*storeTime = bridge.now.Add(-time.Minute)
	calls := len(bridge.modelCalls)
	judgeAll := fmt.Sprintf(`{"since_days":30,"judged_before":%d}`, bridge.now.Add(-2*time.Minute).Unix())
	report := c.do("POST", "/session-filings/run", judgeAll, http.StatusOK)
	already := report["already_judged"].(map[string]any)
	if len(bridge.modelCalls) != calls+1 || already["accepted"] != 2.0 || already["dismissed"] != 1.0 {
		t.Errorf("judging everything again = %v", report)
	}
	if judged := report["judged"].([]any); len(judged) != 1 || judged[0].(map[string]any)["status"] != "left_as_filed" || judged[0].(map[string]any)["session_id"] != "br_by_header" {
		t.Errorf("judged again = %v", judged)
	}
	if theOneLink("br_right")["project_id"] != "project_000001" || theOneLink("br_moved")["project_id"] != "project_000002" ||
		theOneLink("br_by_header")["project_id"] != "project_000002" || len(linksOfSession(c, "br_unfiled")) != 0 {
		t.Error("judging everything again changed what a person decided")
	}
}

func TestEveryChatIsJudgedAgainInPassesThatCarryOn(t *testing.T) {
	bridge := &fakeBridge{
		chats: []fakeChat{
			{id: "br_a", name: "chat a", goal: "One.", updatedAgo: 20 * 24 * time.Hour},
			{id: "br_b", name: "chat b", goal: "Two.", updatedAgo: 21 * 24 * time.Hour},
			{id: "br_c", name: "chat c", goal: "Three.", updatedAgo: 22 * 24 * time.Hour},
		},
		verdicts: map[string]string{
			"chat a": `{"project_id":"project_000001","confidence":0.9,"why":"It fits."}`,
			"chat b": `{"project_id":"project_000001","confidence":0.9,"why":"It fits."}`,
			"chat c": `{"project_id":"project_000001","confidence":0.9,"why":"It fits."}`,
		},
	}
	c, storeTime := newSessionFilerClient(t, bridge)
	c.do("POST", "/session-filings/run", `{"since_days":30}`, http.StatusOK)
	bridge.lock.Lock()
	bridge.verdicts["chat a"] = `{"project_id":"project_000002","confidence":0.9,"why":"It fits better here."}`
	bridge.verdicts["chat b"] = `{"project_id":"","confidence":0,"why":"No home covers it."}`
	bridge.verdicts["chat c"] = `{"project_id":"","nothing_to_file":true,"confidence":0,"why":"A test."}`
	bridge.lock.Unlock()
	*storeTime = bridge.now
	judgeAll := fmt.Sprintf(`{"since_days":30,"limit":2,"judged_before":%d}`, bridge.now.Unix())
	if report := c.do("POST", "/session-filings/run", judgeAll, http.StatusOK); len(report["judged"].([]any)) != 2 || report["remaining"] != 1.0 {
		t.Errorf("the first pass = %v", report)
	}
	if report := c.do("POST", "/session-filings/run", judgeAll, http.StatusOK); len(report["judged"].([]any)) != 1 || report["remaining"] != 0.0 {
		t.Errorf("the second pass = %v", report)
	}
	if report := c.do("POST", "/session-filings/run", judgeAll, http.StatusOK); len(report["judged"].([]any)) != 0 {
		t.Errorf("a third pass = %v, want nothing left", report)
	}
	// The filer's own link always says what its newest judgment says.
	if links := linksOfSession(c, "br_a"); len(links) != 1 || links[0].(map[string]any)["project_id"] != "project_000002" {
		t.Errorf("links of the chat filed elsewhere = %v", links)
	}
	if len(linksOfSession(c, "br_b")) != 0 || len(linksOfSession(c, "br_c")) != 0 {
		t.Error("a chat with no home, or nothing to file, kept the filer's old link")
	}
	c.do("POST", "/session-filings/run", `{"judged_before":0}`, http.StatusBadRequest)
}

func TestAChatThatRepeatsOneMessageInFiveChatsIsATestAndIsNotFiled(t *testing.T) {
	bridge := &fakeBridge{verdicts: map[string]string{}}
	for index := range 5 {
		name := fmt.Sprintf("sky %d", index)
		bridge.chats = append(bridge.chats, fakeChat{id: fmt.Sprintf("br_sky_%d", index), name: name, updatedAgo: 2 * time.Hour})
		bridge.verdicts[name] = `{"project_id":"project_000002","confidence":0.9,"why":"A question."}`
	}
	bridge.chats = append(bridge.chats, fakeChat{id: "br_longer", name: "longer", updatedAgo: 2 * time.Hour, messages: []string{"Why is the sky blue?", "And at sunset?"}})
	bridge.verdicts["longer"] = `{"project_id":"project_000002","confidence":0.9,"why":"A question."}`
	c, _ := newSessionFilerClient(t, bridge)

	// Four chats that ask one thing are a person asking again.
	for index := range 4 {
		bridge.writeMessages(t, fmt.Sprintf("br_sky_%d", index), "Why is the sky blue?")
	}
	c.do("POST", "/session-filings/run", `{}`, http.StatusOK)
	for index := range 4 {
		if links := linksOfSession(c, fmt.Sprintf("br_sky_%d", index)); len(links) != 1 {
			t.Errorf("chat %d of four that ask one thing has links %v, want the filer's", index, links)
		}
	}
	calls := len(bridge.modelCalls)

	// The fifth shows the run for what it is, the four before it too.
	bridge.writeMessages(t, "br_sky_4", " why is the sky blue?\n")
	c.do("POST", "/session-filings/run", `{}`, http.StatusOK)
	filings := filingsBySession(t, c, "")
	for index := range 5 {
		sessionID := fmt.Sprintf("br_sky_%d", index)
		if filings[sessionID]["status"] != SessionFilingNothingToFile || len(linksOfSession(c, sessionID)) != 0 {
			t.Errorf("run %d of the test = %v with links %v", index, filings[sessionID], linksOfSession(c, sessionID))
		}
	}
	if filings["br_longer"]["status"] != SessionFilingFiled {
		t.Errorf("the chat that went on after the question = %v", filings["br_longer"])
	}
	if len(bridge.modelCalls) != calls {
		t.Errorf("a repeated message took %d model calls, want none", len(bridge.modelCalls)-calls)
	}
	if report := c.do("POST", "/session-filings/run", `{}`, http.StatusOK); len(report["judged"].([]any)) != 0 {
		t.Errorf("the next pass judged %v again", report["judged"])
	}
}

func TestAnAreaTakesNoChats(t *testing.T) {
	bridge := &fakeBridge{
		projectIDsTheModelMayPick: ",project_000001,project_000006,project_000005",
		chats:                     []fakeChat{{id: "br_level", name: "a level", goal: "Build the harbor level.", updatedAgo: time.Minute}},
		verdicts:                  map[string]string{"a level": `{"project_id":"project_000005","runner_up_project_id":"project_000006","confidence":0.9,"why":"It builds a level."}`},
	}
	c, _ := newSessionFilerClient(t, bridge)
	c.do("PATCH", "/projects/project_000002", `{"archived":true}`, http.StatusOK)
	c.do("POST", "/projects", `{"name":"Boat game","kind":"stream","takes_chats":false,"goal":"A game about boats."}`, http.StatusCreated)
	c.do("POST", "/projects", `{"name":"World","parent_id":"project_000004","goal":"Ship the first island.","chat_scope":"Levels, islands and weather."}`, http.StatusCreated)
	combat := c.do("POST", "/projects", `{"name":"Combat","parent_id":"project_000004","goal":"Fights between boats."}`, http.StatusCreated)
	if combat["takes_chats"] != true || combat["chat_scope"] != "" {
		t.Errorf("a new project = %v", combat)
	}
	c.do("POST", "/session-filings/run", `{}`, http.StatusOK)
	if prompt := bridge.prompts["a level"]; !strings.Contains(prompt, "## In no area\n\n- project_000001: Chat UI. The chat sidebar and composer.\n\n## Boat game\n\n"+
		"- project_000006: Combat. Fights between boats.\n- project_000005: World. Levels, islands and weather.\n\n# The chat") {
		t.Errorf("the homes the model was shown = %s", prompt)
	}
	if links := linksOfSession(c, "br_level"); len(links) != 1 || links[0].(map[string]any)["project_id"] != "project_000005" {
		t.Errorf("links = %v", links)
	}

	link := `{"entity_type":"session","entity_ref":"br_level","created_by":"principal_000001"}`
	c.do("POST", "/projects/project_000004/links", link, http.StatusBadRequest)
	filing := filingsBySession(t, c, "")["br_level"]["id"].(string)
	c.do("POST", "/session-filings/"+filing+"/accept", `{"project_id":"project_000004"}`, http.StatusBadRequest)
	// It still owns everything else a project can.
	c.do("POST", "/projects/project_000004/links", `{"entity_type":"repo","entity_ref":"15"}`, http.StatusCreated)
	c.do("PATCH", "/projects/project_000004", `{"takes_chats":true,"changed_by":"test"}`, http.StatusOK)
	c.do("POST", "/projects/project_000004/links", link, http.StatusCreated)
	c.do("PATCH", "/projects/project_000004", `{"takes_chats":"yes"}`, http.StatusBadRequest)
	changes := c.do("GET", "/projects/project_000004/changes", "", http.StatusOK)["changes"].([]any)
	if change := changes[len(changes)-1].(map[string]any); change["field"] != "takes_chats" || change["old_value"] != "false" || change["new_value"] != "true" {
		t.Errorf("the recorded change = %v", change)
	}
}

func TestAProposalIsDecidedByAPersonOrClosedByADirectFiling(t *testing.T) {
	bridge := &fakeBridge{
		chats: []fakeChat{
			{id: "br_a", name: "chat a", goal: "Something unclear.", updatedAgo: time.Minute},
			{id: "br_b", name: "chat b", goal: "Something else unclear.", updatedAgo: time.Minute},
			{id: "br_c", name: "chat c", goal: "A third unclear thing.", updatedAgo: time.Minute},
		},
		verdicts: map[string]string{
			"chat a": `{"project_id":"","confidence":0,"why":"No home covers it."}`,
			"chat b": `{"project_id":"","confidence":0,"why":"No home covers it."}`,
			"chat c": `{"project_id":"","confidence":0,"why":"No home covers it."}`,
		},
	}
	c, _ := newSessionFilerClient(t, bridge)
	c.do("POST", "/session-filings/run", `{"since_days":7,"limit":10}`, http.StatusOK)
	filings := filingsBySession(t, c, "?status=proposed")
	if len(filings) != 3 {
		t.Fatalf("proposals = %v", filings)
	}

	// A proposal with no project needs the person to name one.
	a := filings["br_a"]["id"].(string)
	c.do("POST", "/session-filings/"+a+"/accept", `{"decided_by":"principal_000001"}`, http.StatusBadRequest)
	c.do("POST", "/session-filings/"+a+"/accept", `{"decided_by":"principal_000001","project_id":"project_000404"}`, http.StatusBadRequest)
	accepted := c.do("POST", "/session-filings/"+a+"/accept", `{"decided_by":"principal_000001","project_id":"project_000002"}`, http.StatusOK)
	if accepted["session_filing"].(map[string]any)["filed_project_id"] != "project_000002" {
		t.Errorf("accepted = %v", accepted)
	}

	// Dismissing leaves the session unfiled, and the filer does not ask again.
	b := filings["br_b"]["id"].(string)
	if dismissed := c.do("POST", "/session-filings/"+b+"/dismiss", `{"decided_by":"principal_000001"}`, http.StatusOK); dismissed["status"] != "dismissed" || dismissed["decided_by"] != "principal_000001" {
		t.Errorf("dismissed = %v", dismissed)
	}

	// Filing the session by hand closes the proposal for it.
	c.do("POST", "/projects/project_000002/links", `{"entity_type":"session","entity_ref":"br_c","created_by":"bridge-ui session header"}`, http.StatusCreated)
	if filing := filingsBySession(t, c, "?session_id=br_c")["br_c"]; filing["status"] != "superseded" || filing["decided_by"] != "bridge-ui session header" {
		t.Errorf("the proposal for a session filed by hand = %v", filing)
	}

	calls := len(bridge.modelCalls)
	report := c.do("POST", "/session-filings/run", `{}`, http.StatusOK)
	if len(report["judged"].([]any)) != 0 || len(bridge.modelCalls) != calls || report["already_judged"].(map[string]any)["dismissed"] != 1.0 || report["filed_by_others"] != 2.0 {
		t.Errorf("pass after the decisions = %v", report)
	}
	if links := linksOfSession(c, "br_b"); len(links) != 0 {
		t.Errorf("a dismissed session was filed: %v", links)
	}
}

func TestTheModelIsShownTheFirstAndLastMessagesAndNoPastedText(t *testing.T) {
	var responses []PersonResponse
	for index := range 40 {
		responses = append(responses, PersonResponse{Text: fmt.Sprintf("message %d", index)})
	}
	responses[0].Text = "look at this <pasted_content id=\"1\">a very\nlong log</pasted_content> " + strings.Repeat("a", 2000)
	responses[39].Text = strings.Repeat("z", 400)
	messages := messagesForTheFiler(responses)
	if len(messages) != filedMessagesShown {
		t.Fatalf("%d messages shown", len(messages))
	}
	if !strings.HasPrefix(messages[0], "look at this [pasted text] aaa") || strings.Contains(messages[0], "long log") || !strings.HasSuffix(messages[0], "a …[cut]") {
		t.Errorf("the first message = %q", messages[0])
	}
	if messages[len(messages)-1] != strings.Repeat("z", filedLaterMessageCharacters)+" …[cut]" {
		t.Errorf("the last message = %q", messages[len(messages)-1])
	}
	if short := messagesForTheFiler(responses[1:4]); strings.Join(short, ",") != "message 1,message 2,message 3" {
		t.Errorf("a short chat is shown as %v", short)
	}
}

func TestAWaitingProposalIsJudgedAgainOnceAProjectIsMadeThatMayFitIt(t *testing.T) {
	bridge := &fakeBridge{
		chats: []fakeChat{
			{id: "br_show", name: "game show site", goal: "Build a site for the game show.", updatedAgo: 100 * time.Hour},
			{id: "br_left", name: "left unfiled", goal: "Something a person said to leave.", updatedAgo: 100 * time.Hour},
		},
		verdicts: map[string]string{
			"game show site": `{"project_id":"","confidence":0,"why":"No project covers a game show site."}`,
			"left unfiled":   `{"project_id":"","confidence":0,"why":"No project covers it."}`,
		},
	}
	c, storeTime := newSessionFilerClient(t, bridge)
	*storeTime = bridge.now.Add(-3 * time.Hour)
	c.do("POST", "/session-filings/run", `{"since_days":7}`, http.StatusOK)
	proposals := filingsBySession(t, c, "?status=proposed")
	if len(proposals) != 2 {
		t.Fatalf("proposals = %v", proposals)
	}
	c.do("POST", "/session-filings/"+proposals["br_left"]["id"].(string)+"/dismiss", `{"decided_by":"principal_000001"}`, http.StatusOK)

	// With no new project, a later pass leaves the proposal waiting; both
	// chats are older than the pass's window.
	*storeTime = bridge.now.Add(-2 * time.Hour)
	calls := len(bridge.modelCalls)
	if report := c.do("POST", "/session-filings/run", `{}`, http.StatusOK); len(report["judged"].([]any)) != 0 || len(bridge.modelCalls) != calls {
		t.Errorf("pass with no new project = %v", report)
	}

	// The person makes the project that was missing. The next pass judges
	// the waiting proposal again, though its chat is older than the window,
	// and leaves the dismissed one alone.
	c.do("POST", "/projects", `{"name":"Game show","goal":"A site that runs a game show night."}`, http.StatusCreated)
	bridge.lock.Lock()
	bridge.projectIDsTheModelMayPick = ",project_000001,project_000004,project_000002"
	bridge.verdicts["game show site"] = `{"project_id":"project_000004","confidence":0.95,"why":"The goal names the game show site."}`
	bridge.lock.Unlock()
	*storeTime = bridge.now.Add(-time.Hour)
	report := c.do("POST", "/session-filings/run", `{}`, http.StatusOK)
	if judged := report["judged"].([]any); len(judged) != 1 || judged[0].(map[string]any)["status"] != "filed" || judged[0].(map[string]any)["filed_project_id"] != "project_000004" {
		t.Fatalf("pass after the project was made = %v", report)
	}
	if old := c.do("GET", "/session-filings?status=superseded&session_id=br_show", "", http.StatusOK)["session_filings"].([]any); len(old) != 1 {
		t.Errorf("the proposal that was judged again = %v", old)
	}
	if links := c.do("GET", "/links?entity_type=session&entity_ref=br_left", "", http.StatusOK)["links"].([]any); len(links) != 0 {
		t.Errorf("a dismissed session was filed: %v", links)
	}

	// Nothing brings either back a second time.
	*storeTime = bridge.now
	calls = len(bridge.modelCalls)
	if report := c.do("POST", "/session-filings/run", `{}`, http.StatusOK); len(report["judged"].([]any)) != 0 || len(bridge.modelCalls) != calls {
		t.Errorf("pass after the proposal was settled = %v", report)
	}
}

func TestThePassNeverFilesUnderAProjectTheModelMadeUpAndStopsAtItsLimit(t *testing.T) {
	bridge := &fakeBridge{
		chats: []fakeChat{
			{id: "br_invented", name: "invented", goal: "Build a new thing.", updatedAgo: time.Minute},
			{id: "br_archived", name: "archived", goal: "Work on the old thing.", updatedAgo: 2 * time.Minute},
			{id: "br_odds", name: "odds", goal: "Anything.", updatedAgo: 3 * time.Minute},
			{id: "br_later", name: "later", goal: "Fix the sidebar.", updatedAgo: 4 * time.Minute},
		},
		verdicts: map[string]string{
			"invented": `{"project_id":"project_000099","confidence":0.99,"why":"It deserves a project of its own."}`,
			"archived": `{"project_id":"project_000003","confidence":0.99,"why":"The archived project."}`,
			"odds":     `{"project_id":"project_000001","confidence":7,"why":"Very sure."}`,
			"later":    `{"project_id":"project_000001","confidence":0.9,"why":"The goal names the sidebar."}`,
		},
	}
	c, _ := newSessionFilerClient(t, bridge)
	report := c.do("POST", "/session-filings/run", `{"limit":3}`, http.StatusBadGateway)
	if len(report["failed"].([]any)) != 3 || len(report["judged"].([]any)) != 0 || report["remaining"] != 1.0 {
		t.Errorf("report = %v", report)
	}
	if filings := c.do("GET", "/session-filings", "", http.StatusOK)["session_filings"].([]any); len(filings) != 0 {
		t.Errorf("a refused verdict was recorded: %v", filings)
	}
	if links := c.do("GET", "/links?entity_type=session", "", http.StatusOK)["links"].([]any); len(links) != 0 {
		t.Errorf("a refused verdict was filed: %v", links)
	}
	if projects := c.do("GET", "/projects?include_archived=true", "", http.StatusOK)["projects"].([]any); len(projects) != 3 {
		t.Errorf("the filer made a project: %v", projects)
	}

	c.do("POST", "/session-filings/run", `{"limit":0}`, http.StatusBadRequest)
	c.do("POST", "/session-filings/run", `{"since_days":9999}`, http.StatusBadRequest)
	c.do("POST", "/session-filings/run", `{"colour":"red"}`, http.StatusBadRequest)
}

func TestAPassIsRefusedWithoutAModelRoleAndWhileAnotherRuns(t *testing.T) {
	store := newTestStore(t)
	filer := &SessionFiler{Store: store, Owners: &Owners{}, UnsureBelowConfidence: 0.8, Window: time.Hour, SessionsPerPass: 5}
	if _, err := filer.Run(t.Context(), SessionFilerRunRequest{}); err == nil || !strings.Contains(err.Error(), "projects.session_filer.model_role") {
		t.Errorf("a pass with no model role: %v", err)
	}
	filer.ModelRole = "balanced"
	filer.running.Lock()
	if _, err := filer.Run(t.Context(), SessionFilerRunRequest{}); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Errorf("a second pass while one runs: %v", err)
	}
	filer.running.Unlock()

	for _, bad := range []*SessionFiler{
		{UnsureBelowConfidence: 0, Window: time.Hour, SessionsPerPass: 5},
		{UnsureBelowConfidence: 1.5, Window: time.Hour, SessionsPerPass: 5},
		{UnsureBelowConfidence: 0.8, Window: 0, SessionsPerPass: 5},
		{UnsureBelowConfidence: 0.8, Window: time.Hour, SessionsPerPass: 0},
		{UnsureBelowConfidence: 0.8, Window: time.Hour, SessionsPerPass: 5, QuietBeforeFilingWithoutABrief: -time.Minute},
	} {
		if err := bad.Validate(); err == nil {
			t.Errorf("settings %+v were accepted", bad)
		}
	}
	if err := filer.Validate(); err != nil {
		t.Errorf("good settings were refused: %v", err)
	}
}

func TestTheFilerFilesOnlyChatsAPersonHasThroughTheBridge(t *testing.T) {
	chat := BridgeSession{Type: "interactive", Purpose: "chat", Origin: "frontend"}
	if reason := sessionFilerSkipReason(chat); reason != "" {
		t.Errorf("a chat is skipped: %s", reason)
	}
	for name, change := range map[string]func(*BridgeSession){
		"an autoworker":        func(session *BridgeSession) { session.Type, session.Purpose = "autonomous", "autoworker" },
		"a subagent":           func(session *BridgeSession) { session.Type, session.Purpose = "system", "subagent" },
		"a voice command":      func(session *BridgeSession) { session.Purpose = "voice" },
		"a discovered session": func(session *BridgeSession) { session.Origin = "discovery" },
		"a managed session":    func(session *BridgeSession) { session.ManagerSessionID = "br_1" },
	} {
		session := chat
		change(&session)
		if sessionFilerSkipReason(session) == "" {
			t.Errorf("%s is filed", name)
		}
	}
}
