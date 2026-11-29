package db

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/eventtriggers"
	"github.com/kayushkin/llm-bridge-server/internal/incomingmessages"
)

// EncodeEventTrigger writes a trigger as the JSON the event_trigger column
// holds; nil is "".
func EncodeEventTrigger(trigger *eventtriggers.Trigger) (string, error) {
	if trigger == nil {
		return "", nil
	}
	encoded, err := json.Marshal(trigger)
	if err != nil {
		return "", fmt.Errorf("encode event_trigger: %w", err)
	}
	return string(encoded), nil
}

// DecodeEventTrigger reads the event_trigger column, or a request's
// event_trigger field: "" and "null" are no trigger. A field the trigger type
// does not have is an error, so a misspelled "condition" is refused rather
// than stored as a trigger that matches every message.
func DecodeEventTrigger(encoded string) (*eventtriggers.Trigger, error) {
	if encoded == "" || encoded == "null" {
		return nil, nil
	}
	var trigger eventtriggers.Trigger
	decoder := json.NewDecoder(bytes.NewReader([]byte(encoded)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&trigger); err != nil {
		return nil, fmt.Errorf("event_trigger: %w", err)
	}
	return &trigger, nil
}

// standaloneSchedulerSubjectKinds maps the one NATS subject the standalone
// scheduler's triggers could name to the message kind that carries the same
// messages here.
var standaloneSchedulerSubjectKinds = map[string]string{"messaging.inbound": incomingmessages.ChatMessageReceivedKind}

// EventTriggerOfStandaloneScheduler rewrites a trigger the standalone
// scheduler stored, which names a NATS subject ({"subject":
// "messaging.inbound", "conditions": […]}), as this scheduler stores it, naming
// the message kind, and checks it decodes. "" stays "". A subject no kind
// carries is an error, as migration 0002 refuses one.
func EventTriggerOfStandaloneScheduler(encoded string) (string, error) {
	if encoded == "" || encoded == "null" {
		return encoded, nil
	}
	var standalone struct {
		Subject    string                    `json:"subject"`
		Conditions []eventtriggers.Condition `json:"conditions"`
	}
	decoder := json.NewDecoder(bytes.NewReader([]byte(encoded)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&standalone); err != nil {
		return "", fmt.Errorf("the standalone scheduler's event_trigger: %w", err)
	}
	kind, known := standaloneSchedulerSubjectKinds[standalone.Subject]
	if !known {
		return "", fmt.Errorf("the standalone scheduler's event_trigger names subject %q, which no message kind here carries", standalone.Subject)
	}
	rewritten, err := EncodeEventTrigger(&eventtriggers.Trigger{MessageKind: kind, Conditions: standalone.Conditions})
	if err != nil {
		return "", err
	}
	if _, err := DecodeEventTrigger(rewritten); err != nil {
		return "", err
	}
	return rewritten, nil
}

// ErrEventAlreadyDelivered means the job already ran for this message.
var ErrEventAlreadyDelivered = errors.New("this message already started a run of this job")

// EventTriggerDelivered reports whether the message already started a run of
// the job.
func (s *Store) EventTriggerDelivered(jobID int64, idempotencyKey string) (bool, error) {
	var count int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM event_trigger_deliveries WHERE job_id=$1 AND idempotency_key=$2`, jobID, idempotencyKey).Scan(&count)
	return count > 0, err
}

// RecordEventTriggerDelivery records that the message started this run.
func (s *Store) RecordEventTriggerDelivery(jobID int64, idempotencyKey string, runID int64) error {
	result, err := s.db.Exec(`INSERT INTO event_trigger_deliveries (job_id, idempotency_key, run_id, created_at) VALUES ($1,$2,$3,$4) ON CONFLICT (job_id, idempotency_key) DO NOTHING`,
		jobID, idempotencyKey, runID, storedNow())
	if err != nil {
		return err
	}
	if inserted, _ := result.RowsAffected(); inserted == 0 {
		return ErrEventAlreadyDelivered
	}
	return nil
}

// EventTriggerReaderPosition answers where the reader of a message kind
// stands, and false when it has never saved a position.
func (s *Store) EventTriggerReaderPosition(messageKind string) (int64, bool, error) {
	var position int64
	err := s.db.QueryRow(`SELECT position FROM event_trigger_reader_positions WHERE message_kind=$1`, messageKind).Scan(&position)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("reading the %s reader's position: %w", messageKind, err)
	}
	return position, true, nil
}

// SetEventTriggerReaderPosition saves where the reader of a kind stands.
func (s *Store) SetEventTriggerReaderPosition(messageKind string, position int64) error {
	_, err := s.db.Exec(`INSERT INTO event_trigger_reader_positions (message_kind, position, updated_at) VALUES ($1,$2,$3)
		ON CONFLICT (message_kind) DO UPDATE SET position=excluded.position, updated_at=excluded.updated_at`,
		messageKind, position, time.Now().UTC())
	if err != nil {
		return fmt.Errorf("saving the %s reader's position: %w", messageKind, err)
	}
	return nil
}

// ScheduleEventTriggerRetry asks for the message at position to be handled
// again at nextAttemptAt, counting one more attempt.
func (s *Store) ScheduleEventTriggerRetry(messageKind string, position int64, nextAttemptAt time.Time) error {
	_, err := s.db.Exec(`INSERT INTO event_trigger_retries (message_kind, position, attempts, next_attempt_at) VALUES ($1,$2,1,$3)
		ON CONFLICT (message_kind, position) DO UPDATE SET attempts=event_trigger_retries.attempts+1, next_attempt_at=excluded.next_attempt_at`,
		messageKind, position, nextAttemptAt.UTC())
	if err != nil {
		return fmt.Errorf("scheduling %s message %d again: %w", messageKind, position, err)
	}
	return nil
}

// EventTriggerRetry is one message waiting to be handled again.
type EventTriggerRetry struct {
	Position int64
	Attempts int64
}

// DueEventTriggerRetries answers the messages of a kind due to be handled
// again by now, oldest first.
func (s *Store) DueEventTriggerRetries(messageKind string, now time.Time) ([]EventTriggerRetry, error) {
	rows, err := s.db.Query(`SELECT position, attempts FROM event_trigger_retries WHERE message_kind=$1 AND next_attempt_at <= $2 ORDER BY position`,
		messageKind, now.UTC())
	if err != nil {
		return nil, fmt.Errorf("reading the %s messages due again: %w", messageKind, err)
	}
	defer rows.Close()
	var retries []EventTriggerRetry
	for rows.Next() {
		var retry EventTriggerRetry
		if err := rows.Scan(&retry.Position, &retry.Attempts); err != nil {
			return nil, err
		}
		retries = append(retries, retry)
	}
	return retries, rows.Err()
}

// RemoveEventTriggerRetry says the message at position needs no more tries.
func (s *Store) RemoveEventTriggerRetry(messageKind string, position int64) error {
	if _, err := s.db.Exec(`DELETE FROM event_trigger_retries WHERE message_kind=$1 AND position=$2`, messageKind, position); err != nil {
		return fmt.Errorf("removing %s message %d from the retries: %w", messageKind, position, err)
	}
	return nil
}
