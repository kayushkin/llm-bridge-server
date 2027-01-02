package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"

	"github.com/kayushkin/llm-bridge-server/internal/sessionlog/store"
)

// defaultPageTurns is how many prompts a page holds when the caller names no limit.
const defaultPageTurns = 30

// pageBounds says how much of a session one reading page holds.
type pageBounds struct {
	// turns is the most prompts the page holds, each with the turns that followed it.
	turns int
	// before, when positive, asks for the turns older than the one holding this event.
	before int64
	// maximumEntries, when positive, ends the page at the prompt that would carry it
	// past this many entries. The newest prompt always comes whole, however long.
	//
	// Prompts alone do not bound a page: on 2026-12-28 thirty prompts of a session
	// that works by itself were 8,359 entries and 7.3 MB, and dash's start-up bundle
	// of twenty sessions was 67 MB, ten seconds of server time.
	maximumEntries int
}

// parseMaximumEntries reads the `entries` parameter. Absent means no bound.
func parseMaximumEntries(query url.Values) (int, error) {
	raw := query.Get("entries")
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("entries must be a positive integer, got %q", raw)
	}
	return n, nil
}

// chosenPage is the turns one reading page holds, oldest first, each built.
type chosenPage struct {
	sessionID string
	turns     []store.StoredTurn
	// entries is how many entries the turns hold together.
	entries int
	// more says a turn older than these holds an entry. A turn without one draws
	// nothing, so it is nothing to load: many sessions open with a status event of
	// their own before the first prompt.
	more bool
	// precedingEntryEventID is the event of the newest entry older than the page,
	// or 0 when there is none.
	precedingEntryEventID int64
}

// storedTail returns the projected page of a session's newest turns — or of the
// turns older than the one holding `bounds.before` — read from stored turns, building
// any that are missing or stale first.
func (s *Server) storedTail(sessionID string, bounds pageBounds, mode payloadMode) (TurnModel, error) {
	page, err := s.choosePage(sessionID, bounds)
	if err != nil {
		return TurnModel{}, err
	}
	return s.readPage(page, mode)
}

// choosePage picks the turns of a page and builds the ones that need it, without
// reading their entries.
func (s *Server) choosePage(sessionID string, bounds pageBounds) (chosenPage, error) {
	if err := s.store.BuildTurnIndex(sessionID); err != nil {
		return chosenPage{}, fmt.Errorf("index turns of %s: %w", sessionID, err)
	}
	window, more, err := s.store.TurnWindow(sessionID, bounds.turns, bounds.before)
	if err != nil {
		return chosenPage{}, fmt.Errorf("choose turns of %s: %w", sessionID, err)
	}
	page := chosenPage{sessionID: sessionID, turns: window, more: more}
	if len(window) == 0 {
		return page, nil
	}
	pairing, err := s.sessionPairing(sessionID)
	if err != nil {
		return chosenPage{}, err
	}
	first, entries, err := s.buildNewestFirst(sessionID, window, pairing, bounds.maximumEntries)
	if err != nil {
		return chosenPage{}, err
	}
	page.turns, page.entries, page.more = window[first:], entries, false
	if more || first > 0 {
		page.more, page.precedingEntryEventID, err = s.entriesBefore(sessionID, page.turns[0], pairing)
		if err != nil {
			return chosenPage{}, err
		}
	}
	return page, nil
}

// buildNewestFirst builds the turns of window that need it, from the newest back,
// until the page holds maximumEntries. It returns where in window the page starts,
// always a prompt when it stops early, and how many entries the page holds.
//
// Newest first, so a bounded page never builds a turn it then leaves out.
func (s *Server) buildNewestFirst(sessionID string, window []store.StoredTurn, pairing sessionPairing, maximumEntries int) (first, entries int, err error) {
	first = len(window)
	entriesSoFar := 0
	for i := len(window) - 1; i >= 0; i-- {
		if err := s.buildIfStale(sessionID, &window[i], pairing); err != nil {
			return 0, 0, err
		}
		var turn Turn
		if err := json.Unmarshal([]byte(window[i].TurnJSON), &turn); err != nil {
			return 0, 0, fmt.Errorf("stored turn %d of %s: %w", window[i].Seq, sessionID, err)
		}
		entriesSoFar += len(turn.EntryIDs)
		overBound := maximumEntries > 0 && entriesSoFar > maximumEntries
		if overBound && first < len(window) {
			return first, entries, nil
		}
		if window[i].HasUserMessage {
			first, entries = i, entriesSoFar
			if overBound {
				return first, entries, nil
			}
		}
	}
	return 0, entriesSoFar, nil
}

// buildIfStale builds one turn when its stored copy is missing or out of date.
func (s *Server) buildIfStale(sessionID string, turn *store.StoredTurn, pairing sessionPairing) error {
	if !turn.NeedsMaterializing(materializerVersion, pairing.fingerprint(turn.Seq)) {
		return nil
	}
	built, err := s.materializeStoredTurn(sessionID, *turn, pairing)
	if err != nil {
		return err
	}
	turn.TurnJSON = built.TurnJSON
	turn.SourceGroupsJSON = built.SourceGroupsJSON
	turn.AggregateSourcesJSON = built.AggregateSourcesJSON
	return nil
}

// entriesBefore says whether any turn older than one of a session's turns holds an
// entry, and names the event of the newest entry before that turn starts, or 0 when
// there is none.
//
// It builds the older turns that need it, from the newest back, until one holds an
// entry: a stale copy would name an entry older than the newest one, and a turn never
// built would look empty.
func (s *Server) entriesBefore(sessionID string, turn store.StoredTurn, pairing sessionPairing) (exist bool, newestEventID int64, err error) {
	for olderThan := turn.Seq; ; {
		previous, err := s.store.TurnBefore(sessionID, olderThan)
		if errors.Is(err, store.ErrNoTurn) {
			return false, 0, nil
		}
		if err != nil {
			return false, 0, fmt.Errorf("turn before %d of %s: %w", olderThan, sessionID, err)
		}
		if err := s.buildIfStale(sessionID, &previous, pairing); err != nil {
			return false, 0, err
		}
		var built Turn
		if err := json.Unmarshal([]byte(previous.TurnJSON), &built); err != nil {
			return false, 0, fmt.Errorf("stored turn %d of %s: %w", previous.Seq, sessionID, err)
		}
		if len(built.EntryIDs) > 0 {
			break
		}
		olderThan = previous.Seq
	}
	newestEventID, err = s.store.NewestStoredEntryBefore(sessionID, turn.Seq, turn.FirstEventID)
	if err != nil {
		return false, 0, fmt.Errorf("newest entry before turn %d of %s: %w", turn.Seq, sessionID, err)
	}
	return true, newestEventID, nil
}

// readPage reads a chosen page's entries and assembles its model.
func (s *Server) readPage(page chosenPage, mode payloadMode) (TurnModel, error) {
	model := TurnModel{
		SessionID: page.sessionID, Turns: []Turn{}, Entries: map[string]Entry{},
		More: page.more, PrecedingEntryEventID: page.precedingEntryEventID,
	}
	if len(page.turns) > 0 {
		stored, err := s.store.StoredEntries(page.sessionID, page.turns[0].Seq, page.turns[len(page.turns)-1].Seq)
		if err != nil {
			return TurnModel{}, fmt.Errorf("read stored entries of %s: %w", page.sessionID, err)
		}
		if err := assembleStoredPage(&model, page.turns, stored); err != nil {
			return TurnModel{}, fmt.Errorf("assemble page of %s: %w", page.sessionID, err)
		}
		// A preview page needs nothing more: the stored entries already are previews.
		if mode == payloadFull {
			if err := s.expandToolPayloads(page.sessionID, model.Entries); err != nil {
				return TurnModel{}, err
			}
		}
		if err := s.addMediaSizes(model.Entries); err != nil {
			return TurnModel{}, fmt.Errorf("page of %s: %w", page.sessionID, err)
		}
		if err := s.nameSessionsOfMisplacedSubagentWork(page.sessionID, model.Entries); err != nil {
			return TurnModel{}, fmt.Errorf("page of %s: %w", page.sessionID, err)
		}
	}

	validators, err := s.store.Validators([]string{page.sessionID})
	if err != nil {
		return TurnModel{}, fmt.Errorf("validator for %s: %w", page.sessionID, err)
	}
	model.Validator = toWireValidator(validators[page.sessionID])
	return model, nil
}
