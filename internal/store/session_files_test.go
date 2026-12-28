package store

import (
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

func TestASessionFileKeepsItsOrigin(t *testing.T) {
	s := testStore(t)
	generation := &msg.SessionFileGeneration{Prompt: "a hood", ReferenceImagePaths: []string{"/work/renders/sketch.png"}, InstanceID: "inst-images"}
	created := time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)
	for _, file := range []SessionFile{
		{FileID: "file_000001", SessionID: "br_1", Filename: "hood.png", MediaType: "image/png", SizeBytes: 4, SharedBy: msg.SessionFileSharedByAgent,
			Path: "/work/session-files/br_1/file_000001/hood.png", SourcePath: "/work/renders/hood.png", Generation: generation, CreatedAt: created},
		{FileID: "file_000002", SessionID: "br_1", Filename: "notes.txt", MediaType: "text/plain", SizeBytes: 2, SharedBy: msg.SessionFileSharedByUser,
			Path: "/work/session-files/br_1/file_000002/notes.txt", CreatedAt: created.Add(time.Minute)},
	} {
		if err := s.InsertSessionFile(file); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.GetSessionFile("br_1", "file_000001")
	if err != nil || got.SourcePath != "/work/renders/hood.png" || got.Generation == nil || got.Generation.Prompt != "a hood" ||
		got.Generation.InstanceID != "inst-images" || len(got.Generation.ReferenceImagePaths) != 1 {
		t.Errorf("get = %+v (generation %+v), %v", got, got.Generation, err)
	}
	listed, err := s.ListSessionFiles("br_1")
	if err != nil || len(listed) != 2 || listed[0].Generation == nil || listed[1].SourcePath != "" || listed[1].Generation != nil {
		t.Errorf("list = %+v, %v", listed, err)
	}

	// A stored generation that does not parse is the caller's error, not an
	// empty origin.
	if _, err := s.db.Exec(`UPDATE session_files SET generation = '{not json' WHERE file_id = 'file_000001'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ListSessionFiles("br_1"); err == nil || !strings.Contains(err.Error(), "generation") {
		t.Errorf("list with a broken generation: %v, want an error naming it", err)
	}
	if _, err := s.GetSessionFile("br_1", "file_000001"); err == nil {
		t.Error("get with a broken generation answered no error")
	}
}

func TestPicturesAndVideosAreMeasuredOnceAndAnsweredBySize(t *testing.T) {
	s := testStore(t)
	created := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
	picture := func(id string, width, height int) SessionFile {
		return SessionFile{FileID: id, SessionID: "br_1", Filename: id + ".png", MediaType: "image/png", SizeBytes: 4, SharedBy: msg.SessionFileSharedByAgent,
			Path: "/work/" + id, WidthPixels: width, HeightPixels: height, CreatedAt: created}
	}
	notes := SessionFile{FileID: "file_000009", SessionID: "br_1", Filename: "notes.txt", MediaType: "text/plain", SharedBy: msg.SessionFileSharedByUser, Path: "/work/notes", CreatedAt: created}
	recording := picture("file_000004", 0, 0)
	recording.Filename, recording.MediaType, recording.CreatedAt = "run.webm", "video/webm", created.Add(-time.Hour)
	for _, file := range []SessionFile{picture("file_000001", 1600, 900), picture("file_000002", 0, 0), picture("file_000003", 0, 0), recording, notes} {
		if err := s.InsertSessionFile(file); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := s.GetSessionFile("br_1", "file_000001"); err != nil || got.WidthPixels != 1600 || got.HeightPixels != 900 {
		t.Errorf("a file shared with its size = %+v, %v", got, err)
	}

	// Three rows as the server wrote them before it kept a size.
	if _, err := s.db.Exec(`UPDATE session_files SET width_pixels = NULL, height_pixels = NULL WHERE file_id IN ('file_000003', 'file_000004', 'file_000009')`); err != nil {
		t.Fatal(err)
	}
	waiting, err := s.SessionMediaNotMeasured()
	if err != nil || len(waiting) != 2 || waiting[0].FileID != "file_000003" || waiting[1].FileID != "file_000004" {
		t.Fatalf("not measured = %+v, %v, want the old picture and the old video", waiting, err)
	}
	if err := s.SetSessionFileMediaSize("file_000003", MediaSize{WidthPixels: 40, HeightPixels: 30}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSessionFileMediaSize("file_000004", MediaSize{WidthPixels: 1280, HeightPixels: 720}); err != nil {
		t.Fatal(err)
	}
	if waiting, err := s.SessionMediaNotMeasured(); err != nil || len(waiting) != 0 {
		t.Errorf("still not measured = %+v, %v", waiting, err)
	}
	sizes, err := s.MediaSizesOfSessionFiles([]string{"file_000001", "file_000002", "file_000003", "file_000004", "file_000009", "file_none"})
	if err != nil || len(sizes) != 3 || sizes["file_000001"] != (MediaSize{1600, 900}) || sizes["file_000003"] != (MediaSize{40, 30}) || sizes["file_000004"] != (MediaSize{1280, 720}) {
		t.Errorf("sizes = %+v, %v, want the three that are known", sizes, err)
	}
}
