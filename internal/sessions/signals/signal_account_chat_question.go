package signals

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"

	"github.com/kayushkin/llm-bridge-server/internal/access/requestcaller"
	"github.com/kayushkin/llm-bridge-server/internal/chatlinks"
	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// A question of source account_chat is one an account chat's reply asked the
// chat's administrator (chatlinks, POST
// /account-chats/{principal}/administrator-questions). It differs from every
// other question on a session in three ways, and each is held here:
//
//   - It is not part of the thread. The person the chat talks with is not who
//     it was asked of, so neither their next message nor a turn's end closes
//     it: SupersedeStaleQuestions and CloseQuestionsAnsweredByMessage skip it.
//   - Only a named administrator answers or dismisses it. The reply that
//     asked runs with the administrator's credentials, and the chat's session
//     belongs to the person, so both would otherwise pass the route's check;
//     chatlinks refuses both when the line is written.
//   - Its answer is not a message into a harness. It goes into the chat as a
//     line from the administrator, and the reply that line starts is what
//     tells the person the outcome.

// AccountChatAdministratorLines writes an administrator's line into an
// account chat, refusing a caller who is not a named administrator.
type AccountChatAdministratorLines interface {
	AddAdministratorLine(ctx context.Context, caller requestcaller.Caller, line chatlinks.AdministratorLine) (added bool, err error)
}

// askedOfAnAdministrator reports whether a signal is a question an account
// chat asked its administrator.
func askedOfAnAdministrator(signal *store.Signal) bool {
	return signal.Source == msg.SignalSourceAccountChat
}

// hiddenFromRequest reports whether the request's caller may not be shown, or
// act on, a signal: a question for the administrator, and a caller narrowed
// to one principal's own records, which is the person the chat belongs to.
// The internal service and an administrator are narrowed to nothing, as on
// every route that filters by owner.
func hiddenFromRequest(r *http.Request, signal *store.Signal) bool {
	if !askedOfAnAdministrator(signal) {
		return false
	}
	caller, known := requestcaller.FromRequest(r)
	return known && caller.NarrowsToOnePrincipal()
}

// withoutSignalsHiddenFromRequest drops the signals the caller may not see.
func withoutSignalsHiddenFromRequest(r *http.Request, signals []store.Signal) []store.Signal {
	shown := signals[:0:0]
	for index := range signals {
		if !hiddenFromRequest(r, &signals[index]) {
			shown = append(shown, signals[index])
		}
	}
	return shown
}

// answerAccountChatQuestion gives an administrator's answer to the account
// chat that asked: the answer is kept as the administrator's line in the
// chat, which starts the reply to the person, and the question is closed with
// it. The line is kept once per question, so a repeated answer changes
// nothing.
func (s *Service) answerAccountChatQuestion(w http.ResponseWriter, r *http.Request, signal *store.Signal, answer string) {
	caller, _ := requestcaller.FromRequest(r)
	_, err := s.AccountChats().AddAdministratorLine(r.Context(), caller, chatlinks.AdministratorLine{
		ChatSessionID: signal.SessionID,
		Text:          fmt.Sprintf("Answer to the question you asked me (%q): %s", signal.Title, answer),
		OnceKey:       "signal-answer:" + signal.ID,
		StartsAReply:  true,
	})
	if err != nil {
		writeAdministratorLineRefusal(w, signal, err)
		return
	}
	if err := s.Store.ResolveSignal(signal.ID, msg.SignalStateAnswered, &msg.SignalAnswer{Text: answer}); err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "answer_not_recorded",
			fmt.Sprintf("the answer went into the chat, but signal %s was not closed: %v", signal.ID, err))
		return
	}
	log.Printf("[signals] %s: %s answered the account chat's question %s", signal.SessionID, caller.PrincipalID, signal.ID)
	httpjson.WriteJSON(w, accountChatQuestionAnswered{Status: msg.SignalStateAnswered, DeliveredVia: "account_chat_reply"})
}

// accountChatQuestionAnswered is what answering such a question answers: the
// same two fields every other answered question carries.
type accountChatQuestionAnswered struct {
	Status       msg.SignalState `json:"status"`
	DeliveredVia string          `json:"delivered_via"`
}

// dismissAccountChatQuestion closes a question for the administrator with no
// answer. The chat keeps a line saying so, which the next reply reads, and
// no reply is started: the administrator said nothing to pass on.
func (s *Service) dismissAccountChatQuestion(w http.ResponseWriter, r *http.Request, signal *store.Signal) {
	caller, _ := requestcaller.FromRequest(r)
	if signal.State == msg.SignalStateOpen {
		_, err := s.AccountChats().AddAdministratorLine(r.Context(), caller, chatlinks.AdministratorLine{
			ChatSessionID: signal.SessionID,
			Text:          fmt.Sprintf("I dismissed the question you asked me (%q) without answering it.", signal.Title),
			OnceKey:       "signal-dismissal:" + signal.ID,
		})
		if err != nil {
			writeAdministratorLineRefusal(w, signal, err)
			return
		}
	}
	if err := s.Store.ResolveSignal(signal.ID, msg.SignalStateDismissed, nil); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	resolved, err := s.Store.GetSignal(signal.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	httpjson.WriteJSON(w, resolved)
}

// writeAdministratorLineRefusal answers why an administrator's line was not
// written into the chat a signal belongs to.
func writeAdministratorLineRefusal(w http.ResponseWriter, signal *store.Signal, err error) {
	switch {
	case errors.Is(err, chatlinks.ErrNotAnAdministratorsLine):
		httpjson.WriteJSONError(w, http.StatusForbidden, "administrator_required",
			fmt.Sprintf("signal %s is a question for the administrator of an account chat: %v", signal.ID, err))
	case errors.Is(err, chatlinks.ErrNoActiveChatLink):
		httpjson.WriteJSONError(w, http.StatusConflict, "account_chat_has_no_active_link", err.Error())
	case errors.Is(err, chatlinks.ErrOff):
		httpjson.WriteJSONError(w, http.StatusServiceUnavailable, "chat_links_off", err.Error())
	default:
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "administrator_line_not_kept", err.Error())
	}
}
