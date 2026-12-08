package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/db"
)

func send(t *testing.T, srv *Server, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, httptest.NewRequest(method, path, bytes.NewBufferString(body)))
	return w
}

const triggeredJobBody = `{"name":"discord DMs","type":"agent","agent":"claude-code",
	"prompt":"{{.sender_display_name}} wrote: {{.body}}",
	"event_trigger":{"message_kind":"chat_message_received","conditions":[
		{"field":"platform","equals":"discord"},{"field":"is_direct_message","equals":true}]}}`

func TestCreateAndClearAnEventTrigger(t *testing.T) {
	srv := setup(t, "")
	w := send(t, srv, http.MethodPost, "/api/jobs", triggeredJobBody)
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	var created db.Job
	json.Unmarshal(w.Body.Bytes(), &created)
	if created.EventTrigger == nil || len(created.EventTrigger.Conditions) != 2 || created.Schedule != "" {
		t.Fatalf("created %+v", created)
	}
	path := "/api/jobs/" + jsonNumber(created.ID)

	// Run now has no message to fill the prompt from.
	if w := send(t, srv, http.MethodPost, path+"/run", ""); w.Code != http.StatusConflict {
		t.Fatalf("run now: %d %s, want 409", w.Code, w.Body)
	}

	// Removing the trigger alone leaves a job that runs on nothing.
	if w := send(t, srv, http.MethodPatch, path, `{"event_trigger":null}`); w.Code != http.StatusBadRequest ||
		!strings.Contains(refusal(w), "schedule or event_trigger is required") {
		t.Fatalf("clear alone: %d %s", w.Code, w.Body)
	}
	// Swapping it for a schedule turns it into a cron job.
	w = send(t, srv, http.MethodPatch, path, `{"event_trigger":null,"schedule":"0 9 * * *","prompt":"good morning"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("swap for a schedule: %d %s", w.Code, w.Body)
	}
	var patched db.Job
	json.Unmarshal(w.Body.Bytes(), &patched)
	if patched.EventTrigger != nil || patched.Schedule != "0 9 * * *" {
		t.Fatalf("patched %+v", patched)
	}
}

func TestCreateRefusesATriggerThatCouldNotRun(t *testing.T) {
	srv := setup(t, "")
	cases := map[string]struct{ body, refusal string }{
		"both schedule and trigger": {
			`{"name":"j","type":"agent","agent":"a","prompt":"p","schedule":"* * * * *","event_trigger":{"message_kind":"chat_message_received"}}`,
			"not both"},
		"a shell job": {
			`{"name":"j","type":"shell","command":"echo","event_trigger":{"message_kind":"chat_message_received"}}`,
			"only for agent jobs"},
		"a misspelled key inside the trigger": {
			`{"name":"j","type":"agent","agent":"a","prompt":"p","event_trigger":{"message_kind":"chat_message_received","condition":[]}}`,
			`unknown field "condition"`},
		"a prompt naming a field the message lacks": {
			`{"name":"j","type":"agent","agent":"a","prompt":"{{.Body}}","event_trigger":{"message_kind":"chat_message_received"}}`,
			`no entry for key "Body"`},
	}
	for name, c := range cases {
		w := send(t, srv, http.MethodPost, "/api/jobs", c.body)
		if w.Code != http.StatusBadRequest || !strings.Contains(refusal(w), c.refusal) {
			t.Errorf("%s: %d %s, want 400 containing %q", name, w.Code, w.Body, c.refusal)
		}
	}
}

func TestPatchRefusesAMisspelledKeyInsideTheTrigger(t *testing.T) {
	srv := setup(t, "")
	w := send(t, srv, http.MethodPost, "/api/jobs", triggeredJobBody)
	var created db.Job
	json.Unmarshal(w.Body.Bytes(), &created)
	w = send(t, srv, http.MethodPatch, "/api/jobs/"+jsonNumber(created.ID), `{"event_trigger":{"message_knd":"chat_message_received"}}`)
	if w.Code != http.StatusBadRequest || !strings.Contains(refusal(w), `unknown field "message_knd"`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestEventTriggerMessageKindsListsTheFields(t *testing.T) {
	w := send(t, setup(t, ""), http.MethodGet, "/api/event-trigger-message-kinds", "")
	var kinds []eventTriggerMessageKind
	if err := json.Unmarshal(w.Body.Bytes(), &kinds); err != nil || w.Code != http.StatusOK {
		t.Fatalf("%d %s %v", w.Code, w.Body, err)
	}
	byName := map[string]eventTriggerMessageKind{}
	for _, kind := range kinds {
		byName[kind.MessageKind] = kind
	}
	fieldTypes := func(kind string) map[string]string {
		types := map[string]string{}
		for _, field := range byName[kind].Fields {
			types[field.Name] = field.Type
		}
		return types
	}
	if byName["chat_message_received"].IdempotencyField != "event_id" || byName["session_stopped_working"].IdempotencyField != "status_id" || byName["scheduler_run_finished"].IdempotencyField != "run_id" {
		t.Fatalf("kinds = %+v", kinds)
	}
	if types := fieldTypes("chat_message_received"); types["body"] != "string" || types["is_direct_message"] != "boolean" || types["timestamp"] != "time" {
		t.Fatalf("chat fields = %v", types)
	}
	if types := fieldTypes("scheduler_run_finished"); types["job_id"] != "number" || types["status"] != "string" {
		t.Fatalf("run fields = %v", types)
	}
}

// refusal is a 400 body's error and details, decoded.
func refusal(w *httptest.ResponseRecorder) string {
	var body APIError
	json.Unmarshal(w.Body.Bytes(), &body)
	return body.Error + " " + body.Details
}

func jsonNumber(id int64) string {
	encoded, _ := json.Marshal(id)
	return string(encoded)
}

// runFollower is the body of an agent job that runs after each run of the job
// it names.
func runFollower(name string, followedJobID int64) map[string]any {
	return map[string]any{"name": name, "type": "agent", "agent": "claude-code", "prompt": "run {{.run_id}} of {{.job_name}} ended {{.status}}",
		"event_trigger": map[string]any{"message_kind": "scheduler_run_finished", "conditions": []map[string]any{{"field": "job_id", "equals": followedJobID}}}}
}

// patchBody is a JSON body for send.
func patchBody(t *testing.T, body map[string]any) string {
	t.Helper()
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

// A chain of jobs, each run after the one before, is fine; a write that would
// close it into a ring is refused, whichever job it changes, since the jobs
// would start each other for ever.
func TestATriggerThatWouldStartJobsInARingIsRefused(t *testing.T) {
	srv := setup(t, "")
	first := createJob(t, srv, map[string]any{"name": "digest", "schedule": "0 8 * * *", "command": "echo digest"})
	second := createJob(t, srv, runFollower("after the digest", first.ID))
	third := createJob(t, srv, runFollower("after that", second.ID))

	// The first job turned into a follower of the third would close the ring.
	w := send(t, srv, http.MethodPatch, "/api/jobs/"+jsonNumber(first.ID), patchBody(t, map[string]any{"schedule": "", "type": "agent", "agent": "claude-code", "prompt": "after {{.job_name}}",
		"event_trigger": runFollower("digest", third.ID)["event_trigger"]}))
	if w.Code != http.StatusBadRequest || !strings.Contains(refusal(w), "start jobs in a ring") {
		t.Fatalf("closing the ring: %d %s, want 400 naming a ring", w.Code, w.Body)
	}
	// So would a job that follows its own runs.
	w = send(t, srv, http.MethodPatch, "/api/jobs/"+jsonNumber(second.ID), patchBody(t, map[string]any{"event_trigger": runFollower("", second.ID)["event_trigger"]}))
	if w.Code != http.StatusBadRequest || !strings.Contains(refusal(w), "start jobs in a ring") {
		t.Fatalf("following itself: %d %s, want 400 naming a ring", w.Code, w.Body)
	}
	// Moving the third to follow the first keeps a chain, and is fine.
	if w := send(t, srv, http.MethodPatch, "/api/jobs/"+jsonNumber(third.ID), patchBody(t, map[string]any{"event_trigger": runFollower("", first.ID)["event_trigger"]})); w.Code != http.StatusOK {
		t.Fatalf("a chain: %d %s", w.Code, w.Body)
	}
}

// A trigger may follow only a job that exists: one naming an id not yet given
// out could be closed into a ring by the job that later gets it.
func TestATriggerFollowingNoJobIsRefused(t *testing.T) {
	srv := setup(t, "")
	w := send(t, srv, http.MethodPost, "/api/jobs", patchBody(t, runFollower("after nothing", 4242)))
	if w.Code != http.StatusBadRequest || !strings.Contains(refusal(w), "job 4242, which does not exist") {
		t.Fatalf("%d %s, want 400 naming job 4242", w.Code, w.Body)
	}
}
