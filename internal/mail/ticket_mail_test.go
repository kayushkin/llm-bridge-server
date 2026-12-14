package mail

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
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/mail/accounts"
	"github.com/kayushkin/llm-bridge-server/internal/mail/localmail"
	"github.com/kayushkin/llm-bridge-server/internal/mail/mailmodule"
	"github.com/kayushkin/llm-bridge-server/internal/mail/mailmodule/mailmoduletest"
	"github.com/kayushkin/llm-bridge-server/internal/mail/ticketmail"
)

// ─── Fakes ──────────────────────────────────────────────────────────────

// fakeTickets answers as issues: cards, who may view and edit each, and the
// email links cards hold. A test edits it between calls.
type fakeTickets struct {
	mu sync.Mutex
	// access is card → principal → "view" or "edit".
	access map[string]map[string]string
	links  []fakeTicketLink
	// down makes every call fail; refuse makes a link answer that refusal.
	down      bool
	refuse    *TicketRefusal
	linkCalls int
}

type fakeTicketLink struct {
	ID, CardID, Locator, ByPrincipalID, Actor string
	Sent                                      bool
}

func (f *fakeTickets) set(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

func (f *fakeTickets) TicketAccess(ctx context.Context, principalID, cardID string) (TicketCardAccess, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return TicketCardAccess{}, errors.New("issues is down")
	}
	level := f.access[cardID][principalID]
	return TicketCardAccess{MayView: level != "", MayEdit: level == "edit"}, nil
}

func (f *fakeTickets) TicketExists(ctx context.Context, cardID string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return false, errors.New("issues is down")
	}
	_, exists := f.access[cardID]
	return exists, nil
}

func (f *fakeTickets) TicketsLinkingMessage(ctx context.Context, locator string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return nil, errors.New("issues is down")
	}
	var cards []string
	for _, link := range f.links {
		if link.Locator == locator {
			cards = append(cards, link.CardID)
		}
	}
	return cards, nil
}

func (f *fakeTickets) LinkMessageToTicket(ctx context.Context, link TicketMessageLink) (TicketLinkReceipt, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.linkCalls++
	if f.down {
		return TicketLinkReceipt{}, errors.New("issues is down")
	}
	if f.refuse != nil {
		return TicketLinkReceipt{}, f.refuse
	}
	if _, exists := f.access[link.CardID]; !exists {
		return TicketLinkReceipt{}, &TicketRefusal{Status: http.StatusNotFound, Message: "not found"}
	}
	if link.ByPrincipalID != "" && f.access[link.CardID][link.ByPrincipalID] != "edit" {
		return TicketLinkReceipt{}, &TicketRefusal{Status: http.StatusForbidden, Message: "edit access to the card is required"}
	}
	for _, existing := range f.links {
		if existing.CardID == link.CardID && existing.Locator == link.Locator {
			return TicketLinkReceipt{LinkID: existing.ID}, nil
		}
	}
	made := fakeTicketLink{ID: fmt.Sprintf("link-%d", len(f.links)+1), CardID: link.CardID, Locator: link.Locator,
		ByPrincipalID: link.ByPrincipalID, Actor: link.Actor, Sent: link.Sent}
	f.links = append(f.links, made)
	return TicketLinkReceipt{LinkID: made.ID, Created: true}, nil
}

// linksOf is the links a card holds to one message.
func (f *fakeTickets) linksOf(cardID, locator string) []fakeTicketLink {
	f.mu.Lock()
	defer f.mu.Unlock()
	var found []fakeTicketLink
	for _, link := range f.links {
		if link.CardID == cardID && link.Locator == locator {
			found = append(found, link)
		}
	}
	return found
}

// fakeTransport is a mail provider that records what it was handed.
type fakeTransport struct {
	mu   sync.Mutex
	sent []OutboundDelivery
	// send decides each Send; nil accepts with a provider id.
	send    func(OutboundDelivery) (OutboundReceipt, error)
	lookup  OutboundLookup
	lookups int
}

func (f *fakeTransport) Send(ctx context.Context, delivery OutboundDelivery) (OutboundReceipt, error) {
	f.mu.Lock()
	f.sent = append(f.sent, delivery)
	send, number := f.send, len(f.sent)
	f.mu.Unlock()
	if send != nil {
		return send(delivery)
	}
	return OutboundReceipt{ProviderMessageID: fmt.Sprintf("provider-%d", number)}, nil
}

func (f *fakeTransport) Lookup(ctx context.Context, accountID, rfcMessageID string) (OutboundLookup, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookups++
	return f.lookup, nil
}

func (f *fakeTransport) set(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

func (f *fakeTransport) sentCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sent)
}

// ─── The test server ────────────────────────────────────────────────────

const (
	deskAgent    = "principal_000001" // edits card-1 and card-2, reads and sends from desk
	deskViewer   = "principal_000002" // views card-1, holds no mail grant
	deskAdmin    = "principal_000003" // an administrator
	deskReader   = "principal_000006" // edits card-1, reads desk, may not send
	testCardOne  = "card-1"
	testCardTwo  = "card-2"
	agentSession = "br_100"
)

type ticketMailEnv struct {
	db        *mailmodule.DB
	server    *Server
	tickets   *fakeTickets
	transport *fakeTransport
	people    *fakePeopleDirectory
	token     string
	pushes    int
	// The three switches, as a test sets them.
	intakeOn, draftsOn, outboundOn bool
}

// newServerOn builds a server on the env's database, as a restart would.
func (e *ticketMailEnv) newServerOn(t *testing.T, lease time.Duration) *Server {
	t.Helper()
	s := newTestServer(t, accounts.New(e.db), localmail.New(e.db), ServerParts{
		People: e.people, TicketMail: ticketmail.New(e.db), Tickets: e.tickets, OutboundTransport: e.transport,
		OutboundAttemptLease: lease,
		TicketIntakeEnabled:  func() bool { return e.intakeOn },
		ReplyDraftsEnabled:   func() bool { return e.draftsOn },
		OutboundEnabled:      func() bool { return e.outboundOn },
	})
	s.intakeSettleDelay = 0
	return s
}

func newTicketMailEnv(t *testing.T) *ticketMailEnv {
	t.Helper()
	e := &ticketMailEnv{db: mailmoduletest.NewDB(t), transport: &fakeTransport{}, people: newFakePeopleDirectory(),
		intakeOn: true, draftsOn: true, outboundOn: true}
	e.tickets = &fakeTickets{access: map[string]map[string]string{
		testCardOne: {deskAgent: "edit", deskViewer: "view", deskAdmin: "edit", deskReader: "edit"},
		testCardTwo: {deskAgent: "edit", deskAdmin: "edit"},
	}}
	e.people.grants[deskAgent] = [][3]string{{"can_read_mail", "mail_account", "desk"}, {"can_send_mail", "mail_account", "desk"}}
	e.people.grants[deskReader] = [][3]string{{"can_read_mail", "mail_account", "desk"}}
	store := accounts.New(e.db)
	for _, account := range []*accounts.Account{
		{ID: "desk", Label: "Support desk", Provider: accounts.ProviderLocal, Address: "support@desk.example", Enabled: true},
		{ID: "other", Label: "Other desk", Provider: accounts.ProviderLocal, Address: "other@desk.example", Enabled: true},
		{ID: "acct-ms", Label: "Provider account", Provider: accounts.ProviderMicrosoft, Address: "user@example.com", Enabled: true},
	} {
		if err := store.Save(account); err != nil {
			t.Fatalf("save account %s: %v", account.ID, err)
		}
	}
	e.server = e.newServerOn(t, 0)
	_, e.token = createIngressCredential(t, e.server, `["desk","other"]`)
	return e
}

// pushedMail is one message a source pushes, by the ids it carries.
type pushedMail struct {
	ProviderID, Revision                          string
	MessageID, InReplyTo, ConversationID, Subject string
	References                                    []string
	Folder                                        string
}

// push delivers a message into an account and answers its id there.
func (e *ticketMailEnv) push(t *testing.T, account string, mail pushedMail) string {
	t.Helper()
	e.pushes++
	if mail.Revision == "" {
		mail.Revision = "ck-1"
	}
	if mail.Subject == "" {
		mail.Subject = "Printer"
	}
	message := map[string]any{"provider_message_id": mail.ProviderID, "source_revision": mail.Revision, "subject": mail.Subject,
		"from": map[string]string{"email": "customer@customer.example"}, "received_at": "2026-10-19T08:00:00Z", "body_text": "hello"}
	for key, value := range map[string]string{"message_id": mail.MessageID, "in_reply_to": mail.InReplyTo,
		"conversation_id": mail.ConversationID, "folder_id": mail.Folder} {
		if value != "" {
			message[key] = value
		}
	}
	if mail.References != nil {
		message["references"] = mail.References
	}
	delivery, err := json.Marshal(map[string]any{"delivery_id": fmt.Sprintf("d-%d", e.pushes), "account_id": account, "message": message})
	if err != nil {
		t.Fatal(err)
	}
	code, got := deliver(t, e.server, e.token, string(delivery))
	if code != http.StatusOK || len(got.Results) != 1 || got.Results[0].Locator == "" {
		t.Fatalf("push %s: %d %+v", mail.ProviderID, code, got)
	}
	return strings.TrimPrefix(got.Results[0].Locator, account+":")
}

func asAgentOf(principal string) map[string]string {
	return map[string]string{testPrincipalHeader: principal, testSessionAgentHeader: agentSession}
}

// call sends a request and decodes its JSON answer.
func call(t *testing.T, s *Server, method, path, body string, header map[string]string, wantStatus int) map[string]json.RawMessage {
	t.Helper()
	w := serve(t, s, method, path, body, header)
	if w.Code != wantStatus {
		t.Fatalf("%s %s = %d, want %d: %s", method, path, w.Code, wantStatus, w.Body)
	}
	answer := map[string]json.RawMessage{}
	if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil {
		t.Fatalf("%s %s answered %s: %v", method, path, w.Body, err)
	}
	return answer
}

func field[T any](t *testing.T, answer map[string]json.RawMessage, name string) T {
	t.Helper()
	var value T
	if err := json.Unmarshal(answer[name], &value); err != nil {
		t.Fatalf("field %s of %v: %v", name, answer, err)
	}
	return value
}

func codeOf(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var answer struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil {
		t.Fatalf("answer %s: %v", w.Body, err)
	}
	return answer.Code
}

// pass runs one pass of intake and answers its outcomes.
func (e *ticketMailEnv) pass(t *testing.T, body string) map[string]int {
	t.Helper()
	return field[map[string]int](t, call(t, e.server, http.MethodPost, "/api/ticket-intake/process", body, nil, http.StatusOK), "outcomes")
}

// intakeOf reads the ledger row of one message.
func (e *ticketMailEnv) intakeOf(t *testing.T, account, id string) ticketmail.IntakeMessage {
	t.Helper()
	rows := field[[]ticketmail.IntakeMessage](t, call(t, e.server, http.MethodGet, "/api/ticket-intake/messages?account="+account, "", nil, http.StatusOK), "messages")
	for _, row := range rows {
		if row.MessageID == id {
			return row
		}
	}
	t.Fatalf("the ledger holds no row for %s:%s among %d", account, id, len(rows))
	return ticketmail.IntakeMessage{}
}

// ticketWithFirstMessage pushes a customer's first message and links it to
// card-1, as a person who opened the ticket would have.
func (e *ticketMailEnv) ticketWithFirstMessage(t *testing.T) string {
	t.Helper()
	first := e.push(t, "desk", pushedMail{ProviderID: "P-1", MessageID: "first@customer.example", ConversationID: "conv-1"})
	e.pass(t, `{"start_after_seq":0}`)
	row := e.intakeOf(t, "desk", first)
	if row.State != ticketmail.IntakePending || row.PendingReason != ticketmail.PendingNoThreadMatch {
		t.Fatalf("a first message is %s/%s, want pending/no_thread_match", row.State, row.PendingReason)
	}
	linked := field[ticketmail.IntakeMessage](t, call(t, e.server, http.MethodPost, "/api/ticket-intake/messages/"+row.ID+"/link",
		`{"card_id":"card-1","reason":"new ticket"}`, as(deskAgent), http.StatusOK), "message")
	if linked.State != ticketmail.IntakeLinked || linked.CardID != testCardOne || linked.MatchedBy != ticketmail.MatchedByPerson || linked.DecidedByPrincipalID != deskAgent {
		t.Fatalf("a person's link: %+v", linked)
	}
	return first
}

const replyBody = `"content":{"to":[{"email":"customer@customer.example"}],"subject":"Re: Printer","body_text":"Please restart it."}`

// draftFor writes a draft answering a message of card-1, as who.
func (e *ticketMailEnv) draftFor(t *testing.T, messageID string, who map[string]string) ticketmail.ReplyDraft {
	t.Helper()
	return field[ticketmail.ReplyDraft](t, call(t, e.server, http.MethodPost, "/api/reply-drafts",
		`{"account_id":"desk","card_id":"card-1","in_reply_to_message_id":"`+messageID+`",`+replyBody+`}`, who, http.StatusCreated), "draft")
}

func authorizeBody(draft ticketmail.ReplyDraft) string {
	return fmt.Sprintf(`{"revision":%d,"payload_sha256":%q}`, draft.Revision, draft.PayloadSHA256)
}

// authorize sends the draft as deskAgent and answers what became of it.
func (e *ticketMailEnv) authorize(t *testing.T, draft ticketmail.ReplyDraft) ticketmail.OutboundMessage {
	t.Helper()
	return field[ticketmail.OutboundMessage](t, call(t, e.server, http.MethodPost, "/api/reply-drafts/"+draft.ID+"/authorize",
		authorizeBody(draft), as(deskAgent), http.StatusOK), "outbound")
}

func (e *ticketMailEnv) outbound(t *testing.T, id string) ticketmail.OutboundMessage {
	t.Helper()
	return field[ticketmail.OutboundMessage](t, call(t, e.server, http.MethodGet, "/api/outbound/"+id, "", nil, http.StatusOK), "outbound")
}

// ─── Intake ─────────────────────────────────────────────────────────────

func TestIntakeNeedsAStartPositionOnceAndReadsEachEventOnce(t *testing.T) {
	e := newTicketMailEnv(t)
	e.push(t, "desk", pushedMail{ProviderID: "OLD-1", MessageID: "old@customer.example"})

	w := serve(t, e.server, http.MethodPost, "/api/ticket-intake/process", `{}`, nil)
	if w.Code != http.StatusConflict || codeOf(t, w) != errorCodeIntakePositionNotSet {
		t.Fatalf("a first pass with no start: %d %s", w.Code, w.Body)
	}
	// Starting at the newest event leaves what was stored before alone.
	first := call(t, e.server, http.MethodPost, "/api/ticket-intake/process", `{"start_at_newest":true}`, nil, http.StatusOK)
	if taken := field[ticketmail.TakeInResult](t, first, "taken_in"); taken.EventsRead != 0 || taken.MessagesAdded != 0 {
		t.Fatalf("a pass started at the newest event read %+v", taken)
	}
	w = serve(t, e.server, http.MethodPost, "/api/ticket-intake/process", `{"start_after_seq":0}`, nil)
	if w.Code != http.StatusConflict || codeOf(t, w) != errorCodeIntakePositionSet {
		t.Fatalf("a second start position: %d %s", w.Code, w.Body)
	}

	// The same delivery twice, and a second revision of the same message,
	// are one ledger row, decided once.
	id := e.push(t, "desk", pushedMail{ProviderID: "NEW-1", MessageID: "new@customer.example"})
	if again := e.push(t, "desk", pushedMail{ProviderID: "NEW-1", MessageID: "new@customer.example"}); again != id {
		t.Fatalf("a replayed delivery made %s, not %s", again, id)
	}
	e.push(t, "desk", pushedMail{ProviderID: "NEW-1", Revision: "ck-2", MessageID: "new@customer.example", Subject: "Printer, again"})
	taken := field[ticketmail.TakeInResult](t, call(t, e.server, http.MethodPost, "/api/ticket-intake/process", `{}`, nil, http.StatusOK), "taken_in")
	if taken.MessagesAdded != 1 || taken.EventsRead != 2 {
		t.Fatalf("two revisions of one message: %+v, want 2 events and 1 message", taken)
	}
	row := e.intakeOf(t, "desk", id)
	if row.LastRevision != 2 || row.State != ticketmail.IntakePending || row.PendingReason != ticketmail.PendingNoThreadMatch {
		t.Fatalf("the row after two revisions: %+v", row)
	}
	// A pass with nothing new reads nothing and decides nothing.
	again := call(t, e.server, http.MethodPost, "/api/ticket-intake/process", `{}`, nil, http.StatusOK)
	if taken := field[ticketmail.TakeInResult](t, again, "taken_in"); taken.EventsRead != 0 {
		t.Fatalf("a repeated pass read %d events", taken.EventsRead)
	}
	if decided := field[int](t, again, "decided"); decided != 0 {
		t.Fatalf("a repeated pass decided %d rows again", decided)
	}
	status := call(t, e.server, http.MethodGet, "/api/ticket-intake", "", nil, http.StatusOK)
	if counts := field[map[string]int](t, status, "counts"); counts["pending"] != 1 || counts["linked"] != 0 {
		t.Fatalf("counts %v, want one pending row: OLD-1 came before the start", counts)
	}
}

func TestIntakeLinksByExactIDsAndNeverBySubject(t *testing.T) {
	e := newTicketMailEnv(t)
	first := e.ticketWithFirstMessage(t)

	byInReplyTo := e.push(t, "desk", pushedMail{ProviderID: "P-2", MessageID: "second@customer.example", InReplyTo: "first@customer.example"})
	byReferences := e.push(t, "desk", pushedMail{ProviderID: "P-3", MessageID: "third@customer.example",
		InReplyTo: "lost@customer.example", References: []string{"first@customer.example", "lost@customer.example"}})
	byThread := e.push(t, "desk", pushedMail{ProviderID: "P-4", MessageID: "fourth@customer.example", ConversationID: "conv-1"})
	// The same subject and sender as the ticket's first message, and no id
	// in common with it.
	sameSubject := e.push(t, "desk", pushedMail{ProviderID: "P-5", MessageID: "stranger@customer.example", Subject: "Printer"})
	// The same thread id in another account is another thread.
	otherAccount := e.push(t, "other", pushedMail{ProviderID: "P-6", MessageID: "elsewhere@customer.example", ConversationID: "conv-1"})

	outcomes := e.pass(t, `{}`)
	if outcomes[intakeOutcomeLinked] != 3 || outcomes[ticketmail.PendingNoThreadMatch] != 2 {
		t.Fatalf("outcomes %v, want 3 linked and 2 with no match", outcomes)
	}
	for id, want := range map[string]string{byInReplyTo: ticketmail.MatchedByInReplyTo, byReferences: ticketmail.MatchedByReferences, byThread: ticketmail.MatchedByProviderThread} {
		row := e.intakeOf(t, "desk", id)
		if row.State != ticketmail.IntakeLinked || row.CardID != testCardOne || row.MatchedBy != want || row.MatchedRef != "desk:"+first ||
			row.DecidedByKind != ticketmail.DecidedByThreadMatch || row.CardLinkID == "" {
			t.Errorf("message %s: %+v, want linked to card-1 by %s through desk:%s", id, row, want, first)
		}
		if links := e.tickets.linksOf(testCardOne, "desk:"+id); len(links) != 1 || links[0].Sent || links[0].ByPrincipalID != "" {
			t.Errorf("issues' links of %s: %+v, want one received link made by the module", id, links)
		}
	}
	if row := e.intakeOf(t, "desk", sameSubject); row.State != ticketmail.IntakePending || row.CardID != "" {
		t.Fatalf("a message sharing only a subject: %+v, want pending and unlinked", row)
	}
	if row := e.intakeOf(t, "other", otherAccount); row.State != ticketmail.IntakePending {
		t.Fatalf("a message of another account with the same thread id: %+v, want pending", row)
	}

	// A message whose ids point at two cards waits, and nobody guesses.
	e.tickets.set(func() {
		e.tickets.links = append(e.tickets.links, fakeTicketLink{ID: "link-x", CardID: testCardTwo, Locator: "desk:" + first})
	})
	before := len(e.tickets.linksOf(testCardOne, "desk:"+first)) + len(e.tickets.linksOf(testCardTwo, "desk:"+first))
	ambiguous := e.push(t, "desk", pushedMail{ProviderID: "P-7", MessageID: "seventh@customer.example", InReplyTo: "first@customer.example"})
	if outcomes := e.pass(t, `{}`); outcomes[ticketmail.PendingAmbiguousThread] != 1 {
		t.Fatalf("outcomes %v, want one ambiguous thread", outcomes)
	}
	row := e.intakeOf(t, "desk", ambiguous)
	if row.State != ticketmail.IntakePending || row.PendingReason != ticketmail.PendingAmbiguousThread || !strings.Contains(row.LastError, testCardTwo) {
		t.Fatalf("an ambiguous message: %+v", row)
	}
	if after := len(e.tickets.linksOf(testCardOne, "desk:"+ambiguous)) + len(e.tickets.linksOf(testCardTwo, "desk:"+ambiguous)); after != 0 || before != 2 {
		t.Fatalf("an ambiguous message was linked: %d links", after)
	}
	// The row's detail shows the candidates, and only cards the reader may
	// view.
	detail := call(t, e.server, http.MethodGet, "/api/ticket-intake/messages/"+row.ID, "", as(deskReader), http.StatusOK)
	if candidates := field[[]ticketmail.ThreadCandidate](t, detail, "candidates"); len(candidates) != 1 || candidates[0].CardID != testCardOne {
		t.Fatalf("candidates for a reader of card-1 only: %+v", candidates)
	}

	// A decided row is not decided again unless asked, and a retry of the
	// unmatched rows changes nothing while nothing changed.
	linksBefore := e.tickets.linkCalls
	if outcomes := e.pass(t, `{"retry_unmatched":true}`); outcomes[intakeOutcomeLinked] != 0 {
		t.Fatalf("a retry linked something: %v", outcomes)
	}
	if e.tickets.linkCalls != linksBefore {
		t.Fatalf("a retry asked issues for %d links", e.tickets.linkCalls-linksBefore)
	}
}

func TestIntakeRecordsWhenIssuesCannotAnswerAndTriesAgain(t *testing.T) {
	e := newTicketMailEnv(t)
	e.ticketWithFirstMessage(t)
	reply := e.push(t, "desk", pushedMail{ProviderID: "P-2", MessageID: "second@customer.example", InReplyTo: "first@customer.example"})

	e.tickets.set(func() { e.tickets.down = true })
	if outcomes := e.pass(t, `{}`); outcomes[ticketmail.PendingOwnerUnavailable] != 1 {
		t.Fatalf("outcomes with issues down: %v", outcomes)
	}
	if row := e.intakeOf(t, "desk", reply); row.State != ticketmail.IntakePending || row.PendingReason != ticketmail.PendingOwnerUnavailable || row.LastError == "" {
		t.Fatalf("a row issues could not answer for: %+v", row)
	}
	e.tickets.set(func() { e.tickets.down = false })
	if outcomes := e.pass(t, `{}`); outcomes[intakeOutcomeLinked] != 1 {
		t.Fatalf("outcomes once issues is back: %v", outcomes)
	}

	// A link issues refuses is put back, with issues' own words.
	refused := e.push(t, "desk", pushedMail{ProviderID: "P-3", MessageID: "third@customer.example", InReplyTo: "first@customer.example"})
	e.tickets.set(func() {
		e.tickets.refuse = &TicketRefusal{Status: http.StatusConflict, Message: "the card is closed to new links"}
	})
	e.pass(t, `{}`)
	if row := e.intakeOf(t, "desk", refused); row.State != ticketmail.IntakePending || !strings.Contains(row.LastError, "closed to new links") || row.CardID != "" {
		t.Fatalf("a refused link: %+v", row)
	}
}

func TestALinkCutOffBeforeItsEndIsFinishedOnceByTheNextPass(t *testing.T) {
	e := newTicketMailEnv(t)
	e.ticketWithFirstMessage(t)
	reply := e.push(t, "desk", pushedMail{ProviderID: "P-2", MessageID: "second@customer.example", InReplyTo: "first@customer.example"})
	// Take the event in, then record the intent to link and stop there, as a
	// process that died between the two would have.
	store := ticketmail.New(e.db)
	if _, err := store.TakeInEvents(context.Background(), 100); err != nil {
		t.Fatal(err)
	}
	row, err := store.Intake(context.Background(), e.intakeOf(t, "desk", reply).ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.BeginLinking(context.Background(), row, ticketmail.LinkDecision{CardID: testCardOne,
		MatchedBy: ticketmail.MatchedByInReplyTo, DecidedBy: ticketmail.DecidedByThreadMatch}); err != nil {
		t.Fatal(err)
	}
	// A restarted server finishes it, and a second pass finds nothing to do.
	e.server = e.newServerOn(t, 0)
	if outcomes := e.pass(t, `{}`); outcomes[intakeOutcomeLinked] != 1 {
		t.Fatalf("outcomes of the pass after the restart: %v", outcomes)
	}
	e.pass(t, `{}`)
	if row := e.intakeOf(t, "desk", reply); row.State != ticketmail.IntakeLinked || row.CardLinkID == "" {
		t.Fatalf("the row after the restart: %+v", row)
	}
	if links := e.tickets.linksOf(testCardOne, "desk:"+reply); len(links) != 1 {
		t.Fatalf("issues holds %d links to the message, want 1", len(links))
	}
}

func TestIntakeSurvivesMalformedAndPurgedMessages(t *testing.T) {
	e := newTicketMailEnv(t)
	e.ticketWithFirstMessage(t)
	// No Message-ID, no thread id, no references: nothing to match by.
	bare := e.push(t, "desk", pushedMail{ProviderID: "P-BARE"})
	broken := e.push(t, "desk", pushedMail{ProviderID: "P-BROKEN", MessageID: "broken@customer.example", InReplyTo: "first@customer.example"})
	good := e.push(t, "desk", pushedMail{ProviderID: "P-GOOD", MessageID: "good@customer.example", InReplyTo: "first@customer.example"})
	purged := e.push(t, "desk", pushedMail{ProviderID: "P-PURGED", MessageID: "purged@customer.example", InReplyTo: "first@customer.example"})
	if _, err := e.db.ExecContext(context.Background(), `UPDATE local_messages SET references_ids = ? WHERE account_id = ? AND id = ?`, `{"not":"a list"`, "desk", broken); err != nil {
		t.Fatal(err)
	}
	call(t, e.server, http.MethodPost, "/api/messages/"+purged+"/purge?account=desk", `{"reason":"sent to the wrong desk"}`, nil, http.StatusOK)

	outcomes := e.pass(t, `{}`)
	if outcomes[intakeOutcomeLinked] != 1 || outcomes[ticketmail.PendingMessageUnreadable] != 1 || outcomes[ticketmail.PendingNoThreadMatch] != 1 {
		t.Fatalf("outcomes %v, want the good message linked past the broken one", outcomes)
	}
	if row := e.intakeOf(t, "desk", bare); row.PendingReason != ticketmail.PendingNoThreadMatch {
		t.Fatalf("a message with no ids: %+v", row)
	}
	if row := e.intakeOf(t, "desk", broken); row.PendingReason != ticketmail.PendingMessageUnreadable || !strings.Contains(row.LastError, "references") {
		t.Fatalf("a message with unreadable ids: %+v", row)
	}
	if row := e.intakeOf(t, "desk", good); row.State != ticketmail.IntakeLinked {
		t.Fatalf("the message after the broken one: %+v", row)
	}
	if row := e.intakeOf(t, "desk", purged); row.State != ticketmail.IntakePurged || row.CardID != "" {
		t.Fatalf("a purged message: %+v", row)
	}
}

func TestAPersonDismissesReopensAndTheDriftReportComparesWithIssues(t *testing.T) {
	e := newTicketMailEnv(t)
	first := e.ticketWithFirstMessage(t)
	noise := e.push(t, "desk", pushedMail{ProviderID: "P-NOISE", MessageID: "newsletter@list.example"})
	e.pass(t, `{}`)
	row := e.intakeOf(t, "desk", noise)
	path := "/api/ticket-intake/messages/" + row.ID

	if w := serve(t, e.server, http.MethodPost, path+"/dismiss", `{"reason":""}`, as(deskAgent)); w.Code != http.StatusBadRequest {
		t.Fatalf("a dismissal with no reason: %d", w.Code)
	}
	dismissed := field[ticketmail.IntakeMessage](t, call(t, e.server, http.MethodPost, path+"/dismiss", `{"reason":"a newsletter"}`, as(deskAgent), http.StatusOK), "message")
	if dismissed.State != ticketmail.IntakeNotATicket || dismissed.DecidedByPrincipalID != deskAgent {
		t.Fatalf("dismissed: %+v", dismissed)
	}
	if w := serve(t, e.server, http.MethodPost, path+"/dismiss", `{"reason":"again"}`, as(deskAgent)); w.Code != http.StatusConflict || codeOf(t, w) != errorCodeIntakeStateChanged {
		t.Fatalf("a second dismissal: %d %s", w.Code, w.Body)
	}
	// A dismissed row is not looked at again by a pass.
	if outcomes := e.pass(t, `{"retry_unmatched":true}`); len(outcomes) != 0 {
		t.Fatalf("a pass decided a dismissed row: %v", outcomes)
	}
	call(t, e.server, http.MethodPost, path+"/reopen", ``, as(deskAgent), http.StatusOK)

	drift := call(t, e.server, http.MethodGet, "/api/ticket-intake/drift", "", nil, http.StatusOK)
	if found := field[[]ticketmail.IntakeDrift](t, drift, "drift"); len(found) != 0 || field[int](t, drift, "checked") != 1 {
		t.Fatalf("drift with the link in place: %s", drift["drift"])
	}
	e.tickets.set(func() { e.tickets.links = nil })
	drift = call(t, e.server, http.MethodGet, "/api/ticket-intake/drift", "", nil, http.StatusOK)
	if found := field[[]ticketmail.IntakeDrift](t, drift, "drift"); len(found) != 1 || found[0].Message.Locator != "desk:"+first || len(found[0].CardsLinkingNow) != 0 {
		t.Fatalf("drift once issues dropped the link: %s", drift["drift"])
	}
}

// ─── Who may read and change what ───────────────────────────────────────

func TestTicketMailRefusesWhoeverMayNot(t *testing.T) {
	e := newTicketMailEnv(t)
	first := e.ticketWithFirstMessage(t)
	row := e.intakeOf(t, "desk", first)
	draft := e.draftFor(t, first, as(deskAgent))
	draftPath := "/api/reply-drafts/" + draft.ID
	authorize := authorizeBody(draft)

	for name, attempt := range map[string]struct {
		method, path, body string
		who                map[string]string
		status             int
		code               string
	}{
		"no caller":                           {http.MethodGet, draftPath, "", map[string]string{testNoCallerHeader: "1"}, http.StatusUnauthorized, errorCodeNoCaller},
		"a pass, by a person":                 {http.MethodPost, "/api/ticket-intake/process", `{}`, as(deskAgent), http.StatusForbidden, errorCodeRouteNotOpenToPrincipal},
		"the ledger, with no account named":   {http.MethodGet, "/api/ticket-intake/messages", "", as(deskAgent), http.StatusForbidden, errorCodeMailAccountNotGranted},
		"the ledger of an ungranted account":  {http.MethodGet, "/api/ticket-intake/messages?account=desk", "", as(deskViewer), http.StatusForbidden, errorCodeMailAccountNotGranted},
		"a ledger row, with no account grant": {http.MethodGet, "/api/ticket-intake/messages/" + row.ID, "", as(deskViewer), http.StatusNotFound, errorCodeIntakeNotFound},
		"a link, by an agent":                 {http.MethodPost, "/api/ticket-intake/messages/" + row.ID + "/link", `{"card_id":"card-1"}`, asAgentOf(deskAgent), http.StatusForbidden, errorCodePersonRequired},
		"a link, by the service":              {http.MethodPost, "/api/ticket-intake/messages/" + row.ID + "/link", `{"card_id":"card-1"}`, nil, http.StatusForbidden, errorCodePersonRequired},
		"a caller that is no principal":       {http.MethodGet, draftPath, "", as("principal_000006x"), http.StatusForbidden, errorCodePrincipalRefused},
		"drafts of a card not viewable":       {http.MethodGet, "/api/reply-drafts?card_id=card-2", "", as(deskViewer), http.StatusNotFound, errorCodeTicketCardNotFound},
		"a draft on a card only viewable": {http.MethodPost, "/api/reply-drafts", `{"account_id":"desk","card_id":"card-1","in_reply_to_message_id":"` + first + `",` + replyBody + `}`,
			as(deskViewer), http.StatusForbidden, errorCodeTicketCardNotEditable},
		"a draft for a card that does not link the message": {http.MethodPost, "/api/reply-drafts", `{"account_id":"desk","card_id":"card-2","in_reply_to_message_id":"` + first + `",` + replyBody + `}`,
			as(deskAgent), http.StatusConflict, errorCodeMessageNotLinked},
		"a draft from a provider account": {http.MethodPost, "/api/reply-drafts", `{"account_id":"acct-ms","card_id":"card-1","in_reply_to_message_id":"x",` + replyBody + `}`,
			as(deskAgent), http.StatusBadRequest, errorCodeAccountNotLocal},
		"a draft with nobody to send to": {http.MethodPost, "/api/reply-drafts", `{"account_id":"desk","card_id":"card-1","in_reply_to_message_id":"` + first + `","content":{"subject":"Re","body_text":"x"}}`,
			as(deskAgent), http.StatusBadRequest, errorCodeInvalidReply},
		"a draft with an unknown field": {http.MethodPost, "/api/reply-drafts", `{"account_id":"desk","card_id":"card-1","send_now":true}`,
			as(deskAgent), http.StatusBadRequest, errorCodeInvalidBody},
		"authorization, by an agent":            {http.MethodPost, draftPath + "/authorize", authorize, asAgentOf(deskAgent), http.StatusForbidden, errorCodePersonRequired},
		"authorization, by the service":         {http.MethodPost, draftPath + "/authorize", authorize, nil, http.StatusForbidden, errorCodePersonRequired},
		"authorization, with no send grant":     {http.MethodPost, draftPath + "/authorize", authorize, as(deskReader), http.StatusForbidden, errorCodeMailSendNotGranted},
		"authorization, by a viewer":            {http.MethodPost, draftPath + "/authorize", authorize, as(deskViewer), http.StatusForbidden, errorCodeTicketCardNotEditable},
		"authorization of another text":         {http.MethodPost, draftPath + "/authorize", `{"revision":1,"payload_sha256":"0000"}`, as(deskAgent), http.StatusConflict, errorCodePayloadMismatch},
		"authorization of a revision not there": {http.MethodPost, draftPath + "/authorize", `{"revision":2,"payload_sha256":"` + draft.PayloadSHA256 + `"}`, as(deskAgent), http.StatusPreconditionFailed, errorCodeStaleRevision},
		"a take-over, by an agent":              {http.MethodPost, draftPath + "/take-over", ``, asAgentOf(deskAgent), http.StatusForbidden, errorCodePersonRequired},
		"an outbox pass, by a person":           {http.MethodPost, "/api/outbound/process", ``, as(deskAgent), http.StatusForbidden, errorCodeRouteNotOpenToPrincipal},
		"the outbox, with no card named":        {http.MethodGet, "/api/outbound", "", as(deskAgent), http.StatusBadRequest, errorCodeInvalidBody},
	} {
		w := serve(t, e.server, attempt.method, attempt.path, attempt.body, attempt.who)
		if w.Code != attempt.status || codeOf(t, w) != attempt.code {
			t.Errorf("%s: %d %s, want %d %s", name, w.Code, w.Body, attempt.status, attempt.code)
		}
	}
	if e.transport.sentCount() != 0 {
		t.Fatalf("a refused request handed %d messages to the transport", e.transport.sentCount())
	}
	// A viewer of the card reads its drafts; an administrator needs no grant.
	call(t, e.server, http.MethodGet, draftPath, "", as(deskViewer), http.StatusOK)
	call(t, e.server, http.MethodGet, "/api/ticket-intake/messages", "", as(deskAdmin), http.StatusOK)
	// Once the viewer loses the card, its draft answers as one that does not
	// exist, and issues not answering is never read as "may not".
	e.tickets.set(func() { delete(e.tickets.access[testCardOne], deskViewer) })
	if w := serve(t, e.server, http.MethodGet, draftPath, "", as(deskViewer)); w.Code != http.StatusNotFound || codeOf(t, w) != errorCodeReplyDraftNotFound {
		t.Fatalf("a draft of a card the caller may not view: %d %s", w.Code, w.Body)
	}
	e.tickets.set(func() { e.tickets.down = true })
	if w := serve(t, e.server, http.MethodGet, draftPath, "", as(deskAgent)); w.Code != http.StatusBadGateway || codeOf(t, w) != errorCodeTicketOwnerUnavailable {
		t.Fatalf("a draft read while issues is down: %d %s", w.Code, w.Body)
	}
}

func TestEachSwitchOffRefusesItsWritesAndSendsNothing(t *testing.T) {
	e := newTicketMailEnv(t)
	first := e.ticketWithFirstMessage(t)
	draft := e.draftFor(t, first, as(deskAgent))
	row := e.intakeOf(t, "desk", first)

	e.intakeOn, e.draftsOn, e.outboundOn = false, false, false
	for path, want := range map[string]string{
		"/api/ticket-intake/process":                         errorCodeTicketIntakeOff,
		"/api/ticket-intake/messages/" + row.ID + "/dismiss": errorCodeTicketIntakeOff,
		"/api/reply-drafts":                                  errorCodeReplyDraftsOff,
		"/api/reply-drafts/" + draft.ID + "/revisions":       errorCodeReplyDraftsOff,
		"/api/reply-drafts/" + draft.ID + "/hand-off":        errorCodeReplyDraftsOff,
		"/api/reply-drafts/" + draft.ID + "/authorize":       errorCodeReplyDraftsOff,
		"/api/outbound/outbound_mail_000001/retry":           errorCodeOutboundOff,
		"/api/outbound/outbound_mail_000001/lookup":          errorCodeOutboundOff,
	} {
		who := as(deskAgent)
		if path == "/api/ticket-intake/process" {
			who = nil
		}
		w := serve(t, e.server, http.MethodPost, path, `{}`, who)
		if w.Code != http.StatusServiceUnavailable || codeOf(t, w) != want {
			t.Errorf("POST %s with every switch off: %d %s, want 503 %s", path, w.Code, w.Body, want)
		}
	}
	// What exists can still be read.
	call(t, e.server, http.MethodGet, "/api/reply-drafts/"+draft.ID, "", as(deskAgent), http.StatusOK)
	call(t, e.server, http.MethodGet, "/api/ticket-intake/messages?account=desk", "", as(deskAgent), http.StatusOK)

	// Drafts on and sending off: the draft is written and cannot leave.
	e.draftsOn = true
	w := serve(t, e.server, http.MethodPost, "/api/reply-drafts/"+draft.ID+"/authorize", authorizeBody(draft), as(deskAgent))
	if w.Code != http.StatusServiceUnavailable || codeOf(t, w) != errorCodeOutboundOff {
		t.Fatalf("authorization with sending off: %d %s", w.Code, w.Body)
	}
	// Sending on, on a server built with no transport, as production is.
	e.outboundOn = true
	bare := newTestServer(t, accounts.New(e.db), localmail.New(e.db), ServerParts{People: e.people, TicketMail: ticketmail.New(e.db), Tickets: e.tickets,
		ReplyDraftsEnabled: func() bool { return true }, OutboundEnabled: func() bool { return true }})
	w = serve(t, bare, http.MethodPost, "/api/reply-drafts/"+draft.ID+"/authorize", authorizeBody(draft), as(deskAgent))
	if w.Code != http.StatusServiceUnavailable || codeOf(t, w) != errorCodeOutboundNoTransport {
		t.Fatalf("authorization with no transport: %d %s", w.Code, w.Body)
	}
	// A server built without issues links nothing.
	withoutIssues := newTestServer(t, accounts.New(e.db), localmail.New(e.db), ServerParts{People: e.people})
	if w := serve(t, withoutIssues, http.MethodGet, "/api/ticket-intake", "", nil); w.Code != http.StatusServiceUnavailable || codeOf(t, w) != errorCodeTicketMailUnavailable {
		t.Fatalf("ticket mail with no issues: %d %s", w.Code, w.Body)
	}
	if e.transport.sentCount() != 0 {
		t.Fatalf("%d messages were handed to the transport", e.transport.sentCount())
	}
	if stored := e.draft(t, draft.ID); stored.State != ticketmail.DraftOpen {
		t.Fatalf("the draft after every refusal: %s", stored.State)
	}
}

func (e *ticketMailEnv) draft(t *testing.T, id string) ticketmail.ReplyDraft {
	t.Helper()
	return field[ticketmail.ReplyDraft](t, call(t, e.server, http.MethodGet, "/api/reply-drafts/"+id, "", nil, http.StatusOK), "draft")
}

// ─── Drafts ─────────────────────────────────────────────────────────────

func TestAPersonTakesADraftOverFromAnAgent(t *testing.T) {
	e := newTicketMailEnv(t)
	first := e.ticketWithFirstMessage(t)
	agent := asAgentOf(deskAgent)
	draft := field[ticketmail.ReplyDraft](t, call(t, e.server, http.MethodPost, "/api/reply-drafts",
		`{"account_id":"desk","card_id":"card-1","in_reply_to_message_id":"`+first+`","provenance_kind":"suggestion","provenance_ref":"suggestion_000001",`+replyBody+`}`,
		agent, http.StatusCreated), "draft")
	if draft.ControlledBy != ticketmail.ControlledByAgent || draft.CreatedBy.Kind != ticketmail.AuthorSessionAgent || draft.CreatedBy.SessionID != agentSession ||
		draft.CreatedBy.PrincipalID != deskAgent || draft.ProvenanceRef != "suggestion_000001" || draft.Revision != 1 {
		t.Fatalf("an agent's draft: %+v", draft)
	}
	revise := func(expected int, text string, who map[string]string) *httptest.ResponseRecorder {
		return serve(t, e.server, http.MethodPost, "/api/reply-drafts/"+draft.ID+"/revisions",
			fmt.Sprintf(`{"expected_revision":%d,"content":{"to":[{"email":"customer@customer.example"}],"subject":"Re: Printer","body_text":%q}}`, expected, text), who)
	}
	// The agent revises its own draft, and an edit made from a stale read is
	// refused with the draft as it is.
	if w := revise(1, "Please restart it twice.", agent); w.Code != http.StatusOK {
		t.Fatalf("the agent's revision: %d %s", w.Code, w.Body)
	}
	if w := revise(1, "An edit from an old read.", agent); w.Code != http.StatusPreconditionFailed || codeOf(t, w) != errorCodeStaleRevision {
		t.Fatalf("a stale revision: %d %s", w.Code, w.Body)
	}
	// A person edits it. From then on the agent cannot.
	w := revise(2, "Please hold the power button for ten seconds.", as(deskAgent))
	if w.Code != http.StatusOK {
		t.Fatalf("the person's revision: %d %s", w.Code, w.Body)
	}
	taken := e.draft(t, draft.ID)
	if taken.ControlledBy != ticketmail.ControlledByPerson || taken.TakenOverByPrincipalID != deskAgent || taken.TakenOverAt == nil || taken.Revision != 3 ||
		taken.RevisionAuthor.Kind != ticketmail.AuthorPerson {
		t.Fatalf("the draft after a person's edit: %+v", taken)
	}
	if w := revise(3, "The agent tries again.", agent); w.Code != http.StatusConflict || codeOf(t, w) != errorCodeDraftTakenOver {
		t.Fatalf("an agent's revision after the takeover: %d %s", w.Code, w.Body)
	}
	if w := revise(3, "The service tries.", nil); w.Code != http.StatusConflict || codeOf(t, w) != errorCodeDraftTakenOver {
		t.Fatalf("the service's revision after the takeover: %d %s", w.Code, w.Body)
	}
	// Every text it had is kept, with who wrote it.
	revisions := field[[]ticketmail.ReplyDraftRevision](t, call(t, e.server, http.MethodGet, "/api/reply-drafts/"+draft.ID+"/revisions", "", as(deskViewer), http.StatusOK), "revisions")
	if len(revisions) != 3 || revisions[0].Author.Kind != ticketmail.AuthorSessionAgent || revisions[2].Author.Kind != ticketmail.AuthorPerson ||
		revisions[0].PayloadSHA256 == revisions[1].PayloadSHA256 || revisions[2].PayloadSHA256 != taken.PayloadSHA256 {
		t.Fatalf("revisions: %+v", revisions)
	}

	// An explicit take-over of a draft nobody has edited yet.
	second := e.draftFor(t, first, agent)
	explicit := field[ticketmail.ReplyDraft](t, call(t, e.server, http.MethodPost, "/api/reply-drafts/"+second.ID+"/take-over", ``, as(deskReader), http.StatusOK), "draft")
	if explicit.ControlledBy != ticketmail.ControlledByPerson || explicit.TakenOverByPrincipalID != deskReader || explicit.Revision != 1 {
		t.Fatalf("an explicit take-over: %+v", explicit)
	}
}

func TestAHandedOffDraftSaysWhatThisServerCannotKnow(t *testing.T) {
	e := newTicketMailEnv(t)
	first := e.ticketWithFirstMessage(t)
	draft := e.draftFor(t, first, as(deskAgent))
	path := "/api/reply-drafts/" + draft.ID + "/hand-off"

	if w := serve(t, e.server, http.MethodPost, path, `{"method":"carrier_pigeon","expected_revision":1}`, as(deskAgent)); w.Code != http.StatusBadRequest {
		t.Fatalf("an unknown method: %d %s", w.Code, w.Body)
	}
	if w := serve(t, e.server, http.MethodPost, path, `{"method":"native_mail_client","expected_revision":7}`, as(deskAgent)); w.Code != http.StatusPreconditionFailed {
		t.Fatalf("a hand-off of a revision not read: %d %s", w.Code, w.Body)
	}
	answer := call(t, e.server, http.MethodPost, path, `{"method":"native_mail_client","expected_revision":1}`, as(deskAgent), http.StatusOK)
	handed := field[ticketmail.ReplyDraft](t, answer, "draft")
	handoff := field[ticketmail.ReplyDraftHandoff](t, answer, "handoff")
	if handed.State != ticketmail.DraftHandedOff || handed.HandoffMethod != ticketmail.HandoffNativeMailClient || handed.ClosedByPrincipalID != deskAgent {
		t.Fatalf("the handed-off draft: %+v", handed)
	}
	if handoff.InReplyToRFCMessageID != "first@customer.example" || len(handoff.References) != 1 || handoff.Content.BodyText != "Please restart it." ||
		!strings.Contains(handoff.Limits, "cannot say whether it was sent") {
		t.Fatalf("the handoff: %+v", handoff)
	}
	// It cannot then be authorized, and nothing was sent.
	w := serve(t, e.server, http.MethodPost, "/api/reply-drafts/"+draft.ID+"/authorize", authorizeBody(draft), as(deskAgent))
	if w.Code != http.StatusConflict || codeOf(t, w) != errorCodeDraftClosed {
		t.Fatalf("authorization of a handed-off draft: %d %s", w.Code, w.Body)
	}
	if e.transport.sentCount() != 0 {
		t.Fatalf("a hand-off sent %d messages", e.transport.sentCount())
	}
	// The copy the person sent from their own client arrives in the Sent
	// folder with a Message-ID of its own, and is linked to the card as a
	// sent message by its In-Reply-To.
	copyID := e.push(t, "desk", pushedMail{ProviderID: "P-SENT", MessageID: "native@mailclient.example", InReplyTo: "first@customer.example", Folder: "SENT"})
	e.pass(t, `{}`)
	if links := e.tickets.linksOf(testCardOne, "desk:"+copyID); len(links) != 1 || !links[0].Sent {
		t.Fatalf("the links of a natively sent copy: %+v", links)
	}
}

// ─── Sending ────────────────────────────────────────────────────────────

func TestAnAuthorizedReplyIsSentOnceWithExactlyWhatWasReviewed(t *testing.T) {
	e := newTicketMailEnv(t)
	first := e.ticketWithFirstMessage(t)
	draft := e.draftFor(t, first, asAgentOf(deskAgent))

	answer := call(t, e.server, http.MethodPost, "/api/reply-drafts/"+draft.ID+"/authorize", authorizeBody(draft), as(deskAgent), http.StatusOK)
	outbound := field[ticketmail.OutboundMessage](t, answer, "outbound")
	if field[bool](t, answer, "replayed") || outbound.State != ticketmail.OutboundSent || outbound.AuthorizedByPrincipalID != deskAgent ||
		outbound.PayloadSHA256 != draft.PayloadSHA256 || outbound.ProviderMessageID != "provider-1" || outbound.SentAt == nil ||
		len(outbound.Attempts) != 1 || outbound.Attempts[0].Outcome != ticketmail.AttemptAccepted || outbound.Attempts[0].StartedByPrincipalID != deskAgent {
		t.Fatalf("the sent reply: %+v", outbound)
	}
	if field[ticketmail.ReplyDraft](t, answer, "draft").State != ticketmail.DraftAuthorized {
		t.Fatalf("the draft after authorization: %s", answer["draft"])
	}
	sent := e.transport.sent[0]
	if sent.From.Email != "support@desk.example" || sent.To[0].Email != "customer@customer.example" || sent.BodyText != "Please restart it." ||
		sent.InReplyTo != "first@customer.example" || len(sent.References) != 1 || sent.References[0] != "first@customer.example" ||
		sent.RFCMessageID != outbound.RFCMessageID || !strings.HasSuffix(sent.RFCMessageID, "@desk.example") {
		t.Fatalf("what the transport was handed: %+v", sent)
	}
	// The same authorization again answers what the first did and hands
	// nothing over; anyone else's, or a retry, is refused.
	replay := call(t, e.server, http.MethodPost, "/api/reply-drafts/"+draft.ID+"/authorize", authorizeBody(draft), as(deskAgent), http.StatusOK)
	if !field[bool](t, replay, "replayed") || field[ticketmail.OutboundMessage](t, replay, "outbound").ID != outbound.ID {
		t.Fatalf("a replayed authorization: %s", replay["outbound"])
	}
	if w := serve(t, e.server, http.MethodPost, "/api/reply-drafts/"+draft.ID+"/authorize", authorizeBody(draft), as(deskAdmin)); w.Code != http.StatusConflict {
		t.Fatalf("a second person's authorization of a sent draft: %d %s", w.Code, w.Body)
	}
	if w := serve(t, e.server, http.MethodPost, "/api/outbound/"+outbound.ID+"/retry", ``, as(deskAgent)); w.Code != http.StatusConflict || codeOf(t, w) != errorCodeOutboundState {
		t.Fatalf("a retry of a sent reply: %d %s", w.Code, w.Body)
	}
	if e.transport.sentCount() != 1 {
		t.Fatalf("the transport was handed %d messages, want 1", e.transport.sentCount())
	}

	// The customer answers our reply. Intake files it under the card by the
	// reply's Message-ID, which no stored message carries yet.
	answerID := e.push(t, "desk", pushedMail{ProviderID: "P-ANSWER", MessageID: "answer@customer.example", InReplyTo: outbound.RFCMessageID})
	e.pass(t, `{}`)
	if row := e.intakeOf(t, "desk", answerID); row.State != ticketmail.IntakeLinked || row.MatchedBy != ticketmail.MatchedByOutboundMessage || row.MatchedRef != outbound.ID {
		t.Fatalf("the customer's answer: %+v", row)
	}
	// The reply's own copy arrives from the provider's Sent folder: it is
	// linked as a sent message and recorded on the outbound message.
	copyID := e.push(t, "desk", pushedMail{ProviderID: "P-COPY", MessageID: outbound.RFCMessageID, InReplyTo: "first@customer.example", Folder: "SENT"})
	e.pass(t, `{}`)
	after := e.outbound(t, outbound.ID)
	if after.SentMessageID != copyID || after.SentLocator != "desk:"+copyID || after.LinkState != ticketmail.LinkLinked || after.CardLinkID == "" {
		t.Fatalf("the outbound message once its copy arrived: %+v", after)
	}
	if links := e.tickets.linksOf(testCardOne, "desk:"+copyID); len(links) != 1 || !links[0].Sent {
		t.Fatalf("the links of the sent copy: %+v", links)
	}
	listed := field[[]ticketmail.OutboundMessage](t, call(t, e.server, http.MethodGet, "/api/outbound?card_id=card-1", "", as(deskViewer), http.StatusOK), "outbound")
	if len(listed) != 1 || listed[0].ID != outbound.ID {
		t.Fatalf("the outbox of the card: %+v", listed)
	}
}

func TestTwoAuthorizationsAtOnceSendOneMessage(t *testing.T) {
	e := newTicketMailEnv(t)
	first := e.ticketWithFirstMessage(t)
	draft := e.draftFor(t, first, as(deskAgent))
	e.people.set(func() {
		e.people.grants[deskReader] = append(e.people.grants[deskReader], [3]string{"can_send_mail", "mail_account", "desk"})
	})

	var wait sync.WaitGroup
	codes := make([]int, 6)
	for index := range codes {
		wait.Add(1)
		go func() {
			defer wait.Done()
			who := as(deskAgent)
			if index%2 == 1 {
				who = as(deskReader)
			}
			codes[index] = serve(t, e.server, http.MethodPost, "/api/reply-drafts/"+draft.ID+"/authorize", authorizeBody(draft), who).Code
		}()
	}
	wait.Wait()
	if e.transport.sentCount() != 1 {
		t.Fatalf("six authorizations at once handed the transport %d messages, want 1 (answers %v)", e.transport.sentCount(), codes)
	}
	outbound := field[[]ticketmail.OutboundMessage](t, call(t, e.server, http.MethodGet, "/api/outbound?card_id=card-1", "", nil, http.StatusOK), "outbound")
	if len(outbound) != 1 || len(outbound[0].Attempts) != 1 {
		t.Fatalf("the outbox after six authorizations: %+v", outbound)
	}
}

func TestARefusedSendMayBeRetriedOrWithdrawn(t *testing.T) {
	e := newTicketMailEnv(t)
	first := e.ticketWithFirstMessage(t)
	draft := e.draftFor(t, first, as(deskAgent))
	e.transport.set(func() {
		e.transport.send = func(OutboundDelivery) (OutboundReceipt, error) {
			return OutboundReceipt{}, &OutboundRefusedError{Detail: "the recipient's domain does not exist"}
		}
	})
	outbound := e.authorize(t, draft)
	if outbound.State != ticketmail.OutboundFailed || !strings.Contains(outbound.LastError, "domain does not exist") || outbound.Attempts[0].Outcome != ticketmail.AttemptRefused {
		t.Fatalf("a refused send: %+v", outbound)
	}
	// Withdrawn, the draft opens again, and the same revision is spent.
	if w := serve(t, e.server, http.MethodPost, "/api/outbound/"+outbound.ID+"/cancel", `{"reason":""}`, as(deskAgent)); w.Code != http.StatusBadRequest {
		t.Fatalf("a withdrawal with no reason: %d", w.Code)
	}
	cancelled := field[ticketmail.OutboundMessage](t, call(t, e.server, http.MethodPost, "/api/outbound/"+outbound.ID+"/cancel", `{"reason":"wrong address"}`, as(deskAgent), http.StatusOK), "outbound")
	if cancelled.State != ticketmail.OutboundCancelled || e.draft(t, draft.ID).State != ticketmail.DraftOpen {
		t.Fatalf("after the withdrawal: outbound %s, draft %s", cancelled.State, e.draft(t, draft.ID).State)
	}
	w := serve(t, e.server, http.MethodPost, "/api/reply-drafts/"+draft.ID+"/authorize", authorizeBody(draft), as(deskAgent))
	if w.Code != http.StatusConflict || codeOf(t, w) != errorCodeRevisionAlreadyQueued {
		t.Fatalf("authorization of a spent revision: %d %s", w.Code, w.Body)
	}
	// A new revision is a new send; refused again, a person retries it.
	revised := field[ticketmail.ReplyDraft](t, call(t, e.server, http.MethodPost, "/api/reply-drafts/"+draft.ID+"/revisions",
		`{"expected_revision":1,"content":{"to":[{"email":"customer@customer.test"}],"subject":"Re: Printer","body_text":"Please restart it."}}`, as(deskAgent), http.StatusOK), "draft")
	second := e.authorize(t, revised)
	if second.State != ticketmail.OutboundFailed || second.ID == outbound.ID {
		t.Fatalf("the second send: %+v", second)
	}
	e.transport.set(func() { e.transport.send = nil })
	if w := serve(t, e.server, http.MethodPost, "/api/outbound/"+second.ID+"/retry", ``, as(deskReader)); w.Code != http.StatusForbidden || codeOf(t, w) != errorCodeMailSendNotGranted {
		t.Fatalf("a retry with no send grant: %d %s", w.Code, w.Body)
	}
	retried := field[ticketmail.OutboundMessage](t, call(t, e.server, http.MethodPost, "/api/outbound/"+second.ID+"/retry", ``, as(deskAgent), http.StatusOK), "outbound")
	if retried.State != ticketmail.OutboundSent || len(retried.Attempts) != 2 || e.transport.sentCount() != 3 {
		t.Fatalf("the retried send: %+v after %d handovers", retried, e.transport.sentCount())
	}
}

func TestAnUncertainSendIsNeverRepeatedUntilItIsSettled(t *testing.T) {
	e := newTicketMailEnv(t)
	first := e.ticketWithFirstMessage(t)
	lost := func(OutboundDelivery) (OutboundReceipt, error) {
		return OutboundReceipt{}, errors.New("the connection dropped after the message was written")
	}
	uncertain := func() ticketmail.OutboundMessage {
		t.Helper()
		e.transport.set(func() { e.transport.send = lost })
		outbound := e.authorize(t, e.draftFor(t, first, as(deskAgent)))
		if outbound.State != ticketmail.OutboundUncertain || outbound.Attempts[0].Outcome != ticketmail.AttemptUncertain || !strings.Contains(outbound.LastError, "connection dropped") {
			t.Fatalf("a send nobody saw the end of: %+v", outbound)
		}
		e.transport.set(func() { e.transport.send = nil })
		return outbound
	}

	// Nothing hands an uncertain message over again: not a retry, not a
	// withdrawal, not a replayed authorization, not a pass.
	one := uncertain()
	handed := e.transport.sentCount()
	for _, path := range []string{"/retry", "/cancel"} {
		w := serve(t, e.server, http.MethodPost, "/api/outbound/"+one.ID+path, `{"reason":"try again"}`, as(deskAgent))
		if w.Code != http.StatusConflict || codeOf(t, w) != errorCodeOutboundUncertain {
			t.Fatalf("POST %s on an uncertain send: %d %s", path, w.Code, w.Body)
		}
	}
	e.transport.set(func() {
		e.transport.lookup = OutboundLookup{Result: ticketmail.ResultUnknown, Detail: "the provider's search is behind"}
	})
	pass := call(t, e.server, http.MethodPost, "/api/outbound/process", ``, nil, http.StatusOK)
	if lookups := field[map[string]int](t, pass, "lookups"); lookups[ticketmail.ResultUnknown] != 1 {
		t.Fatalf("the pass's lookups: %v", lookups)
	}
	if after := e.outbound(t, one.ID); after.State != ticketmail.OutboundUncertain || len(after.Reconciliations) != 1 || e.transport.sentCount() != handed {
		t.Fatalf("after an unknown lookup: %+v, %d handovers", after, e.transport.sentCount())
	}
	// The provider holds it: sent, with no second handover.
	e.transport.set(func() {
		e.transport.lookup = OutboundLookup{Result: ticketmail.ResultFound, ProviderMessageID: "provider-found"}
	})
	found := field[ticketmail.OutboundMessage](t, call(t, e.server, http.MethodPost, "/api/outbound/"+one.ID+"/lookup", ``, as(deskAgent), http.StatusOK), "outbound")
	if found.State != ticketmail.OutboundSent || found.ProviderMessageID != "provider-found" || e.transport.sentCount() != handed {
		t.Fatalf("after a lookup that found it: %+v", found)
	}

	// The provider does not hold it: not sent, and only then may a person
	// send it again.
	two := uncertain()
	handed = e.transport.sentCount()
	e.transport.set(func() { e.transport.lookup = OutboundLookup{Result: ticketmail.ResultAbsent} })
	call(t, e.server, http.MethodPost, "/api/outbound/process", ``, nil, http.StatusOK)
	if after := e.outbound(t, two.ID); after.State != ticketmail.OutboundNotSent || e.transport.sentCount() != handed {
		t.Fatalf("after a lookup that found nothing: %+v", after)
	}
	retried := field[ticketmail.OutboundMessage](t, call(t, e.server, http.MethodPost, "/api/outbound/"+two.ID+"/retry", ``, as(deskAgent), http.StatusOK), "outbound")
	if retried.State != ticketmail.OutboundSent || retried.RFCMessageID != two.RFCMessageID || len(retried.Attempts) != 2 || e.transport.sentCount() != handed+1 {
		t.Fatalf("the retry after it settled as not sent: %+v", retried)
	}

	// A person says what they found, and must say where they looked.
	three := uncertain()
	reconcile := "/api/outbound/" + three.ID + "/reconcile"
	for body, who := range map[string]map[string]string{
		`{"result":"confirmed_sent","detail":""}`:                       as(deskAgent),
		`{"result":"found","detail":"the Sent folder"}`:                 as(deskAgent),
		`{"result":"confirmed_sent","detail":"the Sent folder"}`:        as(deskReader),
		`{"result":"confirmed_sent","detail":"the Sent folder", "x":1}`: asAgentOf(deskAgent),
	} {
		if w := serve(t, e.server, http.MethodPost, reconcile, body, who); w.Code == http.StatusOK {
			t.Fatalf("reconcile %s as %v was accepted", body, who)
		}
	}
	settled := field[ticketmail.OutboundMessage](t, call(t, e.server, http.MethodPost, reconcile,
		`{"result":"confirmed_sent","detail":"it is in the provider's Sent folder","provider_message_id":"seen-by-hand"}`, as(deskAgent), http.StatusOK), "outbound")
	if settled.State != ticketmail.OutboundSent || settled.Reconciliations[0].ByPrincipalID != deskAgent || settled.Reconciliations[0].Kind != ticketmail.ReconciledByPerson {
		t.Fatalf("a person's confirmation: %+v", settled)
	}
	if w := serve(t, e.server, http.MethodPost, reconcile, `{"result":"confirmed_not_sent","detail":"changed my mind"}`, as(deskAgent)); w.Code != http.StatusConflict {
		t.Fatalf("a second reconciliation: %d %s", w.Code, w.Body)
	}

	// The reply's own copy in the Sent folder settles it too; a copy in any
	// other folder does not.
	four := uncertain()
	handed = e.transport.sentCount()
	e.transport.set(func() { e.transport.lookup = OutboundLookup{Result: ticketmail.ResultUnknown} })
	e.push(t, "other", pushedMail{ProviderID: "P-CC", MessageID: four.RFCMessageID, Folder: "SENT"})
	e.push(t, "desk", pushedMail{ProviderID: "P-DRAFT", MessageID: four.RFCMessageID, Folder: "INBOX"})
	e.pass(t, `{}`)
	if after := e.outbound(t, four.ID); after.State != ticketmail.OutboundUncertain {
		t.Fatalf("a copy outside the account's Sent folder settled it: %+v", after)
	}
	sentCopy := e.push(t, "desk", pushedMail{ProviderID: "P-SENT", MessageID: four.RFCMessageID, Folder: "SENT"})
	e.pass(t, `{}`)
	after := e.outbound(t, four.ID)
	if after.State != ticketmail.OutboundSent || after.SentMessageID != sentCopy || after.LinkState != ticketmail.LinkLinked ||
		after.Reconciliations[len(after.Reconciliations)-1].Kind != ticketmail.ReconciledBySentCopy || e.transport.sentCount() != handed {
		t.Fatalf("after the sent copy arrived: %+v, %d handovers", after, e.transport.sentCount())
	}
}

func TestASendCutOffByARestartIsUncertainAndNothingSendsItAgain(t *testing.T) {
	e := newTicketMailEnv(t)
	first := e.ticketWithFirstMessage(t)
	draft := e.draftFor(t, first, as(deskAgent))
	// The process dies inside the send: the attempt is recorded and its end
	// never is. A transport that holds the message past its lease is the
	// same thing.
	const lease = 40 * time.Millisecond
	e.server = e.newServerOn(t, lease)
	handed, release := make(chan struct{}), make(chan struct{})
	e.transport.set(func() {
		e.transport.lookup = OutboundLookup{Result: ticketmail.ResultUnknown, Detail: "the provider cannot be searched"}
		e.transport.send = func(OutboundDelivery) (OutboundReceipt, error) {
			close(handed)
			<-release
			return OutboundReceipt{ProviderMessageID: "answered-too-late"}, nil
		}
	})
	store := ticketmail.New(e.db)
	done := make(chan ticketmail.OutboundMessage)
	go func() { done <- e.authorize(t, draft) }()
	// While the transport still holds the message and its lease has run
	// out, another process starts and runs its pass.
	<-handed
	time.Sleep(2 * lease)
	restarted := e.newServerOn(t, 0)
	pass := call(t, restarted, http.MethodPost, "/api/outbound/process", ``, nil, http.StatusOK)
	expired := field[[]string](t, pass, "leases_expired")
	if len(expired) != 1 {
		t.Fatalf("the pass after the restart expired %v, want the one attempt", expired)
	}
	close(release)
	late := <-done
	// The transport's late "accepted" is not written over what the lease
	// decided.
	if late.State != ticketmail.OutboundUncertain || late.ID != expired[0] || late.ProviderMessageID != "" {
		t.Fatalf("the send after its lease ran out: %+v", late)
	}
	e.transport.set(func() { e.transport.send = nil })
	// Passes, restarts and a replayed authorization send nothing.
	for range 3 {
		restarted = e.newServerOn(t, 0)
		call(t, restarted, http.MethodPost, "/api/outbound/process", ``, nil, http.StatusOK)
		call(t, restarted, http.MethodPost, "/api/ticket-intake/process", `{}`, nil, http.StatusOK)
		call(t, restarted, http.MethodPost, "/api/reply-drafts/"+draft.ID+"/authorize", authorizeBody(draft), as(deskAgent), http.StatusOK)
	}
	if e.transport.sentCount() != 1 {
		t.Fatalf("the transport was handed %d messages across restarts, want the 1 before", e.transport.sentCount())
	}
	stored, err := store.Outbound(context.Background(), late.ID)
	if err != nil || stored.State != ticketmail.OutboundUncertain || len(stored.Attempts) != 1 || stored.Attempts[0].Outcome != ticketmail.AttemptUncertain {
		t.Fatalf("the stored message: %+v, %v", stored, err)
	}

	// A message authorized and never attempted — the process died before the
	// attempt was written — stays queued until a person sends it.
	second := e.draftFor(t, first, as(deskAgent))
	identity, err := store.MessageIdentity(context.Background(), "desk", first)
	if err != nil {
		t.Fatal(err)
	}
	_, queued, _, err := store.AuthorizeReplyDraft(context.Background(), second.ID, ticketmail.Authorization{PrincipalID: deskAgent, Revision: second.Revision,
		PayloadSHA256: second.PayloadSHA256, RFCMessageID: "reply.queued@desk.example", InReplyToRFCMessageID: identity.RFCMessageID})
	if err != nil {
		t.Fatal(err)
	}
	call(t, restarted, http.MethodPost, "/api/outbound/process", ``, nil, http.StatusOK)
	if e.outbound(t, queued.ID).State != ticketmail.OutboundQueued || e.transport.sentCount() != 1 {
		t.Fatalf("a pass sent a queued message: %s, %d handovers", e.outbound(t, queued.ID).State, e.transport.sentCount())
	}
	sent := field[ticketmail.OutboundMessage](t, call(t, restarted, http.MethodPost, "/api/outbound/"+queued.ID+"/retry", ``, as(deskAgent), http.StatusOK), "outbound")
	if sent.State != ticketmail.OutboundSent || e.transport.sentCount() != 2 {
		t.Fatalf("a person's send of the queued message: %+v", sent)
	}
}

func TestATransportThatStoresTheSentCopyGetsItLinkedAtOnce(t *testing.T) {
	e := newTicketMailEnv(t)
	first := e.ticketWithFirstMessage(t)
	copyID := e.push(t, "desk", pushedMail{ProviderID: "P-STORED", MessageID: "stored-copy@desk.example", Folder: "SENT"})
	e.transport.set(func() {
		e.transport.send = func(OutboundDelivery) (OutboundReceipt, error) {
			return OutboundReceipt{ProviderMessageID: "provider-9", ProviderThreadID: "thread-9", SentMessageID: copyID}, nil
		}
	})
	outbound := e.authorize(t, e.draftFor(t, first, as(deskAgent)))
	if outbound.State != ticketmail.OutboundSent || outbound.LinkState != ticketmail.LinkLinked || outbound.ProviderThreadID != "thread-9" {
		t.Fatalf("a sent reply whose copy the transport stored: %+v", outbound)
	}
	links := e.tickets.linksOf(testCardOne, "desk:"+copyID)
	if len(links) != 1 || !links[0].Sent || links[0].Actor != deskAgent {
		t.Fatalf("the links of the stored copy: %+v", links)
	}

	// Issues refuses the link at the moment the reply leaves: the reply is
	// sent all the same, and the next pass makes the link.
	second := e.draftFor(t, first, as(deskAgent))
	otherCopy := e.push(t, "desk", pushedMail{ProviderID: "P-STORED-2", MessageID: "stored-copy-2@desk.example", Folder: "SENT"})
	e.transport.set(func() {
		e.transport.send = func(OutboundDelivery) (OutboundReceipt, error) {
			return OutboundReceipt{ProviderMessageID: "provider-10", SentMessageID: otherCopy}, nil
		}
	})
	// The card still links the message being answered, so the authorization
	// passes; only the link of the copy is refused.
	e.tickets.set(func() {
		e.tickets.refuse = &TicketRefusal{Status: http.StatusServiceUnavailable, Message: "issues is restarting"}
	})
	unlinked := e.authorize(t, second)
	if unlinked.State != ticketmail.OutboundSent || unlinked.LinkState != ticketmail.LinkFailed || !strings.Contains(unlinked.LastError, "issues is restarting") {
		t.Fatalf("a sent reply issues would not link: %+v", unlinked)
	}
	e.tickets.set(func() { e.tickets.refuse = nil })
	pass := call(t, e.server, http.MethodPost, "/api/outbound/process", ``, nil, http.StatusOK)
	if field[int](t, pass, "sent_copies_linked") != 1 || e.outbound(t, unlinked.ID).LinkState != ticketmail.LinkLinked {
		t.Fatalf("the pass after issues came back: %v, link %s", pass, e.outbound(t, unlinked.ID).LinkState)
	}
	if e.transport.sentCount() != 2 {
		t.Fatalf("linking a copy handed the transport %d messages, want 2", e.transport.sentCount())
	}
}

// ─── What a source may check ────────────────────────────────────────────

func TestASourceChecksWhatTheMailboxHoldsByItsOwnIDs(t *testing.T) {
	e := newTicketMailEnv(t)
	e.push(t, "desk", pushedMail{ProviderID: "S-1", Revision: "ck-1", MessageID: "s1@customer.example"})
	e.push(t, "desk", pushedMail{ProviderID: "S-1", Revision: "ck-2", MessageID: "s1@customer.example", Subject: "changed"})
	gone := e.push(t, "desk", pushedMail{ProviderID: "S-2", MessageID: "s2@customer.example"})
	call(t, e.server, http.MethodPost, "/api/messages/"+gone+"/purge?account=desk", `{"reason":"asked to be forgotten"}`, nil, http.StatusOK)

	check := func(token, body string) *httptest.ResponseRecorder {
		header := map[string]string{testNoCallerHeader: "1"}
		if token != "" {
			header[IngressTokenHeader] = token
		}
		return serve(t, e.server, http.MethodPost, "/api/ingress/reconciliations", body, header)
	}
	body := `{"account_id":"desk","messages":[
		{"provider_message_id":"S-1","source_revision":"ck-2"},{"provider_message_id":"S-1","source_revision":"ck-1"},
		{"provider_message_id":"S-1","source_revision":"ck-9"},{"provider_message_id":"S-1"},
		{"provider_message_id":"S-2","source_revision":"ck-1"},{"provider_message_id":"S-404","source_revision":"ck-1"}]}`
	w := check(e.token, body)
	if w.Code != http.StatusOK {
		t.Fatalf("a check: %d %s", w.Code, w.Body)
	}
	var answer struct {
		Results []localmail.SourceState `json:"results"`
		Counts  map[string]int          `json:"counts"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	want := []string{localmail.SourceCurrent, localmail.SourceReplaced, localmail.SourceRevisionUnknown, localmail.SourceCurrent, localmail.SourcePurged, localmail.SourceMissing}
	for index, state := range want {
		if answer.Results[index].State != state {
			t.Errorf("messages[%d]: %s, want %s", index, answer.Results[index].State, state)
		}
	}
	if answer.Results[0].StoredSourceRevision != "ck-2" || answer.Results[0].StoredRevision != 2 || answer.Results[0].Locator == "" || answer.Results[4].PurgedAt == nil {
		t.Fatalf("results: %+v", answer.Results)
	}
	for name, attempt := range map[string]struct {
		token, body string
		status      int
	}{
		"no token":             {"", body, http.StatusUnauthorized},
		"a wrong token":        {"msi_wrong", body, http.StatusUnauthorized},
		"an unbound account":   {e.token, `{"account_id":"acct-ms","messages":[{"provider_message_id":"S-1"}]}`, http.StatusForbidden},
		"no messages":          {e.token, `{"account_id":"desk","messages":[]}`, http.StatusBadRequest},
		"a message with no id": {e.token, `{"account_id":"desk","messages":[{"source_revision":"ck-1"}]}`, http.StatusBadRequest},
		"an unknown field":     {e.token, `{"account_id":"desk","messages":[{"provider_message_id":"S-1","subject":"Printer"}]}`, http.StatusBadRequest},
		"not JSON":             {e.token, `{"account_id":`, http.StatusBadRequest},
	} {
		if w := check(attempt.token, attempt.body); w.Code != attempt.status {
			t.Errorf("%s: %d %s, want %d", name, w.Code, w.Body, attempt.status)
		}
	}
}

// A client's generated types say a list is an array. With nothing stored,
// every list a route answers is [], never null.
func TestEmptyListsAreAnsweredAsEmptyArrays(t *testing.T) {
	e := newTicketMailEnv(t)
	for _, read := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/ticket-intake/messages", ""},
		{http.MethodGet, "/api/ticket-intake/drift", ""},
		{http.MethodGet, "/api/reply-drafts?card_id=" + testCardOne, ""},
		{http.MethodGet, "/api/outbound", ""},
		{http.MethodPost, "/api/outbound/process", ""},
		{http.MethodPost, "/api/ticket-intake/process", `{"start_at_newest":true}`},
	} {
		w := serve(t, e.server, read.method, read.path, read.body, nil)
		if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "null") {
			t.Errorf("%s %s = %d %s, want 200 with no null in it", read.method, read.path, w.Code, w.Body)
		}
	}
	// A message that reached no card has a row whose detail lists no
	// candidates, and a draft's handoff of a message with no references
	// carries an empty list.
	first := e.push(t, "desk", pushedMail{ProviderID: "P-1", MessageID: "first@customer.example"})
	e.pass(t, `{}`)
	row := e.intakeOf(t, "desk", first)
	w := serve(t, e.server, http.MethodGet, "/api/ticket-intake/messages/"+row.ID, "", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"candidates": []`) {
		t.Errorf("the detail of an unmatched message = %d %s, want an empty candidates list", w.Code, w.Body)
	}
}
