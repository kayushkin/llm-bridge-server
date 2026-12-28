package server

import (
	"fmt"
	"strings"

	"github.com/kayushkin/llm-bridge-server/internal/store"
)

// PictureSizesReader answers the size of each named session file whose size is
// known, leaving out the rest.
type PictureSizesReader func(fileIDs []string) (map[string]store.PictureSize, error)

// SetPictureSizes names where the size of a shared picture is read. An event
// written before the server kept it holds none, and events are never changed,
// so a page adds it as it is read. main calls it once, before anything is
// served; without it such a picture goes out without its size.
func (s *Server) SetPictureSizes(read PictureSizesReader) { s.pictureSizes = read }

// addPictureSizes gives every shared picture among entries that says no size
// the one the server has since read from the file.
func (s *Server) addPictureSizes(entries map[string]Entry) error {
	if s.pictureSizes == nil {
		return nil
	}
	var fileIDs []string
	for _, entry := range entries {
		if file := entry.SessionFile; file != nil && file.WidthPixels == 0 && strings.HasPrefix(file.MediaType, "image/") {
			fileIDs = append(fileIDs, file.FileID)
		}
	}
	if len(fileIDs) == 0 {
		return nil
	}
	sizes, err := s.pictureSizes(fileIDs)
	if err != nil {
		return fmt.Errorf("sizes of the shared pictures: %w", err)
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
