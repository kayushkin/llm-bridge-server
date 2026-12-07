package api

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/db"
)

// A job's reference id is its row id written the way every store here writes
// one, scheduler_job_000076, so that text naming a job can say which job and a
// chat can draw it as a chip. A bare number cannot be told from any other.
var jobReferencePattern = regexp.MustCompile(`^scheduler_job_(\d{6,})$`)

// JobReferenceID is the reference id of job id.
func JobReferenceID(id int64) string { return fmt.Sprintf("scheduler_job_%06d", id) }

// JobReferenceRecentRuns is how many of a job's newest runs its reference
// answer carries: the strip a chat's job sticker draws.
const JobReferenceRecentRuns = 14

// JobReference is what GET /api/job-references/{reference} answers: the job,
// its reference id, how its newest runs went, without their output, and when
// this server will next start it.
type JobReference struct {
	// Its fields sit at the top of the answer, as encoding/json writes an
	// embedded struct; the tag has tygo render that as `extends`.
	db.Job      `tstype:",extends"`
	ReferenceID string `json:"reference_id"`
	// LastRun is RecentRuns' first, kept as its own field because
	// reference-store's summary names `last_run.status`.
	LastRun *db.RunHeader `json:"last_run"`
	// RecentRuns is the newest JobReferenceRecentRuns runs, newest first.
	RecentRuns []db.RunHeader `json:"recent_runs"`
	// NextRunAt is null when nothing will start the job on a schedule
	// (cron.Scheduler.NextRunAt says when that is).
	NextRunAt *time.Time `json:"next_run_at"`
}

// ErrNotAJobReference is a reference that is not scheduler_job_ and a
// number.
var ErrNotAJobReference = errors.New("not a job reference")

// JobReferenceOf reads the job a reference id names, with its newest runs
// and its next run.
func (s *Server) JobReferenceOf(reference string) (JobReference, error) {
	found := jobReferencePattern.FindStringSubmatch(reference)
	if found == nil {
		return JobReference{}, fmt.Errorf("%w: a job reference is scheduler_job_ and at least six digits", ErrNotAJobReference)
	}
	id, err := strconv.ParseInt(found[1], 10, 64)
	if err != nil {
		return JobReference{}, fmt.Errorf("%w: the job reference's number is too large", ErrNotAJobReference)
	}
	job, err := s.store.GetJob(id)
	if errors.Is(err, sql.ErrNoRows) {
		return JobReference{}, ErrJobNotFound
	}
	if err != nil {
		return JobReference{}, fmt.Errorf("failed to get job: %w", err)
	}
	recentRuns, err := s.store.RecentRunHeaders(id, JobReferenceRecentRuns)
	if err != nil {
		return JobReference{}, fmt.Errorf("failed to get the job's newest runs: %w", err)
	}
	answer := JobReference{Job: *job, ReferenceID: JobReferenceID(id), RecentRuns: recentRuns}
	if len(recentRuns) > 0 {
		answer.LastRun = &recentRuns[0]
	}
	if next, scheduled := s.scheduler.NextRunAt(*job, time.Now()); scheduled {
		answer.NextRunAt = &next
	}
	return answer, nil
}

// handleJobReference looks a job up by its reference id, for reference-store.
func (s *Server) handleJobReference(w http.ResponseWriter, r *http.Request) {
	reference := r.PathValue("reference")
	answer, err := s.JobReferenceOf(reference)
	switch {
	case errors.Is(err, ErrNotAJobReference):
		writeError(w, 400, strings.TrimPrefix(err.Error(), ErrNotAJobReference.Error()+": "), reference)
	case errors.Is(err, ErrJobNotFound):
		writeError(w, 404, "job not found", "")
	case err != nil:
		message, details, _ := strings.Cut(err.Error(), ": ")
		writeError(w, 500, message, details)
	default:
		writeJSON(w, answer)
	}
}
