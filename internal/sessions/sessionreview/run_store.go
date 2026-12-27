package sessionreview

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/kayushkin/llm-bridge-server/postgresstorage"
)

// ReviewRun is one grouping of every finding in a window by failure kind,
// and of the time the window's sessions wasted by kind of waste.
type ReviewRun struct {
	ID          string    `json:"id"`
	WindowStart time.Time `json:"window_start"`
	WindowEnd   time.Time `json:"window_end"`
	// ChatsInWindow is the chats with at least one brief revision in the
	// window: those a failure could have been found in.
	ChatsInWindow    int            `json:"chats_in_window"`
	ReviewsReviewed  int            `json:"reviews_reviewed"`
	ReviewsReviewing int            `json:"reviews_reviewing"`
	ReviewsFailed    int            `json:"reviews_failed"`
	StartedBy        string         `json:"started_by"`
	CreatedAt        time.Time      `json:"created_at"`
	Groups           []FailureGroup `json:"groups"`
	// TimeWindowStart and TimeWindowEnd are the whole UTC days the time
	// waste groups cover: from the day the window starts through the day it
	// ends.
	TimeWindowStart time.Time `json:"time_window_start"`
	TimeWindowEnd   time.Time `json:"time_window_end"`
	// TimeWasteGroups is the window's wasted time by kind and key, the most
	// seconds first.
	TimeWasteGroups []TimeWasteGroup `json:"time_waste_groups"`

	seq int64
}

// FailureGroup is the findings of one failure kind in one run.
type FailureGroup struct {
	ID           string      `json:"id"`
	ReviewRunID  string      `json:"review_run_id"`
	FailureKind  FailureKind `json:"failure_kind"`
	ChatCount    int         `json:"chat_count"`
	FindingCount int         `json:"finding_count"`
	// ChangeProposalID is the proposal this group started, or the open one
	// for its kind that already covered it; absent when it led to none.
	ChangeProposalID string    `json:"change_proposal_id,omitempty"`
	Members          []Finding `json:"members,omitempty"`

	seq int64
}

// NewReviewRun is a run to record.
type NewReviewRun struct {
	WindowStart   time.Time
	WindowEnd     time.Time
	ChatsInWindow int
	Reviews       TurnReviewCounts
	StartedBy     string
}

// NewFailureGroup is one group of a run to record, with the findings in it.
type NewFailureGroup struct {
	FailureKind FailureKind
	ChatCount   int
	Members     []Finding
}

// CreateReviewRun records a run, its failure groups and its time waste groups
// in one transaction.
func (s *Store) CreateReviewRun(run NewReviewRun, groups []NewFailureGroup, timeGroups []NewTimeWasteGroup) (ReviewRun, error) {
	transaction, err := s.db.Begin()
	if err != nil {
		return ReviewRun{}, err
	}
	defer transaction.Rollback()
	created := ReviewRun{WindowStart: run.WindowStart.UTC(), WindowEnd: run.WindowEnd.UTC(), ChatsInWindow: run.ChatsInWindow,
		ReviewsReviewed: run.Reviews.Reviewed, ReviewsReviewing: run.Reviews.Reviewing, ReviewsFailed: run.Reviews.Failed,
		StartedBy: run.StartedBy, Groups: []FailureGroup{}, TimeWasteGroups: []TimeWasteGroup{}}
	err = transaction.QueryRow(`
		INSERT INTO review_runs (window_start, window_end, chats_in_window, reviews_reviewed, reviews_reviewing, reviews_failed, started_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING seq, created_at`,
		created.WindowStart, created.WindowEnd, created.ChatsInWindow, created.ReviewsReviewed, created.ReviewsReviewing,
		created.ReviewsFailed, created.StartedBy,
	).Scan(&created.seq, &created.CreatedAt)
	if err != nil {
		return ReviewRun{}, err
	}
	created.ID = postgresstorage.FormatRecordID(ReviewRunIDPrefix, created.seq)
	created.TimeWindowStart, created.TimeWindowEnd = timeWindowOf(created.WindowStart, created.WindowEnd)
	for _, group := range groups {
		createdGroup := FailureGroup{ReviewRunID: created.ID, FailureKind: group.FailureKind, ChatCount: group.ChatCount,
			FindingCount: len(group.Members), Members: group.Members}
		err := transaction.QueryRow(`
			INSERT INTO failure_groups (review_run_seq, failure_kind, chat_count, finding_count) VALUES ($1, $2, $3, $4) RETURNING seq`,
			created.seq, group.FailureKind, group.ChatCount, len(group.Members),
		).Scan(&createdGroup.seq)
		if err != nil {
			return ReviewRun{}, err
		}
		createdGroup.ID = postgresstorage.FormatRecordID(FailureGroupIDPrefix, createdGroup.seq)
		for _, member := range group.Members {
			if _, err := transaction.Exec(`INSERT INTO failure_group_members (failure_group_seq, finding_seq) VALUES ($1, $2)`,
				createdGroup.seq, member.seq); err != nil {
				return ReviewRun{}, err
			}
		}
		created.Groups = append(created.Groups, createdGroup)
	}
	for _, group := range timeGroups {
		createdGroup, err := insertTimeWasteGroup(transaction, created.seq, created.ID, group)
		if err != nil {
			return ReviewRun{}, fmt.Errorf("time waste group %s: %w", group.WasteKind, err)
		}
		created.TimeWasteGroups = append(created.TimeWasteGroups, createdGroup)
	}
	return created, transaction.Commit()
}

// SetFailureGroupProposal records the proposal a group started or was
// covered by.
func (s *Store) SetFailureGroupProposal(group FailureGroup, proposal ChangeProposal) error {
	return expectOneRow(s.db.Exec(`UPDATE failure_groups SET change_proposal_seq = $2 WHERE seq = $1`, group.seq, proposal.seq))
}

const reviewRunColumns = `seq, window_start, window_end, chats_in_window, reviews_reviewed, reviews_reviewing, reviews_failed, started_by, created_at`

func scanReviewRun(row rowScanner) (ReviewRun, error) {
	var run ReviewRun
	err := row.Scan(&run.seq, &run.WindowStart, &run.WindowEnd, &run.ChatsInWindow, &run.ReviewsReviewed,
		&run.ReviewsReviewing, &run.ReviewsFailed, &run.StartedBy, &run.CreatedAt)
	run.ID = postgresstorage.FormatRecordID(ReviewRunIDPrefix, run.seq)
	run.TimeWindowStart, run.TimeWindowEnd = timeWindowOf(run.WindowStart, run.WindowEnd)
	run.Groups = []FailureGroup{}
	run.TimeWasteGroups = []TimeWasteGroup{}
	return run, err
}

// GetReviewRun answers one run with its groups and each group's findings.
func (s *Store) GetReviewRun(id string) (ReviewRun, error) {
	seq, err := postgresstorage.ParseRecordID(ReviewRunIDPrefix, id)
	if err != nil {
		return ReviewRun{}, ErrNotFound
	}
	run, err := scanReviewRun(s.db.QueryRow(`SELECT `+reviewRunColumns+` FROM review_runs WHERE seq = $1`, seq))
	if errors.Is(err, sql.ErrNoRows) {
		return ReviewRun{}, ErrNotFound
	}
	if err != nil {
		return ReviewRun{}, err
	}
	runs := []ReviewRun{run}
	if err := s.attachGroups(runs); err != nil {
		return ReviewRun{}, err
	}
	if err := s.attachTimeWasteGroups(runs, true); err != nil {
		return ReviewRun{}, err
	}
	for index := range runs[0].Groups {
		group := &runs[0].Groups[index]
		rows, err := s.db.Query(`
			SELECT `+prefixedFindingColumns+` FROM turn_review_findings finding
			JOIN failure_group_members member ON member.finding_seq = finding.seq
			WHERE member.failure_group_seq = $1 ORDER BY finding.turn_ended_at, finding.seq`, group.seq)
		if err != nil {
			return ReviewRun{}, err
		}
		if group.Members, err = collectFindings(rows); err != nil {
			return ReviewRun{}, err
		}
	}
	return runs[0], nil
}

const prefixedFindingColumns = `finding.seq, finding.turn_review_seq, finding.session_id, finding.evidence_kind, finding.evidence_ref,
	finding.failure_kind, finding.reason, finding.turn_ended_at`

// ListReviewRuns answers the newest runs with their groups, without members
// or evidence.
func (s *Store) ListReviewRuns(limit int) ([]ReviewRun, error) {
	rows, err := s.db.Query(`SELECT `+reviewRunColumns+` FROM review_runs ORDER BY seq DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	runs := []ReviewRun{}
	for rows.Next() {
		run, err := scanReviewRun(rows)
		if err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := s.attachGroups(runs); err != nil {
		return nil, err
	}
	return runs, s.attachTimeWasteGroups(runs, false)
}

// attachGroups fills in each run's groups, the most chats first.
func (s *Store) attachGroups(runs []ReviewRun) error {
	if len(runs) == 0 {
		return nil
	}
	seqs := make([]int64, 0, len(runs))
	position := map[int64]int{}
	for index, run := range runs {
		seqs = append(seqs, run.seq)
		position[run.seq] = index
	}
	rows, err := s.db.Query(`
		SELECT seq, review_run_seq, failure_kind, chat_count, finding_count, change_proposal_seq FROM failure_groups
		WHERE review_run_seq = ANY($1) ORDER BY chat_count DESC, finding_count DESC, seq`, seqs)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var group FailureGroup
		var runSeq, proposalSeq int64
		if err := rows.Scan(&group.seq, &runSeq, &group.FailureKind, &group.ChatCount, &group.FindingCount, &proposalSeq); err != nil {
			return err
		}
		group.ID = postgresstorage.FormatRecordID(FailureGroupIDPrefix, group.seq)
		group.ReviewRunID = postgresstorage.FormatRecordID(ReviewRunIDPrefix, runSeq)
		if proposalSeq != 0 {
			group.ChangeProposalID = postgresstorage.FormatRecordID(ChangeProposalIDPrefix, proposalSeq)
		}
		runs[position[runSeq]].Groups = append(runs[position[runSeq]].Groups, group)
	}
	return rows.Err()
}
