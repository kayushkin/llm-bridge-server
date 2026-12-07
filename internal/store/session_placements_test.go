package store

import (
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

func TestSessionPlacementsRoundTripAndReplaceAnOrphan(t *testing.T) {
	s := testStore(t)
	decidedAt := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	placement := msg.SessionPlacement{SessionID: "br_1", InstanceID: "inst_pc", MachineID: "m_pc", MachineName: "pc",
		Needs: []msg.PlacementNeed{msg.PlacementNeedRust}, DecidedBy: msg.PlacementDecidedByServer, Reason: "it needs rust",
		Candidates: []msg.PlacementCandidate{{MachineID: "m_pc", MachineName: "pc", InstanceID: "inst_pc", Eligible: true, Reason: "could take it"}},
		DecidedAt:  decidedAt}
	if err := s.RecordSessionPlacement(placement); err != nil {
		t.Fatal(err)
	}
	read, found, err := s.SessionPlacementOf("br_1")
	if err != nil || !found {
		t.Fatalf("found=%v err=%v", found, err)
	}
	if read.InstanceID != "inst_pc" || len(read.Needs) != 1 || len(read.Candidates) != 1 || !read.DecidedAt.Equal(decidedAt) {
		t.Fatalf("read back %+v", read)
	}

	placement.InstanceID = "inst_server"
	if err := s.RecordSessionPlacement(placement); err != nil {
		t.Fatalf("a create retried after a failed one must replace its orphaned placement: %v", err)
	}
	if read, _, err := s.SessionPlacementOf("br_1"); err != nil || read.InstanceID != "inst_server" {
		t.Fatalf("after the retry: %+v %v", read, err)
	}

	if _, found, err := s.SessionPlacementOf("br_never_placed"); err != nil || found {
		t.Fatalf("an unplaced session: found=%v err=%v", found, err)
	}
	if err := s.RecordSessionPlacement(msg.SessionPlacement{SessionID: "br_2"}); err == nil {
		t.Fatal("a placement with no instance must be refused")
	}
}

func TestPlaceSessionByFirstMessageMovesAWaitingSessionOnce(t *testing.T) {
	s := testStore(t)
	if err := s.CreateSession(&Session{SessionID: "br_waits", Harness: "claude_code", InstanceID: "inst_server", State: "idle"}); err != nil {
		t.Fatal(err)
	}
	held := msg.SessionPlacement{SessionID: "br_waits", InstanceID: "inst_server", MachineID: "m_server", MachineName: "server",
		Needs: []msg.PlacementNeed{}, DecidedBy: msg.PlacementDecidedByServer, Reason: "no needs", Candidates: []msg.PlacementCandidate{},
		DecidedAt: time.Now().UTC(), AwaitingFirstMessage: true}
	if err := s.RecordSessionPlacement(held); err != nil {
		t.Fatal(err)
	}
	decided := held
	decided.AwaitingFirstMessage = false
	decided.InstanceID, decided.MachineID, decided.MachineName = "inst_pc", "m_pc", "pc"
	decided.DecidedBy = msg.PlacementDecidedByFirstMessage
	moved, err := s.PlaceSessionByFirstMessage(decided)
	if err != nil || !moved {
		t.Fatalf("moved=%v err=%v", moved, err)
	}
	session, err := s.GetSession("br_waits")
	if err != nil || session.InstanceID != "inst_pc" {
		t.Fatalf("session after the move: %+v %v", session, err)
	}
	if read, _, err := s.SessionPlacementOf("br_waits"); err != nil || read.AwaitingFirstMessage || read.DecidedBy != msg.PlacementDecidedByFirstMessage {
		t.Fatalf("placement after the move: %+v %v", read, err)
	}

	decided.InstanceID = "inst_media"
	moved, err = s.PlaceSessionByFirstMessage(decided)
	if err != nil || moved {
		t.Fatalf("a second placement must change nothing: moved=%v err=%v", moved, err)
	}
	if session, _ := s.GetSession("br_waits"); session.InstanceID != "inst_pc" {
		t.Fatalf("the second placement moved the session to %s", session.InstanceID)
	}
	decided.AwaitingFirstMessage = true
	if _, err := s.PlaceSessionByFirstMessage(decided); err == nil {
		t.Fatal("a placement that still says it waits must be refused")
	}
}
