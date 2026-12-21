package projects

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func decisionIDs(decisions []any) string {
	var ids []string
	for _, decision := range decisions {
		ids = append(ids, decision.(map[string]any)["id"].(string))
	}
	return strings.Join(ids, ",")
}

func TestADecisionIsRecordedCheckedListedAndReversed(t *testing.T) {
	// Keep the decisions and their reversal inside the 90-day activity window.
	store, owners := newTestStore(t), fakeOwners(t)
	store.now = func() time.Time { return time.Unix(1790000300, 0) }
	owners.Clock = store.now
	c := newClientWithOwners(t, store, owners)
	c.do("POST", "/projects", `{"name":"Messaging"}`, http.StatusCreated)
	c.do("POST", "/projects", `{"name":"Signal","parent_id":"project_000001"}`, http.StatusCreated)
	c.do("POST", "/projects", `{"name":"Billing"}`, http.StatusCreated)
	c.do("POST", "/projects/project_000002/goals", `{"statement":"Read Signal"}`, http.StatusCreated)

	byOrchestrator := c.do("POST", "/decisions", `{"question":" Which library? ","answer":"signal-cli","why":"It is maintained","decider_kind":"orchestrator",
		"decided_by":"br_1790000000000000001","goal_id":"goal_000001","decided_at":1790000000,"recorded_by":"test"}`, http.StatusCreated)
	if byOrchestrator["id"] != "decision_000001" || byOrchestrator["question"] != "Which library?" || byOrchestrator["project_id"] != "project_000002" ||
		byOrchestrator["state"] != "stands" || byOrchestrator["decided_at"] != 1790000000.0 {
		t.Fatalf("orchestrator's decision = %v, want it filed under its goal's project", byOrchestrator)
	}
	c.do("POST", "/decisions", `{"question":"Ship it?","answer":"Yes","decider_kind":"person","project_id":"project_000001","decided_at":1790000100}`, http.StatusCreated)
	c.do("POST", "/decisions", `{"question":"Which bank?","answer":"Any","decider_kind":"person","project_id":"project_000003","decided_at":1790000200}`, http.StatusCreated)

	for body, why := range map[string]string{
		`{"question":"q","answer":"a","decider_kind":"orchestrator","project_id":"project_000001"}`:                   "an orchestrator's decision without decided_by",
		`{"question":"q","answer":"a","decider_kind":"robot","project_id":"project_000001"}`:                          "an unknown decider kind",
		`{"question":"q","answer":"a","decider_kind":"person"}`:                                                       "a decision that names no session, project or goal",
		`{"question":" ","answer":"a","decider_kind":"person","project_id":"project_000001"}`:                         "a blank question",
		`{"question":"q","answer":"a","decider_kind":"person","project_id":"project_000003","goal_id":"goal_000001"}`: "a goal of another project",
		`{"question":"q","answer":"a","decider_kind":"person","project_id":"project_000099"}`:                         "an unknown project",
		`{"question":"q","answer":"a","decider_kind":"person","project_id":"project_000001","source_type":"signal"}`:  "a source type with no ref",
		`{"question":"q","answer":"a","decider_kind":"person","project_id":"project_000001","colour":"red"}`:          "an unknown field",
	} {
		recorder := httptest.NewRecorder()
		c.mux.ServeHTTP(recorder, httptest.NewRequest("POST", "/decisions", strings.NewReader(body)))
		if recorder.Code != http.StatusBadRequest {
			t.Errorf("%s: POST /decisions = %d, want 400: %s", why, recorder.Code, recorder.Body)
		}
	}
	// The deciding session is checked with the bridge.
	recorder := httptest.NewRecorder()
	c.mux.ServeHTTP(recorder, httptest.NewRequest("POST", "/decisions", strings.NewReader(
		`{"question":"q","answer":"a","decider_kind":"orchestrator","decided_by":"br_unknown","project_id":"project_000001"}`)))
	if recorder.Code == http.StatusCreated {
		t.Errorf("a decision by a session the bridge does not know was recorded: %s", recorder.Body)
	}

	if listed := decisionIDs(c.do("GET", "/decisions?project_id=project_000001", "", http.StatusOK)["decisions"].([]any)); listed != "decision_000002" {
		t.Errorf("project_000001's decisions = %s, want only its own", listed)
	}
	if listed := decisionIDs(c.do("GET", "/decisions?project_id=project_000001&include_sub_projects=true", "", http.StatusOK)["decisions"].([]any)); listed != "decision_000002,decision_000001" {
		t.Errorf("project_000001's decisions with its sub-projects = %s, newest first", listed)
	}
	if listed := decisionIDs(c.do("GET", "/decisions?decided_by_an_orchestrator=true", "", http.StatusOK)["decisions"].([]any)); listed != "decision_000001" {
		t.Errorf("decisions by an orchestrator = %s", listed)
	}
	c.do("GET", "/decisions?include_sub_projects=true", "", http.StatusBadRequest)
	c.do("GET", "/decisions?decider_kind=person&decided_by_an_orchestrator=true", "", http.StatusBadRequest)
	c.do("GET", "/decisions?project_id=project_000099", "", http.StatusNotFound)

	c.do("POST", "/decisions/decision_000002/reverse", `{"reversed_by":"test"}`, http.StatusBadRequest)
	reversed := c.do("POST", "/decisions/decision_000002/reverse", `{"reversed_by":"test","because":"Not ready"}`, http.StatusOK)
	if reversed["state"] != "reversed" || reversed["reversed_because"] != "Not ready" || reversed["reversed_at"] == 0.0 {
		t.Errorf("reversed decision = %v", reversed)
	}
	c.do("POST", "/decisions/decision_000002/reverse", `{"reversed_by":"test","because":"again"}`, http.StatusConflict)
	if got := c.do("GET", "/decisions/decision_000002", "", http.StatusOK); got["state"] != "reversed" {
		t.Errorf("GET of the reversed decision = %v", got)
	}
	c.do("GET", "/decisions/decision_000099", "", http.StatusNotFound)

	// The rollup carries only decisions that stand; its count covers reversed ones too.
	rollup := c.do("GET", "/projects/project_000001/rollup", "", http.StatusOK)
	if decisions := rollup["decisions"].([]any); len(decisions) != 0 {
		t.Errorf("rollup decisions = %v, want none: the only one of project_000001 was reversed", decisions)
	}
	activity := c.do("GET", "/projects/project_000001/activity?days=90", "", http.StatusOK)
	var kinds []string
	for _, event := range activity["events"].([]any) {
		if kind := event.(map[string]any)["kind"].(string); strings.HasPrefix(kind, "decision_") {
			kinds = append(kinds, kind)
		}
	}
	if strings.Join(kinds, ",") != "decision_reversed,decision_recorded" && strings.Join(kinds, ",") != "decision_recorded,decision_reversed" {
		t.Errorf("project_000001's decision activity = %v, want one recorded and one reversed", kinds)
	}
}

func TestTheCapturePassRecordsAnsweredQuestionsOnce(t *testing.T) {
	now := time.Now()
	resolved := now.Add(-time.Hour).UTC().Format(time.RFC3339)
	old := now.Add(-30 * 24 * time.Hour).UTC().Format(time.RFC3339)
	bridge := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/signals":
			if request.URL.Query().Get("kind") != "question" || request.URL.Query().Get("state") != "answered" {
				http.Error(writer, "unexpected query "+request.URL.RawQuery, http.StatusBadRequest)
				return
			}
			writer.Write([]byte(`[
				{"id":"sig_2","session_id":"br_1","title":"Deploy now?","answer":{"option":"Yes","text":"after lunch"},"created_at":"` + resolved + `","resolved_at":"` + resolved + `"},
				{"id":"sig_1","session_id":"br_1","title":"Old question","answer":{"option":"No"},"created_at":"` + old + `","resolved_at":"` + old + `"}]`))
		case "/session-briefs":
			if request.URL.Query().Get("updated_since") == "" {
				http.Error(writer, "unexpected query "+request.URL.RawQuery, http.StatusBadRequest)
				return
			}
			writer.Write([]byte(`[{"loose_ends":[
				{"id":"le_1","session_id":"br_2","text":"Keep the old page?","context":"It has no traffic","state":"answered","resolution":"Delete it","resolved_at":"` + resolved + `"},
				{"id":"le_2","session_id":"br_2","text":"Still open","state":"open"}]}]`))
		default:
			http.NotFound(writer, request)
		}
	}))
	t.Cleanup(bridge.Close)
	store := newTestStore(t)
	capture := &DecisionCapture{Store: store, Owners: &Owners{Bridge: httpOwners{client: bridge.Client(), url: bridge.URL}}}

	report, err := capture.Run(context.Background(), DecisionCaptureRunRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if report.AnsweredSignals != 1 || report.AnsweredLooseEnds != 1 || report.AlreadyRecorded != 0 || len(report.Recorded) != 2 {
		encoded, _ := json.Marshal(report)
		t.Fatalf("first pass = %s, want the recent signal and loose end recorded", encoded)
	}
	signal := report.Recorded[0]
	if signal.Question != "Deploy now?" || signal.Answer != "Yes\nafter lunch" || signal.DeciderKind != DeciderPerson || signal.DecidedBy != "" ||
		signal.SourceType != DecisionSourceSignal || signal.SourceRef != "sig_2" || signal.SessionID != "br_1" || signal.RecordedBy != DecisionCaptureRecordedBy {
		t.Errorf("decision from the signal = %+v", signal)
	}
	if looseEnd := report.Recorded[1]; looseEnd.Question != "Keep the old page?\nIt has no traffic" || looseEnd.Answer != "Delete it" || looseEnd.SourceRef != "le_1" {
		t.Errorf("decision from the loose end = %+v", looseEnd)
	}

	again, err := capture.Run(context.Background(), DecisionCaptureRunRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if again.AlreadyRecorded != 2 || len(again.Recorded) != 0 {
		t.Errorf("second pass = %+v, want both found already recorded", again)
	}
	if _, err := capture.Run(context.Background(), DecisionCaptureRunRequest{SinceDays: MaximumDecisionCaptureDays + 1}); err == nil {
		t.Error("a pass over more than the maximum window ran")
	}
}
