package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/model"
)

func proposedSummaryForTest(t *testing.T, s *Store, cardID string, sourceVersion time.Time, text string) *model.Suggestion {
	t.Helper()
	generating, err := s.CreateGeneratingSuggestion(NewSuggestion{CardID: cardID, BoardID: "board-1", Kind: model.SuggestionSummary,
		RequestedBy: "principal_000001", OrganizationID: "principal_000023", SourceItemUpdatedAt: sourceVersion})
	if err != nil {
		t.Fatal(err)
	}
	proposal, err := json.Marshal(model.SummaryProposal{Text: text})
	if err != nil {
		t.Fatal(err)
	}
	proposed, err := s.ProposeSuggestion(generating.ID, proposal)
	if err != nil {
		t.Fatal(err)
	}
	return proposed
}

// An acceptance is one transaction. One that fails after its note was written
// leaves no note, no event and a suggestion still proposed, which is also
// what a crash at that point leaves: there is no half-made acceptance to find
// and repair afterwards.
func TestAnAcceptanceThatFailsPartWayWritesNothing(t *testing.T) {
	s := newTestStore(t)
	version := time.Date(2026, 9, 18, 0, 0, 0, 1000, time.UTC)
	suggestion := proposedSummaryForTest(t, s, "card-1", version, "the summary")
	lockAt := func(at time.Time) func(*sql.Tx, string) (time.Time, map[string]any, error) {
		return func(*sql.Tx, string) (time.Time, map[string]any, error) {
			return at, map[string]any{"id": "card-1"}, nil
		}
	}
	assertUntouched := func(what string) {
		t.Helper()
		notes, err := s.ListCardNotes("card-1", "", "")
		if err != nil {
			t.Fatal(err)
		}
		events, err := s.ListCardEvents("card-1", "")
		if err != nil {
			t.Fatal(err)
		}
		stored, err := s.GetSuggestion(suggestion.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(notes) != 0 || len(events) != 0 || stored.State != model.SuggestionProposed || stored.DecidedBy != "" || len(stored.Effect) != 0 {
			t.Fatalf("%s left something behind: notes %+v, events %+v, suggestion %+v", what, notes, events, stored)
		}
	}

	// The note is written before its event, and the event refuses this clock
	// state: the note must go with it.
	_, _, _, err := s.AcceptSuggestion(SuggestionAcceptance{ID: suggestion.ID, DecidedBy: "principal_000001",
		ClockState: model.ClockState("no-such-state"), LockCardContent: lockAt(version)})
	if err == nil {
		t.Fatal("an acceptance with a clock state no event takes succeeded")
	}
	assertUntouched("an acceptance whose event was refused")

	contentDown := errors.New("the content store is down")
	_, _, _, err = s.AcceptSuggestion(SuggestionAcceptance{ID: suggestion.ID, DecidedBy: "principal_000001", ClockState: model.ClockRunning,
		LockCardContent: func(*sql.Tx, string) (time.Time, map[string]any, error) { return time.Time{}, nil, contentDown }})
	if !errors.Is(err, contentDown) {
		t.Fatalf("an acceptance whose content could not be locked: %v", err)
	}
	assertUntouched("an acceptance whose content could not be locked")

	var stale *SuggestionStale
	_, _, _, err = s.AcceptSuggestion(SuggestionAcceptance{ID: suggestion.ID, DecidedBy: "principal_000001", ClockState: model.ClockRunning,
		LockCardContent: lockAt(version.Add(time.Microsecond))})
	if !errors.As(err, &stale) || stale.Suggestion.ID != suggestion.ID {
		t.Fatalf("an acceptance against moved content: %v", err)
	}
	assertUntouched("a stale acceptance")

	// The same acceptance, with nothing in its way, is made whole.
	accepted, events, created, err := s.AcceptSuggestion(SuggestionAcceptance{ID: suggestion.ID, DecidedBy: "principal_000001",
		ClockState: model.ClockRunning, LockCardContent: lockAt(version)})
	if err != nil || !created || accepted.State != model.SuggestionAccepted || len(events) != 2 {
		t.Fatalf("the acceptance: %+v, %d events, created %v, %v", accepted, len(events), created, err)
	}
	notes, err := s.ListCardNotes("card-1", "", "")
	if err != nil || len(notes) != 1 || notes[0].Body != "the summary" {
		t.Fatalf("notes after the acceptance: %+v, %v", notes, err)
	}
}

// The database itself keeps a card to one open proposal and one suggestion
// being written per kind, whatever a caller of the store does.
func TestTheDatabaseKeepsOneOpenAndOneGeneratingSuggestionPerCardAndKind(t *testing.T) {
	s := newTestStore(t)
	version := time.Date(2026, 9, 18, 0, 0, 0, 0, time.UTC)
	first := proposedSummaryForTest(t, s, "card-1", version, "first")
	second := proposedSummaryForTest(t, s, "card-1", version, "second")
	if stored, err := s.GetSuggestion(first.ID); err != nil || stored.State != model.SuggestionSuperseded || stored.SupersededBy != second.ID {
		t.Fatalf("the first proposal after the second: %+v, %v", stored, err)
	}
	for _, state := range []model.SuggestionState{model.SuggestionProposed, model.SuggestionGenerating} {
		insert := func() error {
			_, err := s.db.Exec(`INSERT INTO suggestions (card_id, board_id, kind, state, source_item_updated_at, created_at, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, ?)`, "card-2", "board-1", string(model.SuggestionSummary), string(state), version, version, version)
			return err
		}
		if err := insert(); err != nil {
			t.Fatalf("the first %s row: %v", state, err)
		}
		if err := insert(); err == nil {
			t.Fatalf("a second %s row for one card and kind was stored", state)
		}
	}
	// Another card, and another kind, are not held back.
	proposedSummaryForTest(t, s, "card-3", version, "another card")

	for _, id := range []string{"suggestion_1", "suggestion_", "suggestion_0000001x", "card_000001", ""} {
		if _, err := s.GetSuggestion(id); !errors.Is(err, ErrNotFound) {
			t.Errorf("GetSuggestion(%q) = %v, want ErrNotFound", id, err)
		}
	}
}
