package orchestratorstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/kayushkin/llm-bridge-server/postgresstorage"
)

// InputReading is what the input board knows about one input the
// orchestrator reads.
type InputReading struct {
	Name          string    `json:"name"`
	LastAttemptAt time.Time `json:"last_attempt_at,omitzero"`
	LastSuccessAt time.Time `json:"last_success_at,omitzero"`
	// FailingSince is the first failure of the current run of failures; zero
	// while the input works.
	FailingSince        time.Time `json:"failing_since,omitzero"`
	ConsecutiveFailures int       `json:"consecutive_failures"`
	LastError           string    `json:"last_error,omitempty"`
	// LastResult says in a line what the last successful read found, when
	// the reader has something to say: the sweep's receipt.
	LastResult string `json:"last_result,omitempty"`
}

const inputReadingColumns = `name, last_attempt_at, last_success_at, failing_since, consecutive_failures, last_error, last_result`

func scanInputReading(row interface{ Scan(...any) error }) (InputReading, error) {
	var reading InputReading
	var lastAttemptAt, lastSuccessAt, failingSince sql.NullTime
	if err := row.Scan(&reading.Name, &lastAttemptAt, &lastSuccessAt, &failingSince, &reading.ConsecutiveFailures, &reading.LastError, &reading.LastResult); err != nil {
		return InputReading{}, err
	}
	reading.LastAttemptAt, reading.LastSuccessAt, reading.FailingSince = timeOf(lastAttemptAt), timeOf(lastSuccessAt), timeOf(failingSince)
	return reading, nil
}

func writeInputReading(ctx context.Context, tx *sql.Tx, reading InputReading) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO input_readings (`+inputReadingColumns+`) VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (name) DO UPDATE SET last_attempt_at = EXCLUDED.last_attempt_at, last_success_at = EXCLUDED.last_success_at, failing_since = EXCLUDED.failing_since,
			consecutive_failures = EXCLUDED.consecutive_failures, last_error = EXCLUDED.last_error, last_result = EXCLUDED.last_result`,
		reading.Name, nullTime(reading.LastAttemptAt), nullTime(reading.LastSuccessAt), nullTime(reading.FailingSince), reading.ConsecutiveFailures, reading.LastError, reading.LastResult); err != nil {
		return fmt.Errorf("orchestrator: saving the reading of %s: %w", reading.Name, err)
	}
	return nil
}

// UpdateInputReading changes one input's reading under the write lock: update
// gets the reading on record (a zero one, named, for an input never read) and
// answers the one to keep.
func (s *Store) UpdateInputReading(ctx context.Context, name string, update func(InputReading) InputReading) error {
	return s.inLockedTransaction(ctx, func(tx *sql.Tx) error {
		reading, err := scanInputReading(tx.QueryRowContext(ctx, `SELECT `+inputReadingColumns+` FROM input_readings WHERE name = $1`, name))
		if isNoRows(err) {
			reading, err = InputReading{Name: name}, nil
		}
		if err != nil {
			return fmt.Errorf("orchestrator: reading the reading of %s: %w", name, err)
		}
		next := update(reading)
		next.Name = name
		return writeInputReading(ctx, tx, next)
	})
}

// InputReadings is every input's reading on record, by name.
func (s *Store) InputReadings(ctx context.Context) (map[string]InputReading, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+inputReadingColumns+` FROM input_readings`)
	if err != nil {
		return nil, fmt.Errorf("orchestrator: reading the input board: %w", err)
	}
	defer rows.Close()
	readings := map[string]InputReading{}
	for rows.Next() {
		reading, err := scanInputReading(rows)
		if err != nil {
			return nil, fmt.Errorf("orchestrator: reading the input board: %w", err)
		}
		readings[reading.Name] = reading
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("orchestrator: reading the input board: %w", err)
	}
	return readings, nil
}

// Delivered is the cursor of what the home session has been told: the context
// parts as one session last received them.
type Delivered struct {
	SessionID   string            `json:"session_id"`
	DeliveredAt time.Time         `json:"delivered_at"`
	Parts       map[string]string `json:"parts"`
}

func readDelivered(ctx context.Context, tx *sql.Tx) (Delivered, error) {
	var delivered Delivered
	var parts []byte
	err := tx.QueryRowContext(ctx, `SELECT session_id, delivered_at, parts FROM home_session_delivery`).Scan(&delivered.SessionID, &delivered.DeliveredAt, &parts)
	if isNoRows(err) {
		return Delivered{}, nil
	}
	if err != nil {
		return Delivered{}, fmt.Errorf("orchestrator: reading what the home session was told: %w", err)
	}
	if err := json.Unmarshal(parts, &delivered.Parts); err != nil {
		return Delivered{}, fmt.Errorf("orchestrator: reading what the home session was told: %w", err)
	}
	return delivered, nil
}

func writeDelivered(ctx context.Context, tx *sql.Tx, delivered Delivered) error {
	parts, err := json.Marshal(delivered.Parts)
	if err != nil {
		return fmt.Errorf("orchestrator: encoding what the home session was told: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO home_session_delivery (session_id, delivered_at, parts) VALUES ($1, $2, $3)
		ON CONFLICT (singleton) DO UPDATE SET session_id = EXCLUDED.session_id, delivered_at = EXCLUDED.delivered_at, parts = EXCLUDED.parts`,
		delivered.SessionID, delivered.DeliveredAt, parts); err != nil {
		return fmt.Errorf("orchestrator: saving what the home session was told: %w", err)
	}
	return nil
}

// AdvanceDelivered moves the cursor under the write lock: advance gets what
// was last delivered (a zero Delivered before the first delivery) and answers
// what is delivered now.
func (s *Store) AdvanceDelivered(ctx context.Context, advance func(previous Delivered) (Delivered, error)) error {
	return s.inLockedTransaction(ctx, func(tx *sql.Tx) error {
		previous, err := readDelivered(ctx, tx)
		if err != nil {
			return err
		}
		next, err := advance(previous)
		if err != nil {
			return err
		}
		return writeDelivered(ctx, tx, next)
	})
}

// LastDelivered answers what was last delivered, a zero Delivered before the
// first delivery.
func (s *Store) LastDelivered(ctx context.Context) (Delivered, error) {
	var delivered Delivered
	err := postgresstorage.InTransaction(ctx, s.db, func(tx *sql.Tx) error {
		var err error
		delivered, err = readDelivered(ctx, tx)
		return err
	})
	return delivered, err
}
