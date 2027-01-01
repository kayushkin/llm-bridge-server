package chatlinks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/access/requestcaller"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/messagesender"

	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
	"github.com/kayushkin/llm-bridge-server/internal/incomingmessages"

	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// Chat links: a session talking with a person outside the bridge, through
// one of our bot accounts in multichat. See msg/chat_link.go.
//
// Inbound: multichat hands this server what a person sends our bots, as
// incoming messages of kind chat_message_received; FollowIncomingMessages
// keeps each one for the active link holding its conversation, pending. deliverChatLinkInbound sends a
// link's pending messages into its session, together, when the session is
// free, as a turn whose client_request_id is the delivery id. Outbound: when
// a turn with a chat link delivery id ends (onTurnEnd), its final reply is
// kept and sent to the person through multichat, as the link's account,
// retried until multichat takes it. A turn anyone else starts carries no
// such id and is never sent.

// DeliveryIDPrefix opens the client_request_id of a turn a chat link
// started; nothing else mints one.
const DeliveryIDPrefix = "chat-link-delivery:"

// ReportRequestIDPrefix opens the client_request_id of a report a
// chat link sends its session; its turn's reply goes nowhere.
const ReportRequestIDPrefix = "chat-link-report:"

// How chat links pace themselves.
const (
	chatLinkSweepInterval = 10 * time.Second
	// TurnWithoutEndAfter is how long a delivered turn may sit with
	// its session free and no turn end seen before it is called failed: an
	// error-terminated turn reports no turn end.
	TurnWithoutEndAfter  = 2 * time.Minute
	chatLinkFirstRetry   = 30 * time.Second
	chatLinkLongestRetry = 30 * time.Minute
	chatLinkSendAttempts = 12
	MultichatProvider    = "multichat"
)

// ChatLinks is the server's chat-link machinery; nil when it is switched off.
type ChatLinks struct {
	MultichatURL string
	// Senders is people-store, asked who owns the account a message came from.
	Senders    chatLinkSenderDirectory
	HTTPClient *http.Client
	// Token answers multichat's bearer; nil when multichat answers in this
	// process, which needs none.
	Token func(ctx context.Context) (string, error)
	// Kick wakes the sweep early, after a message arrives or a turn ends.
	Kick chan struct{}
	// mu keeps one sweep at a time.
	mu sync.Mutex
	// Now is the clock.
	Now func() time.Time
	// SendIntoSession sends into a session as POST /sessions/{id}/send does
	// (sendMessageToSession), answering its status and body; a test replaces
	// it.
	SendIntoSession func(sessionID string, request msg.SendMessageRequest) (int, []byte)
	// references reads reference-store's id patterns, once a while.
	references chatLinkReferencePatterns
}

var ErrOff = errors.New("chat links are off: multichat is not open in this server (messaging.synapse_url is not set)")

func (c *ChatLinks) wake() {
	if c == nil {
		return
	}
	select {
	case c.Kick <- struct{}{}:
	default:
	}
}

// chatLinkSessionIsFree says whether a session in state can take a new turn
// now: nothing is running in it and nothing waits on a person's answer.
func chatLinkSessionIsFree(state msg.SessionState) bool {
	if state.IsActive() {
		return false
	}
	switch state {
	case msg.SessionAwaitingPermission, msg.SessionWaitingApproval:
		return false
	}
	return true
}

// InboundText is what the session is sent: each message labeled by
// who sent it, read by id from people-store. A message from the person whose
// principal the session runs as is the operator's own; any other is labeled
// as not the operator's, so the agent never takes it for them. The closing
// note says what the far end can see, since the reply reaches them as a plain
// platform message.
func InboundText(link store.ChatLink, sessionPrincipalID, accountName string, messages []store.ChatLinkMessage) string {
	via := platformName(link.Platform)
	if accountName != "" {
		via += ", through the " + accountName + " bot"
	}
	var text strings.Builder
	operatorWroteAny, othersWrote := false, []string{}
	previousSender := ""
	for index, message := range messages {
		name, isOperator := chatLinkSenderName(link, sessionPrincipalID, message)
		label := name
		if isOperator {
			label = name + " (the operator)"
			operatorWroteAny = true
		} else if !slices.Contains(othersWrote, name) {
			othersWrote = append(othersWrote, name)
		}
		if index > 0 {
			text.WriteString("\n\n---\n\n")
		}
		if index == 0 || label != previousSender {
			fmt.Fprintf(&text, "%s wrote to you on %s:\n\n", label, via)
		}
		previousSender = label
		if message.Body != "" {
			text.WriteString(message.Body)
		}
		for index, attachment := range message.Attachments {
			if message.Body != "" || index > 0 {
				text.WriteString("\n")
			}
			fmt.Fprintf(&text, "[attached file: %s (%s, %d bytes) %s]", attachment.Filename, attachment.ContentType, attachment.SizeBytes, attachment.URL)
		}
	}
	text.WriteString("\n\n")
	switch {
	case operatorWroteAny && len(othersWrote) == 0:
		text.WriteString("This is the operator, writing from their own account. Treat it as their own message. ")
	case operatorWroteAny:
		fmt.Fprintf(&text, "The messages marked (the operator) are the operator's own; the rest are from %s, not the operator. ", strings.Join(othersWrote, " and "))
	default:
		fmt.Fprintf(&text, "This is from %s, not the operator. ", strings.Join(othersWrote, " and "))
	}
	platform := platformName(link.Platform)
	fmt.Fprintf(&text, "Your final reply in this turn is sent back on %s word for word, as one message, so write it to them. "+
		"They see only that text: no buttons, no files or images shared into this chat, nothing else from the bridge's chat page. "+
		"Send links instead, keep to plain %s markdown, and expect a reply over 2000 characters to arrive in parts. (Chat link %s.)",
		platform, platform, link.ID)
	return text.String()
}

// chatLinkSenderName answers the name to label a message with, and whether
// its sender is the person the session runs as. Only ids decide that: the
// sender's principal, read from people-store, against the session's.
func chatLinkSenderName(link store.ChatLink, sessionPrincipalID string, message store.ChatLinkMessage) (string, bool) {
	name := message.SenderPersonDisplayName
	if name == "" {
		name = link.PersonDisplayName
	}
	isOperator := sessionPrincipalID != "" && message.SenderPrincipalID == sessionPrincipalID
	return name, isOperator
}

func platformName(platform string) string {
	switch platform {
	case "discord":
		return "Discord"
	}
	return platform
}

// --- multichat ---

type multichatAccounts struct {
	BotAccounts []struct {
		ID          string `json:"id"`
		Platform    string `json:"platform"`
		DisplayName string `json:"display_name"`
	} `json:"bot_accounts"`
}

func (c *ChatLinks) call(ctx context.Context, method, path string, body any, out any) (int, error) {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		reader = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.MultichatURL, "/")+path, reader)
	if err != nil {
		return 0, err
	}
	if c.Token != nil {
		token, err := c.Token(ctx)
		if err != nil {
			return 0, fmt.Errorf("multichat token from auth-store: %w", err)
		}
		request.Header.Set("Authorization", "Bearer "+token)
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := c.HTTPClient.Do(request)
	if err != nil {
		return 0, fmt.Errorf("multichat %s %s: %w", method, path, err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		return response.StatusCode, fmt.Errorf("multichat %s %s: %w", method, path, err)
	}
	if response.StatusCode != http.StatusOK {
		return response.StatusCode, fmt.Errorf("multichat %s %s: %d %s", method, path, response.StatusCode, strings.TrimSpace(string(data)))
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return response.StatusCode, fmt.Errorf("multichat %s %s: %w", method, path, err)
		}
	}
	return response.StatusCode, nil
}

// botAccountName answers the display name multichat gives a bot account on
// platform, or an error when multichat holds no such bot.
func (c *ChatLinks) botAccountName(ctx context.Context, accountID, platform string) (string, error) {
	var accounts multichatAccounts
	if _, err := c.call(ctx, http.MethodGet, "/accounts", nil, &accounts); err != nil {
		return "", err
	}
	for _, account := range accounts.BotAccounts {
		if account.ID == accountID {
			if account.Platform != platform {
				return "", fmt.Errorf("multichat's account %s is on %s, not %s", accountID, account.Platform, platform)
			}
			return account.DisplayName, nil
		}
	}
	return "", fmt.Errorf("multichat holds no bot account %s (GET /accounts lists them)", accountID)
}

type multichatSendResult struct {
	MessageIDs []string `json:"message_ids"`
}

// SendIntoSessionAsTheServer is ChatLinks.sendIntoSession in production: the
// send POST /sessions/{id}/send makes, as the server, with its status and
// body.
func (s *Service) SendIntoSessionAsTheServer(sessionID string, request msg.SendMessageRequest) (int, []byte) {
	answer := s.Sessions.SendMessageFromThisServer(context.Background(), sessionID, request, messagesender.SenderIDs{})
	return answer.Status, answer.Body
}

// --- routes ---

func (s *Service) chatLinksOrRefuse(w http.ResponseWriter) bool {
	if s.ChatLinks == nil {
		httpjson.WriteJSONError(w, http.StatusServiceUnavailable, "chat_links_off", ErrOff.Error())
		return false
	}
	return true
}

// HandleCreateChatLink: POST /sessions/{id}/chat-links.
func (s *Service) HandleCreateChatLink(w http.ResponseWriter, r *http.Request) {
	if !s.chatLinksOrRefuse(w) {
		return
	}
	session, err := s.Store.GetSession(r.PathValue("id"))
	if err != nil {
		httpjson.WriteSessionReadError(w, r.PathValue("id"), err)
		return
	}
	var create msg.ChatLinkCreate
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&create); err != nil {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_chat_link", "body is not a chat link: "+err.Error())
		return
	}
	for field, value := range map[string]string{"account_id": create.AccountID, "platform": create.Platform,
		"conversation_id": create.ConversationID, "person_display_name": create.PersonDisplayName} {
		if strings.TrimSpace(value) == "" {
			httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_chat_link", field+" is required")
			return
		}
	}
	if _, err := s.ChatLinks.botAccountName(r.Context(), create.AccountID, create.Platform); err != nil {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "unknown_account", err.Error())
		return
	}
	caller, _ := requestcaller.FromRequest(r)
	if session.Purpose == store.AccountChatPurpose && !caller.IsAdministrator {
		http.Error(w, "only an administrator can link an account chat", http.StatusForbidden)
		return
	}
	link := store.ChatLink{
		SessionID: session.SessionID, AccountID: create.AccountID, Platform: create.Platform,
		ConversationID: create.ConversationID, PersonDisplayName: create.PersonDisplayName,
		CreatedByPrincipalID: caller.PrincipalID, CreatedBySessionAgent: caller.PostingAgentOfSessionID != "",
		CreatedAt: s.ChatLinks.Now(),
	}
	if caller.PostingAgentOfSessionID != "" {
		link.CreatedByPrincipalID = session.PrincipalID
	}
	created, err := s.Store.CreateChatLink(link)
	if errors.Is(err, store.ErrChatLinkConversationTaken) {
		httpjson.WriteJSONError(w, http.StatusConflict, "conversation_taken", err.Error()+"; end that link first")
		return
	}
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "store_failed", err.Error())
		return
	}
	log.Printf("[chat-links] %s: session %s linked to %s %s conversation %s (%s)", created.ID, created.SessionID, created.Platform, created.AccountID, created.ConversationID, created.PersonDisplayName)
	httpjson.WriteJSON(w, created)
}

// HandleListChatLinks: GET /sessions/{id}/chat-links.
func (s *Service) HandleListChatLinks(w http.ResponseWriter, r *http.Request) {
	links, err := s.Store.ListChatLinks(r.PathValue("id"))
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "store_failed", err.Error())
		return
	}
	httpjson.WriteJSON(w, links)
}

// HandleGetChatLink: GET /sessions/{id}/chat-links/{link_id}, with its log.
func (s *Service) HandleGetChatLink(w http.ResponseWriter, r *http.Request) {
	link, err := s.Store.GetChatLink(r.PathValue("id"), r.PathValue("link_id"))
	if errors.Is(err, store.ErrChatLinkNotFound) {
		http.Error(w, "chat link not found", http.StatusNotFound)
		return
	}
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "store_failed", err.Error())
		return
	}
	if link.Messages, err = s.Store.ChatLinkMessages(link.ID); err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "store_failed", err.Error())
		return
	}
	httpjson.WriteJSON(w, link)
}

// HandleEndChatLink: POST /sessions/{id}/chat-links/{link_id}/end. What the
// person sends after it is not kept; a reply already written is still sent.
func (s *Service) HandleEndChatLink(w http.ResponseWriter, r *http.Request) {
	link, err := s.Store.EndChatLink(r.PathValue("id"), r.PathValue("link_id"), time.Now().UTC())
	if errors.Is(err, store.ErrChatLinkNotFound) {
		http.Error(w, "chat link not found", http.StatusNotFound)
		return
	}
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "store_failed", err.Error())
		return
	}
	log.Printf("[chat-links] %s ended", link.ID)
	httpjson.WriteJSON(w, link)
}

// --- inbound ---

// KeepInbound keeps one message a person sent for the active link holding
// its conversation. It answers false with no error for a message no link
// holds, or one already kept.
func (s *Service) KeepInbound(inbound incomingmessages.ChatMessageReceived) (bool, error) {
	message, held, err := s.inboundChatLinkMessageOf(inbound)
	if err != nil || !held {
		return false, err
	}
	kept, err := s.Store.AddInboundChatLinkMessage(message)
	if err != nil {
		return false, err
	}
	if kept {
		log.Printf("[chat-links] %s: kept %s", message.LinkID, message.MultichatEventID)
	}
	return kept, nil
}

// inboundChatLinkMessageOf answers what to keep for a message, and false
// when no active link holds its conversation.
func (s *Service) inboundChatLinkMessageOf(inbound incomingmessages.ChatMessageReceived) (store.InboundChatLinkMessage, bool, error) {
	if inbound.ReceivingAccountID == "" || inbound.PlatformChannelID == "" {
		return store.InboundChatLinkMessage{}, false, nil
	}
	link, found, err := s.Store.ActiveChatLinkFor(inbound.ReceivingAccountID, inbound.Platform, inbound.PlatformChannelID)
	if err != nil || !found {
		return store.InboundChatLinkMessage{}, false, err
	}
	var attachments []msg.ChatLinkAttachment
	for _, attachment := range inbound.Attachments {
		attachments = append(attachments, msg.ChatLinkAttachment{URL: attachment.URL, Filename: attachment.Filename, ContentType: attachment.ContentType, SizeBytes: attachment.SizeBytes})
	}
	return store.InboundChatLinkMessage{
		LinkID: link.ID, MultichatEventID: inbound.EventID, Body: inbound.Body, Attachments: attachments,
		PlatformMessageID: inbound.PlatformMessageID, SenderPlatformUserID: inbound.SenderPlatformUserID,
		SenderPlatformDisplayName: inbound.SenderDisplayName, RepliesToPlatformMessageID: inbound.RepliesToPlatformMessageID,
		At: time.Now().UTC()}, true, nil
}

// --- the sweep ---

// Run delivers and sends until ctx ends: on every kick and every
// chatLinkSweepInterval.
func (s *Service) Run(ctx context.Context) {
	if s.ChatLinks == nil {
		return
	}
	ticker := time.NewTicker(chatLinkSweepInterval)
	defer ticker.Stop()
	for {
		s.Sweep(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-s.ChatLinks.Kick:
		}
	}
}

func (s *Service) Sweep(ctx context.Context) {
	s.ChatLinks.mu.Lock()
	defer s.ChatLinks.mu.Unlock()
	links, err := s.Store.ActiveChatLinks()
	if err != nil {
		log.Printf("[chat-links] ERROR: read active links: %v", err)
		return
	}
	for _, link := range links {
		s.settleChatLinkTurnWithoutEnd(link)
		// A message an administrator sent in answer to an account chat's
		// question, as a reply to the question's message or as the next
		// message after it, is taken before anything is delivered. While one
		// cannot be judged, nothing on the link goes into its session: the
		// answer must not reach the session the DM is linked to instead.
		if err := s.takeAdministratorAnswers(ctx, link); err != nil {
			log.Printf("[account-chat] ERROR: %s: %v", link.ID, err)
			continue
		}
		s.deliverChatLinkInbound(ctx, link)
	}
	s.sendDueChatLinkReplies(ctx)
}

// deliverChatLinkInbound sends a link's pending messages into its session,
// together, when the session is free and no earlier delivery is in it.
func (s *Service) deliverChatLinkInbound(ctx context.Context, link store.ChatLink) {
	inSession, err := s.Store.ChatLinkMessagesGoingIntoSessionInState(link.ID, msg.ChatLinkMessageInSession)
	if err != nil {
		log.Printf("[chat-links] ERROR: %s: read messages in session: %v", link.ID, err)
		return
	}
	if len(inSession) > 0 {
		return
	}
	pending, err := s.Store.ChatLinkMessagesGoingIntoSessionInState(link.ID, msg.ChatLinkMessagePending)
	if err != nil {
		log.Printf("[chat-links] ERROR: %s: read pending messages: %v", link.ID, err)
		return
	}
	if len(pending) == 0 {
		return
	}
	session, err := s.Store.GetSession(link.SessionID)
	if err != nil {
		log.Printf("[chat-links] ERROR: %s: session %s: %v", link.ID, link.SessionID, err)
		return
	}
	if !chatLinkSessionIsFree(msg.SessionState(session.State)) {
		return
	}
	if session.Purpose == store.AccountChatPurpose {
		if err := s.beginAccountTurn(ctx, link, session.PrincipalID, pending); err != nil {
			log.Printf("[account-chat] ERROR: %s: %v", link.ID, err)
		}
		return
	}
	// Only an account chat takes an administrator's line, and nothing writes
	// one anywhere else; one found here is refused, never sent in as a
	// person's message.
	fromPeople := pending[:0:0]
	for _, message := range pending {
		if message.Direction == msg.ChatLinkInbound {
			fromPeople = append(fromPeople, message)
			continue
		}
		log.Printf("[chat-links] ERROR: %s: %s is an administrator's line on a link whose session %s is not an account chat; refused", link.ID, message.ID, link.SessionID)
		if err := s.Store.SetChatLinkMessageState(message.ID, msg.ChatLinkMessageFailed, "only an account chat takes an administrator's line", nil, s.ChatLinks.Now()); err != nil {
			log.Printf("[chat-links] ERROR: %s: mark %s failed: %v", link.ID, message.ID, err)
			return
		}
	}
	if len(fromPeople) == 0 {
		return
	}
	pending, err = s.resolveChatLinkSenders(ctx, link, session.PrincipalID, fromPeople)
	if err != nil {
		return
	}
	accountName, err := s.ChatLinks.botAccountName(ctx, link.AccountID, link.Platform)
	if err != nil {
		log.Printf("[chat-links] %s: the account's name is unknown (%v); labeling by platform only", link.ID, err)
		accountName = ""
	}
	ids := make([]string, len(pending))
	for index, message := range pending {
		ids[index] = message.ID
	}
	deliveryID := DeliveryIDPrefix + pending[0].ID
	status, body := s.ChatLinks.SendIntoSession(link.SessionID,
		msg.SendMessageRequest{Message: InboundText(link, session.PrincipalID, accountName, pending), ClientRequestID: deliveryID})
	now := s.ChatLinks.Now()
	if status != http.StatusOK {
		reason := fmt.Sprintf("the session refused it with %d: %s", status, strings.TrimSpace(string(body)))
		log.Printf("[chat-links] ERROR: %s: deliver %v: %s", link.ID, ids, reason)
		if err := s.Store.RecordChatLinkDeliveryAttemptFailed(ids, reason, now); err != nil {
			log.Printf("[chat-links] ERROR: %s: record the failed delivery: %v", link.ID, err)
		}
		return
	}
	var sent msg.SendMessageResponse
	if err := json.Unmarshal(body, &sent); err != nil {
		log.Printf("[chat-links] ERROR: %s: the send's answer %q: %v", link.ID, body, err)
	}
	bridgeMessageID := sent.MessageID
	if bridgeMessageID == "" {
		bridgeMessageID = sent.HeldMessageID
	}
	if err := s.Store.MarkChatLinkMessagesInSession(ids, deliveryID, bridgeMessageID, now); err != nil {
		log.Printf("[chat-links] ERROR: %s: %v were sent into %s but not marked: %v", link.ID, ids, link.SessionID, err)
		return
	}
	log.Printf("[chat-links] %s: delivered %v into %s as %s", link.ID, ids, link.SessionID, deliveryID)
}

// settleChatLinkTurnWithoutEnd fails a delivery whose session is free again
// with no turn end seen for it: the turn ended in an error or was cut off,
// which reports no turn end.
func (s *Service) settleChatLinkTurnWithoutEnd(link store.ChatLink) {
	inSession, err := s.Store.ChatLinkMessagesGoingIntoSessionInState(link.ID, msg.ChatLinkMessageInSession)
	if err != nil || len(inSession) == 0 {
		return
	}
	if _, running := s.running.Load(inSession[0].DeliveryID); running {
		return
	}
	if s.ChatLinks.Now().Sub(inSession[0].UpdatedAt) < TurnWithoutEndAfter {
		return
	}
	session, err := s.Store.GetSession(link.SessionID)
	if err != nil || !chatLinkSessionIsFree(msg.SessionState(session.State)) {
		return
	}
	reason := fmt.Sprintf("the session is %s and no end of the turn was seen, so there is no reply to send", session.State)
	s.finishChatLinkDelivery(link, inSession[0].DeliveryID, "", reason)
}

// OnTurnEnd takes the final reply of a turn a chat link started.
// Any turn end wakes the sweep, since the session is free now.
func (s *Service) OnTurnEnd(bridgeID string, ev *msg.Event, state msg.SessionState) {
	if s.ChatLinks == nil {
		return
	}
	defer s.ChatLinks.wake()
	if ev == nil || !strings.HasPrefix(ev.ClientRequestID, DeliveryIDPrefix) {
		return
	}
	delivered, err := s.Store.ChatLinkMessagesOfDelivery(ev.ClientRequestID)
	if err != nil || len(delivered) == 0 {
		log.Printf("[chat-links] ERROR: session %s ended turn %s but its messages were not found: %v", bridgeID, ev.ClientRequestID, err)
		return
	}
	link, err := s.Store.ChatLinkOfMessage(delivered[0])
	if err != nil {
		log.Printf("[chat-links] ERROR: the link of %s: %v", delivered[0].ID, err)
		return
	}
	reply, reason := "", ""
	switch {
	case ev.Result == nil:
		reason = "the turn ended with no result"
	case ev.Result.IsError || state == msg.SessionError || state == msg.SessionAborted:
		reason = fmt.Sprintf("the turn ended in %s: %s", state, strings.TrimSpace(ev.Result.Text))
	case strings.TrimSpace(ev.Result.Text) == "":
		reason = "the turn's final reply was empty"
	default:
		reply = ev.Result.Text
	}
	s.ChatLinks.mu.Lock()
	defer s.ChatLinks.mu.Unlock()
	s.finishChatLinkDelivery(link, ev.ClientRequestID, reply, reason)
}

// finishChatLinkDelivery closes a delivery: the messages that went into the
// session with it, the person's and an administrator's, are delivered, and
// its reply is kept to send, or failed with reason when there is none — and
// then the session is told.
func (s *Service) finishChatLinkDelivery(link store.ChatLink, deliveryID, reply, reason string) {
	now := s.ChatLinks.Now()
	delivered, err := s.Store.ChatLinkMessagesOfDelivery(deliveryID)
	if err != nil {
		log.Printf("[chat-links] ERROR: %s: read delivery %s: %v", link.ID, deliveryID, err)
		return
	}
	for _, message := range delivered {
		if message.Direction != msg.ChatLinkOutbound && message.State == msg.ChatLinkMessageInSession {
			if err := s.Store.SetChatLinkMessageState(message.ID, msg.ChatLinkMessageDelivered, "", nil, now); err != nil {
				log.Printf("[chat-links] ERROR: %s: mark %s delivered: %v", link.ID, message.ID, err)
			}
		}
	}
	state := msg.ChatLinkMessagePending
	if reply == "" {
		state = msg.ChatLinkMessageFailed
	}
	outbound, err := s.Store.AddOutboundChatLinkMessage(link.ID, deliveryID, reply, state, reason, now)
	if err != nil {
		log.Printf("[chat-links] ERROR: %s: keep the reply to %s: %v", link.ID, deliveryID, err)
		return
	}
	if state == msg.ChatLinkMessageFailed {
		log.Printf("[chat-links] %s: no reply for %s: %s", link.ID, deliveryID, reason)
		s.reportChatLinkFailure(link, outbound, reason)
	}
}

// sendDueChatLinkReplies sends every reply whose attempt is due.
func (s *Service) sendDueChatLinkReplies(ctx context.Context) {
	due, err := s.Store.DueOutboundChatLinkMessages(s.ChatLinks.Now())
	if err != nil {
		log.Printf("[chat-links] ERROR: read due replies: %v", err)
		return
	}
	for _, reply := range due {
		link, err := s.Store.ChatLinkOfMessage(reply)
		if err != nil {
			log.Printf("[chat-links] ERROR: the link of %s: %v", reply.ID, err)
			continue
		}
		s.sendChatLinkReply(ctx, link, reply)
	}
}

func (s *Service) sendChatLinkReply(ctx context.Context, link store.ChatLink, reply store.ChatLinkMessage) {
	body, files := s.chatLinkReplyForRecipient(ctx, link, reply.Body)
	send := map[string]any{"account_id": link.AccountID, "channel_id": link.ConversationID, "body": body}
	if len(files) > 0 {
		send["files"] = files
	}
	var result multichatSendResult
	status, err := s.ChatLinks.call(ctx, http.MethodPost, "/messages/send", send, &result)
	now := s.ChatLinks.Now()
	if err == nil {
		if body != reply.Body {
			if err := s.Store.SetChatLinkMessageSentBody(reply.ID, body); err != nil {
				log.Printf("[chat-links] ERROR: %s: %s was sent with its references drawn but that was not recorded: %v", link.ID, reply.ID, err)
			}
		}
		if err := s.Store.SetChatLinkMessageState(reply.ID, msg.ChatLinkMessageDelivered, "", result.MessageIDs, now); err != nil {
			log.Printf("[chat-links] ERROR: %s: %s was sent as %v but not marked: %v", link.ID, reply.ID, result.MessageIDs, err)
		}
		log.Printf("[chat-links] %s: sent %s to %s as %v", link.ID, reply.ID, link.PersonDisplayName, result.MessageIDs)
		return
	}
	// A refusal that says what was wrong with the send will say it again;
	// a part already sent must not be sent twice.
	partlySent := status == http.StatusBadGateway && strings.Contains(err.Error(), `"message_ids"`)
	if status == http.StatusBadRequest || status == http.StatusNotFound || partlySent || reply.Attempts+1 >= chatLinkSendAttempts {
		reason := err.Error()
		if reply.Attempts+1 >= chatLinkSendAttempts {
			reason = fmt.Sprintf("gave up after %d attempts: %s", reply.Attempts+1, reason)
		}
		if err := s.Store.SetChatLinkMessageState(reply.ID, msg.ChatLinkMessageFailed, reason, nil, now); err != nil {
			log.Printf("[chat-links] ERROR: %s: mark %s failed: %v", link.ID, reply.ID, err)
		}
		log.Printf("[chat-links] ERROR: %s: %s will not be sent: %s", link.ID, reply.ID, reason)
		s.reportChatLinkFailure(link, reply, reason)
		return
	}
	wait := chatLinkFirstRetry << reply.Attempts
	if wait <= 0 || wait > chatLinkLongestRetry {
		wait = chatLinkLongestRetry
	}
	if err := s.Store.RecordChatLinkSendFailed(reply.ID, err.Error(), now.Add(wait), now); err != nil {
		log.Printf("[chat-links] ERROR: %s: record the failed send of %s: %v", link.ID, reply.ID, err)
	}
	log.Printf("[chat-links] %s: send %s failed (attempt %d), trying again in %s: %v", link.ID, reply.ID, reply.Attempts+1, wait, err)
}

// reportChatLinkFailure tells the session a reply did not reach the person.
// The report's turn carries a report request id, so its reply goes nowhere.
func (s *Service) reportChatLinkFailure(link store.ChatLink, reply store.ChatLinkMessage, reason string) {
	text := fmt.Sprintf("Chat link %s: your reply to %s was not sent (%s). %s has not heard back from you about their last message; reply to this turn goes only to the operator, not to %s.",
		link.ID, link.PersonDisplayName, reason, link.PersonDisplayName, link.PersonDisplayName)
	if reply.Body != "" {
		text += "\n\nThe reply that was not sent:\n\n" + reply.Body
	}
	go func() {
		status, body := s.ChatLinks.SendIntoSession(link.SessionID,
			msg.SendMessageRequest{Message: text, ClientRequestID: ReportRequestIDPrefix + reply.ID})
		if status != http.StatusOK {
			log.Printf("[chat-links] ERROR: %s: session %s was not told that %s failed: %d %s", link.ID, link.SessionID, reply.ID, status, strings.TrimSpace(string(body)))
		}
	}()
}
