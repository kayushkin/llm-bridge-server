package server

import (
	"context"

	"github.com/kayushkin/llm-bridge-server/internal/sessions"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/items"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/items/model"
)

// personaNotes is the notes store as the session core reads a character's
// notes from it, nil until EnableNotes.
func (s *Server) personaNotes() sessions.PersonaNotes {
	notes := s.referenceReadable.notes.Load()
	if notes == nil {
		return nil
	}
	return personaNotesInStore{notes: notes}
}

type personaNotesInStore struct {
	notes *items.Store
}

func (reader personaNotesInStore) NotesWithTag(_ context.Context, tag string) ([]sessions.PersonaNote, error) {
	listed, err := reader.notes.ListItems(items.ListParams{Type: model.TypeNote, Tag: tag, Limit: 2})
	if err != nil {
		return nil, err
	}
	found := make([]sessions.PersonaNote, 0, len(listed))
	for _, note := range listed {
		found = append(found, sessions.PersonaNote{ID: note.ID, Body: note.Body})
	}
	return found, nil
}
