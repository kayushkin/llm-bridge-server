package server

import (
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/sessions"

	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// markDoneTestServer returns a server whose event writes succeed: a
// claude_code instance and the session log in this process.
// HandleMarkSessionDone goes through Manager.BroadcastEvent, which stores the
// injected event and returns the real error.
func markDoneTestServer(t *testing.T) (*Server, *store.Store, string) {
	t.Helper()
	return testServerWithInstance(t, msg.HarnessClaudeCode)
}

func seedMarkDoneSession(t *testing.T, st *store.Store, instanceID, id string) {
	t.Helper()
	if err := st.CreateSession(&store.Session{
		SessionID:  id,
		Harness:    "claude_code",
		InstanceID: instanceID,
		State:      string(msg.SessionIdle),
	}); err != nil {
		t.Fatalf("seed session: %v", err)
	}
}

func readSession(t *testing.T, st *store.Store, id string) *store.Session {
	t.Helper()
	sess, err := st.GetSession(id)
	if err != nil {
		t.Fatalf("get session %s: %v", id, err)
	}
	if sess == nil {
		t.Fatalf("session %s not found", id)
	}
	return sess
}

func postMarkDone(t *testing.T, srv *Server, id string, done bool) {
	t.Helper()
	resp := doJSON(t, srv, "POST", "/sessions/"+id+"/mark-done", sessions.MarkSessionDoneRequest{Done: done})
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("mark-done(done=%v) status = %d; want 204", done, resp.StatusCode)
	}
}

// TestMarkSessionDoneMovesBothHalvesInBothDirections is the property
// HandleMarkSessionDone's own doc comment claims: it moves the session
// state AND the folder, and "reversing both undoes a manual mark".
//
// Marking done worked. Reversing it moved only the folder: the state
// half was dropped because derivation.go's EventSessionState pass-through
// listed every lifecycle state the handler can send EXCEPT the one it
// sends when done=false. A reopened session stayed "completed" forever,
// so anything reading session.state saw a finished session the user had
// explicitly put back on the board.
func TestMarkSessionDoneMovesBothHalvesInBothDirections(t *testing.T) {
	srv, st, instID := markDoneTestServer(t)
	const id = "br_mark_done_round_trip"
	seedMarkDoneSession(t, st, instID, id)

	postMarkDone(t, srv, id, true)
	if got := readSession(t, st, id); got.State != string(msg.SessionCompleted) || got.FolderName != store.ArchiveFolder {
		t.Fatalf("after mark done: state=%q folder=%q; want %q / %q",
			got.State, got.FolderName, msg.SessionCompleted, store.ArchiveFolder)
	}

	postMarkDone(t, srv, id, false)
	got := readSession(t, st, id)
	if got.FolderName != "" {
		t.Errorf("after reopen: folder=%q; want empty", got.FolderName)
	}
	if got.State != string(msg.SessionIdle) {
		t.Errorf("after reopen: state=%q; want %q — the state half of the mark did not reverse",
			got.State, msg.SessionIdle)
	}
}

// TestMarkSessionDoneReopenIsNotOnlyAFolderMove states the failure the
// test above catches as its own case, so a future change that fixes the
// folder while regressing the state cannot pass by half.
func TestMarkSessionDoneReopenIsNotOnlyAFolderMove(t *testing.T) {
	srv, st, instID := markDoneTestServer(t)
	const id = "br_mark_done_reopen"
	seedMarkDoneSession(t, st, instID, id)

	postMarkDone(t, srv, id, true)
	postMarkDone(t, srv, id, false)

	if got := readSession(t, st, id).State; got == string(msg.SessionCompleted) {
		t.Fatalf("reopened session still reads %q — the folder moved and the state did not", got)
	}
}

func TestMarkDoneDismissesOnlyThisSessionsOpenSignals(t *testing.T) {
	srv, st, instance := markDoneTestServer(t)
	const id = "br_archive"
	seedMarkDoneSession(t, st, instance, id)
	seedMarkDoneSession(t, st, instance, "br_other")

	notification := newSignalRow(t, st, &msg.Signal{SessionID: id, Kind: msg.SignalKindNotification, Source: msg.SignalSourceTool})
	question := newSignalRow(t, st, &msg.Signal{SessionID: id, Kind: msg.SignalKindQuestion, Source: msg.SignalSourceDerived})
	parked := newSignalRow(t, st, &msg.Signal{SessionID: id, Kind: msg.SignalKindQuestion, Source: msg.SignalSourceTool, RequestID: "hreq_1"})
	decision := srv.parkedAsks.Park(id, parked.RequestID)
	answered := newSignalRow(t, st, &msg.Signal{SessionID: id, Kind: msg.SignalKindQuestion, State: msg.SignalStateAnswered, Answer: &msg.SignalAnswer{Text: "Yes"}})
	acknowledged := newSignalRow(t, st, &msg.Signal{SessionID: id, Kind: msg.SignalKindNotification, State: msg.SignalStateAcknowledged})
	other := newSignalRow(t, st, &msg.Signal{SessionID: "br_other", Kind: msg.SignalKindQuestion})

	var changed []string
	st.SetNotifier(&notifierRecorder{onSignals: func(sessionID string) { changed = append(changed, sessionID) }})
	postMarkDone(t, srv, id, true)
	if len(changed) != 1 || changed[0] != id {
		t.Errorf("signal updates = %v, want only %s", changed, id)
	}
	select {
	case got := <-decision:
		if got.Behavior != "deny" {
			t.Errorf("parked question received %q, want deny", got.Behavior)
		}
	default:
		t.Error("archiving left the tool waiting for an answer")
	}

	checkState := func(signal *msg.Signal, want msg.SignalState) {
		t.Helper()
		got, err := st.GetSignal(signal.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.State != want || !reflect.DeepEqual(got.Answer, signal.Answer) {
			t.Errorf("signal %s has state %q and answer %v, want %q and %v", signal.ID, got.State, got.Answer, want, signal.Answer)
		}
		if want == msg.SignalStateDismissed && got.ResolvedAt == nil {
			t.Errorf("missing dismissal time for %s", signal.ID)
		}
	}
	for _, signal := range []*msg.Signal{notification, question, parked} {
		checkState(signal, msg.SignalStateDismissed)
	}
	checkState(answered, msg.SignalStateAnswered)
	checkState(acknowledged, msg.SignalStateAcknowledged)
	checkState(other, msg.SignalStateOpen)

	later := newSignalRow(t, st, &msg.Signal{SessionID: id, Kind: msg.SignalKindNotification})
	postMarkDone(t, srv, id, false)
	checkState(later, msg.SignalStateOpen)
	checkState(question, msg.SignalStateDismissed)
}

func TestAutoArchiveLeavesSignalsOpen(t *testing.T) {
	_, st, instance := markDoneTestServer(t)
	const id = "br_old"
	seedMarkDoneSession(t, st, instance, id)
	question := newSignalRow(t, st, &msg.Signal{SessionID: id, Kind: msg.SignalKindQuestion})
	notification := newSignalRow(t, st, &msg.Signal{SessionID: id, Kind: msg.SignalKindNotification})
	if _, err := st.ArchiveOld(time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := readSession(t, st, id); got.FolderName != store.ArchiveFolder {
		t.Fatalf("auto-archive left session in %q", got.FolderName)
	}
	for _, signal := range []*msg.Signal{question, notification} {
		got, err := st.GetSignal(signal.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.State != msg.SignalStateOpen || got.ResolvedAt != nil {
			t.Errorf("auto-archive changed signal %s to %q at %v", got.ID, got.State, got.ResolvedAt)
		}
	}
}
