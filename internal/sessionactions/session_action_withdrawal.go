package sessionactions

// A button outlives the reason it was offered: the agent does the work itself,
// another session deploys the repo, or a newer button replaces it. Until
// 2026-12-27 the button stayed pressable and the agent told the person in words
// to ignore it. Now the agent withdraws it: the record moves to withdrawn with
// the agent's reason, the chat draws the button disabled wherever its id is
// written, and a confirm is refused.
//
// Only a button still waiting can be withdrawn, and a withdrawn one stays so.
// An agent that was wrong offers a new button.

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"
	"unicode"

	"github.com/kayushkin/llm-bridge-server/internal/access/requestcaller"
	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// maximumSessionActionWithdrawalReasonCharacters keeps a reason to the one
// line the chat draws beside the disabled button.
const maximumSessionActionWithdrawalReasonCharacters = 300

// maximumSessionActionWithdrawalBytes bounds a withdrawal's body, which holds
// only the reason.
const maximumSessionActionWithdrawalBytes = 8 << 10

// HandleWithdrawSessionAction is
// POST /sessions/{id}/actions/{action_id}/withdraw. The body is a
// msg.SessionActionWithdrawRequest. Answers 200 and the record as withdrawn;
// 409 when the action is running, has run or was withdrawn already.
func (s *Service) HandleWithdrawSessionAction(w http.ResponseWriter, r *http.Request) {
	session, err := s.Store.GetSession(r.PathValue("id"))
	if err != nil {
		httpjson.WriteSessionReadError(w, r.PathValue("id"), err)
		return
	}
	var request msg.SessionActionWithdrawRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maximumSessionActionWithdrawalBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_session_action_withdrawal", "body is not a session action withdrawal: "+err.Error())
		return
	}
	reason := strings.TrimSpace(request.Reason)
	if problem := sessionActionWithdrawalReasonProblem(reason); problem != "" {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_session_action_withdrawal", problem)
		return
	}
	actionID := r.PathValue("action_id")
	withdrawn, err := s.Store.WithdrawSessionAction(session.SessionID, actionID, reason, time.Now().UTC())
	if errors.Is(err, store.ErrSessionActionNotFound) {
		http.Error(w, "session action not found", http.StatusNotFound)
		return
	}
	if errors.Is(err, store.ErrSessionActionNotOffered) {
		current, readErr := s.Store.GetSessionAction(session.SessionID, actionID)
		if readErr != nil {
			httpjson.WriteJSONError(w, http.StatusInternalServerError, "read_session_action", readErr.Error())
			return
		}
		httpjson.WriteJSONError(w, http.StatusConflict, "session_action_not_waiting", fmt.Sprintf(
			"%s is %s, so there is no waiting button to withdraw", actionID, current.State))
		return
	}
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "withdraw_session_action", err.Error())
		return
	}
	log.Printf("[session-actions] %s in %s withdrawn by %s: %s", actionID, session.SessionID, describeWithdrawerForLog(r), reason)
	if err := s.broadcastSessionAction(withdrawn); err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "record_session_action_event", fmt.Sprintf(
			"%s is withdrawn and cannot be pressed, but its session_action event was not written, so the chat still draws it as waiting: %v", actionID, err))
		return
	}
	httpjson.WriteJSON(w, withdrawn)
}

// sessionActionWithdrawalReasonProblem says what is wrong with a trimmed
// reason, or "" when nothing is.
func sessionActionWithdrawalReasonProblem(reason string) string {
	switch {
	case reason == "":
		return "reason is required: it is what the person reads beside the disabled button"
	case len([]rune(reason)) > maximumSessionActionWithdrawalReasonCharacters:
		return fmt.Sprintf("reason is longer than %d characters; one short line is enough", maximumSessionActionWithdrawalReasonCharacters)
	case strings.IndexFunc(reason, unicode.IsControl) >= 0:
		return "reason cannot contain a line break or another control character"
	}
	return ""
}

// writeSessionActionWithdrawn refuses a confirm of a withdrawn action, which a
// chat page that has not drawn the withdrawal yet can still send.
func writeSessionActionWithdrawn(w http.ResponseWriter, action store.SessionAction) {
	httpjson.WriteJSONError(w, http.StatusConflict, "session_action_withdrawn", fmt.Sprintf(
		"%s was withdrawn as out of date, so it was not run: %s", action.ActionID, action.WithdrawnReason))
}

func describeWithdrawerForLog(r *http.Request) string {
	if principalID, _ := requestcaller.PrincipalIdentityOfRequest(r); principalID != "" {
		return principalID
	}
	return "its own agent or the internal service"
}
