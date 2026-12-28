package rules

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"
)

// variedSessions are sessions that differ in every field a condition may test, with
// each field also absent and null once.
func variedSessions() []SubjectObservation {
	snapshots := []string{
		`{"session_id":"plain","state":"completed","purpose":"chat","folder_name":"Work","harness":"claude_code","origin":"user","type":"chat","status":{"reason":"turn_ended"}}`,
		`{"session_id":"archived","state":"completed","purpose":"autoworker","folder_name":"Archive","harness":"codex","origin":"scheduler","type":"job","status":{"reason":"idle_reaped"}}`,
		`{"session_id":"bare","state":"idle"}`,
		`{"session_id":"nulls","state":"idle","purpose":null,"folder_name":null,"harness":null,"origin":null,"type":null,"status":null}`,
		`{"session_id":"quoted","state":"error","purpose":"it's \"odd\"","folder_name":"Café \\ 猫","harness":"codex","origin":"","type":"chat","status":{"reason":""}}`,
	}
	observations := make([]SubjectObservation, len(snapshots))
	for i, raw := range snapshots {
		var read SessionSnapshot
		if err := json.Unmarshal([]byte(raw), &read); err != nil {
			panic(err)
		}
		observations[i] = SubjectObservation{Type: SubjectTypeSession, ID: read.SessionID, State: read.State, Snapshot: json.RawMessage(raw)}
	}
	return observations
}

func subjectIDs(subjects []Subject) []string {
	ids := make([]string, len(subjects))
	for i, subject := range subjects {
		ids[i] = subject.ID
	}
	slices.Sort(ids)
	return ids
}

func undecided(t *testing.T, s *Store, revision RuleRevision) []string {
	t.Helper()
	subjects, err := s.UndecidedSubjects(SubjectTypeSession, revision)
	if err != nil {
		t.Fatal(err)
	}
	return subjectIDs(subjects)
}

// The query and EvaluateSession must agree on every field condition: a session the
// query leaves out is one no rule ever looks at.
func TestUndecidedSubjectsAreExactlyThoseTheFieldConditionsAllow(t *testing.T) {
	s := newTestStore(t)
	subjects, err := s.ObserveSubjects(variedSessions())
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range SessionFields {
		values := map[string]bool{"": true, "nowhere": true}
		for _, subject := range subjects {
			snapshot, err := ParseSessionSnapshot(subject.Snapshot)
			if err != nil {
				t.Fatal(err)
			}
			value, err := snapshot.Field(field)
			if err != nil {
				t.Fatal(err)
			}
			values[value] = true
		}
		for value := range maps.Keys(values) {
			for _, kind := range []string{ConditionFieldIn, ConditionFieldNotIn} {
				definition := Definition{Conditions: []Condition{{Kind: kind, Field: field, Values: []string{value, "another"}}}}
				var matched []Subject
				for _, subject := range subjects {
					decision, err := EvaluateSession(context.Background(), definition, subject, time.Now(), &fakeFacts{})
					if err != nil {
						t.Fatal(err)
					}
					if decision.Matched {
						matched = append(matched, subject)
					}
				}
				if got, want := undecided(t, s, RuleRevision{ID: "rule_revision_000001", Definition: definition}), subjectIDs(matched); !slices.Equal(got, want) {
					t.Errorf("%s %s %q: the query finds %v, evaluation matches %v", field, kind, value, got, want)
				}
			}
		}
	}
}

// A condition the query cannot test must leave the subject in, for EvaluateSession.
func TestUndecidedSubjectsKeepsWhatOnlyEvaluationCanDecide(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.ObserveSubjects(variedSessions()); err != nil {
		t.Fatal(err)
	}
	definition := Definition{Conditions: []Condition{
		{Kind: ConditionUpdatedBefore, Age: "30m"},
		{Kind: ConditionSessionTagAbsent, Tag: "settled"},
		{Kind: ConditionLinkedCardInColumn, BoardID: testBoard, ColumnID: testInProgress},
	}}
	if got := undecided(t, s, RuleRevision{ID: "rule_revision_000001", Definition: definition}); len(got) != len(variedSessions()) {
		t.Fatalf("want every session, got %v", got)
	}
}

func TestADecidedSubjectIsUndecidedAgainOnlyInANewStateEpisode(t *testing.T) {
	s := newTestStore(t)
	rule, err := s.CreateRule("tidy", "", SourceSession, testAdmin)
	if err != nil {
		t.Fatal(err)
	}
	definition := `{"conditions":[{"kind":"field_in","field":"state","values":["completed"]},{"kind":"updated_before","age":"30m"}],"effects":[{"kind":"add_session_tag","tag":"x"}]}`
	var revisions []RuleRevision
	for range 2 {
		revision, err := s.AddRevision(rule.ID, json.RawMessage(definition), "", testAdmin)
		if err != nil {
			t.Fatal(err)
		}
		revisions = append(revisions, *revision)
	}
	observe := func(state string) Subject {
		t.Helper()
		stored, err := s.ObserveSubjects([]SubjectObservation{{Type: SubjectTypeSession, ID: "s1", State: state, Snapshot: session("s1", state, "", "2026-10-19T10:00:00Z")}})
		if err != nil {
			t.Fatal(err)
		}
		return stored[0]
	}
	expect := func(when string, revision RuleRevision, want ...string) {
		t.Helper()
		if got := undecided(t, s, revision); fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("%s: undecided %v, want %v", when, got, want)
		}
	}
	subject := observe("completed")
	expect("before a run", revisions[0], "s1")
	if err := s.RecordRun(&Run{RuleID: rule.ID, RuleRevisionID: revisions[0].ID, SubjectType: subject.Type, SubjectID: subject.ID,
		TriggerKey: subject.TriggerKey(), Mode: ModeShadow, Cause: CauseSweep, Facts: json.RawMessage(`{}`), Outcome: OutcomeShadowed, DecidedAt: 1}); err != nil {
		t.Fatal(err)
	}
	expect("after a run", revisions[0])
	expect("another revision has its own runs", revisions[1], "s1")
	observe("completed")
	expect("a frame in the same state", revisions[0])
	observe("idle")
	expect("outside the rule's states", revisions[0])
	observe("completed")
	expect("back in the state", revisions[0], "s1")
}
