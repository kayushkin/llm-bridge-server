package goalruns

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/ids"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/messagesender"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/signals"
	"github.com/kayushkin/llm-bridge/msg"
)

// settle moves a run to a state that waits for the person, with the reason,
// and records the check when there is one.
func (s *Service) settle(run msg.GoalRun, state msg.GoalRunState, reason string, check *msg.GoalRunCheck) error {
	run.State, run.StateReason = state, reason
	if state == msg.GoalRunComplete || state == msg.GoalRunStopped {
		now := time.Now().UTC()
		run.FinishedAt = &now
	}
	_, err := s.Store.SaveGoalRun(run, check)
	return err
}

// settleAndTell settles the run and tells the person why it stopped. A save
// that fails is logged: the turn end has no caller to report it to.
func (s *Service) settleAndTell(run msg.GoalRun, state msg.GoalRunState, reason string, check *msg.GoalRunCheck) {
	if err := s.settle(run, state, reason, check); err != nil {
		log.Printf("[goal-runs] %s: ERROR settle %s as %s: %v", run.SessionID, run.ID, state, err)
		return
	}
	titles := map[msg.GoalRunState]string{
		msg.GoalRunBlocked:      "Goal run needs you",
		msg.GoalRunLimitReached: "Goal run reached a limit",
	}
	title, tells := titles[state]
	if !tells {
		return
	}
	s.tellPerson(run, msg.SignalSeverityWarn, title+": "+headline(run.Objective),
		reason+fmt.Sprintf("\n\nResume %s when you have answered or raised the limit.", run.ID))
}

// tellPerson raises a notification on the run's session. A notification asks
// for nothing and does not move the session's state.
func (s *Service) tellPerson(run msg.GoalRun, severity msg.SignalSeverity, title, body string) {
	session, err := s.Store.GetSession(run.SessionID)
	if err != nil {
		log.Printf("[goal-runs] %s: ERROR read the session to tell the person about %s: %v", run.SessionID, run.ID, err)
		return
	}
	signal := &msg.Signal{
		ID:          ids.NewSignalID(),
		SessionID:   run.SessionID,
		SessionType: session.Type,
		Kind:        msg.SignalKindNotification,
		Source:      msg.SignalSourceGoalRun,
		RequestID:   run.ID,
		Surface:     signals.SignalSurfaceForSession(session),
		Title:       limitRunes(title, signals.NotifyMaxTitleRunes),
		Body:        limitRunes(body, signals.NotifyMaxBodyRunes),
		Severity:    severity,
		State:       msg.SignalStateOpen,
	}
	if err := s.Store.CreateSignal(signal); err != nil {
		log.Printf("[goal-runs] %s: ERROR raise a notification about %s: %v", run.SessionID, run.ID, err)
	}
}

// send puts a message into the run's session as this server.
func (s *Service) send(run msg.GoalRun, message, clientRequestID string) error {
	answer := s.Sessions.SendMessageFromThisServer(context.Background(), run.SessionID,
		msg.SendMessageRequest{Message: message, ClientRequestID: clientRequestID}, messagesender.SenderIDs{})
	if !answer.Sent() {
		return fmt.Errorf("the send answered %d: %s", answer.Status, strings.TrimSpace(string(answer.Body)))
	}
	return nil
}

// limitRunes keeps a notice inside the signal table's limits. The full report
// stays on the run and its checks.
func limitRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit-1]) + "…"
}
