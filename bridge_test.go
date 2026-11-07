package gmessageswebbridge

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge/servicesettings"
)

type sentEvent struct {
	RoomID, UserID string
	Timestamp      int64
	Content        map[string]any
}

type fakeMatrix struct {
	rooms        int
	registered   []string
	names        map[string]string
	joins        []string
	sent         []sentEvent
	notices      []string
	uploads      int
	failSend     bool
	bridgeStates []string
}

func newFakeMatrix() *fakeMatrix { return &fakeMatrix{names: map[string]string{}} }

func (f *fakeMatrix) UserID(localpart string) string { return "@" + localpart + ":test" }
func (f *fakeMatrix) RegisterPuppet(ctx context.Context, localpart string) error {
	f.registered = append(f.registered, localpart)
	return nil
}
func (f *fakeMatrix) SetDisplayName(ctx context.Context, userID, displayName string) error {
	f.names[userID] = displayName
	return nil
}
func (f *fakeMatrix) CreatePortalRoom(ctx context.Context, name, operatorUserID, conversationID string) (string, error) {
	f.rooms++
	return fmt.Sprintf("!room%d:test", f.rooms), nil
}
func (f *fakeMatrix) SetRoomName(ctx context.Context, roomID, name string) error { return nil }
func (f *fakeMatrix) SetBridgeState(ctx context.Context, roomID, conversationID, name string) error {
	f.bridgeStates = append(f.bridgeStates, roomID+" "+conversationID)
	return nil
}
func (f *fakeMatrix) InviteAndJoin(ctx context.Context, roomID, userID string) error {
	f.joins = append(f.joins, roomID+" "+userID)
	return nil
}
func (f *fakeMatrix) SendMessage(ctx context.Context, roomID, userID string, timestamp int64, content map[string]any) (string, error) {
	if f.failSend {
		return "", fmt.Errorf("synapse is down")
	}
	f.sent = append(f.sent, sentEvent{roomID, userID, timestamp, content})
	return fmt.Sprintf("$event%d", len(f.sent)), nil
}
func (f *fakeMatrix) SendNotice(ctx context.Context, roomID, text string) error {
	f.notices = append(f.notices, text)
	return nil
}
func (f *fakeMatrix) UploadMedia(ctx context.Context, userID, filename, mimeType string, data []byte) (string, error) {
	f.uploads++
	return "mxc://test/media", nil
}

func newTestBridge(t *testing.T) (*Bridge, *Store, *fakeMatrix) {
	t.Helper()
	store, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	matrix := newFakeMatrix()
	return NewBridge(store, matrix, "@admin:test"), store, matrix
}

func text(id string, outgoing bool, sender, body string) PageMessage {
	return PageMessage{MessageID: id, Outgoing: outgoing, SenderLabel: sender, TimestampMilliseconds: 1792000000000, Parts: []PagePart{{Kind: PartKindText, Text: body}}}
}

func TestIngestMakesOneRoomAndPostsEachMessageOnce(t *testing.T) {
	bridge, _, matrix := newTestBridge(t)
	ctx := context.Background()
	batch := []PageMessage{text("m1", false, "Kat", "hi"), text("m2", true, "", "hey")}
	result, err := bridge.IngestMessages(ctx, "conversationA", "Kat", batch)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Posted) != 2 || matrix.rooms != 1 || len(matrix.sent) != 2 {
		t.Fatalf("posted %v, rooms %d, sent %d", result.Posted, matrix.rooms, len(matrix.sent))
	}
	if matrix.sent[0].UserID != "@"+PuppetLocalpart("conversationA", "Kat")+":test" {
		t.Errorf("incoming message sent as %s", matrix.sent[0].UserID)
	}
	if matrix.sent[1].UserID != "@"+SelfPuppetLocalpart+":test" {
		t.Errorf("outgoing message sent as %s, want the self puppet", matrix.sent[1].UserID)
	}
	if matrix.sent[0].Timestamp != 1792000000000 {
		t.Errorf("timestamp %d not passed through", matrix.sent[0].Timestamp)
	}

	again, err := bridge.IngestMessages(ctx, "conversationA", "Kat", append(batch, text("m3", false, "Kat", "you there?")))
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Posted) != 1 || len(again.AlreadyKnown) != 2 || matrix.rooms != 1 || len(matrix.sent) != 3 {
		t.Fatalf("second batch: posted %v known %v rooms %d sent %d", again.Posted, again.AlreadyKnown, matrix.rooms, len(matrix.sent))
	}
	if len(matrix.joins) != 2 {
		t.Errorf("joins %v, want each puppet joined once", matrix.joins)
	}
}

func TestTheSameNameInTwoConversationsIsTwoPuppets(t *testing.T) {
	if PuppetLocalpart("a", "Sam") == PuppetLocalpart("b", "Sam") {
		t.Fatal("two conversations' Sam share a puppet")
	}
	if !strings.HasPrefix(PuppetLocalpart("a", "Sam"), PuppetLocalpartPrefix) {
		t.Fatal("puppet localpart lacks the platform prefix multichat reads")
	}
}

func TestAFailedSendStopsTheBatchAndLeavesTheMessageUnknown(t *testing.T) {
	bridge, store, matrix := newTestBridge(t)
	matrix.failSend = true
	_, err := bridge.IngestMessages(context.Background(), "c", "Kat", []PageMessage{text("m1", false, "Kat", "hi")})
	if err == nil {
		t.Fatal("ingest succeeded with Synapse down")
	}
	known, _ := store.KnownMessageIDs([]string{"m1"})
	if known["m1"] {
		t.Fatal("a message that never reached Matrix was recorded as known")
	}
}

func TestAnImageIsUploadedAndAnUnsupportedPartBecomesANotice(t *testing.T) {
	bridge, _, matrix := newTestBridge(t)
	message := PageMessage{MessageID: "m1", SenderLabel: "Kat", TimestampMilliseconds: 1, Parts: []PagePart{
		{Kind: PartKindImage, MimeType: "image/png", DataBase64: base64.StdEncoding.EncodeToString([]byte("png"))},
		{Kind: PartKindUnsupported, Description: "mws-audio-message-part: Kat sent audio"},
	}}
	if _, err := bridge.IngestMessages(context.Background(), "c", "Kat", []PageMessage{message}); err != nil {
		t.Fatal(err)
	}
	if matrix.uploads != 1 || matrix.sent[0].Content["msgtype"] != "m.image" || matrix.sent[1].Content["msgtype"] != "m.notice" {
		t.Fatalf("uploads %d, sent %+v", matrix.uploads, matrix.sent)
	}
}

func TestAnOperatorReplyIsHandedOutOnceAndItsPageMessageIsNotPostedBack(t *testing.T) {
	bridge, store, matrix := newTestBridge(t)
	ctx := context.Background()
	if _, err := bridge.IngestMessages(ctx, "c", "Kat", []PageMessage{text("m1", false, "Kat", "hi")}); err != nil {
		t.Fatal(err)
	}
	conversation, _, _ := store.Conversation("c")
	if err := bridge.QueueOperatorMessage(ctx, conversation.RoomID, "$reply", "m.text", "on my way"); err != nil {
		t.Fatal(err)
	}
	// Synapse retries the same event: still one item.
	if err := bridge.QueueOperatorMessage(ctx, conversation.RoomID, "$reply", "m.text", "on my way"); err != nil {
		t.Fatal(err)
	}
	items, err := store.ClaimQueuedOutbox()
	if err != nil || len(items) != 1 || items[0].Body != "on my way" {
		t.Fatalf("claim = %+v, %v", items, err)
	}
	if again, _ := store.ClaimQueuedOutbox(); len(again) != 0 {
		t.Fatalf("a claimed item was handed out twice: %+v", again)
	}
	if err := bridge.FinishSend(ctx, items[0].OutboxID, SendOutcomeSent, "pageReply", ""); err != nil {
		t.Fatal(err)
	}
	sentBefore := len(matrix.sent)
	result, err := bridge.IngestMessages(ctx, "c", "Kat", []PageMessage{text("pageReply", true, "", "on my way")})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Posted) != 0 || len(matrix.sent) != sentBefore {
		t.Fatalf("the operator's own reply was posted back into Matrix: %+v", result)
	}
}

func TestAReplyInARoomThatIsNotAPortalIsIgnoredAndAnImageReplyGetsANotice(t *testing.T) {
	bridge, store, matrix := newTestBridge(t)
	ctx := context.Background()
	if err := bridge.QueueOperatorMessage(ctx, "!elsewhere:test", "$e", "m.text", "hi"); err != nil {
		t.Fatal(err)
	}
	if _, err := bridge.IngestMessages(ctx, "c", "Kat", []PageMessage{text("m1", false, "Kat", "hi")}); err != nil {
		t.Fatal(err)
	}
	conversation, _, _ := store.Conversation("c")
	if err := bridge.QueueOperatorMessage(ctx, conversation.RoomID, "$img", "m.image", "photo.jpg"); err != nil {
		t.Fatal(err)
	}
	items, _ := store.ClaimQueuedOutbox()
	if len(items) != 0 || len(matrix.notices) != 1 {
		t.Fatalf("items %+v notices %v", items, matrix.notices)
	}
}

func TestAClaimNobodyAnsweredBecomesUnconfirmedWithANotice(t *testing.T) {
	bridge, store, matrix := newTestBridge(t)
	ctx := context.Background()
	if _, err := bridge.IngestMessages(ctx, "c", "Kat", []PageMessage{text("m1", false, "Kat", "hi")}); err != nil {
		t.Fatal(err)
	}
	conversation, _, _ := store.Conversation("c")
	bridge.QueueOperatorMessage(ctx, conversation.RoomID, "$r", "m.text", "x")
	items, _ := store.ClaimQueuedOutbox()
	if _, err := store.database.Exec(`UPDATE outbox SET updated_at = 0 WHERE outbox_id = ?`, items[0].OutboxID); err != nil {
		t.Fatal(err)
	}
	if err := bridge.ReportStaleClaims(ctx); err != nil {
		t.Fatal(err)
	}
	item, _, _ := store.OutboxItemByID(items[0].OutboxID)
	if item.State != OutboxStateUnconfirmed || len(matrix.notices) != 1 {
		t.Fatalf("state %s notices %v", item.State, matrix.notices)
	}
}

func TestTheAppserviceQueuesOnlyTheOperatorsMessagesAndRefusesAWrongToken(t *testing.T) {
	bridge, store, _ := newTestBridge(t)
	ctx := context.Background()
	bridge.IngestMessages(ctx, "c", "Kat", []PageMessage{text("m1", false, "Kat", "hi")})
	conversation, _, _ := store.Conversation("c")
	mux := http.NewServeMux()
	(&AppserviceAPI{Bridge: bridge, Store: store, HomeserverToken: "hs", OperatorUserID: "@admin:test"}).Register(mux)

	body := fmt.Sprintf(`{"events":[
		{"type":"m.room.message","room_id":%q,"sender":"@admin:test","event_id":"$a","content":{"msgtype":"m.text","body":"from me"}},
		{"type":"m.room.message","room_id":%q,"sender":"@gmessagesweb_x:test","event_id":"$b","content":{"msgtype":"m.text","body":"a puppet"}}]}`, conversation.RoomID, conversation.RoomID)
	request := httptest.NewRequest(http.MethodPut, "/_matrix/app/v1/transactions/t1", bytes.NewBufferString(body))
	request.Header.Set("Authorization", "Bearer wrong")
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("wrong token answered %d", recorder.Code)
	}

	request = httptest.NewRequest(http.MethodPut, "/_matrix/app/v1/transactions/t1", bytes.NewBufferString(body))
	request.Header.Set("Authorization", "Bearer hs")
	recorder = httptest.NewRecorder()
	mux.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("transaction answered %d %s", recorder.Code, recorder.Body)
	}
	items, _ := store.ClaimQueuedOutbox()
	if len(items) != 1 || items[0].Body != "from me" {
		t.Fatalf("queued %+v, want only the operator's message", items)
	}
}

func TestTheRegistryRefusesToStartWithoutItsSecrets(t *testing.T) {
	_, err := NewSettingsRegistry(servicesettings.MapEnvironment(map[string]string{"HOME": "/home/x"}))
	if err == nil {
		t.Fatal("started with no tokens set")
	}
	_, err = NewSettingsRegistry(servicesettings.MapEnvironment(map[string]string{"GMESSAGES_WEB_BRIDGE_ADDR": ":1"}))
	if err == nil || !strings.Contains(err.Error(), "GMESSAGES_WEB_BRIDGE_ADDR") {
		t.Fatalf("an undeclared variable was not refused by name: %v", err)
	}
}

func TestTheEmbeddedExtensionHasAVersion(t *testing.T) {
	version, err := ExtensionVersion(ExtensionFiles())
	if err != nil || version == "" {
		t.Fatalf("version %q, %v", version, err)
	}
}

func TestAnOldDatabaseLosesTheReadWhileUnreadColumnAndKeepsItsConversations(t *testing.T) {
	directory := t.TempDir()
	store, err := OpenStore(directory)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.database.Exec(`DROP TABLE conversations; CREATE TABLE conversations (conversation_id TEXT PRIMARY KEY, name TEXT NOT NULL, room_id TEXT NOT NULL DEFAULT '', read_while_unread INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL);
		INSERT INTO conversations VALUES ('a', 'Kat', '!kat', 1, 1, 1)`); err != nil {
		t.Fatal(err)
	}
	store.Close()
	store, err = OpenStore(directory)
	if err != nil {
		t.Fatalf("reopen an old database: %v", err)
	}
	defer store.Close()
	conversations, err := store.ListConversations()
	if err != nil || len(conversations) != 1 || conversations[0].RoomID != "!kat" {
		t.Fatalf("conversations %+v, %v", conversations, err)
	}
	var left int
	store.database.QueryRow(`SELECT count(*) FROM pragma_table_info('conversations') WHERE name = 'read_while_unread'`).Scan(&left)
	if left != 0 {
		t.Fatal("the read_while_unread column is still there")
	}
}

func TestAReplyThatAppearsLateIsMatchedNotPostedTwice(t *testing.T) {
	bridge, store, matrix := newTestBridge(t)
	ctx := context.Background()
	bridge.IngestMessages(ctx, "c", "Deandre", []PageMessage{text("m1", false, "Deandre", "hi")})
	conversation, _, _ := store.Conversation("c")
	bridge.QueueOperatorMessage(ctx, conversation.RoomID, "$reply", "m.text", "testing")
	items, _ := store.ClaimQueuedOutbox()
	if err := bridge.FinishSend(ctx, items[0].OutboxID, SendOutcomeUnconfirmed, "", "no new outgoing message"); err != nil {
		t.Fatal(err)
	}
	sentBefore, noticesBefore := len(matrix.sent), len(matrix.notices)
	result, err := bridge.IngestMessages(ctx, "c", "Deandre", []PageMessage{text("late", true, "", "testing")})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Posted) != 0 || len(matrix.sent) != sentBefore || len(matrix.notices) != noticesBefore+1 {
		t.Fatalf("late reply: posted %v, sent %d->%d, notices %v", result.Posted, sentBefore, len(matrix.sent), matrix.notices)
	}
	item, _, _ := store.OutboxItemByID(items[0].OutboxID)
	if item.State != OutboxStateSent || item.MessageID != "late" {
		t.Fatalf("outbox item %+v", item)
	}
}

func TestAMessageWithNoNamedSenderPostsAsTheUnknownSender(t *testing.T) {
	bridge, _, matrix := newTestBridge(t)
	message := text("m1", false, "", "promo")
	message.PageLabel = "Received on October 20, 2026 at 1:00 PM."
	if _, err := bridge.IngestMessages(context.Background(), "g", "Prince 1Click, Quaid Sterling", []PageMessage{message}); err != nil {
		t.Fatal(err)
	}
	if matrix.names[matrix.sent[0].UserID] != UnknownSenderLabel {
		t.Fatalf("sent as %s named %q", matrix.sent[0].UserID, matrix.names[matrix.sent[0].UserID])
	}
}

func TestAnUnnamedMessageInAOneToOneConversationPostsAsTheOtherPerson(t *testing.T) {
	bridge, _, matrix := newTestBridge(t)
	ctx := context.Background()
	direct := token([2]string{"1", "\x01\x02\x03\x04\x05\x06\x07\x08"}, [2]string{"2", "39"})
	named := text("m1", false, "Karen", "see you")
	unnamed := text("m2", false, "", "ready")
	unnamed.PageLabel = "Received on October 24, 2026 at 9:07 PM."
	if _, err := bridge.IngestMessages(ctx, direct, "Karen", []PageMessage{named, unnamed}); err != nil {
		t.Fatal(err)
	}
	if len(matrix.sent) != 2 || matrix.sent[1].UserID != matrix.sent[0].UserID {
		t.Fatalf("unnamed message sent as %s, named one as %s", matrix.sent[1].UserID, matrix.sent[0].UserID)
	}
	if matrix.names[matrix.sent[1].UserID] != "Karen" {
		t.Fatalf("unnamed message's puppet is named %q", matrix.names[matrix.sent[1].UserID])
	}
}

func TestAnUnnamedMessageInAGroupStillPostsAsTheUnknownSender(t *testing.T) {
	bridge, _, matrix := newTestBridge(t)
	group := token([2]string{"2", "22"})
	message := text("m1", false, "", "lol")
	if _, err := bridge.IngestMessages(context.Background(), group, "Prince 1Click, Quaid Sterling", []PageMessage{message}); err != nil {
		t.Fatal(err)
	}
	if matrix.names[matrix.sent[0].UserID] != UnknownSenderLabel {
		t.Fatalf("sent as %s named %q", matrix.sent[0].UserID, matrix.names[matrix.sent[0].UserID])
	}
}

func TestWriteBridgeStatesWritesEveryRoomedConversation(t *testing.T) {
	bridge, store, matrix := newTestBridge(t)
	ctx := context.Background()
	if _, err := bridge.IngestMessages(ctx, "c1", "Carol", []PageMessage{text("m1", false, "Carol", "hi")}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.UpsertConversation("c2", "Dave"); err != nil {
		t.Fatal(err)
	}
	written, err := bridge.WriteBridgeStates(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if written != 1 || len(matrix.bridgeStates) != 1 || matrix.bridgeStates[0] != "!room1:test c1" {
		t.Fatalf("wrote %d: %v", written, matrix.bridgeStates)
	}
}

func TestAnImagePartThatIsNotAnImagePostsANoticeAndUploadsNothing(t *testing.T) {
	bridge, _, matrix := newTestBridge(t)
	message := text("m1", false, "Kat", "")
	message.Parts = []PagePart{
		{Kind: PartKindImage, MimeType: "text/html; charset=utf-8", DataBase64: base64.StdEncoding.EncodeToString([]byte("<html>sign in</html>"))},
		{Kind: PartKindText, Text: "lol"},
	}
	if _, err := bridge.IngestMessages(context.Background(), "c", "Kat", []PageMessage{message}); err != nil {
		t.Fatal(err)
	}
	if matrix.uploads != 0 {
		t.Fatalf("uploaded %d files", matrix.uploads)
	}
	if len(matrix.sent) != 2 || matrix.sent[0].Content["msgtype"] != "m.notice" || matrix.sent[1].Content["body"] != "lol" {
		t.Fatalf("sent %+v", matrix.sent)
	}
	if body, _ := matrix.sent[0].Content["body"].(string); !strings.Contains(body, "text/html") {
		t.Fatalf("notice %q does not say what came instead", body)
	}
}
