package sessionreview

import (
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/kayushkin/llm-bridge-server/postgresstorage"
)

// The records live in Postgres, in the schema of Module. The server
// provisions, migrates and opens the module, then hands the pool to NewStore.

var (
	// ErrNotFound is a record that does not exist.
	ErrNotFound = errors.New("not found")
	// ErrStateConflict is a change the record's state does not allow, or one
	// another caller made first.
	ErrStateConflict = errors.New("state conflict")
)

// The type part of each record's public id: turn_review_000001.
const (
	TurnReviewIDPrefix     = "turn_review"
	ReviewRunIDPrefix      = "session_review_run"
	FailureGroupIDPrefix   = "failure_group"
	ChangeProposalIDPrefix = "change_proposal"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// Module is the Postgres schema and role the session review keeps its records
// in, with the migrations that build them.
func Module() (postgresstorage.Module, error) {
	migrations, err := postgresstorage.MigrationsFromFiles(migrationFiles, "migrations")
	if err != nil {
		return postgresstorage.Module{}, err
	}
	return postgresstorage.Module{Schema: "session_review", Role: "session_review_module", Migrations: migrations}, nil
}

// Store reads and writes the session review's records.
type Store struct {
	db *sql.DB
}

// NewStore wraps the module's pool.
func NewStore(db *sql.DB) *Store {
	return &Store{db: db}
}

// Failure is why a review or a draft failed, as the operation or the check
// that refused it said.
type Failure struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func failureOf(code, message string) *Failure {
	if code == "" {
		return nil
	}
	return &Failure{Code: code, Message: message}
}

// TurnReview is one review of one finished chat turn.
type TurnReview struct {
	ID            string    `json:"id"`
	SessionID     string    `json:"session_id"`
	TurnID        string    `json:"turn_id"`
	ResultEventID int64     `json:"result_event_id"`
	TurnEndedAt   time.Time `json:"turn_ended_at"`
	// FollowUpEventID is the person's message that started the turn, absent
	// when the turn did not start with one.
	FollowUpEventID int64           `json:"follow_up_event_id,omitempty"`
	LooseEndIDs     []string        `json:"loose_end_ids"`
	State           TurnReviewState `json:"state"`
	OperationID     string          `json:"operation_id,omitempty"`
	Failure         *Failure        `json:"failure,omitempty"`
	Findings        []Finding       `json:"findings"`
	CreatedAt       time.Time       `json:"created_at"`
	SettledAt       *time.Time      `json:"settled_at,omitempty"`

	seq int64
}

// Finding is what one review found in one piece of evidence.
type Finding struct {
	TurnReviewID string       `json:"turn_review_id"`
	SessionID    string       `json:"session_id"`
	EvidenceKind EvidenceKind `json:"evidence_kind"`
	// EvidenceRef is the follow-up's user message event id, or the loose
	// end's id.
	EvidenceRef string      `json:"evidence_ref"`
	FailureKind FailureKind `json:"failure_kind"`
	Reason      string      `json:"reason"`
	TurnEndedAt time.Time   `json:"turn_ended_at"`

	seq int64
}

// NewTurnReview is a turn review to record before its operation is submitted.
type NewTurnReview struct {
	SessionID       string
	TurnID          string
	ResultEventID   int64
	TurnEndedAt     time.Time
	FollowUpEventID int64
	LooseEndIDs     []string
}

// NewFinding is one finding of a settled review.
type NewFinding struct {
	EvidenceKind EvidenceKind
	EvidenceRef  string
	FailureKind  FailureKind
	Reason       string
}

const turnReviewColumns = `seq, session_id, turn_id, result_event_id, turn_ended_at, follow_up_event_id, loose_end_ids,
	state, operation_id, failure_code, failure_message, created_at, settled_at`

type rowScanner interface {
	Scan(destinations ...any) error
}

func scanTurnReview(row rowScanner) (TurnReview, error) {
	var review TurnReview
	var looseEndIDs []byte
	var failureCode, failureMessage string
	var settledAt sql.NullTime
	err := row.Scan(&review.seq, &review.SessionID, &review.TurnID, &review.ResultEventID, &review.TurnEndedAt,
		&review.FollowUpEventID, &looseEndIDs, &review.State, &review.OperationID, &failureCode, &failureMessage,
		&review.CreatedAt, &settledAt)
	if err != nil {
		return TurnReview{}, err
	}
	if err := json.Unmarshal(looseEndIDs, &review.LooseEndIDs); err != nil {
		return TurnReview{}, fmt.Errorf("turn review %d: loose_end_ids: %w", review.seq, err)
	}
	review.ID = postgresstorage.FormatRecordID(TurnReviewIDPrefix, review.seq)
	review.Failure = failureOf(failureCode, failureMessage)
	if settledAt.Valid {
		review.SettledAt = &settledAt.Time
	}
	review.Findings = []Finding{}
	return review, nil
}

// CreateTurnReview records a review of a finished turn. created is false when
// that turn already has one, which is then left as it is.
func (s *Store) CreateTurnReview(review NewTurnReview) (TurnReview, bool, error) {
	looseEndIDs := review.LooseEndIDs
	if looseEndIDs == nil {
		looseEndIDs = []string{}
	}
	encoded, err := json.Marshal(looseEndIDs)
	if err != nil {
		return TurnReview{}, false, err
	}
	created, err := scanTurnReview(s.db.QueryRow(`
		INSERT INTO turn_reviews (session_id, turn_id, result_event_id, turn_ended_at, follow_up_event_id, loose_end_ids, state)
		VALUES ($1, $2, $3, $4, $5, $6, 'reviewing')
		ON CONFLICT (result_event_id) DO NOTHING
		RETURNING `+turnReviewColumns,
		review.SessionID, review.TurnID, review.ResultEventID, review.TurnEndedAt.UTC(), review.FollowUpEventID, encoded))
	if errors.Is(err, sql.ErrNoRows) {
		return TurnReview{}, false, nil
	}
	if err != nil {
		return TurnReview{}, false, err
	}
	return created, true, nil
}

// SetTurnReviewOperation records the operation that runs a review.
func (s *Store) SetTurnReviewOperation(review TurnReview, operationID string) error {
	return expectOneRow(s.db.Exec(`UPDATE turn_reviews SET operation_id = $2 WHERE seq = $1 AND state = 'reviewing'`, review.seq, operationID))
}

// FailTurnReview settles a review that is still reviewing as failed.
func (s *Store) FailTurnReview(review TurnReview, failure Failure) error {
	return expectOneRow(s.db.Exec(`
		UPDATE turn_reviews SET state = 'failed', failure_code = $2, failure_message = $3, settled_at = now()
		WHERE seq = $1 AND state = 'reviewing'`, review.seq, failure.Code, failure.Message))
}

// CompleteTurnReview writes a review's findings and settles it as reviewed,
// in one transaction. ErrStateConflict means another reader settled it first.
func (s *Store) CompleteTurnReview(review TurnReview, findings []NewFinding) error {
	transaction, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer transaction.Rollback()
	var state TurnReviewState
	if err := transaction.QueryRow(`SELECT state FROM turn_reviews WHERE seq = $1 FOR UPDATE`, review.seq).Scan(&state); err != nil {
		return err
	}
	if state != TurnReviewReviewing {
		return ErrStateConflict
	}
	for _, finding := range findings {
		if _, err := transaction.Exec(`
			INSERT INTO turn_review_findings (turn_review_seq, session_id, evidence_kind, evidence_ref, failure_kind, reason, turn_ended_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			review.seq, review.SessionID, finding.EvidenceKind, finding.EvidenceRef, finding.FailureKind, finding.Reason, review.TurnEndedAt.UTC()); err != nil {
			return fmt.Errorf("finding on %s %s: %w", finding.EvidenceKind, finding.EvidenceRef, err)
		}
	}
	if _, err := transaction.Exec(`UPDATE turn_reviews SET state = 'reviewed', settled_at = now() WHERE seq = $1`, review.seq); err != nil {
		return err
	}
	return transaction.Commit()
}

// TurnReviewFilter selects turn reviews. The zero value selects every one.
type TurnReviewFilter struct {
	SessionID string
	State     TurnReviewState
	// Limit caps the reviews, newest first.
	Limit int
}

// ListTurnReviews answers the matching reviews, newest first, with their
// findings.
func (s *Store) ListTurnReviews(filter TurnReviewFilter) ([]TurnReview, error) {
	query := `SELECT ` + turnReviewColumns + ` FROM turn_reviews WHERE ($1 = '' OR session_id = $1) AND ($2 = '' OR state = $2) ORDER BY seq DESC LIMIT $3`
	rows, err := s.db.Query(query, filter.SessionID, string(filter.State), filter.Limit)
	if err != nil {
		return nil, err
	}
	reviews, err := collectTurnReviews(rows)
	if err != nil {
		return nil, err
	}
	return reviews, s.attachFindings(reviews)
}

// GetTurnReview answers one review with its findings.
func (s *Store) GetTurnReview(id string) (TurnReview, error) {
	seq, err := postgresstorage.ParseRecordID(TurnReviewIDPrefix, id)
	if err != nil {
		return TurnReview{}, ErrNotFound
	}
	review, err := scanTurnReview(s.db.QueryRow(`SELECT `+turnReviewColumns+` FROM turn_reviews WHERE seq = $1`, seq))
	if errors.Is(err, sql.ErrNoRows) {
		return TurnReview{}, ErrNotFound
	}
	if err != nil {
		return TurnReview{}, err
	}
	reviews := []TurnReview{review}
	if err := s.attachFindings(reviews); err != nil {
		return TurnReview{}, err
	}
	return reviews[0], nil
}

// ReviewingTurnReviews answers the reviews still waiting on their operation,
// oldest first.
func (s *Store) ReviewingTurnReviews(limit int) ([]TurnReview, error) {
	rows, err := s.db.Query(`SELECT `+turnReviewColumns+` FROM turn_reviews WHERE state = 'reviewing' ORDER BY seq LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	return collectTurnReviews(rows)
}

func collectTurnReviews(rows *sql.Rows) ([]TurnReview, error) {
	defer rows.Close()
	reviews := []TurnReview{}
	for rows.Next() {
		review, err := scanTurnReview(rows)
		if err != nil {
			return nil, err
		}
		reviews = append(reviews, review)
	}
	return reviews, rows.Err()
}

const findingColumns = `seq, turn_review_seq, session_id, evidence_kind, evidence_ref, failure_kind, reason, turn_ended_at`

func scanFinding(row rowScanner) (Finding, error) {
	var finding Finding
	var turnReviewSeq int64
	err := row.Scan(&finding.seq, &turnReviewSeq, &finding.SessionID, &finding.EvidenceKind, &finding.EvidenceRef,
		&finding.FailureKind, &finding.Reason, &finding.TurnEndedAt)
	finding.TurnReviewID = postgresstorage.FormatRecordID(TurnReviewIDPrefix, turnReviewSeq)
	return finding, err
}

func collectFindings(rows *sql.Rows) ([]Finding, error) {
	defer rows.Close()
	findings := []Finding{}
	for rows.Next() {
		finding, err := scanFinding(rows)
		if err != nil {
			return nil, err
		}
		findings = append(findings, finding)
	}
	return findings, rows.Err()
}

// attachFindings fills in each review's findings.
func (s *Store) attachFindings(reviews []TurnReview) error {
	if len(reviews) == 0 {
		return nil
	}
	seqs := make([]int64, 0, len(reviews))
	position := map[int64]int{}
	for index, review := range reviews {
		seqs = append(seqs, review.seq)
		position[review.seq] = index
	}
	rows, err := s.db.Query(`SELECT `+findingColumns+` FROM turn_review_findings WHERE turn_review_seq = ANY($1) ORDER BY seq`, seqs)
	if err != nil {
		return err
	}
	findings, err := collectFindings(rows)
	if err != nil {
		return err
	}
	for _, finding := range findings {
		seq, err := postgresstorage.ParseRecordID(TurnReviewIDPrefix, finding.TurnReviewID)
		if err != nil {
			return err
		}
		reviews[position[seq]].Findings = append(reviews[position[seq]].Findings, finding)
	}
	return nil
}

// LooseEndIDsUnderReview answers the session's loose ends that a review
// already judges or is judging. A failed review's loose ends are not among
// them, so the next turn's review takes them again.
func (s *Store) LooseEndIDsUnderReview(sessionID string) (map[string]bool, error) {
	rows, err := s.db.Query(`
		SELECT jsonb_array_elements_text(loose_end_ids) FROM turn_reviews
		WHERE session_id = $1 AND state <> 'failed'`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	underReview := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		underReview[id] = true
	}
	return underReview, rows.Err()
}

// EarliestTurnEndReviewed is the end of the oldest turn any review covers;
// found is false while there is no review.
func (s *Store) EarliestTurnEndReviewed() (time.Time, bool, error) {
	var earliest sql.NullTime
	if err := s.db.QueryRow(`SELECT min(turn_ended_at) FROM turn_reviews`).Scan(&earliest); err != nil {
		return time.Time{}, false, err
	}
	return earliest.Time, earliest.Valid, nil
}

// TurnReviewCounts is how many reviews of turns that ended in a window are in
// each state.
type TurnReviewCounts struct {
	Reviewed  int
	Reviewing int
	Failed    int
}

// CountTurnReviewsBetween counts the reviews of turns that ended in [from, to).
func (s *Store) CountTurnReviewsBetween(from, to time.Time) (TurnReviewCounts, error) {
	var counts TurnReviewCounts
	err := s.db.QueryRow(`
		SELECT count(*) FILTER (WHERE state = 'reviewed'), count(*) FILTER (WHERE state = 'reviewing'), count(*) FILTER (WHERE state = 'failed')
		FROM turn_reviews WHERE turn_ended_at >= $1 AND turn_ended_at < $2`, from.UTC(), to.UTC(),
	).Scan(&counts.Reviewed, &counts.Reviewing, &counts.Failed)
	return counts, err
}

// FindingsOfFailuresBetween answers every finding of a failure (any kind but
// none) on a turn that ended in [from, to), oldest first.
func (s *Store) FindingsOfFailuresBetween(from, to time.Time) ([]Finding, error) {
	rows, err := s.db.Query(`
		SELECT `+findingColumns+` FROM turn_review_findings
		WHERE failure_kind <> $1 AND turn_ended_at >= $2 AND turn_ended_at < $3
		ORDER BY turn_ended_at, seq`, string(FailureNone), from.UTC(), to.UTC())
	if err != nil {
		return nil, err
	}
	return collectFindings(rows)
}

// CountChatsWithFailureBetween counts the chats with at least one finding of
// kind on a turn that ended in [from, to).
func (s *Store) CountChatsWithFailureBetween(kind FailureKind, from, to time.Time) (int, error) {
	var count int
	err := s.db.QueryRow(`
		SELECT count(DISTINCT session_id) FROM turn_review_findings
		WHERE failure_kind = $1 AND turn_ended_at >= $2 AND turn_ended_at < $3`, string(kind), from.UTC(), to.UTC(),
	).Scan(&count)
	return count, err
}

// expectOneRow turns an UPDATE that matched no row into ErrStateConflict.
func expectOneRow(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return ErrStateConflict
	}
	return nil
}
