package signals

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sort"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/sessions/parkedasks"

	"github.com/kayushkin/llm-bridge-server/internal/sessions/messagesender"

	"github.com/kayushkin/llm-bridge-server/internal/httpjson"

	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// SignalAnswerRequest carries the answers for one question group.
//
// Keyed by SIGNAL ID, which is what a form holds. The title-keyed payload the
// parked hook pairs on is derived server-side, so no caller has to know that
// the tool path matches answers by question text.
type SignalAnswerRequest struct {
	Answers    map[string]string `json:"answers"`
	ResolvedBy string            `json:"resolved_by,omitempty"`
}

// HandleAnswerSignal serves POST /signals/{id}/answer — the ONE way to answer
// a question, whichever producer raised it and whether or not its session is
// still running.
//
// This is the seam that used to live in the browser. chat-core inspected
// request_id, then either (a) re-read GET /sessions/{id}/hooks/pending, merged
// the answers into the parked tool input, and POSTed it to the hook resolve
// route, or (b) POSTed the text to /sessions/{id}/send. Two transports, chosen
// by a client, over a distinction only the server can actually evaluate: a
// request_id says a park EXISTED, not that it is still live, and only the
// server knows which. Every surface that wanted to answer a question had to
// reimplement all of it.
//
// The choice is now made here, once, and it is a choice about DELIVERY, not
// about the question:
//
//   - the park is still live      → hand the answer to the blocked tool call
//   - the park is gone, or there
//     never was one (derived)     → deliver it as the session's next message,
//     starting the process again if the
//     session has since been reaped
//
// Both close the same rows the same way. A caller cannot tell the two apart
// except by the informational delivered_via in the response, and must not try.
func (s *Service) HandleAnswerSignal(w http.ResponseWriter, r *http.Request) {
	signalID := r.PathValue("id")
	signal, err := s.Store.GetSignal(signalID)
	if err != nil || hiddenFromRequest(r, signal) {
		http.Error(w, "signal not found", http.StatusNotFound)
		return
	}
	if signal.Kind != msg.SignalKindQuestion {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "not_a_question",
			fmt.Sprintf("signal %s is a %s; only a question can be answered (acknowledge or dismiss a notification)", signalID, signal.Kind))
		return
	}
	if signal.State != msg.SignalStateOpen {
		httpjson.WriteJSONError(w, http.StatusConflict, "already_resolved",
			fmt.Sprintf("signal %s is already %s", signalID, signal.State))
		return
	}

	sess, err := s.Store.GetSession(signal.SessionID)
	if err != nil {
		httpjson.WriteSessionReadError(w, signal.SessionID, err)
		return
	}

	var req SignalAnswerRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	// A question an account chat asked its administrator is answered into
	// that chat, by an administrator and nobody else, and never as a message
	// to a harness: an account chat has none.
	if askedOfAnAdministrator(signal) {
		if req.Answers[signal.ID] == "" {
			httpjson.WriteJSONError(w, http.StatusBadRequest, "incomplete_answer", fmt.Sprintf("the answer to signal %s (%q) is empty", signal.ID, signal.Title))
			return
		}
		s.answerAccountChatQuestion(w, r, signal, req.Answers[signal.ID])
		return
	}

	group, err := s.openQuestionGroup(signal)
	if err != nil {
		http.Error(w, fmt.Sprintf("look up the question group: %v", err), http.StatusInternalServerError)
		return
	}

	// One AskUserQuestion call carries several questions and resolves ONCE, so
	// a partial answer would resolve the whole request with the rest blank.
	// Enforced here rather than in a card, because the card is not the only
	// caller and the invariant belongs to the request.
	missing := make([]string, 0, len(group))
	for _, q := range group {
		if req.Answers[q.ID] == "" {
			missing = append(missing, q.Title)
		}
	}
	if len(missing) > 0 {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "incomplete_answer",
			fmt.Sprintf("this request carries %d questions and resolves once; unanswered: %v", len(group), missing))
		return
	}

	if signal.RequestID != "" && s.ParkedAsks.IsParked(signal.SessionID, signal.RequestID) {
		if s.answerThroughParkedHook(signal, group, req) {
			s.recordCardWaitingEndedForSignal(signal, "Question answered; the worker has the ball again")
			httpjson.WriteJSON(w, map[string]any{"status": "answered", "delivered_via": "parked_hook"})
			return
		}
		// The park drained between IsParked and deliver. Not an error — it is
		// the ordinary race, and the message path is the correct fallback
		// rather than a failure to report.
		log.Printf("[signals] %s/%s: park vanished mid-answer; delivering as a message instead", signal.SessionID, signal.RequestID)
	}

	if err := s.answerAsNextMessage(r, sess, group, req); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.recordCardWaitingEndedForSignal(signal, "Question answered; the worker has the ball again")
	httpjson.WriteJSON(w, map[string]any{"status": "answered", "delivered_via": "message"})
}

// HandleAnswerSessionQuestions serves POST /sessions/{id}/signals/answer —
// answer several of one session's open questions in ONE reply, whichever
// groups they were raised in.
//
// POST /signals/{id}/answer answers one group: a tool call's questions, the
// questions one turn asked, or a lone question. Its answer goes out as a
// message, and a message retires every other question on the thread. So a
// person looking at two groups on one session could answer only one of them;
// the other closed unanswered the moment the first reply was sent. This verb
// takes the answers to all of them, sends one message with each answer under
// its question, and records each question with its own answer.
//
// It never touches a live park. A question a tool call is still blocked on is
// answered through that call (POST /signals/{id}/answer), because the answer
// has to reach the call and not the thread; naming one here is refused before
// anything is sent.
//
// Every refusal is a JSON error. A server built before this route answers a
// plain-text 404 from the mux, and a caller tells the two apart by that.
func (s *Service) HandleAnswerSessionQuestions(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	sess, err := s.Store.GetSession(sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		httpjson.WriteJSONError(w, http.StatusNotFound, "session_not_found", fmt.Sprintf("session %s not found", sessionID))
		return
	}
	if err != nil {
		log.Printf("read session %s: %v", sessionID, err)
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "session_read_failed", fmt.Sprintf("read session %s: %v", sessionID, err))
		return
	}

	var req SignalAnswerRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_request_body", "the body must be JSON: {\"answers\": {\"<signal id>\": \"<answer>\"}}")
		return
	}

	group, refusal, err := s.QuestionsAnsweredInOneReply(sessionID, req.Answers)
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "question_lookup_failed", fmt.Sprintf("look up the session's open questions: %v", err))
		return
	}
	if refusal != nil {
		httpjson.WriteJSONError(w, refusal.Status, refusal.Code, refusal.Message)
		return
	}

	if err := s.answerAsNextMessage(r, sess, group, req); err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "answer_not_delivered", err.Error())
		return
	}
	answeredSignalIDs := make([]string, 0, len(group))
	for index := range group {
		answeredSignalIDs = append(answeredSignalIDs, group[index].ID)
		s.recordCardWaitingEndedForSignal(&group[index], "Question answered; the worker has the ball again")
	}
	httpjson.WriteJSON(w, map[string]any{"status": "answered", "delivered_via": "message", "answered_signal_ids": answeredSignalIDs})
}

// AnswerRefusal is why a set of answers was not accepted: the HTTP status,
// a code a caller can branch on, and a sentence a person can act on.
type AnswerRefusal struct {
	Status  int
	Code    string
	Message string
}

// QuestionsAnsweredInOneReply returns the open questions of one session that
// the answers name, oldest first, or why they cannot be answered together.
// It writes nothing.
//
// The rules, each checked before anything is sent:
//
//   - every id is an open question of this session;
//   - none is behind a live park (that answer belongs to the blocked call);
//   - every answer has text;
//   - a group that resolves once — a tool call's questions, the questions one
//     turn asked — is answered whole or not at all, as POST
//     /signals/{id}/answer requires of it.
func (s *Service) QuestionsAnsweredInOneReply(sessionID string, answers map[string]string) ([]store.Signal, *AnswerRefusal, error) {
	if len(answers) == 0 {
		return nil, &AnswerRefusal{http.StatusBadRequest, "no_answers", "answers names no question"}, nil
	}
	open, err := s.Store.ListSignals(store.SignalFilter{SessionID: sessionID, State: msg.SignalStateOpen, Kind: msg.SignalKindQuestion})
	if err != nil {
		return nil, nil, err
	}
	// ListSignals answers newest first; the reply reads in the order asked.
	sort.SliceStable(open, func(i, j int) bool {
		if !open[i].CreatedAt.Equal(open[j].CreatedAt) {
			return open[i].CreatedAt.Before(open[j].CreatedAt)
		}
		return open[i].ID < open[j].ID
	})
	openByID := make(map[string]store.Signal, len(open))
	for _, q := range open {
		openByID[q.ID] = q
	}

	namedIDs := make([]string, 0, len(answers))
	for id := range answers {
		namedIDs = append(namedIDs, id)
	}
	sort.Strings(namedIDs)
	for _, id := range namedIDs {
		q, isOpenQuestion := openByID[id]
		if !isOpenQuestion {
			return nil, s.refusalForSignalThatIsNotAnOpenQuestion(sessionID, id), nil
		}
		if askedOfAnAdministrator(&q) {
			return nil, &AnswerRefusal{http.StatusConflict, "question_for_the_administrator",
				fmt.Sprintf("signal %s is a question an account chat asked its administrator; answer it by itself through POST /signals/%s/answer, which writes the answer into that chat", id, id)}, nil
		}
		if q.RequestID != "" && s.ParkedAsks.IsParked(sessionID, q.RequestID) {
			return nil, &AnswerRefusal{http.StatusConflict, "question_is_parked",
				fmt.Sprintf("signal %s is waiting inside a tool call; answer it through POST /signals/%s/answer, which hands the answer to that call", id, id)}, nil
		}
		if answers[id] == "" {
			return nil, &AnswerRefusal{http.StatusBadRequest, "incomplete_answer", fmt.Sprintf("the answer to signal %s (%q) is empty", id, q.Title)}, nil
		}
	}

	group := make([]store.Signal, 0, len(answers))
	namedRequestIDs := map[string]bool{}
	for _, q := range open {
		if _, named := answers[q.ID]; named {
			group = append(group, q)
			if q.RequestID != "" {
				namedRequestIDs[q.RequestID] = true
			}
		}
	}
	missing := make([]string, 0)
	for _, q := range open {
		if _, named := answers[q.ID]; !named && namedRequestIDs[q.RequestID] {
			missing = append(missing, q.Title)
		}
	}
	if len(missing) > 0 {
		return nil, &AnswerRefusal{http.StatusBadRequest, "incomplete_answer",
			fmt.Sprintf("these questions were asked together with one you answered and resolve with it; unanswered: %v", missing)}, nil
	}
	return group, nil, nil
}

// refusalForSignalThatIsNotAnOpenQuestion says why one named id cannot be
// answered. A signal of another session reads as not found, so the route
// tells a caller nothing about sessions it does not own.
func (s *Service) refusalForSignalThatIsNotAnOpenQuestion(sessionID, signalID string) *AnswerRefusal {
	signal, err := s.Store.GetSignal(signalID)
	if err != nil || signal.SessionID != sessionID {
		return &AnswerRefusal{http.StatusNotFound, "signal_not_found", fmt.Sprintf("signal %s is not a signal of session %s", signalID, sessionID)}
	}
	if signal.Kind != msg.SignalKindQuestion {
		return &AnswerRefusal{http.StatusBadRequest, "not_a_question",
			fmt.Sprintf("signal %s is a %s; only a question can be answered (acknowledge or dismiss a notification)", signalID, signal.Kind)}
	}
	return &AnswerRefusal{http.StatusConflict, "already_resolved", fmt.Sprintf("signal %s is already %s", signalID, signal.State)}
}

// recordCardWaitingEndedForSignal closes the card's waiting period for a
// question that was surfaced to it. Only a kanban-surface question opened
// one, so only that kind closes one — a chat question never touched the card.
func (s *Service) recordCardWaitingEndedForSignal(signal *store.Signal, summary string) {
	if signal == nil || signal.Surface != msg.SignalSurfaceKanban || signal.Kind != msg.SignalKindQuestion || signal.LinkedTodoID == "" {
		return
	}
	s.recordCardWaitingEnded(signal.LinkedTodoID, signal.SessionID, summary)
}

// openQuestionGroup returns every open question that resolves together with
// this one: the whole parked request, or the single row a derived question is.
func (s *Service) openQuestionGroup(signal *store.Signal) ([]store.Signal, error) {
	if signal.RequestID == "" {
		return []store.Signal{*signal}, nil
	}
	siblings, err := s.Store.ListSignalsByRequestID(signal.SessionID, signal.RequestID)
	if err != nil {
		return nil, err
	}
	group := make([]store.Signal, 0, len(siblings))
	for _, sib := range siblings {
		if sib.State == msg.SignalStateOpen && sib.Kind == msg.SignalKindQuestion {
			group = append(group, sib)
		}
	}
	return group, nil
}

// answerThroughParkedHook hands the answers to the tool call still blocked on
// them. Reports whether the parked entry was still there to take them.
//
// The parked tool input is fetched and passed back UNDER the answers because
// the hook resolve replaces the tool input wholesale — rebuilding it from the
// signal rows would drop whatever the record does not carry (multiSelect,
// option previews). The client used to do this fetch itself; it is server-side
// now, which also removes the window where a client held a stale copy.
func (s *Service) answerThroughParkedHook(signal *store.Signal, group []store.Signal, req SignalAnswerRequest) bool {
	// The hook pairs answers by question TEXT, which is what the row's title
	// was minted from. That mapping is this function's business alone.
	answersByTitle := make(map[string]string, len(group))
	for _, q := range group {
		answersByTitle[q.Title] = req.Answers[q.ID]
	}

	updated := s.parkedToolInputWithAnswers(signal.SessionID, signal.RequestID, answersByTitle)
	decision := parkedasks.Decision{
		Behavior:     "allow",
		UpdatedInput: updated,
		ResolvedBy:   resolvedByOrUser(req.ResolvedBy),
	}
	if !s.ParkedAsks.Deliver(signal.SessionID, signal.RequestID, decision) {
		return false
	}
	// The prehook handler that was blocked on the channel now wakes and
	// broadcasts the resolution, which closes the rows through
	// ResolveSignalsForRequest. Closing them here as well would race it.
	return true
}

// parkedToolInputWithAnswers merges answers into the live parked tool input.
// Falls back to an answers-only payload when the pending hook cannot be found,
// which is the shape the hook accepts anyway — a caller has still answered,
// and refusing over a missing preview would fail a question that works.
func (s *Service) parkedToolInputWithAnswers(bridgeID, requestID string, answersByTitle map[string]string) json.RawMessage {
	merged := map[string]any{}
	for _, ev := range s.Harness.PendingHooks(bridgeID) {
		if ev.Hook == nil || ev.Hook.RequestID != requestID || len(ev.Hook.Input) == 0 {
			continue
		}
		if err := json.Unmarshal(ev.Hook.Input, &merged); err != nil {
			log.Printf("[signals] %s/%s: parked tool input unparseable, answering without it: %v", bridgeID, requestID, err)
			merged = map[string]any{}
		}
		break
	}
	merged["answers"] = answersByTitle
	encoded, err := json.Marshal(merged)
	if err != nil {
		log.Printf("[signals] %s/%s: re-encode tool input: %v", bridgeID, requestID, err)
		return nil
	}
	return encoded
}

// answerAsNextMessage delivers the answer as the session's next turn, which is
// how a question is answered when nothing is waiting on a channel: a derived
// question never parked anything, and a parked one whose process has since
// died has nothing left to deliver to.
//
// Starting a stopped session is the point, not a side effect. A question
// outlives its session, so answering one is exactly the moment to bring that
// session back — the person answering is continuing the conversation and
// wants to see what happens next.
func (s *Service) answerAsNextMessage(r *http.Request, sess *store.Session, group []store.Signal, req SignalAnswerRequest) error {
	text := AnswerTextForMessage(group, req.Answers)

	// While the server drains before a restart, the answer waits to be sent
	// like any other message (restart_drain.go); the questions are answered
	// now either way.
	_, held, err := s.Sessions.HoldMessageIfRestartDraining(sess.SessionID, msg.SendMessageRequest{Message: text}, messagesender.SenderPrincipalIDOfRequest(r), "signal_answer")
	if err != nil {
		return err
	}
	if !held {
		if err := s.sendAnswerNow(r, sess, text); err != nil {
			return err
		}
	}

	// Answering an archived session reopens it, for the same reason replying
	// to one does: you are continuing it, and you are about to want to see the
	// result. State stays with the derivation pipeline; only the folder moves.
	if sess.FolderName == store.ArchiveFolder {
		if err := s.Store.SetSessionFolder(sess.SessionID, ""); err != nil {
			log.Printf("[signals] failed to reopen archived session %s on answer: %v", sess.SessionID, err)
		}
	}

	s.RecordAnswersAndRetireOtherQuestions(sess.SessionID, group, req.Answers)
	return nil
}

// RecordAnswersAndRetireOtherQuestions closes each answered question with its
// own answer, then retires every other question still open on the thread.
//
// What just happened is a MESSAGE, and a message retires every question on
// the thread — that is what /send has always done. Closing only the group
// would leave a sibling open behind a reply, and it could never be answered
// in its own context again: the answer would land at the end of a
// conversation that has moved past it.
//
// Reachable, not hypothetical. One session on this host carried three open
// questions minted in the same second with no request_id, so each was its own
// group. Answering one of them without this left two behind, permanently —
// that session was completed and archived, so no turn-end would ever come to
// supersede them. POST /sessions/{id}/signals/answer is how a caller answers
// such questions together instead of losing all but one.
func (s *Service) RecordAnswersAndRetireOtherQuestions(sessionID string, group []store.Signal, answers map[string]string) {
	for _, q := range group {
		answer := &msg.SignalAnswer{Text: answers[q.ID]}
		if err := s.Store.ResolveSignal(q.ID, msg.SignalStateAnswered, answer); err != nil {
			log.Printf("[signals] %s: resolve on answer: %v", q.ID, err)
		}
	}
	s.SupersedeStaleQuestions(sessionID)
}

// sendAnswerNow starts the session if its process is gone, records the answer
// as the user's message, and sends it.
func (s *Service) sendAnswerNow(r *http.Request, sess *store.Session, text string) error {
	if s.Harness.Get(sess.SessionID) == nil {
		if err := s.restartForAnswer(r, sess); err != nil {
			return err
		}
	}
	userEvent := msg.Event{
		Type:            msg.EventUserMessage,
		BridgeSessionID: sess.SessionID,
		Timestamp:       time.Now(),
		Result:          &msg.ResultEvent{Text: text},
	}
	if err := s.MessageSenders.Stamp(r, &userEvent); err != nil {
		return err
	}
	if _, err := s.Harness.BroadcastEvent(&userEvent); err != nil {
		return fmt.Errorf("persist user_message: %w", err)
	}
	return s.Harness.Send(sess.SessionID, text, nil)
}

// restartForAnswer brings back the process a reaped session lost.
func (s *Service) restartForAnswer(r *http.Request, sess *store.Session) error {
	if sess.InstanceID == "" || s.HarnessStore() == nil {
		return fmt.Errorf("session has no instance bound, so its answer cannot be delivered")
	}
	inst, err := s.HarnessStore().GetInstance(sess.InstanceID)
	if err != nil {
		return fmt.Errorf("instance not found: %w", err)
	}
	if _, err := s.Sessions.StartOnInstance(r.Context(), sess, inst); err != nil {
		return fmt.Errorf("failed to start harness: %w", err)
	}
	return nil
}

// AnswerTextForMessage renders a group as the one message that carries it.
// A single question sends its answer verbatim — anything else would put words
// in the user's mouth. Several questions are labeled, because the assistant
// asked them separately and an unlabeled concatenation is unreadable.
func AnswerTextForMessage(group []store.Signal, answers map[string]string) string {
	if len(group) == 1 {
		return answers[group[0].ID]
	}
	out := ""
	for i, q := range group {
		if i > 0 {
			out += "\n\n"
		}
		out += q.Title + "\n" + answers[q.ID]
	}
	return out
}

func resolvedByOrUser(resolvedBy string) string {
	if resolvedBy == "" {
		return "user"
	}
	return resolvedBy
}
