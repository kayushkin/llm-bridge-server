package sessions

import (
	"log"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/usagerefusals"
	"github.com/kayushkin/llm-bridge/msg"
)

// OnTurnEnd is the Manager's turn-end observer. The manager already runs it
// on its own goroutine; the renamer gets one more so a slow title call never
// holds up the classifier, whose verdict changes the session's state.
func (s *Service) OnTurnEnd(bridgeID string, ev *msg.Event, state msg.SessionState) {
	if state == msg.SessionError && ev != nil && usagerefusals.ForCredits(ev) {
		if err := s.carryOnWithCodexAfterCreditRefusal(bridgeID); err != nil {
			log.Printf("[handoff] %s: could not carry on with Codex after a credit refusal: %v", bridgeID, err)
			if _, writeErr := s.Harness.StoreEventWithoutMovingState(&msg.Event{
				BridgeSessionID: bridgeID, Type: msg.EventSystem, Timestamp: time.Now(),
				System: &msg.SystemEvent{Subtype: msg.SystemSubtypeSessionHandoffFailed, Message: "Could not carry on with Codex: " + err.Error()},
			}); writeErr != nil {
				log.Printf("[handoff] ERROR %s: record that the handoff failed: %v", bridgeID, writeErr)
			}
		} else {
			return
		}
	}
	// Error frames used to end derivation without running result observers.
	if ev != nil && ev.Type == msg.EventError {
		return
	}
	go s.maybeAutoRename(bridgeID)
	go s.Peers.ReportPeerRequestTurnEnd(bridgeID, ev, state)
	go s.ChatLinkService.OnTurnEnd(bridgeID, ev, state)
	go s.briefThenReviewTurn(bridgeID, state)
	go s.GoalRunService.CheckGoalRunAtTurnEnd(bridgeID, state)
	s.Signals.ClassifyTurnEnd(bridgeID, ev, state)
	if ev != nil && ev.Result != nil && !ev.Result.IsError && (state == msg.SessionIdle || state == msg.SessionAwaitingUser || state == msg.SessionBackgroundTasksRunning) {
		if err := s.advanceQueue(bridgeID); err != nil {
			log.Printf("[queue] %s: %v", bridgeID, err)
		}
	}
}

// TurnReviewer is the session review's turn-end pass as the session core
// calls it (internal/sessions/sessionreview).
type TurnReviewer interface {
	ReviewTurnEnd(bridgeID string, state msg.SessionState)
}

// briefThenReviewTurn updates the chat's brief and then reviews the turn, in
// that order: the review judges the problems the brief pass records as
// dropped at this turn end.
func (s *Service) briefThenReviewTurn(bridgeID string, state msg.SessionState) {
	s.BriefService.UpdateSessionBriefAtTurnEnd(bridgeID, state)
	if s.TurnReviewer == nil {
		return
	}
	if reviewer := s.TurnReviewer(); reviewer != nil {
		reviewer.ReviewTurnEnd(bridgeID, state)
	}
}
