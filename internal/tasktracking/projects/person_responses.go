package projects

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/postgresstorage"
)

// A person's responses: every message a person typed or said in one of their
// own chats, with a summary of the assistant's reply it answered. The
// recorder (person_response_recorder.go) writes them from the session log,
// the summarizer (person_response_summarizer.go) writes the summaries, and a
// project's context (project_context.go) reads them back for every chat filed
// under the project.

// PersonResponseIDPrefix is the type part of a response's public id,
// person_response_000001.
const PersonResponseIDPrefix = "person_response"

// How a response's sender is known.
const (
	// PersonResponseSenderRecorded: the server stamped the sender on the
	// message.
	PersonResponseSenderRecorded = "recorded"
	// PersonResponseSenderInferred: the message carries no sender, and the
	// session's principal is taken as its sender.
	PersonResponseSenderInferred = "inferred"
)

// PersonResponseSenderBases lists every way a sender is known.
var PersonResponseSenderBases = []string{PersonResponseSenderRecorded, PersonResponseSenderInferred}

// What a response's summary of the reply it answered is.
const (
	// PersonResponseSummaryPending: not summarized yet.
	PersonResponseSummaryPending = "pending"
	// PersonResponseSummaryOpening: the chat's first message answered nothing.
	PersonResponseSummaryOpening = "opening"
	// PersonResponseSummaryNoReply: no assistant text came before it.
	PersonResponseSummaryNoReply = "no_reply"
	// PersonResponseSummaryVerbatim: the reply was short enough to keep whole.
	PersonResponseSummaryVerbatim = "verbatim"
	// PersonResponseSummaryWritten: a model summarized the reply.
	PersonResponseSummaryWritten = "summary"
	// PersonResponseSummaryFailed: the model failed too many times.
	PersonResponseSummaryFailed = "summary_failed"
)

// PersonResponseSummaryKinds lists every kind of summary.
var PersonResponseSummaryKinds = []string{PersonResponseSummaryPending, PersonResponseSummaryOpening, PersonResponseSummaryNoReply,
	PersonResponseSummaryVerbatim, PersonResponseSummaryWritten, PersonResponseSummaryFailed}

// PersonResponse is one message a person wrote in one of their own chats.
type PersonResponse struct {
	ID        string `json:"id"`
	SessionID string `json:"session_id"`
	// EventID is the session log's id of the message.
	EventID           int64  `json:"event_id"`
	SenderPrincipalID string `json:"sender_principal_id"`
	// SenderBasis is how the sender is known: recorded or inferred.
	SenderBasis string `json:"sender_basis"`
	// SentAt is when the session log recorded the message, in Unix seconds.
	SentAt int64  `json:"sent_at"`
	Text   string `json:"text"`
	// AnsweringFromEventID is the session's previous user message, 0 for
	// none: the reply this message answered is the assistant text between it
	// and EventID.
	AnsweringFromEventID int64 `json:"answering_from_event_id"`
	// SummaryKind is pending, opening, no_reply, verbatim, summary or
	// summary_failed.
	SummaryKind string `json:"summary_kind"`
	// AnsweringSummary is the reply the message answered: a model's summary,
	// or the reply itself when it was short.
	AnsweringSummary string `json:"answering_summary"`
	SummaryModel     string `json:"summary_model"`
	SummaryAttempts  int    `json:"summary_attempts"`
	SummaryError     string `json:"summary_error"`
	SummarizedAt     int64  `json:"summarized_at"`
	CreatedAt        int64  `json:"created_at"`
}

// PersonResponseReaderPosition is where the recorder has read the session
// log to.
type PersonResponseReaderPosition struct {
	// ReadThroughEventID is the newest event the recorder has judged.
	ReadThroughEventID int64 `json:"read_through_event_id"`
	// FirstSenderStampedEventID is the first user message the recorder met
	// that carries a sender, 0 until it meets one.
	FirstSenderStampedEventID int64 `json:"first_sender_stamped_event_id"`
	UpdatedAt                 int64 `json:"updated_at"`
}

const personResponseColumns = `number, session_id, event_id, sender_principal_id, sender_basis, sent_at, text, answering_from_event_id,
	summary_kind, answering_summary, summary_model, summary_attempts, summary_error, summarized_at, created_at`

func scanPersonResponse(row scanner) (PersonResponse, error) {
	var response PersonResponse
	var number int64
	err := row.Scan(&number, &response.SessionID, &response.EventID, &response.SenderPrincipalID, &response.SenderBasis, &response.SentAt,
		&response.Text, &response.AnsweringFromEventID, &response.SummaryKind, &response.AnsweringSummary, &response.SummaryModel,
		&response.SummaryAttempts, &response.SummaryError, &response.SummarizedAt, &response.CreatedAt)
	if err != nil {
		return PersonResponse{}, err
	}
	response.ID = postgresstorage.FormatRecordID(PersonResponseIDPrefix, number)
	return response, nil
}

func scanPersonResponses(rows *sql.Rows) ([]PersonResponse, error) {
	defer rows.Close()
	responses := []PersonResponse{}
	for rows.Next() {
		response, err := scanPersonResponse(rows)
		if err != nil {
			return nil, err
		}
		responses = append(responses, response)
	}
	return responses, rows.Err()
}

// PersonResponseReaderPositionNow is where the recorder has read to; the zero
// position before its first pass.
func (store *Store) PersonResponseReaderPositionNow() (PersonResponseReaderPosition, error) {
	var position PersonResponseReaderPosition
	err := store.database.QueryRow(`SELECT read_through_event_id, first_sender_stamped_event_id, updated_at FROM person_response_reader`).
		Scan(&position.ReadThroughEventID, &position.FirstSenderStampedEventID, &position.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return PersonResponseReaderPosition{}, nil
	}
	return position, err
}

// MovePersonResponseReaderBack sets where the recorder has read to back to
// an earlier event, so its next pass reads the log again from there: after
// the owner of unowned history changed, say. A message read before is not
// recorded twice. Moving it forward is refused, since that would skip events
// nobody read.
func (store *Store) MovePersonResponseReaderBack(eventID int64) error {
	if eventID < 0 {
		return fmt.Errorf("%w: an event id is 0 or more", ErrInvalid)
	}
	position, err := store.PersonResponseReaderPositionNow()
	if err != nil {
		return err
	}
	if eventID > position.ReadThroughEventID {
		return fmt.Errorf("%w: the recorder has read only to event %d, so it cannot be moved on to %d", ErrInvalid, position.ReadThroughEventID, eventID)
	}
	_, err = store.database.Exec(`UPDATE person_response_reader SET read_through_event_id = $1, updated_at = $2`, eventID, store.now().Unix())
	return err
}

// RecordPersonResponses writes responses the recorder judged a person's, the
// messages sessions wrote to each other and the position it read to, in one
// transaction, so a pass that stops part way
// reads again from where its last write ended. A message already recorded is
// left as it is. It answers how many it wrote.
func (store *Store) RecordPersonResponses(responses []PersonResponse, fromSessions []sessionToSessionMessage, position PersonResponseReaderPosition) (int, error) {
	for _, response := range responses {
		if !contains(PersonResponseSenderBases, response.SenderBasis) || !contains(PersonResponseSummaryKinds, response.SummaryKind) {
			return 0, fmt.Errorf("%w: a person's response needs a known sender basis and summary kind, got %q and %q",
				ErrInvalid, response.SenderBasis, response.SummaryKind)
		}
		if response.SessionID == "" || response.EventID <= 0 || response.SenderPrincipalID == "" {
			return 0, fmt.Errorf("%w: a person's response needs a session, an event and a sender", ErrInvalid)
		}
	}
	written := 0
	err := store.inTransaction(func(transaction *sql.Tx) error {
		now := store.now().Unix()
		for _, response := range responses {
			result, err := transaction.Exec(`INSERT INTO person_responses (session_id, event_id, sender_principal_id, sender_basis, sent_at, text,
				answering_from_event_id, summary_kind, created_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) ON CONFLICT (event_id) DO NOTHING`,
				response.SessionID, response.EventID, response.SenderPrincipalID, response.SenderBasis, response.SentAt, response.Text,
				response.AnsweringFromEventID, response.SummaryKind, now)
			if err != nil {
				return err
			}
			inserted, err := result.RowsAffected()
			if err != nil {
				return err
			}
			written += int(inserted)
		}
		if err := recordSessionToSessionMessages(transaction, fromSessions); err != nil {
			return err
		}
		_, err := transaction.Exec(`INSERT INTO person_response_reader (only_row, read_through_event_id, first_sender_stamped_event_id, updated_at)
			VALUES (true, $1, $2, $3) ON CONFLICT (only_row) DO UPDATE SET read_through_event_id = EXCLUDED.read_through_event_id,
			first_sender_stamped_event_id = EXCLUDED.first_sender_stamped_event_id, updated_at = EXCLUDED.updated_at`,
			position.ReadThroughEventID, position.FirstSenderStampedEventID, now)
		return err
	})
	return written, err
}

// PendingPersonResponses is the newest limit responses not summarized yet,
// newest first, so the chats a person has now get their summaries first.
func (store *Store) PendingPersonResponses(limit int) ([]PersonResponse, error) {
	rows, err := store.database.Query(`SELECT `+personResponseColumns+` FROM person_responses WHERE summary_kind = $1 AND `+writtenByThePerson+` ORDER BY event_id DESC LIMIT $2`,
		PersonResponseSummaryPending, limit)
	if err != nil {
		return nil, err
	}
	return scanPersonResponses(rows)
}

// PersonResponseSummary is what the summarizer settles for one response.
type PersonResponseSummary struct {
	ResponseID string
	// Kind is any kind but pending, or pending again after a failed attempt
	// that leaves tries.
	Kind     string
	Summary  string
	Model    string
	Error    string
	Attempts int
}

// SettlePersonResponseSummaries writes the summaries in one transaction.
func (store *Store) SettlePersonResponseSummaries(summaries []PersonResponseSummary) error {
	for _, summary := range summaries {
		if !contains(PersonResponseSummaryKinds, summary.Kind) {
			return fmt.Errorf("%w: unknown summary kind %q", ErrInvalid, summary.Kind)
		}
		if _, ok := recordNumberOf(PersonResponseIDPrefix, summary.ResponseID); !ok {
			return fmt.Errorf("%w: %q is not a person's response id", ErrInvalid, summary.ResponseID)
		}
	}
	return store.inTransaction(func(transaction *sql.Tx) error {
		now := store.now().Unix()
		for _, summary := range summaries {
			number, _ := recordNumberOf(PersonResponseIDPrefix, summary.ResponseID)
			summarizedAt := now
			if summary.Kind == PersonResponseSummaryPending {
				summarizedAt = 0
			}
			result, err := transaction.Exec(`UPDATE person_responses SET summary_kind = $1, answering_summary = $2, summary_model = $3, summary_error = $4,
				summary_attempts = $5, summarized_at = $6 WHERE number = $7`,
				summary.Kind, summary.Summary, summary.Model, summary.Error, summary.Attempts, summarizedAt, number)
			if err != nil {
				return err
			}
			if changed, err := result.RowsAffected(); err != nil {
				return err
			} else if changed == 0 {
				return fmt.Errorf("person's response %s: %w", summary.ResponseID, ErrNotFound)
			}
		}
		return nil
	})
}

// PersonResponseFilter narrows a list of responses. Empty fields narrow
// nothing.
type PersonResponseFilter struct {
	SessionID         string
	SenderPrincipalID string
	// ProjectID keeps the responses of the chats linked to the project.
	ProjectID string
	// ExceptSessionID leaves one chat's responses out.
	ExceptSessionID string
	SummaryKind     string
	// BeforeEventID keeps responses older than this event, for paging
	// newest first.
	BeforeEventID int64
	// Limit is the most answered; 0 for every one.
	Limit int
	// NewestFirst orders newest first; otherwise oldest first.
	NewestFirst bool
}

// PersonResponses lists responses.
func (store *Store) PersonResponses(filter PersonResponseFilter) ([]PersonResponse, error) {
	conditions := []string{writtenByThePerson}
	var arguments []any
	placeholder := func(value any) string {
		arguments = append(arguments, value)
		return "$" + strconv.Itoa(len(arguments))
	}
	if filter.SessionID != "" {
		conditions = append(conditions, "session_id = "+placeholder(filter.SessionID))
	}
	if filter.SenderPrincipalID != "" {
		conditions = append(conditions, "sender_principal_id = "+placeholder(filter.SenderPrincipalID))
	}
	if filter.ProjectID != "" {
		number, ok := recordNumberOf(ProjectIDPrefix, filter.ProjectID)
		if !ok {
			return []PersonResponse{}, nil
		}
		conditions = append(conditions, "session_id IN (SELECT entity_ref FROM project_links WHERE entity_type = "+placeholder(EntitySession)+
			" AND project_number = "+placeholder(number)+")")
	}
	if filter.ExceptSessionID != "" {
		conditions = append(conditions, "session_id <> "+placeholder(filter.ExceptSessionID))
	}
	if filter.SummaryKind != "" {
		if !contains(PersonResponseSummaryKinds, filter.SummaryKind) {
			return nil, fmt.Errorf("%w: summary_kind must be one of %s", ErrInvalid, strings.Join(PersonResponseSummaryKinds, ", "))
		}
		conditions = append(conditions, "summary_kind = "+placeholder(filter.SummaryKind))
	}
	if filter.BeforeEventID > 0 {
		conditions = append(conditions, "event_id < "+placeholder(filter.BeforeEventID))
	}
	query := `SELECT ` + personResponseColumns + ` FROM person_responses WHERE ` + strings.Join(conditions, " AND ")
	if filter.NewestFirst {
		query += " ORDER BY event_id DESC"
	} else {
		query += " ORDER BY event_id"
	}
	if filter.Limit > 0 {
		query += " LIMIT " + placeholder(filter.Limit)
	}
	rows, err := store.database.Query(query, arguments...)
	if err != nil {
		return nil, err
	}
	return scanPersonResponses(rows)
}

// A message opens a test when the same person sent it, word for word, as the
// only message of at least this many other chats, each within this long of it.
// A person asks the same thing again now and then; only a test run says one
// sentence in five new chats in two days.
const (
	repeatedMessageMinimumOtherChats = 4
	repeatedMessageWindow            = 48 * time.Hour
)

// ChatsRepeatingOneMessage lists the chats that are runs of a test, by session
// id, with how many other chats hold the same single message. Capitals and the
// space around a message do not tell two apart.
func (store *Store) ChatsRepeatingOneMessage() (map[string]int64, error) {
	rows, err := store.database.Query(`WITH single_message_chats AS (
			SELECT session_id, min(sender_principal_id) AS sender_principal_id, min(sent_at) AS sent_at, min(lower(btrim(text, E' \t\r\n'))) AS message
			FROM person_responses WHERE `+writtenByThePerson+` GROUP BY session_id HAVING count(*) = 1
		), repeats AS (
			SELECT session_id, count(*) OVER (PARTITION BY sender_principal_id, message ORDER BY sent_at
				RANGE BETWEEN $1::bigint PRECEDING AND $1::bigint FOLLOWING) - 1 AS other_chats
			FROM single_message_chats WHERE message <> ''
		)
		SELECT session_id, other_chats FROM repeats WHERE other_chats >= $2`, int64(repeatedMessageWindow/time.Second), repeatedMessageMinimumOtherChats)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	otherChats := map[string]int64{}
	for rows.Next() {
		var sessionID string
		var count int64
		if err := rows.Scan(&sessionID, &count); err != nil {
			return nil, err
		}
		otherChats[sessionID] = count
	}
	return otherChats, rows.Err()
}

// PersonResponseCounts is how many responses there are of each summary kind.
func (store *Store) PersonResponseCounts() (map[string]int, error) {
	rows, err := store.database.Query(`SELECT summary_kind, count(*) FROM person_responses WHERE ` + writtenByThePerson + ` GROUP BY summary_kind`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := map[string]int{}
	for _, kind := range PersonResponseSummaryKinds {
		counts[kind] = 0
	}
	for rows.Next() {
		var kind string
		var count int
		if err := rows.Scan(&kind, &count); err != nil {
			return nil, err
		}
		counts[kind] = count
	}
	return counts, rows.Err()
}
