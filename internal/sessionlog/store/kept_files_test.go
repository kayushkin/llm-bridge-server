package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"sync"
	"testing"
)

// fakeFileKeeper keeps files in memory and counts the times each was kept.
type fakeFileKeeper struct {
	mu          sync.Mutex
	contents    map[string][]byte
	sessions    map[string][]string
	keepFailure error
	keepBlocks  chan struct{}
}

func newFakeFileKeeper() *fakeFileKeeper {
	return &fakeFileKeeper{contents: map[string][]byte{}, sessions: map[string][]string{}}
}

func (keeper *fakeFileKeeper) KeepFile(sessionID, sha256Hex, _ string, content []byte) error {
	if keeper.keepBlocks != nil {
		<-keeper.keepBlocks
	}
	keeper.mu.Lock()
	defer keeper.mu.Unlock()
	if keeper.keepFailure != nil {
		return keeper.keepFailure
	}
	keeper.contents[sha256Hex] = bytes.Clone(content)
	keeper.sessions[sha256Hex] = append(keeper.sessions[sha256Hex], sessionID)
	return nil
}

func (keeper *fakeFileKeeper) ReadKeptFile(sha256Hex string) ([]byte, error) {
	keeper.mu.Lock()
	defer keeper.mu.Unlock()
	content, kept := keeper.contents[sha256Hex]
	if !kept {
		return nil, fmt.Errorf("no file %s", sha256Hex)
	}
	return content, nil
}

// madeUpPNG is bytes that begin as a PNG does, of a length whose base64 needs
// padding when the length is not a multiple of three.
func madeUpPNG(seed int64, length int) []byte {
	content := make([]byte, length)
	rand.New(rand.NewSource(seed)).Read(content)
	copy(content, "\x89PNG\x0D\x0A\x1A\x0A")
	return content
}

func markerOf(content []byte) string {
	sum := sha256.Sum256(content)
	return keptFileMarker + hex.EncodeToString(sum[:])
}

// imageResultBody is a tool result holding an image as a harness sends one:
// in the result, and twice in the harness's own frame.
func imageResultBody(turnID string, image []byte) []byte {
	encoded := base64.StdEncoding.EncodeToString(image)
	return []byte(`{"type":"tool_result","turn_id":"` + turnID + `","tool_result":{"tool_id":"toolu_1","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + encoded + `"}}]},` +
		`"raw":{"message":{"content":[{"source":{"data": "` + encoded + `"}}]},"tool_use_result":{"file":{"base64":"` + encoded + `"}}}}`)
}

func storedText(t *testing.T, s *Store, eventID int64) string {
	t.Helper()
	var text string
	if err := s.reader.QueryRow(`SELECT data::text FROM events WHERE id = $1`, eventID).Scan(&text); err != nil {
		t.Fatal(err)
	}
	return text
}

func appendBody(t *testing.T, s *Store, sessionID, eventType string, body []byte) int64 {
	t.Helper()
	eventID, err := s.StoreEvent(context.Background(), sessionID, eventType, body)
	if err != nil {
		t.Fatal(err)
	}
	return eventID
}

// checkReadersAnswer reads one event through every method that answers bodies.
func checkReadersAnswer(t *testing.T, s *Store, sessionID string, eventID int64, body []byte) {
	t.Helper()
	check := func(reader string, got []byte, err error) {
		t.Helper()
		if err != nil {
			t.Errorf("%s: %v", reader, err)
		} else if !bytes.Equal(got, body) {
			t.Errorf("%s answers %d bytes that are not the %d sent", reader, len(got), len(body))
		}
	}
	byID, err := s.EventsByID(sessionID, []int64{eventID})
	check("EventsByID", byID[eventID], err)
	for reader, read := range map[string]func() ([]StoredEventBody, error){
		"EventRowsAfter":       func() ([]StoredEventBody, error) { return s.EventRowsAfter(sessionID, eventID-1) },
		"CurrentTurnEventRows": func() ([]StoredEventBody, error) { return s.CurrentTurnEventRows(sessionID) },
	} {
		rows, err := read()
		var got []byte
		for _, row := range rows {
			if row.ID == eventID {
				got = row.Data
			}
		}
		check(reader, got, err)
	}
	listed, err := s.ListEventsSinceID(sessionID, eventID-1, nil)
	if err != nil || len(listed) == 0 {
		t.Errorf("ListEventsSinceID: %d events, %v", len(listed), err)
	} else if want := injectEventID(body, eventID); !bytes.Equal(listed[0], want) {
		t.Errorf("ListEventsSinceID answers %d bytes, want %d", len(listed[0]), len(want))
	}
	turn, found, err := s.TurnOfEvent(sessionID, eventID)
	if err != nil || !found {
		t.Fatalf("TurnOfEvent: %v, %v", found, err)
	}
	for reader, read := range map[string]func() ([]EventRow, error){
		"TurnEvents":     func() ([]EventRow, error) { return s.TurnEvents(sessionID, turn) },
		"TurnEventsTail": func() ([]EventRow, error) { return s.TurnEventsTail(sessionID, turn, 100) },
	} {
		rows, err := read()
		var got []byte
		for _, row := range rows {
			if row.ID == eventID {
				got = row.Data
			}
		}
		check(reader, got, err)
	}
}

func TestAnImageInAnEventIsKeptOnceAsAFileAndReadBackAsSent(t *testing.T) {
	s := newTestStore(t)
	keeper := newFakeFileKeeper()
	s.SetFileKeeper(keeper)
	for remainder := range 3 {
		image := madeUpPNG(int64(remainder), 9000+remainder)
		body := imageResultBody("turn-1", image)
		eventID := appendBody(t, s, "session-a", "tool_result", body)

		text := storedText(t, s, eventID)
		if got := strings.Count(text, markerOf(image)); got != 3 {
			t.Errorf("the stored body holds the file's marker %d times, want 3", got)
		}
		if len(text) > 1000 {
			t.Errorf("the stored body is %d bytes long, so it still holds the image", len(text))
		}
		if sessions := keeper.sessions[strings.TrimPrefix(markerOf(image), keptFileMarker)]; len(sessions) != 1 || sessions[0] != "session-a" {
			t.Errorf("the image was kept for %v, want once for session-a", sessions)
		}
		checkReadersAnswer(t, s, "session-a", eventID, body)
	}
}

func TestWhichStringsAreTakenForFiles(t *testing.T) {
	image := madeUpPNG(1, 9000)
	encoded := base64.StdEncoding.EncodeToString(image)
	notAFile := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte("a signature. "), 900))
	inner, err := json.Marshal(map[string]string{"output": "data:image/png;base64," + encoded})
	if err != nil {
		t.Fatal(err)
	}
	nested, err := json.Marshal(map[string]string{"aggregatedOutput": string(inner)})
	if err != nil {
		t.Fatal(err)
	}
	for name, example := range map[string]struct {
		body  string
		files int
	}{
		"a whole string":                {`{"data":"` + encoded + `"}`, 1},
		"an element of a list":          {`{"images":["` + encoded + `", "` + encoded + `"]}`, 2},
		"a data URL":                    {`{"image_url":"data:image/png;base64,` + encoded + `"}`, 1},
		"JSON inside a string":          {string(nested), 1},
		"what a person wrote":           {`{"result":{"text":"` + encoded + `"}}`, 0},
		"a data URL a person wrote":     {`{"result":{"text" : "data:image/png;base64,` + encoded + `"}}`, 0},
		"a data URL among words":        {`{"note":"see data:image/png;base64,` + encoded + `"}`, 0},
		"an image followed by words":    {`{"note":"` + encoded + ` as you see"}`, 0},
		"base64 of something else":      {`{"signature":"` + notAFile + `"}`, 0},
		"a small image":                 {`{"data":"` + base64.StdEncoding.EncodeToString(image[:3000]) + `"}`, 0},
		"base64 cut short":              {`{"data":"` + encoded[:len(encoded)-1] + `"}`, 0},
		"padding that hides other bits": {`{"data":"` + base64.StdEncoding.EncodeToString(image[:8998])[:11998] + `9="}`, 0},
	} {
		t.Run(name, func(t *testing.T) {
			if !json.Valid([]byte(example.body)) {
				t.Fatal("the example is not JSON")
			}
			keeper := newFakeFileKeeper()
			without, err := takeFilesOut(keeper, "session-a", []byte(example.body))
			if err != nil {
				t.Fatal(err)
			}
			if got := bytes.Count(without.data, []byte(keptFileMarker)); got != example.files {
				t.Errorf("%d files were taken out, want %d", got, example.files)
			}
			if !json.Valid(without.data) {
				t.Error("the body without its files is not JSON")
			}
			restored, err := putFilesBack(keeper, without)
			if err != nil || string(restored) != example.body {
				t.Errorf("the body does not come back as it was (%v)", err)
			}
		})
	}
}

func TestAMarkerAnEventOnlyMentionsIsLeftAsItIs(t *testing.T) {
	s := newTestStore(t)
	keeper := newFakeFileKeeper()
	s.SetFileKeeper(keeper)
	image, other := madeUpPNG(1, 9000), madeUpPNG(2, 9000)
	appendBody(t, s, "session-a", "tool_result", imageResultBody("turn-1", image))
	appendBody(t, s, "session-a", "tool_result", imageResultBody("turn-1", other))

	mention := []byte(`{"turn_id":"turn-1","tool_result":{"content":"a row holding ` + markerOf(image) + `"}}`)
	checkReadersAnswer(t, s, "session-a", appendBody(t, s, "session-a", "tool_result", mention), mention)

	// Beside another image, and cut short at the body's end.
	encoded := base64.StdEncoding.EncodeToString(other)
	beside := []byte(`{"turn_id":"turn-1","note":"` + markerOf(image) + `","data":"` + encoded + `","end":"` + keptFileMarker + `12"}`)
	eventID := appendBody(t, s, "session-a", "tool_result", beside)
	if strings.Contains(storedText(t, s, eventID), encoded) {
		t.Error("the image beside a mention was not taken out")
	}
	checkReadersAnswer(t, s, "session-a", eventID, beside)

	// Beside the very image it names, putting the file back would change the
	// mention too, so the body stays whole.
	same := []byte(`{"turn_id":"turn-1","note":"` + markerOf(other) + `","data":"` + encoded + `"}`)
	eventID = appendBody(t, s, "session-a", "tool_result", same)
	if storedText(t, s, eventID) != string(same) {
		t.Error("a body that cannot be put back was stored without its file")
	}
	checkReadersAnswer(t, s, "session-a", eventID, same)
}

func TestAnEventWhoseFilesCannotBeKeptIsStoredWhole(t *testing.T) {
	for name, keeper := range map[string]*fakeFileKeeper{
		"file-store refuses":         {contents: map[string][]byte{}, sessions: map[string][]string{}, keepFailure: errors.New("the disk is full")},
		"file-store does not answer": {contents: map[string][]byte{}, sessions: map[string][]string{}, keepBlocks: make(chan struct{})},
		"no file-store":              nil,
	} {
		t.Run(name, func(t *testing.T) {
			s := newTestStore(t)
			if keeper != nil {
				s.SetFileKeeper(keeper)
				if keeper.keepBlocks != nil {
					defer close(keeper.keepBlocks)
				}
			}
			body := imageResultBody("turn-1", madeUpPNG(1, 9000))
			eventID := appendBody(t, s, "session-a", "tool_result", body)
			if storedText(t, s, eventID) != string(body) {
				t.Error("the event was not stored whole")
			}
			checkReadersAnswer(t, s, "session-a", eventID, body)
		})
	}
}

func TestAKeptFileThatCannotBeReadFailsTheRead(t *testing.T) {
	s := newTestStore(t)
	keeper := newFakeFileKeeper()
	s.SetFileKeeper(keeper)
	eventID := appendBody(t, s, "session-a", "tool_result", imageResultBody("turn-1", madeUpPNG(1, 9000)))
	clear(keeper.contents)
	if _, err := s.EventsByID("session-a", []int64{eventID}); err == nil || !strings.Contains(err.Error(), fmt.Sprintf("event %d", eventID)) {
		t.Errorf("reading an event whose file is gone answers %v, want an error naming the event", err)
	}
	s.fileKeeper.Store(nil)
	if _, err := s.EventsByID("session-a", []int64{eventID}); !errors.Is(err, errNoFileKeeper) {
		t.Errorf("reading it with no file-store answers %v", err)
	}
}

func TestAWriteSentAgainAnswersTheFirstBodyWithItsFiles(t *testing.T) {
	s := newTestStore(t)
	s.SetFileKeeper(newFakeFileKeeper())
	body := imageResultBody("turn-1", madeUpPNG(1, 9000))
	event := EventToAppend{SessionID: "session-a", Type: "tool_result", IdempotencyKey: "runner_entry:1:1", Data: body}
	first, err := s.AppendEvent(context.Background(), event)
	if err != nil || first.AlreadyStored || !bytes.Equal(first.Data, body) {
		t.Fatalf("first write: %v, already stored %v, body as sent %v", err, first.AlreadyStored, bytes.Equal(first.Data, body))
	}
	event.Data = []byte(`{"another":"body"}`)
	again, err := s.AppendEvent(context.Background(), event)
	if err != nil || !again.AlreadyStored || again.ID != first.ID || !bytes.Equal(again.Data, body) {
		t.Errorf("second write: %v, already stored %v, id %d (first %d), first body %v", err, again.AlreadyStored, again.ID, first.ID, bytes.Equal(again.Data, body))
	}
}

func TestThePassTakesTheFilesOutOfStoredEvents(t *testing.T) {
	s := newTestStore(t)
	on := func() bool { return true }
	pass := func(enabled func() bool) {
		t.Helper()
		if err := s.KeepFilesOfStoredEvents(context.Background(), enabled); err != nil {
			t.Fatal(err)
		}
	}
	bodies := map[int64][]byte{}
	var withImages []int64
	for index := range 4 {
		body := imageResultBody("turn-1", madeUpPNG(int64(index), 9000+index))
		eventID := appendBody(t, s, "session-a", "tool_result", body)
		bodies[eventID] = body
		withImages = append(withImages, eventID)
	}
	words := []byte(`{"turn_id":"turn-1","tool_result":{"content":"` + strings.Repeat("plain words and numbers 0123 ", 2000) + `"}}`)
	bodies[appendBody(t, s, "session-a", "tool_result", words)] = words

	if err := s.KeepFilesOfStoredEvents(context.Background(), on); !errors.Is(err, errNoFileKeeper) {
		t.Fatalf("a pass with no file-store answers %v", err)
	}
	keeper := newFakeFileKeeper()
	s.SetFileKeeper(keeper)

	// Switched off after its second event, then on again.
	asked := 0
	pass(func() bool {
		asked++
		return asked != 4
	})
	for _, eventID := range withImages {
		if text := storedText(t, s, eventID); len(text) > 1000 {
			t.Errorf("event %d still holds its image (%d bytes)", eventID, len(text))
		}
	}
	for eventID, body := range bodies {
		checkReadersAnswer(t, s, "session-a", eventID, body)
	}
	var checkedThrough, changed, before, after int64
	if err := s.reader.QueryRow(`SELECT checked_through_event_id, events_changed, body_bytes_before, body_bytes_after FROM kept_files_pass`).
		Scan(&checkedThrough, &changed, &before, &after); err != nil {
		t.Fatal(err)
	}
	if changed != 4 || after >= before/10 {
		t.Errorf("the pass records %d events changed, %d bytes to %d", changed, before, after)
	}

	// An event stored whole since is taken up by the next pass.
	keeper.keepFailure = errors.New("the disk is full")
	late := imageResultBody("turn-1", madeUpPNG(50, 9000))
	lateID := appendBody(t, s, "session-a", "tool_result", late)
	if lateID <= checkedThrough {
		t.Fatalf("event %d is below the pass's mark %d", lateID, checkedThrough)
	}
	if err := s.KeepFilesOfStoredEvents(context.Background(), on); err == nil {
		t.Error("a pass file-store refuses ends as if it had finished")
	}
	keeper.keepFailure = nil
	pass(on)
	if text := storedText(t, s, lateID); len(text) > 1000 {
		t.Error("the event stored whole was not taken up by the next pass")
	}
	checkReadersAnswer(t, s, "session-a", lateID, late)
}

func TestThePassLeavesAnEventWhoseFileDoesNotReadBack(t *testing.T) {
	s := newTestStore(t)
	body := imageResultBody("turn-1", madeUpPNG(1, 9000))
	eventID := appendBody(t, s, "session-a", "tool_result", body)
	s.SetFileKeeper(corruptingKeeper{newFakeFileKeeper()})
	if err := s.KeepFilesOfStoredEvents(context.Background(), func() bool { return true }); err != nil {
		t.Fatal(err)
	}
	if storedText(t, s, eventID) != string(body) {
		t.Error("the pass replaced a body whose file did not read back the same")
	}
}

// corruptingKeeper answers every file with its last byte changed.
type corruptingKeeper struct{ *fakeFileKeeper }

func (keeper corruptingKeeper) ReadKeptFile(sha256Hex string) ([]byte, error) {
	content, err := keeper.fakeFileKeeper.ReadKeptFile(sha256Hex)
	if err != nil {
		return nil, err
	}
	content = bytes.Clone(content)
	content[len(content)-1]++
	return content, nil
}

func TestThePassNeverWritesOverARowThatChangedWhileItWorked(t *testing.T) {
	s := newTestStore(t)
	eventID := appendBody(t, s, "session-a", "tool_result", imageResultBody("turn-1", madeUpPNG(1, 9000)))
	changed := `{"turn_id":"turn-1","changed":true}`
	s.SetFileKeeper(changingKeeper{newFakeFileKeeper(), func() {
		if _, err := s.writer.Exec(`UPDATE events SET data = $1 WHERE id = $2`, changed, eventID); err != nil {
			t.Error(err)
		}
	}})
	if err := s.KeepFilesOfStoredEvents(context.Background(), func() bool { return true }); err == nil {
		t.Error("the pass says nothing of a row that changed under it")
	}
	if text := storedText(t, s, eventID); text != changed {
		t.Errorf("the pass wrote over a change made while it worked: %.80s", text)
	}
}

// changingKeeper does something each time a file is kept.
type changingKeeper struct {
	*fakeFileKeeper
	whenKept func()
}

func (keeper changingKeeper) KeepFile(sessionID, sha256Hex, contentType string, content []byte) error {
	keeper.whenKept()
	return keeper.fakeFileKeeper.KeepFile(sessionID, sha256Hex, contentType, content)
}
