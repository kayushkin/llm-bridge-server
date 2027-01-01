package store

import (
	"context"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

func TestTeamSessionsAreTheOpenOnesAndTheOnesPutAwayLately(t *testing.T) {
	s := testStore(t)
	for _, session := range []Session{
		{SessionID: "br_lead", Type: msg.SessionTypeInteractive, Purpose: "chat", DisplayName: "The lead"},
		{SessionID: "br_fork", Type: msg.SessionTypeInteractive, Purpose: "chat", ForkedFromSessionID: "br_lead"},
		{SessionID: "br_button", Type: msg.SessionTypeInteractive, Purpose: "chat"},
		{SessionID: "br_worker", Type: msg.SessionTypeAutonomous, Purpose: "delegate", ManagerSessionID: "br_lead"},
		{SessionID: "br_job", Type: msg.SessionTypeAutonomous, Purpose: "scheduled"},
		{SessionID: "br_away", Type: msg.SessionTypeInteractive, Purpose: "chat"},
		{SessionID: "br_account_chat", Type: msg.SessionTypeInteractive, Purpose: AccountChatPurpose},
		{SessionID: "br_account_reply", Type: msg.SessionTypeAutonomous, Purpose: AccountAgentPurpose, ManagerSessionID: "br_account_chat"},
		{SessionID: "br_long_away", Type: msg.SessionTypeInteractive, Purpose: "chat"},
	} {
		session.Harness, session.InstanceID, session.State = "claude_code", "inst_a", "idle"
		if err := s.CreateSession(&session); err != nil {
			t.Fatal(err)
		}
	}
	for _, sessionID := range []string{"br_away", "br_long_away"} {
		if err := s.SetSessionFolder(sessionID, ArchiveFolder); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.Exec(`UPDATE sessions SET updated_at = now() - interval '30 days' WHERE bridge_id IN ('br_long_away', 'br_lead')`); err != nil {
		t.Fatal(err)
	}
	for _, offered := range []struct{ kind, result string }{{"new_session_and_send", "br_button"}, {"new_session_and_send", ""}, {"fork_and_send", "br_fork"}} {
		if _, err := s.db.Exec(`INSERT INTO session_actions (session_id, label, type, command, state, offered_at, result_session_id) VALUES ('br_lead', 'Start', $1, 'x', 'succeeded', now(), $2)`,
			offered.kind, offered.result); err != nil {
			t.Fatal(err)
		}
	}
	for id, state := range map[string]msg.SignalState{"br_fork": msg.SignalStateOpen, "br_lead": msg.SignalStateAnswered} {
		if err := s.CreateSignal(&Signal{ID: "sig_" + id, SessionID: id, Kind: msg.SignalKindQuestion, Source: "turn_end", Surface: "web", Title: "Which one?", State: state}); err != nil {
			t.Fatal(err)
		}
	}
	sessions, err := s.TeamSessions(context.Background(), time.Now().Add(-14*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]TeamSession{}
	for _, session := range sessions {
		got[session.SessionID] = session
	}
	if len(got) != 5 || got["br_job"].SessionID != "" || got["br_long_away"].SessionID != "" {
		t.Errorf("sessions: %+v", got)
	}
	if lead := got["br_lead"]; lead.DisplayName != "The lead" || lead.HasOpenQuestion || lead.InstanceID != "inst_a" || lead.State != "idle" {
		t.Errorf("lead: %+v", lead)
	}
	if got["br_fork"].ForkedFromSessionID != "br_lead" || got["br_fork"].StartedByButtonInSessionID != "" || !got["br_fork"].HasOpenQuestion {
		t.Errorf("fork: %+v", got["br_fork"])
	}
	if got["br_button"].StartedByButtonInSessionID != "br_lead" || got["br_worker"].ManagerSessionID != "br_lead" || got["br_away"].FolderName != ArchiveFolder {
		t.Errorf("button %+v, worker %+v, away %+v", got["br_button"], got["br_worker"], got["br_away"])
	}
}
