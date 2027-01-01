package projects

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// A response another session's agent wrote, found after it was recorded as a
// person's (migration 0007). It is marked, never deleted, and every other
// query of person_responses holds to writtenByThePerson.

// writtenByThePerson is the condition that leaves marked responses out.
const writtenByThePerson = "session_written_reason = ''"

// SessionWrittenMark says some recorded responses are not the person's.
type SessionWrittenMark struct {
	PersonResponseIDs []string `json:"person_response_ids"`
	// SessionWritten false takes a mark back.
	SessionWritten bool `json:"session_written"`
	// Reason is how it is known that a session wrote them.
	Reason string `json:"reason"`
	// WrittenBySessionID is the session that wrote them, "" when not known.
	WrittenBySessionID string `json:"written_by_session_id"`
	MarkedBy           string `json:"marked_by"`
}

// SessionWrittenMarkAnswer is how many responses a mark changed, and how many
// are marked now.
type SessionWrittenMarkAnswer struct {
	Changed int64 `json:"changed"`
	Marked  int64 `json:"marked"`
}

// MarkPersonResponsesSessionWritten marks responses as written by another
// session, or takes the mark back. Every id must be a recorded response.
func (store *Store) MarkPersonResponsesSessionWritten(mark SessionWrittenMark) (SessionWrittenMarkAnswer, error) {
	reason, markedBy := strings.TrimSpace(mark.Reason), strings.TrimSpace(mark.MarkedBy)
	switch {
	case len(mark.PersonResponseIDs) == 0:
		return SessionWrittenMarkAnswer{}, fmt.Errorf("%w: person_response_ids names the responses", ErrInvalid)
	case mark.SessionWritten && (reason == "" || markedBy == ""):
		return SessionWrittenMarkAnswer{}, fmt.Errorf("%w: a mark needs a reason and marked_by", ErrInvalid)
	}
	numbers := make([]int64, len(mark.PersonResponseIDs))
	for index, id := range mark.PersonResponseIDs {
		number, isID := recordNumberOf(PersonResponseIDPrefix, id)
		if !isID {
			return SessionWrittenMarkAnswer{}, fmt.Errorf("%w: %q is not a person's response id", ErrInvalid, id)
		}
		numbers[index] = number
	}
	markedAt := store.now().Unix()
	writtenBy := mark.WrittenBySessionID
	if !mark.SessionWritten {
		reason, writtenBy, markedBy, markedAt = "", "", "", 0
	}
	var answer SessionWrittenMarkAnswer
	err := store.inTransaction(func(transaction *sql.Tx) error {
		var found int
		if err := transaction.QueryRow(`SELECT count(*) FROM person_responses WHERE number = ANY($1)`, numbers).Scan(&found); err != nil {
			return err
		}
		if distinct := countDistinct(numbers); found != distinct {
			return fmt.Errorf("%d of the %d responses: %w", distinct-found, distinct, ErrNotFound)
		}
		result, err := transaction.Exec(`UPDATE person_responses SET session_written_reason = $2, session_written_by = $3, session_written_marked_by = $4, session_written_marked_at = $5
			WHERE number = ANY($1) AND (session_written_reason <> '') <> ($2 <> '')`, numbers, reason, writtenBy, markedBy, markedAt)
		if err != nil {
			return err
		}
		if answer.Changed, err = result.RowsAffected(); err != nil {
			return err
		}
		return transaction.QueryRow(`SELECT count(*) FROM person_responses WHERE NOT (` + writtenByThePerson + `)`).Scan(&answer.Marked)
	})
	return answer, err
}

func countDistinct(numbers []int64) int {
	seen := map[int64]bool{}
	for _, number := range numbers {
		seen[number] = true
	}
	return len(seen)
}

// EventIDsOfSessionWrittenResponses is the message of every marked response.
func (store *Store) EventIDsOfSessionWrittenResponses(ctx context.Context) ([]int64, error) {
	rows, err := store.database.QueryContext(ctx, `SELECT event_id FROM person_responses WHERE NOT (`+writtenByThePerson+`) ORDER BY event_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var eventIDs []int64
	for rows.Next() {
		var eventID int64
		if err := rows.Scan(&eventID); err != nil {
			return nil, err
		}
		eventIDs = append(eventIDs, eventID)
	}
	return eventIDs, rows.Err()
}

// MarkSessionWrittenResponses is POST /person-responses/session-written.
func (handlers *Handlers) MarkSessionWrittenResponses(writer http.ResponseWriter, request *http.Request) {
	var mark SessionWrittenMark
	decoder := json.NewDecoder(request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&mark); err != nil {
		writeError(writer, fmt.Errorf("%w: %w", ErrInvalid, err))
		return
	}
	answer, err := handlers.Store.MarkPersonResponsesSessionWritten(mark)
	if err != nil {
		writeError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, answer)
}
