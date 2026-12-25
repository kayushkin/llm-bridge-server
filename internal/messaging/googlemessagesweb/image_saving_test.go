package googlemessagesweb

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func picture(id string) PageMessage {
	return PageMessage{MessageID: id, SenderLabel: "Priya", TimestampMilliseconds: 1792000000000, Parts: []PagePart{
		{Kind: PartKindText, Text: "look"},
		{Kind: PartKindImage, MimeType: "image/png", DataBase64: base64.StdEncoding.EncodeToString([]byte("png"))},
	}}
}

// roomThatAsks makes a conversation whose images wait for approval.
func roomThatAsks(t *testing.T, bridge *Bridge, store *Store) string {
	t.Helper()
	if _, err := bridge.IngestMessages(context.Background(), "c", "Priya", []PageMessage{text("m0", false, "Priya", "hi")}); err != nil {
		t.Fatal(err)
	}
	conversation, _, err := store.Conversation("c")
	if err != nil {
		t.Fatal(err)
	}
	if err := bridge.ChooseImageSaving(conversation.RoomID, ImageSavingAsk); err != nil {
		t.Fatal(err)
	}
	return conversation.RoomID
}

func onlyWithheldImage(t *testing.T, bridge *Bridge, roomID string) WithheldImage {
	t.Helper()
	saving, err := bridge.ImageSavingOfRoom(roomID)
	if err != nil {
		t.Fatal(err)
	}
	if len(saving.WithheldImages) != 1 {
		t.Fatalf("withheld images %+v, want one", saving.WithheldImages)
	}
	return saving.WithheldImages[0]
}

func TestAConversationThatAsksUploadsNoImageEvenWhenTheExtensionSendsItsBytes(t *testing.T) {
	bridge, store, matrix := newTestBridge(t)
	roomID := roomThatAsks(t, bridge, store)
	marked := picture("m2")
	marked.Parts[1] = PagePart{Kind: PartKindWithheldImage}
	if _, err := bridge.IngestMessages(context.Background(), "c", "Priya", []PageMessage{picture("m1"), marked}); err != nil {
		t.Fatal(err)
	}
	if matrix.uploads != 0 {
		t.Fatalf("uploaded %d images nobody approved", matrix.uploads)
	}
	saving, err := bridge.ImageSavingOfRoom(roomID)
	if err != nil {
		t.Fatal(err)
	}
	if saving.SavesImages || saving.Choice != ImageSavingAsk || len(saving.WithheldImages) != 2 {
		t.Fatalf("image saving %+v", saving)
	}
	image := saving.WithheldImages[0]
	if image.State != WithheldImageStateWithheld || image.MessageID != "m1" || image.PartIndex != 1 || image.PlaceholderEventID != "$event3" {
		t.Fatalf("withheld image %+v", image)
	}
	notice := matrix.sent[2]
	if notice.Content["msgtype"] != "m.notice" || notice.Content["body"] != WithheldImageNotice || notice.Timestamp != 1792000000000 {
		t.Fatalf("placeholder %+v", notice)
	}
}

func TestTheDefaultDecidesForAConversationNobodyChoseFor(t *testing.T) {
	bridge, store, matrix := newTestBridge(t)
	ctx := context.Background()
	if err := bridge.ChooseSaveImagesByDefault(false); err != nil {
		t.Fatal(err)
	}
	if _, err := bridge.IngestMessages(ctx, "c", "Priya", []PageMessage{picture("m1")}); err != nil {
		t.Fatal(err)
	}
	if matrix.uploads != 0 {
		t.Fatal("an image was saved with the default off")
	}
	conversation, _, _ := store.Conversation("c")
	if err := bridge.ChooseImageSaving(conversation.RoomID, ImageSavingSave); err != nil {
		t.Fatal(err)
	}
	if _, err := bridge.IngestMessages(ctx, "c", "Priya", []PageMessage{picture("m2")}); err != nil {
		t.Fatal(err)
	}
	if matrix.uploads != 1 {
		t.Fatalf("uploads %d, want the one that arrived after the room was set to save", matrix.uploads)
	}
}

func TestAnApprovedImageReplacesItsNoticeAndNoOtherImageIsSaved(t *testing.T) {
	bridge, store, matrix := newTestBridge(t)
	ctx := context.Background()
	roomID := roomThatAsks(t, bridge, store)
	if _, err := bridge.IngestMessages(ctx, "c", "Priya", []PageMessage{picture("m1")}); err != nil {
		t.Fatal(err)
	}
	image := onlyWithheldImage(t, bridge, roomID)
	if err := bridge.SaveApprovedImage(ctx, image.WithheldImageID, "image/png", []byte("png")); !errors.Is(err, ErrImageNotApproved) || matrix.uploads != 0 {
		t.Fatalf("saving an image nobody approved: %v, uploads %d", err, matrix.uploads)
	}
	for range 2 { // pressing twice is one approval
		approved, err := bridge.ApproveWithheldImage(image.WithheldImageID)
		if err != nil || approved.State != WithheldImageStateApproved {
			t.Fatalf("approve: %+v, %v", approved, err)
		}
	}
	toRead, err := store.ApprovedImages()
	if err != nil || len(toRead) != 1 || toRead[0].WithheldImageID != image.WithheldImageID {
		t.Fatalf("images to read %+v, %v", toRead, err)
	}
	if err := bridge.SaveApprovedImage(ctx, image.WithheldImageID, "image/png", []byte("png")); err != nil {
		t.Fatal(err)
	}
	edit := matrix.sent[len(matrix.sent)-1]
	relation, _ := edit.Content["m.relates_to"].(map[string]any)
	shown, _ := edit.Content["m.new_content"].(map[string]any)
	if matrix.uploads != 1 || relation["event_id"] != image.PlaceholderEventID || relation["rel_type"] != "m.replace" || shown["msgtype"] != "m.image" || edit.UserID != image.SenderUserID {
		t.Fatalf("uploads %d, edit %+v", matrix.uploads, edit)
	}
	saving, err := bridge.ImageSavingOfRoom(roomID)
	if err != nil || len(saving.WithheldImages) != 0 {
		t.Fatalf("still withheld %+v, %v", saving.WithheldImages, err)
	}
	// The next one waits for its own approval.
	if _, err := bridge.IngestMessages(ctx, "c", "Priya", []PageMessage{picture("m2")}); err != nil {
		t.Fatal(err)
	}
	if matrix.uploads != 1 {
		t.Fatal("approving one image let the next one through")
	}
}

func TestAnImageThatCouldNotBeSavedSaysWhyAndMayBeApprovedAgain(t *testing.T) {
	bridge, store, matrix := newTestBridge(t)
	ctx := context.Background()
	roomID := roomThatAsks(t, bridge, store)
	if _, err := bridge.IngestMessages(ctx, "c", "Priya", []PageMessage{picture("m1")}); err != nil {
		t.Fatal(err)
	}
	id := onlyWithheldImage(t, bridge, roomID).WithheldImageID
	fail := map[string]func() error{
		"the page no longer shows the message": func() error { return bridge.FailApprovedImage(id, "the page no longer shows the message") },
		`the page answered "text/html"`:        func() error { return bridge.SaveApprovedImage(ctx, id, "text/html", []byte("<html>")) },
		"synapse is down": func() error {
			matrix.failSend = true
			defer func() { matrix.failSend = false }()
			if err := bridge.SaveApprovedImage(ctx, id, "image/png", []byte("png")); err == nil {
				return errors.New("no error came back")
			}
			return nil
		},
	}
	for reason, attempt := range fail {
		if _, err := bridge.ApproveWithheldImage(id); err != nil {
			t.Fatal(err)
		}
		if err := attempt(); err != nil {
			t.Fatalf("%s: %v", reason, err)
		}
		image := onlyWithheldImage(t, bridge, roomID)
		if image.State != WithheldImageStateFailed || !strings.Contains(image.Error, reason) {
			t.Fatalf("after %q: %+v", reason, image)
		}
	}
}

func TestTheExtensionIsToldToLeaveImagesOnThePageAndThatMessagesWereMissed(t *testing.T) {
	bridge, store, _ := newTestBridge(t)
	fresh, err := bridge.WhatIsUnknownIn("never seen", []string{"m9"})
	if err != nil || !fresh.SaveImages || fresh.ConversationHasMessages || len(fresh.Unknown) != 1 {
		t.Fatalf("a new conversation: %+v, %v", fresh, err)
	}
	roomThatAsks(t, bridge, store)
	missed, err := bridge.WhatIsUnknownIn("c", []string{"m8", "m9"})
	if err != nil || missed.SaveImages || !missed.ConversationHasMessages || len(missed.Unknown) != 2 {
		t.Fatalf("a conversation with a gap: %+v, %v", missed, err)
	}
}

// TestTheRoutesFromApprovalToSavedImage walks the way a page and the extension
// do it, over HTTP, with a room id escaped as a browser escapes it.
func TestTheRoutesFromApprovalToSavedImage(t *testing.T) {
	bridge, store, matrix := newTestBridge(t)
	activity := newExtensionActivity()
	mux := http.NewServeMux()
	(&ExtensionAPI{Bridge: bridge, Store: store, Token: "secret", activity: activity}).Register(mux)
	(&OperatorAPI{Bridge: bridge, activity: activity}).Register(mux)
	call := func(want int, method, path, body string, into any) {
		t.Helper()
		request := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		request.Header.Set("Authorization", "Bearer secret")
		recorder := httptest.NewRecorder()
		mux.ServeHTTP(recorder, request)
		if recorder.Code != want {
			t.Fatalf("%s %s: %d %s, want %d", method, path, recorder.Code, recorder.Body, want)
		}
		if into != nil {
			if err := json.Unmarshal(recorder.Body.Bytes(), into); err != nil {
				t.Fatal(err)
			}
		}
	}
	roomID := roomThatAsks(t, bridge, store)
	room := "/conversations/" + url.PathEscape(roomID) + "/image-saving"
	call(http.StatusBadRequest, "PUT", room, `{"choice":"sometimes"}`, nil)
	call(http.StatusNotFound, "PUT", "/conversations/%21other%3Atest/image-saving", `{"choice":"ask"}`, nil)
	call(http.StatusBadRequest, "PUT", "/google-messages/image-saving-settings", `{}`, nil)
	call(http.StatusOK, "PUT", "/google-messages/image-saving-settings", `{"save_images_by_default":false}`, nil)

	sent, _ := json.Marshal(map[string]any{"conversation_id": "c", "conversation_name": "Priya", "messages": []PageMessage{picture("m1")}})
	call(http.StatusOK, "POST", "/extension/messages", string(sent), nil)
	var saving RoomImageSaving
	call(http.StatusOK, "GET", room, "", &saving)
	if len(saving.WithheldImages) != 1 || saving.SaveImagesByDefault || saving.SavesImages {
		t.Fatalf("image saving %+v", saving)
	}
	id := saving.WithheldImages[0].WithheldImageID
	result := fmt.Sprintf("/extension/withheld-images/%d/result", id)
	read := `{"outcome":"read","mime_type":"image/png","data_base64":"cG5n"}`
	call(http.StatusConflict, "POST", result, read, nil)
	call(http.StatusNotFound, "POST", "/google-messages/withheld-images/999/approve", "", nil)
	call(http.StatusOK, "POST", fmt.Sprintf("/google-messages/withheld-images/%d/approve", id), "", nil)

	var work extensionWork
	call(http.StatusOK, "PUT", "/extension/pause", `{"seconds":60}`, nil)
	call(http.StatusOK, "GET", "/extension/work", "", &work)
	if len(work.ImagesToSave) != 0 {
		t.Fatal("a paused extension was handed an image to read")
	}
	call(http.StatusOK, "PUT", "/extension/pause", `{"seconds":0}`, nil)
	call(http.StatusOK, "GET", "/extension/work", "", &work)
	if len(work.ImagesToSave) != 1 || work.ImagesToSave[0].MessageID != "m1" || work.ImagesToSave[0].PartIndex != 1 {
		t.Fatalf("work %+v", work)
	}
	call(http.StatusOK, "POST", result, read, nil)
	if matrix.uploads != 1 {
		t.Fatalf("uploads %d", matrix.uploads)
	}
}

func TestTextsCountAsStoppedOnlyAfterALongSilenceAndTheReasonIsTheExtensionsOwn(t *testing.T) {
	activity := newExtensionActivity()
	start := activity.startedAt
	if problem := activity.problem(start.Add(ExtensionSilenceAllowed)); problem != "" {
		t.Fatalf("a server just started already complains: %s", problem)
	}
	if problem := activity.problem(start.Add(ExtensionSilenceAllowed + time.Second)); !strings.Contains(problem, "said nothing") {
		t.Fatalf("problem %q", problem)
	}
	activity.askedForWork(start.Add(time.Hour))
	if problem := activity.problem(start.Add(time.Hour + time.Minute)); problem != "" {
		t.Fatalf("complains while the extension works: %s", problem)
	}
	if !activity.reportedTab("open: /web/welcome", start.Add(2*time.Hour)) || activity.reportedTab("open: /web/welcome", start.Add(2*time.Hour)) {
		t.Fatal("only a changed report is news")
	}
	if problem := activity.problem(start.Add(2 * time.Hour)); !strings.Contains(problem, "/web/welcome") {
		t.Fatalf("problem %q does not repeat what the extension said", problem)
	}
}
