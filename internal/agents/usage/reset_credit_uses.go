package usage

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

// The states of a try to use a reset credit. A try is running while the
// provider is asked; answered once it sent its outcome; failed when no answer
// came; interrupted when the server stopped before one did. A failed or
// interrupted try may have used the credit, so it is retried with the same
// idempotency key, never started afresh.
const (
	ResetCreditUseRunning     = "running"
	ResetCreditUseAnswered    = "answered"
	ResetCreditUseFailed      = "failed"
	ResetCreditUseInterrupted = "interrupted"
)

// ResetCreditUse is one try to use a reset credit. CreditTitle is the
// credit's title when the try began, for display only. Outcome is the
// provider's own word when it answered; Error says why no answer came. Times
// are unix seconds.
type ResetCreditUse struct {
	ID                     int64  `json:"id"`
	Provider               string `json:"provider"`
	CreditID               string `json:"credit_id"`
	CreditTitle            string `json:"credit_title,omitempty"`
	IdempotencyKey         string `json:"idempotency_key"`
	RetryOfID              *int64 `json:"retry_of_id,omitempty"`
	RequestedByPrincipalID string `json:"requested_by_principal_id"`
	RequestedAt            int64  `json:"requested_at"`
	State                  string `json:"state"`
	Outcome                string `json:"outcome,omitempty"`
	Error                  string `json:"error,omitempty"`
	FinishedAt             *int64 `json:"finished_at,omitempty"`
}

// ErrResetCreditUseRunning is a try begun while another try for the same
// provider is still running.
var ErrResetCreditUseRunning = errors.New("another try to use a reset credit of this provider is still running")

// ErrResetCreditUseNotFound names a try this store does not hold.
var ErrResetCreditUseNotFound = errors.New("no such try to use a reset credit")

// ErrResetCreditUseNotRetryable is a retry of a try that got its answer, or
// that was already retried.
var ErrResetCreditUseNotRetryable = errors.New("only the newest try of an attempt, and only one that failed or was interrupted, can be retried")

const resetCreditUseColumns = `id, provider, credit_id, credit_title, idempotency_key, retry_of_id, requested_by_principal_id,
	requested_at, state, outcome, error, finished_at`

// BeginResetCreditUse records a new attempt to use the credit creditID, with
// a new idempotency key, as running.
func (s *Store) BeginResetCreditUse(provider, creditID, creditTitle, principalID string) (ResetCreditUse, error) {
	if provider == "" || creditID == "" || principalID == "" {
		return ResetCreditUse{}, fmt.Errorf("a provider, a credit id and the principal asking are all required (got %q, %q, %q)", provider, creditID, principalID)
	}
	return s.insertResetCreditUse(s.db, provider, creditID, creditTitle, uuid.NewString(), nil, principalID)
}

// RetryResetCreditUse records a new try of the attempt that try id belongs
// to, with that attempt's idempotency key, as running. Only the newest try of
// an attempt that failed or was interrupted can be retried.
func (s *Store) RetryResetCreditUse(id int64, principalID string) (ResetCreditUse, error) {
	if principalID == "" {
		return ResetCreditUse{}, errors.New("the principal asking is required")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return ResetCreditUse{}, err
	}
	defer tx.Rollback()
	previous, err := scanResetCreditUse(tx.QueryRow(`SELECT `+resetCreditUseColumns+` FROM reset_credit_uses WHERE id = $1 FOR UPDATE`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return ResetCreditUse{}, fmt.Errorf("%w: %d", ErrResetCreditUseNotFound, id)
	}
	if err != nil {
		return ResetCreditUse{}, err
	}
	if previous.State != ResetCreditUseFailed && previous.State != ResetCreditUseInterrupted {
		return ResetCreditUse{}, fmt.Errorf("%w: try %d is %s", ErrResetCreditUseNotRetryable, id, previous.State)
	}
	retry, err := s.insertResetCreditUse(tx, previous.Provider, previous.CreditID, previous.CreditTitle, previous.IdempotencyKey, &previous.ID, principalID)
	if err != nil {
		return ResetCreditUse{}, err
	}
	return retry, tx.Commit()
}

// queryRower is a pool or a transaction.
type queryRower interface {
	QueryRow(query string, args ...any) *sql.Row
}

func (s *Store) insertResetCreditUse(db queryRower, provider, creditID, creditTitle, idempotencyKey string, retryOfID *int64, principalID string) (ResetCreditUse, error) {
	use, err := scanResetCreditUse(db.QueryRow(`
		INSERT INTO reset_credit_uses
			(provider, credit_id, credit_title, idempotency_key, retry_of_id, requested_by_principal_id, requested_at, state)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING `+resetCreditUseColumns,
		provider, creditID, creditTitle, idempotencyKey, retryOfID, principalID, time.Now().Unix(), ResetCreditUseRunning))
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		switch pgErr.ConstraintName {
		case "reset_credit_uses_one_running":
			return ResetCreditUse{}, ErrResetCreditUseRunning
		case "reset_credit_uses_retry_of_id_key":
			return ResetCreditUse{}, fmt.Errorf("%w: try %d was already retried", ErrResetCreditUseNotRetryable, *retryOfID)
		}
	}
	return use, err
}

// FinishResetCreditUse records the provider's outcome for a running try.
func (s *Store) FinishResetCreditUse(id int64, outcome string) (ResetCreditUse, error) {
	return s.settleResetCreditUse(id, ResetCreditUseAnswered, sql.NullString{String: outcome, Valid: true}, sql.NullString{})
}

// FailResetCreditUse records why a running try got no answer.
func (s *Store) FailResetCreditUse(id int64, reason string) (ResetCreditUse, error) {
	return s.settleResetCreditUse(id, ResetCreditUseFailed, sql.NullString{}, sql.NullString{String: reason, Valid: true})
}

func (s *Store) settleResetCreditUse(id int64, state string, outcome, reason sql.NullString) (ResetCreditUse, error) {
	use, err := scanResetCreditUse(s.db.QueryRow(`
		UPDATE reset_credit_uses SET state = $2, outcome = $3, error = $4, finished_at = $5
		WHERE id = $1 AND state = 'running'
		RETURNING `+resetCreditUseColumns, id, state, outcome, reason, time.Now().Unix()))
	if errors.Is(err, sql.ErrNoRows) {
		return ResetCreditUse{}, fmt.Errorf("try %d to use a reset credit is not running, so its end cannot be recorded", id)
	}
	return use, err
}

// InterruptRunningResetCreditUses marks every try still running as
// interrupted, and returns how many it marked. Only this process asks the
// provider, so at its start a running try is one a restart cut off: its
// answer, if the provider sent one, never arrived.
func (s *Store) InterruptRunningResetCreditUses() (int64, error) {
	result, err := s.db.Exec(`
		UPDATE reset_credit_uses
		SET state = 'interrupted', finished_at = $1,
		    error = 'the server stopped before the provider answered; retry this try to learn whether the credit was used'
		WHERE state = 'running'
	`, time.Now().Unix())
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// ResetCreditUses returns a provider's newest tries, newest first, at most
// limit of them.
func (s *Store) ResetCreditUses(provider string, limit int) ([]ResetCreditUse, error) {
	if provider == "" || limit <= 0 {
		return nil, fmt.Errorf("a provider and a limit above zero are required (got %q, %d)", provider, limit)
	}
	rows, err := s.db.Query(`SELECT `+resetCreditUseColumns+` FROM reset_credit_uses WHERE provider = $1 ORDER BY id DESC LIMIT $2`, provider, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	uses := []ResetCreditUse{}
	for rows.Next() {
		use, err := scanResetCreditUse(rows)
		if err != nil {
			return nil, err
		}
		uses = append(uses, use)
	}
	return uses, rows.Err()
}

// scanner is a row of either kind.
type scanner interface {
	Scan(dest ...any) error
}

func scanResetCreditUse(row scanner) (ResetCreditUse, error) {
	var (
		use        ResetCreditUse
		retryOfID  sql.NullInt64
		outcome    sql.NullString
		reason     sql.NullString
		finishedAt sql.NullInt64
	)
	if err := row.Scan(&use.ID, &use.Provider, &use.CreditID, &use.CreditTitle, &use.IdempotencyKey, &retryOfID,
		&use.RequestedByPrincipalID, &use.RequestedAt, &use.State, &outcome, &reason, &finishedAt); err != nil {
		return ResetCreditUse{}, err
	}
	if retryOfID.Valid {
		use.RetryOfID = &retryOfID.Int64
	}
	if finishedAt.Valid {
		use.FinishedAt = &finishedAt.Int64
	}
	use.Outcome = outcome.String
	use.Error = reason.String
	return use, nil
}
