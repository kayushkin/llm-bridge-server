package store

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

func handoffOf(previous, next *Session, cause msg.SessionHandoffCause) (msg.SessionPlacement, SessionHandoffRecord) {
	placement := msg.SessionPlacement{SessionID: next.SessionID, InstanceID: next.InstanceID, MachineID: "m_2", MachineName: "laptop",
		Needs: []msg.PlacementNeed{}, DecidedBy: msg.PlacementDecidedByCaller, Reason: "handed off", Candidates: []msg.PlacementCandidate{}, DecidedAt: time.Now()}
	return placement, SessionHandoffRecord{CarriedContext: "what was said", SessionHandoff: msg.SessionHandoff{
		SessionID: next.SessionID, Cause: cause, ThroughEventID: 41, FromWorkingDir: "/work/a", ToWorkingDir: next.WorkingDir,
		From:                   msg.SessionRunsOn{Harness: msg.Harness(previous.Harness), InstanceID: previous.InstanceID, MachineName: "server", Model: "model-a"},
		To:                     msg.SessionRunsOn{Harness: msg.Harness(next.Harness), InstanceID: next.InstanceID, MachineName: "laptop", Model: "model-b"},
		RequestedByPrincipalID: "principal_000001",
	}}
}

func TestHandOffSessionMovesTheRowAndKeepsWhatItLeft(t *testing.T) {
	s := testStore(t)
	previous := &Session{SessionID: "br_1", Harness: "claude_code", InstanceID: "inst_a", State: "error", HarnessSessionID: "conversation-a",
		ParentID: "conversation-parent", HarnessConfig: json.RawMessage(`{"model":"model-a"}`)}
	if err := s.CreateSession(previous); err != nil {
		t.Fatal(err)
	}
	next := *previous
	next.Harness, next.InstanceID, next.HarnessSessionID, next.WorkingDir = "codex", "inst_b", "", "/work/b"
	next.HarnessConfig = json.RawMessage(`{"model":"model-b"}`)
	placement, handoff := handoffOf(previous, &next, msg.SessionHandoffUsageLimit)
	stored, err := s.HandOffSession(previous, &next, placement, handoff)
	if err != nil {
		t.Fatal(err)
	}
	if stored.ID != "session_handoff_000001" || stored.FromHarnessSessionID != "conversation-a" || stored.From.Model != "model-a" ||
		stored.To.Harness != msg.HarnessCodex || stored.CarriedContext != "what was said" || stored.ThroughEventID != 41 {
		t.Fatalf("stored %+v", stored)
	}
	row, err := s.GetSession("br_1")
	if err != nil {
		t.Fatal(err)
	}
	if row.Harness != "codex" || row.InstanceID != "inst_b" || row.HarnessSessionID != "" || row.ParentID != "" || row.WorkingDir != "/work/b" ||
		string(row.HarnessConfig) != `{"model":"model-b"}` {
		t.Fatalf("the row after the handoff: %+v", row)
	}
	if read, found, err := s.SessionPlacementOf("br_1"); err != nil || !found || read.InstanceID != "inst_b" {
		t.Fatalf("a session with no placement gets one: %+v %v %v", read, found, err)
	}

	if _, err := s.HandOffSession(previous, &next, placement, handoff); !errors.Is(err, ErrSessionChangedBeforeHandoff) {
		t.Fatalf("a second handoff decided from the old row: %v", err)
	}
	if handoffs, err := s.SessionHandoffs("br_1"); err != nil || len(handoffs) != 1 {
		t.Fatalf("handoffs %+v %v", handoffs, err)
	}
	if handoffs, err := s.SessionHandoffs("br_other"); err != nil || len(handoffs) != 0 {
		t.Fatalf("another session's handoffs %+v %v", handoffs, err)
	}

	sessionID, inserted, err := s.UpsertDiscoveredSession("conversation-a", "", "a title", "claude_code", "inst_a", "", "", time.Now(), time.Now())
	if err != nil || inserted || sessionID != "br_1" {
		t.Fatalf("the conversation it left was found on disk: %q inserted=%v %v", sessionID, inserted, err)
	}
	if after, err := s.GetSession("br_1"); err != nil || after.InstanceID != "inst_b" || after.HarnessSessionID != "" {
		t.Fatalf("finding the conversation it left changed the row: %+v %v", after, err)
	}

	if err := s.DeleteSession("br_1"); err != nil {
		t.Fatalf("delete a handed-off session: %v", err)
	}
	if _, left, err := s.SessionThatLeftHarnessSession("conversation-a"); err != nil || left {
		t.Fatalf("a deleted session's handoffs: left=%v %v", left, err)
	}
}

func TestHandOffSessionRefusesAMismatchedPlacement(t *testing.T) {
	s := testStore(t)
	previous := &Session{SessionID: "br_1", Harness: "claude_code", InstanceID: "inst_a", State: "idle"}
	if err := s.CreateSession(previous); err != nil {
		t.Fatal(err)
	}
	next := *previous
	next.InstanceID = "inst_b"
	placement, handoff := handoffOf(previous, &next, msg.SessionHandoffRequested)
	placement.InstanceID = "inst_c"
	if _, err := s.HandOffSession(previous, &next, placement, handoff); err == nil {
		t.Fatal("a placement on another instance must be refused")
	}
	if row, err := s.GetSession("br_1"); err != nil || row.InstanceID != "inst_a" {
		t.Fatalf("a refused handoff moved the row: %+v %v", row, err)
	}
}
