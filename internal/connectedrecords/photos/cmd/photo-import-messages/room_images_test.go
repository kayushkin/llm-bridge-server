package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/photos"
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/photos/internal/importbatch"
	"github.com/kayushkin/llm-bridge-server/internal/messaging/commandlineaccess"
)

func TestAPictureFromADeletedMessageIsImportedLikeAnyOther(t *testing.T) {
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	// llm-bridge-server serves multichat at /messaging, with no /api, and only
	// to a caller with its credential.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer t" {
			http.Error(w, "no credential", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/messaging/message-log":
			json.NewEncoder(w).Encode(map[string]any{"messages": []map[string]any{{
				"ref": "message_000042", "media_url": "mxc://chat.example/abc", "media_mimetype": "image/png",
				"sent_at": "2026-10-01T12:00:00Z", "redacted_at": "2026-10-01T12:05:00Z",
			}}})
		case "/messaging/media/chat.example/abc":
			w.Write(picture.Bytes())
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	in := importbatch.New()
	chat := multichat{base: commandlineaccess.MultichatURLUnderBridge(server.URL), token: "t", client: server.Client()}
	if err := addRoomImages(chat, in, "!room:chat.example", func(loggedMessage) string { return "folder" }); err != nil {
		t.Fatal(err)
	}
	if len(in.Photos) != 1 || in.Photos[0].SourcePath != "message_000042" {
		t.Fatalf("photos = %+v, report = %v", in.Photos, in.Report)
	}
}

func TestAMessageWhosePhotoIsStoredIsNotFetchedAgain(t *testing.T) {
	const stored = 1001 // one more than a page of sightings
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/photos/sightings":
			if r.URL.Query().Get("source_machine") != multichatMachine {
				t.Errorf("asked for sightings of %q", r.URL.Query().Get("source_machine"))
			}
			first, last := 1, 1000
			if r.URL.Query().Get("offset") == "1000" {
				first, last = 1001, stored
			}
			page := []photos.Sighting{}
			for number := first; number <= last; number++ {
				page = append(page, photos.Sighting{SourcePath: fmt.Sprintf("message_%06d", number)})
			}
			json.NewEncoder(w).Encode(page)
		case "/messaging/message-log":
			json.NewEncoder(w).Encode(map[string]any{"messages": []map[string]any{{
				"ref": fmt.Sprintf("message_%06d", stored), "media_url": "mxc://chat.example/abc", "media_mimetype": "image/png", "sent_at": "2026-10-01T12:00:00Z",
			}}})
		default:
			t.Errorf("fetched %s, whose photo is stored", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	imported, err := importedMessages(server.URL+"/photos", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	in := importbatch.New()
	chat := multichat{base: commandlineaccess.MultichatURLUnderBridge(server.URL), token: "t", client: server.Client(), imported: imported}
	if err := addRoomImages(chat, in, "!room:chat.example", func(loggedMessage) string { return "folder" }); err != nil {
		t.Fatal(err)
	}
	if len(in.Photos) != 0 || in.Report["photo-store already has it"] != 1 {
		t.Fatalf("photos = %+v, report = %v; want the stored one skipped", in.Photos, in.Report)
	}
}
