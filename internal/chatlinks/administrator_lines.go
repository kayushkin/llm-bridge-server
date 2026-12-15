package chatlinks

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"

	"github.com/kayushkin/llm-bridge-server/internal/access/requestcaller"
	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
	"github.com/kayushkin/llm-bridge-server/internal/ids"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// An account chat talks with one person, and that person is not its
// administrator. Two things cross between the chat and the administrator, and
// both are here:
//
//   - The reply asks the administrator a question: a signal of source
//     account_chat on the chat's session, and a message to the administrator's
//     own DM saying it is waiting.
//   - The administrator writes a line into the chat: the answer to such a
//     question, or anything they type into it from the bridge. It is kept as
//     a chat link message of direction administrator, the sweep starts a reply
//     with it, and that reply is what the person reads.
//
// The person who owns the chat can do neither. Nor can the reply that asked:
// it runs with the administrator's credentials, so only this check stops it
// from answering its own question.

// Bounds on a question, held like a notification's: a refusal the model reads
// and fixes, never a cut text the administrator takes for the whole of it.
const (
	administratorQuestionMaximumRunes       = 200
	administratorQuestionDetailMaximumRunes = 4000
	administratorQuestionMaximumOptions     = 6
	administratorQuestionOptionMaximumRunes = 80
	// An account chat holds at most this many questions the administrator
	// has not answered, so a reply that asks in a loop is stopped.
	administratorQuestionsOpenAtOnce = 5
)

// ErrNotAnAdministratorsLine is why a line was refused: the caller is not a
// named administrator, or is the reply that asked.
var ErrNotAnAdministratorsLine = errors.New("only a named administrator writes into an account chat")

// ErrNoActiveChatLink says the account chat has no link a reply could go out on.
var ErrNoActiveChatLink = errors.New("the account chat has no active chat link, so no reply could reach the person")

// administratorQuestionRequest is the body of
// POST /account-chats/{principal}/administrator-questions.
type administratorQuestionRequest struct {
	Question string   `json:"question"`
	Detail   string   `json:"detail"`
	Options  []string `json:"options"`
}

// administratorQuestionAnswer is what that route answers.
type administratorQuestionAnswer struct {
	Signal *msg.Signal `json:"signal"`
	// AdministratorMessageQueued says a message to the administrator's own
	// DM is waiting to be sent. False means the question is only on the
	// bridge's pages, and the reply should say so to nobody but its log.
	AdministratorMessageQueued bool `json:"administrator_message_queued"`
	// AlreadyAsked says this chat already holds the same question, open, and
	// that one is answered here; nothing new was raised.
	AlreadyAsked bool `json:"already_asked"`
}

// askAdministrator serves POST /account-chats/{principal}/administrator-questions:
// the reply of an account chat asks the chat's administrator a question.
func (s *Service) askAdministrator(w http.ResponseWriter, r *http.Request) {
	principalID := r.PathValue("principal")
	profile, ok, err := s.Store.AccountChatProfile(principalID)
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "profile_read_failed", err.Error())
		return
	}
	if !ok {
		httpjson.WriteJSONError(w, http.StatusNotFound, "no_account_chat", fmt.Sprintf("%s has no account chat profile", principalID))
		return
	}
	if profile.Tools == nil {
		httpjson.WriteJSONError(w, http.StatusConflict, "account_chat_has_no_tools",
			"this account chat has no delegated tools, so it has no session a question could be raised on")
		return
	}
	chat, err := s.Store.GetSession(profile.Tools.SessionID)
	if err != nil {
		httpjson.WriteSessionReadError(w, profile.Tools.SessionID, err)
		return
	}
	if chat.Purpose != store.AccountChatPurpose || chat.PrincipalID != principalID {
		httpjson.WriteJSONError(w, http.StatusConflict, "not_this_principals_account_chat",
			fmt.Sprintf("session %s is not the account chat of %s", chat.SessionID, principalID))
		return
	}

	var request administratorQuestionRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_request_body",
			`the body must be JSON: {"question": "...", "detail": "...", "options": ["Yes", "No"]}; `+err.Error())
		return
	}
	question, detail, options, problem := checkedAdministratorQuestion(request)
	if problem != "" {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_question", problem)
		return
	}

	open, err := s.openAdministratorQuestions(chat.SessionID)
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "question_lookup_failed", err.Error())
		return
	}
	for index := range open {
		if open[index].Title == question {
			httpjson.WriteJSON(w, administratorQuestionAnswer{Signal: &open[index], AlreadyAsked: true})
			return
		}
	}
	if len(open) >= administratorQuestionsOpenAtOnce {
		titles := make([]string, len(open))
		for index := range open {
			titles[index] = open[index].Title
		}
		httpjson.WriteJSONError(w, http.StatusConflict, "too_many_open_questions",
			fmt.Sprintf("this chat already has %d questions the administrator has not answered, and holds at most %d: %q",
				len(open), administratorQuestionsOpenAtOnce, titles))
		return
	}

	signal := &msg.Signal{
		ID:            ids.NewSignalID(),
		SessionID:     chat.SessionID,
		SessionType:   chat.Type,
		Kind:          msg.SignalKindQuestion,
		Source:        msg.SignalSourceAccountChat,
		Surface:       msg.SignalSurfaceChat,
		Title:         question,
		Body:          detail,
		Options:       options,
		AllowFreeform: true,
		State:         msg.SignalStateOpen,
	}
	if err := s.Store.CreateSignal(signal); err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "question_not_kept", err.Error())
		return
	}
	stored, err := s.Store.GetSignal(signal.ID)
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "question_not_kept", err.Error())
		return
	}

	personName := chat.DisplayName
	if name, err := s.ChatPrincipal(r.Context(), principalID, false); err == nil {
		personName = name
	}
	queued := s.queueAdministratorQuestionMessage(profile, chat, personName, stored)
	log.Printf("[account-chat] %s: question %s for the administrator (message queued: %t)", chat.SessionID, stored.ID, queued)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	if err := json.NewEncoder(w).Encode(administratorQuestionAnswer{Signal: stored, AdministratorMessageQueued: queued}); err != nil {
		log.Printf("[account-chat] %s: write the answer for %s: %v", chat.SessionID, stored.ID, err)
	}
}

// checkedAdministratorQuestion trims a question and holds it to its bounds.
// problem is empty when it is usable.
func checkedAdministratorQuestion(request administratorQuestionRequest) (question, detail string, options []msg.SignalOption, problem string) {
	question = strings.TrimSpace(request.Question)
	detail = strings.TrimSpace(request.Detail)
	if question == "" {
		return "", "", nil, "question is required: it is the one line the administrator reads first"
	}
	if count := len([]rune(question)); count > administratorQuestionMaximumRunes {
		return "", "", nil, fmt.Sprintf("question is %d characters and the limit is %d; put the rest in detail", count, administratorQuestionMaximumRunes)
	}
	if count := len([]rune(detail)); count > administratorQuestionDetailMaximumRunes {
		return "", "", nil, fmt.Sprintf("detail is %d characters and the limit is %d", count, administratorQuestionDetailMaximumRunes)
	}
	if len(request.Options) > administratorQuestionMaximumOptions {
		return "", "", nil, fmt.Sprintf("%d options were given and the limit is %d", len(request.Options), administratorQuestionMaximumOptions)
	}
	for _, option := range request.Options {
		label := strings.TrimSpace(option)
		if label == "" {
			return "", "", nil, "an option cannot be empty"
		}
		if count := len([]rune(label)); count > administratorQuestionOptionMaximumRunes {
			return "", "", nil, fmt.Sprintf("the option %q is %d characters and the limit is %d", label, count, administratorQuestionOptionMaximumRunes)
		}
		options = append(options, msg.SignalOption{Label: label, Value: label})
	}
	return question, detail, options, ""
}

// openAdministratorQuestions answers the questions an account chat has asked
// its administrator that are still open, oldest first.
func (s *Service) openAdministratorQuestions(chatSessionID string) ([]store.Signal, error) {
	open, err := s.Store.ListSignals(store.SignalFilter{SessionID: chatSessionID, State: msg.SignalStateOpen, Kind: msg.SignalKindQuestion})
	if err != nil {
		return nil, err
	}
	questions := make([]store.Signal, 0, len(open))
	for _, signal := range open {
		if signal.Source == msg.SignalSourceAccountChat {
			questions = append(questions, signal)
		}
	}
	// ListSignals answers newest first.
	for left, right := 0, len(questions)-1; left < right; left, right = left+1, right-1 {
		questions[left], questions[right] = questions[right], questions[left]
	}
	return questions, nil
}

// queueAdministratorQuestionMessage queues a message to the administrator's
// own DM, the one that gets the chat's limit notices, saying a question
// waits. It names the chat by its session id, as a link to the chat's page
// when chat_links.reference_page_base_url is set: a reply on the
// administrator's own link has no references drawn for it, so the link is
// written here. It reports whether the message was queued; a failure is
// logged and the question stands without it.
func (s *Service) queueAdministratorQuestionMessage(profile store.AccountChatProfile, chat *store.Session, personName string, question *msg.Signal) bool {
	if s.ChatLinks == nil || profile.OperatorLinkID == "" {
		return false
	}
	chatReference := chat.SessionID
	if page := referencePageForChat("", chat.SessionID, s.Settings.String(config.SettingChatLinksReferencePageBaseURL)); page != "" {
		chatReference = "[" + chat.SessionID + "](" + page + ")"
	}
	var text strings.Builder
	fmt.Fprintf(&text, "**%s** needs your answer before I go on (chat %s):\n\n**%s**", personName, chatReference, question.Title)
	if question.Body != "" {
		fmt.Fprintf(&text, "\n%s", question.Body)
	}
	if len(question.Options) > 0 {
		labels := make([]string, len(question.Options))
		for index, option := range question.Options {
			labels[index] = option.Label
		}
		fmt.Fprintf(&text, "\n\nOptions: %s, or your own words.", strings.Join(labels, " / "))
	}
	fmt.Fprintf(&text, "\n\nAnswer on that chat's page or on the signals page. Your answer starts my reply to %s.", personName)
	if _, err := s.Store.AddOutboundChatLinkMessage(profile.OperatorLinkID, "administrator-question-"+question.ID, text.String(), msg.ChatLinkMessagePending, "", s.ChatLinks.Now()); err != nil {
		log.Printf("[account-chat] ERROR: %s: queue the message about question %s: %v", chat.SessionID, question.ID, err)
		return false
	}
	s.ChatLinks.wake()
	return true
}

// administratorOfCaller answers the administrator a request acts as, with
// their name, or why the request may not write into an account chat. It must
// act as a person principal-store marks an administrator, by a login, by the
// internal service naming them, or by the agent of one of their own
// sessions. It is refused to a session's posting token, to a connected
// server, and to the agent of any session that acts for an account chat,
// whose token is that administrator's own.
func (s *Service) administratorOfCaller(ctx context.Context, caller requestcaller.Caller) (principalID, displayName string, err error) {
	if caller.PrincipalID == "" || caller.Peer != nil || caller.PostingAgentOfSessionID != "" || caller.DelegatingAgentOfSessionID != "" {
		return "", "", ErrNotAnAdministratorsLine
	}
	if caller.SessionAgentTokenOfSessionID != "" {
		actsForAnAccountChat, err := s.sessionActsForAnAccountChat(caller.SessionAgentTokenOfSessionID)
		if err != nil {
			return "", "", fmt.Errorf("read the lineage of the calling agent's session %s: %w", caller.SessionAgentTokenOfSessionID, err)
		}
		if actsForAnAccountChat {
			return "", "", fmt.Errorf("%w: a session that acts for an account chat cannot speak as its administrator", ErrNotAnAdministratorsLine)
		}
	}
	name, err := s.ChatPrincipal(ctx, caller.PrincipalID, true)
	if err != nil {
		return "", "", fmt.Errorf("%w: %v", ErrNotAnAdministratorsLine, err)
	}
	return caller.PrincipalID, name, nil
}

// sessionLineageMaximum bounds the walk up a session's lineage. A lineage
// that long is refused, not passed.
const sessionLineageMaximum = 64

// sessionActsForAnAccountChat reports whether a session is an account chat,
// one of its replies, or a session one of those started, however far down:
// a reply's delegate holds the same administrator token the reply does.
func (s *Service) sessionActsForAnAccountChat(sessionID string) (bool, error) {
	seen := map[string]bool{}
	waiting := []string{sessionID}
	for len(waiting) > 0 {
		id := waiting[0]
		waiting = waiting[1:]
		if id == "" || seen[id] {
			continue
		}
		if len(seen) == sessionLineageMaximum {
			return true, nil
		}
		seen[id] = true
		session, err := s.Store.GetSession(id)
		if errors.Is(err, sql.ErrNoRows) && id != sessionID {
			// An ancestor that is gone names no account chat.
			continue
		}
		if err != nil {
			return false, err
		}
		if session.Purpose == store.AccountAgentPurpose || session.Purpose == store.AccountChatPurpose {
			return true, nil
		}
		waiting = append(waiting, session.ManagerSessionID, session.ForkedFromSessionID, session.RootSessionID)
	}
	return false, nil
}

// AdministratorLine is one line an administrator writes into an account chat.
type AdministratorLine struct {
	// ChatSessionID is the account chat's session.
	ChatSessionID string
	// Text is what the reply reads as the administrator's line.
	Text string
	// OnceKey, when set, keeps the same line from being added twice: the id of
	// the question it answers.
	OnceKey string
	// StartsAReply says the line should start a reply to the person now. A
	// line that does not is only read by the next reply something else starts.
	StartsAReply bool
}

// AddAdministratorLine keeps a line the calling administrator writes into an
// account chat. One that starts a reply is picked up by the sweep, which
// sends the reply to the person when the chat is free. It answers false when
// the chat already held a line with the same OnceKey.
func (s *Service) AddAdministratorLine(ctx context.Context, caller requestcaller.Caller, line AdministratorLine) (bool, error) {
	if s.ChatLinks == nil {
		return false, ErrOff
	}
	text := strings.TrimSpace(line.Text)
	if text == "" {
		return false, errors.New("an administrator's line cannot be empty")
	}
	administratorID, administratorName, err := s.administratorOfCaller(ctx, caller)
	if err != nil {
		return false, err
	}
	chat, err := s.Store.GetSession(line.ChatSessionID)
	if err != nil {
		return false, err
	}
	if chat.Purpose != store.AccountChatPurpose {
		return false, fmt.Errorf("session %s is not an account chat", chat.SessionID)
	}
	link, err := s.activeLinkOfAccountChat(chat)
	if err != nil {
		return false, err
	}
	added, err := s.Store.AddAdministratorChatLinkMessage(store.AdministratorChatLinkMessage{
		LinkID: link.ID, OnceKey: line.OnceKey, Body: text, StartsAReply: line.StartsAReply,
		AdministratorPrincipalID: administratorID, AdministratorDisplayName: administratorName, At: s.ChatLinks.Now(),
	})
	if err != nil {
		return false, err
	}
	if added && line.StartsAReply {
		s.ChatLinks.wake()
	}
	return added, nil
}

// activeLinkOfAccountChat answers the link an account chat's replies go out
// on: the one its tools are delegated to, or else its one active link.
func (s *Service) activeLinkOfAccountChat(chat *store.Session) (store.ChatLink, error) {
	profile, ok, err := s.Store.AccountChatProfile(chat.PrincipalID)
	if err != nil {
		return store.ChatLink{}, err
	}
	if ok && profile.Tools != nil && profile.Tools.SessionID == chat.SessionID {
		link, err := s.Store.GetChatLink(chat.SessionID, profile.Tools.LinkID)
		if err != nil {
			return store.ChatLink{}, err
		}
		if !link.EndedAt.IsZero() {
			return store.ChatLink{}, ErrNoActiveChatLink
		}
		return link, nil
	}
	links, err := s.Store.ListChatLinks(chat.SessionID)
	if err != nil {
		return store.ChatLink{}, err
	}
	for _, link := range links {
		if link.EndedAt.IsZero() {
			return link, nil
		}
	}
	return store.ChatLink{}, ErrNoActiveChatLink
}
