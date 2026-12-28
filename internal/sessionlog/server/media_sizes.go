package server

import (
	"fmt"

	"github.com/kayushkin/llm-bridge-server/internal/store"
)

// MediaSizesReader answers the size of each named session file whose size is
// known, leaving out the rest.
type MediaSizesReader func(fileIDs []string) (map[string]store.MediaSize, error)

// SetMediaSizes names where the size of a shared picture or video is read. An event
// written before the server kept it holds none, and events are never changed,
// so a page adds it as it is read. main calls it once, before anything is
// served; without it such a file goes out without its size.
func (s *Server) SetMediaSizes(read MediaSizesReader) { s.mediaSizes = read }

// addMediaSizes gives every shared picture and video among entries that says no size
// the one the server has since read from the file.
func (s *Server) addMediaSizes(entries map[string]Entry) error {
	if s.mediaSizes == nil {
		return nil
	}
	var fileIDs []string
	for _, entry := range entries {
		if file := entry.SessionFile; file != nil && file.WidthPixels == 0 && store.IsPictureOrVideo(file.MediaType) {
			fileIDs = append(fileIDs, file.FileID)
		}
	}
	if len(fileIDs) == 0 {
		return nil
	}
	sizes, err := s.mediaSizes(fileIDs)
	if err != nil {
		return fmt.Errorf("sizes of the shared pictures and videos: %w", err)
	}
	for id, entry := range entries {
		if entry.SessionFile == nil {
			continue
		}
		if size, known := sizes[entry.SessionFile.FileID]; known {
			file := *entry.SessionFile
			file.WidthPixels, file.HeightPixels = size.WidthPixels, size.HeightPixels
			entry.SessionFile = &file
			entries[id] = entry
		}
	}
	return nil
}
