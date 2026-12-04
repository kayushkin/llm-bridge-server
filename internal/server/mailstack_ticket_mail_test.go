package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/kayushkin/llm-bridge/msg"

	"github.com/kayushkin/llm-bridge-server/internal/access/grants"
	"github.com/kayushkin/llm-bridge-server/internal/access/login"
	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/mail"
	"github.com/kayushkin/llm-bridge-server/internal/mail/ticketmail"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	issuesmodel "github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/model"
)

// These tests run ticket mail as main wires it: the mail module asking the
// issues module in this process about cards, and principal-store and
// grant-store about people, with no fake between them.

func ticketMailErrorCode(t *testing.T, response *httptest.ResponseRecorder) string {
	t.Helper()
	var answer struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil {
		t.Fatalf("answer %s: %v", response.Body, err)
	}
	return answer.Code
}

func (test *mailstackTestServer) turnOn(t *testing.T, keys ...string) {
	t.Helper()
	for _, key := range keys {
		if err := test.server.settings.Set(key, "true"); err != nil {
			t.Fatalf("turn %s on: %v", key, err)
		}
	}
}

// ingressCaller mints an ingress credential for desk and answers a caller
// that carries it and nothing else.
func (test *mailstackTestServer) ingressCaller(t *testing.T) accessTestCaller {
	t.Helper()
	var credential struct {
		Token string `json:"token"`
	}
	test.mustDecode(t, test.call(t, callerServiceTokenAlone, "POST", "/mail/api/ingress/credentials", `{"source":"custody","account_ids":["desk"]}`), http.StatusCreated, &credential)
	if credential.Token == "" {
		t.Fatal("the minted credential carries no token")
	}
	return accessTestCaller{"a source with an ingress credential", func(_ *accessTestServer, request *http.Request) {
		request.Header.Set(mail.IngressTokenHeader, credential.Token)
	}}
}

// push delivers one received message into desk and answers its id there.
func (test *mailstackTestServer) push(t *testing.T, source accessTestCaller, providerID, messageID, inReplyTo string) string {
	t.Helper()
	message := map[string]any{"provider_message_id": providerID, "source_revision": "r1", "subject": "Printer", "message_id": messageID,
		"from": map[string]string{"email": "pat@demo.invalid"}, "received_at": "2026-10-19T08:00:00Z", "body_text": "hello"}
	if inReplyTo != "" {
		message["in_reply_to"] = inReplyTo
	}
	return test.pushMessage(t, source, message)
}

// pushMessage delivers message, in the ingress contract's own fields.
func (test *mailstackTestServer) pushMessage(t *testing.T, source accessTestCaller, message map[string]any) string {
	t.Helper()
	body, err := json.Marshal(map[string]any{"deliveries": []any{map[string]any{"delivery_id": fmt.Sprintf("delivery-%v", message["provider_message_id"]), "account_id": "desk", "message": message}}})
	if err != nil {
		t.Fatal(err)
	}
	var answer struct {
		Results []struct {
			Locator string `json:"locator"`
		} `json:"results"`
	}
	test.mustDecode(t, test.call(t, source, "POST", "/mail/api/ingress/deliveries", string(body)), http.StatusOK, &answer)
	if len(answer.Results) != 1 || !strings.HasPrefix(answer.Results[0].Locator, "desk:") {
		t.Fatalf("push %v: %+v", message["provider_message_id"], answer)
	}
	return strings.TrimPrefix(answer.Results[0].Locator, "desk:")
}

func (test *mailstackTestServer) intakePass(t *testing.T, body string) {
	t.Helper()
	if response := test.call(t, callerServiceTokenAlone, "POST", "/mail/api/ticket-intake/process", body); response.Code != http.StatusOK {
		t.Fatalf("intake pass %s: %d %s", body, response.Code, response.Body)
	}
}

func (test *mailstackTestServer) intakeRowOf(t *testing.T, messageID string) ticketmail.IntakeMessage {
	t.Helper()
	var answer struct {
		Messages []ticketmail.IntakeMessage `json:"messages"`
	}
	test.mustDecode(t, test.call(t, callerServiceTokenAlone, "GET", "/mail/api/ticket-intake/messages?account=desk", ""), http.StatusOK, &answer)
	for _, row := range answer.Messages {
		if row.MessageID == messageID {
			return row
		}
	}
	t.Fatalf("the intake ledger holds no row for desk:%s among %d", messageID, len(answer.Messages))
	return ticketmail.IntakeMessage{}
}

// mailEventsOf counts a card's email_received and email_sent events and its
// email links, read from issues' own store.
func (test *mailstackTestServer) mailEventsOf(t *testing.T, cardID string) (received, sent int, emailLinks []string) {
	t.Helper()
	events, err := test.kanban.ListCardEvents(cardID, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		switch event.Kind {
		case issuesmodel.EventEmailReceived:
			received++
		case issuesmodel.EventEmailSent:
			sent++
		}
	}
	links, err := test.kanban.ListCardLinks(cardID)
	if err != nil {
		t.Fatal(err)
	}
	for _, link := range links {
		if link.EntityType == "email" {
			emailLinks = append(emailLinks, link.EntityRef)
		}
	}
	return received, sent, emailLinks
}

// recordingTransport is a provider that takes every message and stores no
// copy of it.
type recordingTransport struct {
	mutex sync.Mutex
	sent  []mail.OutboundDelivery
}

func (transport *recordingTransport) Send(_ context.Context, delivery mail.OutboundDelivery) (mail.OutboundReceipt, error) {
	transport.mutex.Lock()
	defer transport.mutex.Unlock()
	transport.sent = append(transport.sent, delivery)
	return mail.OutboundReceipt{ProviderMessageID: fmt.Sprintf("provider-%d", len(transport.sent))}, nil
}

func (transport *recordingTransport) Lookup(context.Context, string, string) (mail.OutboundLookup, error) {
	return mail.OutboundLookup{}, errors.New("this test never looks a message up")
}

func (transport *recordingTransport) deliveries() []mail.OutboundDelivery {
	transport.mutex.Lock()
	defer transport.mutex.Unlock()
	return append([]mail.OutboundDelivery(nil), transport.sent...)
}

// Until the operator turns each switch on, every write of ticket mail is
// refused, by the settings this server stores.
func TestTicketMailIsOffUntilItsStoredSettingsAreTurnedOn(t *testing.T) {
	test := newMailstackTestServer(t)
	for _, refused := range []struct {
		caller             accessTestCaller
		method, path, body string
		code               string
	}{
		{callerServiceTokenAlone, "POST", "/mail/api/ticket-intake/process", `{"start_at_newest":true}`, "mail_ticket_intake_off"},
		{callerAdministratorThroughDash, "POST", "/mail/api/reply-drafts",
			`{"account_id":"desk","card_id":"` + test.seenCardID + `","in_reply_to_message_id":"` + test.linkedMessageID + `","content":{"to":[{"email":"pat@demo.invalid"}],"subject":"Re: Printer","body_text":"Restart it."}}`,
			"mail_reply_drafts_off"},
	} {
		response := test.call(t, refused.caller, refused.method, refused.path, refused.body)
		if response.Code != http.StatusServiceUnavailable || ticketMailErrorCode(t, response) != refused.code {
			t.Errorf("%s %s with every switch off = %d %s, want 503 %s", refused.method, refused.path, response.Code, response.Body, refused.code)
		}
	}
	// Reading the state of intake is not refused: it says intake is off.
	var status struct {
		Enabled bool `json:"enabled"`
	}
	test.mustDecode(t, test.call(t, callerServiceTokenAlone, "GET", "/mail/api/ticket-intake", ""), http.StatusOK, &status)
	if status.Enabled {
		t.Fatal("intake reads as on with its setting at the default")
	}
}

// A customer's reply reaches the card of the message it answers, through
// issues itself, once, however often intake runs.
func TestIntakeLinksAReplyToItsCardThroughIssuesOnce(t *testing.T) {
	test := newMailstackTestServer(t)
	test.turnOn(t, config.SettingMailTicketIntakeEnabled)
	source := test.ingressCaller(t)

	first := test.push(t, source, "SRC-FIRST", "first@customer.example", "")
	test.intakePass(t, `{"start_after_seq":0}`)
	row := test.intakeRowOf(t, first)
	if row.State != ticketmail.IntakePending || row.PendingReason != ticketmail.PendingNoThreadMatch {
		t.Fatalf("a first message: %+v, want pending with no thread match", row)
	}
	// The fixture's two messages were linked to cards before intake existed:
	// intake records them as linked and asks issues for nothing.
	if fixture := test.intakeRowOf(t, test.linkedMessageID); fixture.State != ticketmail.IntakeLinked || fixture.CardID != test.seenCardID {
		t.Fatalf("a message a card already links: %+v", fixture)
	}
	if received, _, _ := test.mailEventsOf(t, test.seenCardID); received != 0 {
		t.Fatalf("recording an existing link wrote %d email_received events", received)
	}

	// A person opens the ticket's thread by linking the first message.
	linkPath := "/mail/api/ticket-intake/messages/" + row.ID + "/link"
	linkBody := `{"card_id":"` + test.seenCardID + `","reason":"new ticket"}`
	if response := test.call(t, callerAdministratorThroughDash, "POST", linkPath, linkBody); response.Code != http.StatusOK {
		t.Fatalf("the administrator's link: %d %s", response.Code, response.Body)
	}
	reply := test.push(t, source, "SRC-REPLY", "reply@customer.example", "first@customer.example")
	test.intakePass(t, `{}`)
	linked := test.intakeRowOf(t, reply)
	if linked.State != ticketmail.IntakeLinked || linked.CardID != test.seenCardID || linked.MatchedBy != ticketmail.MatchedByInReplyTo || linked.CardLinkID == "" {
		t.Fatalf("the reply: %+v, want linked to the card by In-Reply-To", linked)
	}
	test.intakePass(t, `{"retry_unmatched":true}`)
	test.intakePass(t, `{}`)
	received, sent, links := test.mailEventsOf(t, test.seenCardID)
	if received != 2 || sent != 0 {
		t.Errorf("the card's events: %d received and %d sent, want 2 and 0", received, sent)
	}
	want := map[string]int{"desk:" + test.linkedMessageID: 1, "desk:" + first: 1, "desk:" + reply: 1}
	for _, link := range links {
		want[link]--
	}
	for locator, missing := range want {
		if missing != 0 {
			t.Errorf("the card's email links %v: %s is off by %d", links, locator, missing)
		}
	}
	if received, _, links := test.mailEventsOf(t, test.unseenCardID); received != 0 || len(links) != 1 {
		t.Errorf("the other card: %d received events and links %v, want none and its one", received, links)
	}
}

// What a person may do with ticket mail follows the board grants and mail
// grants grant-store holds, and a session's agent is never that person.
func TestTicketMailFollowsBoardAndMailGrantsAndRefusesASessionsAgent(t *testing.T) {
	transport := &recordingTransport{}
	test := newMailstackTestServerSendingThrough(t, transport)
	test.turnOn(t, config.SettingMailTicketIntakeEnabled, config.SettingMailReplyDraftsEnabled)
	source := test.ingressCaller(t)
	first := test.push(t, source, "SRC-FIRST", "first@customer.example", "")
	unrelated := test.push(t, source, "SRC-OTHER", "other@customer.example", "")
	test.intakePass(t, `{"start_after_seq":0}`)
	row := test.intakeRowOf(t, first)
	linkPath := func(row ticketmail.IntakeMessage) string {
		return "/mail/api/ticket-intake/messages/" + row.ID + "/link"
	}
	linkBody := `{"card_id":"` + test.seenCardID + `","reason":"new ticket"}`

	// The member views one board and reads no mailbox.
	if response := test.call(t, callerMemberThroughDash, "GET", "/mail/api/ticket-intake/messages?account=desk", ""); response.Code != http.StatusForbidden {
		t.Errorf("the member listing intake of a mailbox they may not read = %d %s, want 403", response.Code, response.Body)
	}
	if response := test.call(t, callerMemberThroughDash, "POST", linkPath(row), linkBody); response.Code != http.StatusNotFound {
		t.Errorf("the member linking a message of a mailbox they may not read = %d %s, want 404", response.Code, response.Body)
	}
	if response := test.call(t, callerAdministratorThroughDash, "POST", linkPath(row), linkBody); response.Code != http.StatusOK {
		t.Fatalf("the administrator's link: %d %s", response.Code, response.Body)
	}
	if response := test.call(t, callerMemberThroughDash, "GET", "/mail/api/reply-drafts?card_id="+test.unseenCardID, ""); response.Code != http.StatusNotFound || ticketMailErrorCode(t, response) != "ticket_card_not_found" {
		t.Errorf("the member reading drafts of a card they may not view = %d %s, want 404 ticket_card_not_found", response.Code, response.Body)
	}
	if response := test.call(t, callerMemberThroughDash, "GET", "/mail/api/reply-drafts?card_id="+test.seenCardID, ""); response.Code != http.StatusOK {
		t.Errorf("the member reading drafts of a card they may view = %d %s", response.Code, response.Body)
	}
	draftBody := `{"account_id":"desk","card_id":"` + test.seenCardID + `","in_reply_to_message_id":"` + first +
		`","content":{"to":[{"email":"pat@demo.invalid"}],"subject":"Re: Printer","body_text":"Restart it."}}`
	if response := test.call(t, callerMemberThroughDash, "POST", "/mail/api/reply-drafts", draftBody); response.Code != http.StatusForbidden || ticketMailErrorCode(t, response) != "ticket_card_not_editable" {
		t.Errorf("the member drafting on a card they may only view = %d %s, want 403 ticket_card_not_editable", response.Code, response.Body)
	}

	// With can_edit on the board the member drafts. Sending stays refused,
	// first by the switch and then for want of can_send_mail.
	grant := func(relation, resourceType, resourceID string) {
		t.Helper()
		if _, _, err := test.stores.Grants.Create(context.Background(), test.grantsDirectory(), test.server.grantResourceChecker(test.stores.Principals), grants.GrantRequest{
			PrincipalID: accessTestMemberID, Relation: relation, ResourceType: resourceType, ResourceID: resourceID,
		}); err != nil {
			t.Fatalf("grant the member %s on %s %s: %v", relation, resourceType, resourceID, err)
		}
	}
	grant(grants.RelationCanEdit, grants.ResourceTypeBoard, test.seenBoardID)
	var created struct {
		Draft ticketmail.ReplyDraft `json:"draft"`
	}
	test.mustDecode(t, test.call(t, callerMemberThroughDash, "POST", "/mail/api/reply-drafts", draftBody), http.StatusCreated, &created)
	authorizePath := "/mail/api/reply-drafts/" + created.Draft.ID + "/authorize"
	encoded, err := json.Marshal(map[string]any{"revision": created.Draft.Revision, "payload_sha256": created.Draft.PayloadSHA256})
	if err != nil {
		t.Fatal(err)
	}
	authorizeBody := string(encoded)
	if response := test.call(t, callerMemberThroughDash, "POST", authorizePath, authorizeBody); response.Code != http.StatusServiceUnavailable || ticketMailErrorCode(t, response) != "mail_outbound_off" {
		t.Errorf("authorizing with sending off = %d %s, want 503 mail_outbound_off", response.Code, response.Body)
	}
	test.turnOn(t, config.SettingMailOutboundEnabled)
	if response := test.call(t, callerMemberThroughDash, "POST", authorizePath, authorizeBody); response.Code != http.StatusForbidden || ticketMailErrorCode(t, response) != "mail_send_not_granted" {
		t.Errorf("the member authorizing with no can_send_mail = %d %s, want 403 mail_send_not_granted", response.Code, response.Body)
	}

	// The agent of an administrator's session carries the administrator's
	// principal, and is still not the person who decides.
	body, err := json.Marshal(msg.CreateSessionRequest{Type: msg.SessionTypeInteractive, Purpose: msg.PurposeChat, Origin: "test",
		Harness: msg.HarnessMock, InstanceID: test.instanceID})
	if err != nil {
		t.Fatal(err)
	}
	var session store.Session
	test.mustDecode(t, test.call(t, callerAdministratorWithLoginCookie, "POST", "/sessions", string(body)), http.StatusCreated, &session)
	test.server.cfg.PublicURL = gatedTestServerPublicURL
	environment, err := test.server.login.SessionAgentEnvironment(&session)
	if err != nil {
		t.Fatal(err)
	}
	token := ""
	for _, entry := range environment {
		if value, found := strings.CutPrefix(entry, login.PrincipalTokenEnvironmentVariable+"="); found {
			token = value
		}
	}
	if token == "" {
		t.Fatalf("no %s in the session agent's environment", login.PrincipalTokenEnvironmentVariable)
	}
	asAgent := accessTestCaller{"the session's agent", func(_ *accessTestServer, request *http.Request) {
		request.Header.Set("Authorization", "Bearer "+token)
	}}
	pending := test.intakeRowOf(t, unrelated)
	if response := test.call(t, asAgent, "GET", "/mail/api/ticket-intake/messages/"+pending.ID, ""); response.Code != http.StatusOK {
		t.Fatalf("the agent reads the intake row = %d %s", response.Code, response.Body)
	}
	for _, refused := range []struct{ path, body string }{
		{linkPath(pending), linkBody},
		{"/mail/api/ticket-intake/messages/" + pending.ID + "/dismiss", `{"reason":"not a ticket"}`},
		{authorizePath, authorizeBody},
	} {
		response := test.call(t, asAgent, "POST", refused.path, refused.body)
		if response.Code != http.StatusForbidden || ticketMailErrorCode(t, response) != "person_required" {
			t.Errorf("the agent's POST %s = %d %s, want 403 person_required", refused.path, response.Code, response.Body)
		}
	}
	if unchanged := test.intakeRowOf(t, unrelated); unchanged.State != ticketmail.IntakePending {
		t.Errorf("the intake row after the agent's attempts: %+v", unchanged)
	}
	// The agent may write a draft for a person to review.
	agentDraftBody := strings.Replace(draftBody, "Restart it.", "Try another tray.", 1)
	var agentDraft struct {
		Draft ticketmail.ReplyDraft `json:"draft"`
	}
	test.mustDecode(t, test.call(t, asAgent, "POST", "/mail/api/reply-drafts", agentDraftBody), http.StatusCreated, &agentDraft)
	if agentDraft.Draft.ControlledBy != ticketmail.ControlledByAgent {
		t.Errorf("the agent's draft is controlled by %q, want the agent", agentDraft.Draft.ControlledBy)
	}
	if sent := transport.deliveries(); len(sent) != 0 {
		t.Fatalf("%d messages left before anyone who may send authorized one", len(sent))
	}

	// With can_send_mail on the account, the member's authorization sends
	// exactly the reviewed draft, once.
	grant(grants.RelationCanSendMail, grants.ResourceTypeMailAccount, "desk")
	var authorized struct {
		Outbound ticketmail.OutboundMessage `json:"outbound"`
	}
	test.mustDecode(t, test.call(t, callerMemberThroughDash, "POST", authorizePath, authorizeBody), http.StatusOK, &authorized)
	test.mustDecode(t, test.call(t, callerMemberThroughDash, "POST", authorizePath, authorizeBody), http.StatusOK, &authorized)
	sent := transport.deliveries()
	if len(sent) != 1 || sent[0].BodyText != "Restart it." || sent[0].InReplyTo != "first@customer.example" || sent[0].RFCMessageID != authorized.Outbound.RFCMessageID ||
		authorized.Outbound.State != ticketmail.OutboundSent || authorized.Outbound.AuthorizedByPrincipalID != accessTestMemberID {
		t.Fatalf("after two identical authorizations: %d deliveries %+v, outbound %+v", len(sent), sent, authorized.Outbound)
	}
	// can_send_mail is not can_read_mail.
	if response := test.call(t, callerMemberThroughDash, "GET", "/mail/api/messages?account=desk", ""); response.Code != http.StatusForbidden {
		t.Errorf("the member listing the mailbox with can_send_mail only = %d %s, want 403", response.Code, response.Body)
	}
	// The reply's own copy arrives from the source's Sent folder, and issues
	// records the card's email_sent once.
	sentCopy := test.pushMessage(t, source, map[string]any{"provider_message_id": "SRC-SENT", "source_revision": "r1", "subject": "Re: Printer",
		"message_id": authorized.Outbound.RFCMessageID, "in_reply_to": "first@customer.example", "folder_id": "SENT",
		"from": map[string]string{"email": "desk@demo.invalid"}, "received_at": "2026-10-19T09:00:00Z", "body_text": "Restart it."})
	test.intakePass(t, `{}`)
	test.intakePass(t, `{"retry_unmatched":true}`)
	received, sentEvents, links := test.mailEventsOf(t, test.seenCardID)
	if received != 1 || sentEvents != 1 {
		t.Errorf("the card's events: %d received and %d sent, want 1 and 1", received, sentEvents)
	}
	found := 0
	for _, link := range links {
		if link == "desk:"+sentCopy {
			found++
		}
	}
	if found != 1 {
		t.Errorf("the card's email links %v hold the sent copy %d times, want once", links, found)
	}
	var after struct {
		Outbound ticketmail.OutboundMessage `json:"outbound"`
	}
	test.mustDecode(t, test.call(t, callerMemberThroughDash, "GET", "/mail/api/outbound/"+authorized.Outbound.ID, ""), http.StatusOK, &after)
	if after.Outbound.SentMessageID != sentCopy || after.Outbound.LinkState != ticketmail.LinkLinked {
		t.Errorf("the outbound message once its copy arrived: %+v", after.Outbound)
	}
}

// As main wires the module there is no transport, so an authorization sends
// nothing whoever makes it and whatever the settings say.
func TestNothingIsSentFromAServerWithNoTransport(t *testing.T) {
	test := newMailstackTestServer(t)
	test.turnOn(t, config.SettingMailTicketIntakeEnabled, config.SettingMailReplyDraftsEnabled, config.SettingMailOutboundEnabled)
	draftBody := `{"account_id":"desk","card_id":"` + test.seenCardID + `","in_reply_to_message_id":"` + test.linkedMessageID +
		`","content":{"to":[{"email":"pat@demo.invalid"}],"subject":"Re: Printer","body_text":"Restart it."}}`
	var created struct {
		Draft ticketmail.ReplyDraft `json:"draft"`
	}
	test.mustDecode(t, test.call(t, callerAdministratorThroughDash, "POST", "/mail/api/reply-drafts", draftBody), http.StatusCreated, &created)
	encoded, err := json.Marshal(map[string]any{"revision": created.Draft.Revision, "payload_sha256": created.Draft.PayloadSHA256})
	if err != nil {
		t.Fatal(err)
	}
	response := test.call(t, callerAdministratorThroughDash, "POST", "/mail/api/reply-drafts/"+created.Draft.ID+"/authorize", string(encoded))
	if response.Code != http.StatusServiceUnavailable || ticketMailErrorCode(t, response) != "mail_outbound_no_transport" {
		t.Fatalf("authorizing on a server with no transport = %d %s, want 503 mail_outbound_no_transport", response.Code, response.Body)
	}
	var after struct {
		Draft ticketmail.ReplyDraft `json:"draft"`
	}
	test.mustDecode(t, test.call(t, callerAdministratorThroughDash, "GET", "/mail/api/reply-drafts/"+created.Draft.ID, ""), http.StatusOK, &after)
	if after.Draft.State != ticketmail.DraftOpen {
		t.Errorf("the draft after the refused authorization is %s, want still a draft", after.Draft.State)
	}
	var outbox struct {
		Outbound []ticketmail.OutboundMessage `json:"outbound"`
	}
	test.mustDecode(t, test.call(t, callerServiceTokenAlone, "GET", "/mail/api/outbound", ""), http.StatusOK, &outbox)
	if len(outbox.Outbound) != 0 {
		t.Errorf("the outbox holds %d messages after a refused authorization", len(outbox.Outbound))
	}
}

// A source checks what the mailbox holds with its ingress credential and no
// login, and the credential opens nothing else of ticket mail.
func TestASourceReconcilesWithItsIngressCredentialAndNoLogin(t *testing.T) {
	test := newMailstackTestServer(t)
	path := "/mail/api/ingress/reconciliations"
	body := `{"account_id":"desk","messages":[{"provider_message_id":"SRC-1"},{"provider_message_id":"SRC-NEVER-SENT"}]}`
	if response := test.call(t, callerWithNoCredential, "POST", path, body); response.Code != http.StatusUnauthorized || !strings.Contains(response.Body.String(), mail.IngressTokenHeader) {
		t.Fatalf("no ingress token: %d %s, want mailstack's 401 naming its header", response.Code, response.Body)
	}
	source := test.ingressCaller(t)
	var answer struct {
		Counts map[string]int `json:"counts"`
	}
	test.mustDecode(t, test.call(t, source, "POST", path, body), http.StatusOK, &answer)
	if answer.Counts["missing"] != 1 || len(answer.Counts) != 2 {
		t.Fatalf("counts %v, want one missing and one the mailbox holds", answer.Counts)
	}
	for _, closed := range []string{"/mail/api/ticket-intake", "/mail/api/outbound", "/mail/api/ticket-intake/messages?account=desk"} {
		if response := test.call(t, source, "GET", closed, ""); response.Code != http.StatusUnauthorized {
			t.Errorf("the ingress credential on GET %s = %d %s, want 401", closed, response.Code, response.Body)
		}
	}
}
