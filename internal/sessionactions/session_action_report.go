package sessionactions

// When a person's press of a button ends, the agent that offered it is told:
// the server sends its session a message with the button's label, how the run
// ended, its output and its error. Until 2026-10-15 the agent learned the
// outcome only when the person came back and said so ("it saved, I shouldn't
// have to tell you that").
//
// The report carries the recorded outcome, so a secret typed into the button
// is already blanked in it, and the typed values themselves are never in it.
// The message is a <bridge-report kind="session-action"> block, so the chat
// folds it instead of drawing it as something the person wrote.
//
// The report also names the session's other buttons still waiting, because a
// press is what most often puts them out of date, and the agent can withdraw
// those (session_action_withdrawal.go).
//
// A deploy is not reported here: deploy-gate already sends the session that
// started a deploy its outcome, and a second report would only repeat it.

import (
	"fmt"
	"log"
	"strings"

	"github.com/kayushkin/llm-bridge-server/internal/sessions/messagesender"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// SessionActionReportsToItsSession says whether this finished action is
// reported to the session that offered it. A failure, or an end nobody saw, is
// always reported; a success only when the offer asked for it. An action offered
// before 2026-10-21 has no stored answer and reported every press, as it did
// then. Until that day every press reported, and of the 25 successful presses
// up to then 12 had nothing for the agent to act on: an answer already under
// the button, or work in another session.
func SessionActionReportsToItsSession(action store.SessionAction) bool {
	if action.Offer.Type == msg.SessionActionDeploy {
		return false
	}
	if action.State != msg.SessionActionSucceeded {
		return true
	}
	return action.Offer.ReportSuccess == nil || *action.Offer.ReportSuccess
}

// SessionActionReport is the message the agent receives when its button's run
// ends. stillWaiting is the session's other buttons a person can still press.
func SessionActionReport(action store.SessionAction, stillWaiting []store.SessionAction) string {
	var report strings.Builder
	fmt.Fprintf(&report, "[session action] The person pressed your button %s, %q, and it %s.",
		action.ActionID, action.Offer.Label, describeSessionActionEnd(action.State))
	if action.ResultSessionID != "" {
		fmt.Fprintf(&report, " It worked in session %s.", action.ResultSessionID)
	}
	if action.Error != "" {
		fmt.Fprintf(&report, "\n\nError: %s", action.Error)
	}
	if action.Output != "" {
		fmt.Fprintf(&report, "\n\nOutput:\n%s", action.Output)
	}
	if len(stillWaiting) > 0 {
		names := make([]string, len(stillWaiting))
		for index, waiting := range stillWaiting {
			names[index] = fmt.Sprintf("%s (%q)", waiting.ActionID, waiting.Offer.Label)
		}
		fmt.Fprintf(&report, "\n\nYour buttons still waiting in this chat: %s. Withdraw any that is now out of date with "+
			"`bridge-button withdraw <id> \"<why>\"` or the withdraw_button tool; the chat then disables it, so never tell the person to ignore a button.",
			strings.Join(names, ", "))
	}
	report.WriteString("\n\nThis is a report, not a new instruction: the person's last request still stands. Carry on with it, and tell them what this outcome means.")
	return msg.WrapBridgeReport(msg.BridgeReportKindSessionAction, report.String())
}

func describeSessionActionEnd(state msg.SessionActionState) string {
	switch state {
	case msg.SessionActionSucceeded:
		return "succeeded"
	case msg.SessionActionFailed:
		return "failed"
	case msg.SessionActionOutcomeUnknown:
		return "ended with its outcome unknown"
	}
	return string(state)
}

// reportSessionActionToItsSession sends the report. A failure is logged, not
// raised: the action has ended and is recorded either way.
func (s *Service) reportSessionActionToItsSession(action store.SessionAction) {
	if !SessionActionReportsToItsSession(action) {
		return
	}
	actions, err := s.Store.ListSessionActions(action.SessionID)
	if err != nil {
		log.Printf("[session-actions] ERROR %s: the report does not name the buttons still waiting in %s: %v", action.ActionID, action.SessionID, err)
	}
	if _, err := s.SendMessageInternally(action.SessionID, SessionActionReport(action, PressableSessionActions(actions)), messagesender.SenderIDs{}); err != nil {
		log.Printf("[session-actions] ERROR %s ended %s but its session %s was not told: %v", action.ActionID, action.State, action.SessionID, err)
	}
}

// PressableSessionActions is the actions a person can still press: offered,
// and not rejected by their reviewer.
func PressableSessionActions(actions []store.SessionAction) []store.SessionAction {
	pressable := []store.SessionAction{}
	for _, action := range actions {
		rejected := action.Review != nil && action.Review.Verdict == msg.SessionActionReviewReject
		if action.State == msg.SessionActionOffered && !rejected {
			pressable = append(pressable, action)
		}
	}
	return pressable
}
