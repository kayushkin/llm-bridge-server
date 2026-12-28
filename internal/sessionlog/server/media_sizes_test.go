package server

import (
	"errors"
	"reflect"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

func TestAPageGivesOldPicturesAndVideosTheirSize(t *testing.T) {
	file := func(id, mediaType string, width, height int) *msg.SessionFile {
		return &msg.SessionFile{FileID: id, MediaType: mediaType, WidthPixels: width, HeightPixels: height}
	}
	entries := func() map[string]Entry {
		return map[string]Entry{
			"old":     {SessionFile: file("file_1", "image/png", 0, 0)},
			"new":     {SessionFile: file("file_2", "image/png", 800, 600)},
			"unknown": {SessionFile: file("file_3", "image/svg+xml", 0, 0)},
			"video":   {SessionFile: file("file_4", "video/mp4", 0, 0)},
			"text":    {},
		}
	}
	var asked []string
	s := &Server{}
	s.SetMediaSizes(func(fileIDs []string) (map[string]store.MediaSize, error) {
		asked = append(asked, fileIDs...)
		return map[string]store.MediaSize{"file_1": {WidthPixels: 1600, HeightPixels: 900}, "file_4": {WidthPixels: 1400, HeightPixels: 860}}, nil
	})
	page := entries()
	if err := s.addMediaSizes(page); err != nil {
		t.Fatal(err)
	}
	want := entries()
	want["old"].SessionFile.WidthPixels, want["old"].SessionFile.HeightPixels = 1600, 900
	want["video"].SessionFile.WidthPixels, want["video"].SessionFile.HeightPixels = 1400, 860
	if !reflect.DeepEqual(page, want) {
		t.Errorf("page = %+v, want only the old picture and the video changed", page)
	}
	if len(asked) != 3 {
		t.Errorf("asked for %v, want the three files without a size", asked)
	}

	// A page with every size already asks nothing, and a failed read is said.
	asked = nil
	if err := s.addMediaSizes(map[string]Entry{"new": entries()["new"], "text": {}}); err != nil || len(asked) != 0 {
		t.Errorf("a page that needs nothing: %v, asked %v", err, asked)
	}
	s.SetMediaSizes(func([]string) (map[string]store.MediaSize, error) { return nil, errors.New("no database") })
	if err := s.addMediaSizes(entries()); err == nil {
		t.Error("a failed read of the sizes was not reported")
	}
}
