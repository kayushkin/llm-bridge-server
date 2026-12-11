package db

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"strings"
)

// BuiltinJobDefaults is what the server creates a built-in job with when no
// job runs its task yet: the task's own title, description and defaults.
type BuiltinJobDefaults struct {
	Task           string
	Name           string
	Description    string
	Schedule       string
	Enabled        bool
	TimeoutSeconds int
	// FormerTasks are the keys the task had before it was renamed. A built-in
	// job that names one becomes the task's job when no job names Task.
	FormerTasks []string
}

// BuiltinJobOutcome is what EnsureBuiltinJob did for one task.
//
//sumtype:decl
type BuiltinJobOutcome interface{ builtinJobOutcome() }

// BuiltinJobFound: a job already names the task, and was left as it is.
type BuiltinJobFound struct{ Job Job }

// BuiltinJobCreated: no job named the task and no shell job ran it, so the
// job was created with the task's defaults.
type BuiltinJobCreated struct{ Job Job }

// BuiltinJobAdopted: one shell job ran the task's command, and became the
// task's job in place, keeping its id, schedule, on/off, hold, timeout and
// runs. FormerCommand is the command it ran.
type BuiltinJobAdopted struct {
	Job           Job
	FormerCommand string
}

// BuiltinJobRenamed: the built-in job of a key the task had before it was
// renamed became the task's job in place, keeping its id, schedule, on/off,
// hold, timeout and runs. FormerTask is the key it named.
type BuiltinJobRenamed struct {
	Job        Job
	FormerTask string
}

// BuiltinJobMerged: several switched-on shell jobs ran the task's command,
// each with its own arguments, and the task takes a list of them. The first by
// id became the task's job in place, as BuiltinJobAdopted describes, and the
// others were switched off, each with a note in its description naming the
// job that runs it now. FormerCommands is what each ran, the kept job's first.
type BuiltinJobMerged struct {
	Job               Job
	SwitchedOffJobIDs []int64
	FormerCommands    []string
}

// BuiltinJobAmbiguous: several shell jobs run the task's command, so none was
// converted and the task has no job. MatchingJobIDs names them.
type BuiltinJobAmbiguous struct{ MatchingJobIDs []int64 }

// BuiltinJobSeedRefused: shell jobs ran the task's command, but the task could
// not keep what they passed it (an argument it does not understand, or two
// jobs that disagree), so nothing was written and the task has no job.
type BuiltinJobSeedRefused struct {
	MatchingJobIDs []int64
	Err            error
}

func (BuiltinJobFound) builtinJobOutcome()       {}
func (BuiltinJobCreated) builtinJobOutcome()     {}
func (BuiltinJobAdopted) builtinJobOutcome()     {}
func (BuiltinJobRenamed) builtinJobOutcome()     {}
func (BuiltinJobMerged) builtinJobOutcome()      {}
func (BuiltinJobAmbiguous) builtinJobOutcome()   {}
func (BuiltinJobSeedRefused) builtinJobOutcome() {}

// ShellJobAdoption says which shell jobs a task takes over and what it keeps
// of them.
type ShellJobAdoption struct {
	// Recognizes reports whether a shell job's command runs the task.
	Recognizes func(command string) bool
	// MergesMatchingJobs lets several matching jobs become the one job.
	MergesMatchingJobs bool
	// Seed, when set, keeps what the commands passed the task. It runs
	// before anything is written, and an error writes nothing.
	Seed func(commands []string) error
}

// ShellJobsToAdopt answers the shell jobs among jobs that run a task's
// command, as adoption.Recognizes reads a command, and whether the choice is
// ambiguous. When several match, the ones switched off are set aside if any
// is on, so a person settles the choice by switching off the extras. A task
// that merges takes every one left; any other task takes one, and more than
// one left is ambiguous, answered with every match.
func ShellJobsToAdopt(jobs []Job, adoption ShellJobAdoption) (toAdopt []Job, ambiguous bool) {
	var matching []Job
	for _, job := range jobs {
		if job.Type == DefaultJobType && adoption.Recognizes(job.Command) {
			matching = append(matching, job)
		}
	}
	if len(matching) < 2 {
		return matching, false
	}
	var switchedOn []Job
	for _, job := range matching {
		if job.Enabled {
			switchedOn = append(switchedOn, job)
		}
	}
	if adoption.MergesMatchingJobs {
		if len(switchedOn) > 0 {
			return switchedOn, false
		}
		return matching, false
	}
	if len(switchedOn) == 1 {
		return switchedOn, false
	}
	return matching, true
}

// EnsureBuiltinJob makes sure a job runs the task defaults names, in one
// transaction: a job that names the task already is left alone; else a
// built-in job that names one of the task's former keys is renamed to it;
// else the shell jobs that run its command (ShellJobsToAdopt) are converted
// in place, after adoption.Seed has kept their arguments; else, with no such
// job, one is created from defaults; when the choice is ambiguous or the
// seed is refused, nothing is written. Running it again changes nothing.
func (s *Store) EnsureBuiltinJob(defaults BuiltinJobDefaults, adoption ShellJobAdoption) (BuiltinJobOutcome, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, fmt.Errorf("built-in job %s: begin: %w", defaults.Task, err)
	}
	defer rollbackUnlessCommitted(tx)
	// No other writer may add or convert a job between the reads below and
	// the write that follows them.
	if _, err := tx.Exec(`LOCK TABLE jobs IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return nil, fmt.Errorf("built-in job %s: lock jobs: %w", defaults.Task, err)
	}
	existing, err := scanJob(tx.QueryRow(`SELECT `+jobColumns+` FROM jobs WHERE builtin_task = $1`, defaults.Task))
	if err == nil {
		return BuiltinJobFound{Job: existing}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("built-in job %s: read its job: %w", defaults.Task, err)
	}
	renamed, found, err := renameJobOfFormerTask(tx, defaults)
	if err != nil {
		return nil, fmt.Errorf("built-in job %s: %w", defaults.Task, err)
	}
	if found {
		if err := tx.Commit(); err != nil {
			return nil, fmt.Errorf("built-in job %s: commit: %w", defaults.Task, err)
		}
		return renamed, nil
	}
	shellJobs, err := listJobsWhere(tx, `type = $1`, DefaultJobType)
	if err != nil {
		return nil, fmt.Errorf("built-in job %s: read the shell jobs: %w", defaults.Task, err)
	}
	toAdopt, ambiguous := ShellJobsToAdopt(shellJobs, adoption)
	ids := make([]int64, 0, len(toAdopt))
	commands := make([]string, 0, len(toAdopt))
	for _, job := range toAdopt {
		ids = append(ids, job.ID)
		commands = append(commands, job.Command)
	}
	if ambiguous {
		return BuiltinJobAmbiguous{MatchingJobIDs: ids}, nil
	}
	if len(toAdopt) > 0 && adoption.Seed != nil {
		if err := adoption.Seed(commands); err != nil {
			return BuiltinJobSeedRefused{MatchingJobIDs: ids, Err: err}, nil
		}
	}
	var outcome BuiltinJobOutcome
	switch len(toAdopt) {
	case 0:
		created, err := insertJob(tx, Job{
			Name: defaults.Name, Description: defaults.Description, Schedule: defaults.Schedule,
			Type: JobTypeBuiltin, BuiltinTask: defaults.Task, TimeoutSecs: defaults.TimeoutSeconds, Enabled: defaults.Enabled,
		})
		if err != nil {
			return nil, fmt.Errorf("built-in job %s: create: %w", defaults.Task, err)
		}
		outcome = BuiltinJobCreated{Job: *created}
	case 1:
		adopted, err := adoptShellJob(tx, toAdopt[0], defaults)
		if err != nil {
			return nil, fmt.Errorf("built-in job %s: adopt shell job %d: %w", defaults.Task, toAdopt[0].ID, err)
		}
		outcome = BuiltinJobAdopted{Job: adopted, FormerCommand: toAdopt[0].Command}
	default:
		merged, err := mergeShellJobs(tx, toAdopt, defaults)
		if err != nil {
			return nil, fmt.Errorf("built-in job %s: merge shell jobs %v: %w", defaults.Task, ids, err)
		}
		outcome = BuiltinJobMerged{Job: merged, SwitchedOffJobIDs: ids[1:], FormerCommands: commands}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("built-in job %s: commit: %w", defaults.Task, err)
	}
	return outcome, nil
}

// renameJobOfFormerTask makes the built-in job of one of the task's former
// keys the task's own: builtin_task, name and description become the task's,
// and the description says which task the job ran before. found is false when
// no job names a former key.
func renameJobOfFormerTask(tx *sql.Tx, defaults BuiltinJobDefaults) (BuiltinJobRenamed, bool, error) {
	for _, former := range defaults.FormerTasks {
		job, err := scanJob(tx.QueryRow(`SELECT `+jobColumns+` FROM jobs WHERE builtin_task = $1`, former))
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return BuiltinJobRenamed{}, false, fmt.Errorf("read the job of former task %s: %w", former, err)
		}
		now := storedNow()
		note := strings.Join([]string{defaults.Description, "",
			fmt.Sprintf("Until %s this job ran task %s, named %q.", now.Format("2006-01-02"), former, job.Name)}, "\n")
		if _, err := tx.Exec(`UPDATE jobs SET builtin_task = $1, name = $2, description = $3, updated_at = $4 WHERE id = $5`,
			defaults.Task, defaults.Name, note, now, job.ID); err != nil {
			return BuiltinJobRenamed{}, false, fmt.Errorf("rename job %d from task %s: %w", job.ID, former, err)
		}
		renamed, err := scanJob(tx.QueryRow(`SELECT `+jobColumns+` FROM jobs WHERE id = $1`, job.ID))
		if err != nil {
			return BuiltinJobRenamed{}, false, fmt.Errorf("read job %d back: %w", job.ID, err)
		}
		return BuiltinJobRenamed{Job: renamed, FormerTask: former}, true, nil
	}
	return BuiltinJobRenamed{}, false, nil
}

// mergeShellJobs makes the first of jobs (the lowest id) the task's job and
// switches the rest off. The kept job's description records every command,
// and its timeout becomes the sum of theirs when each had one, since one run
// now does what each did; when any had none, the task's default applies.
func mergeShellJobs(tx *sql.Tx, jobs []Job, defaults BuiltinJobDefaults) (Job, error) {
	kept := jobs[0]
	totalTimeout := 0
	for _, job := range jobs {
		if job.TimeoutSecs <= 0 {
			totalTimeout = 0
			break
		}
		totalTimeout += job.TimeoutSecs
	}
	now := storedNow()
	var others []string
	for _, job := range jobs[1:] {
		others = append(others, fmt.Sprintf("Shell job %d ran: %s", job.ID, job.Command))
	}
	mergedDefaults := defaults
	mergedDefaults.Description = defaults.Description + "\n\nThis job also took over the switched-on shell jobs that ran the same task:\n" + strings.Join(others, "\n")
	adopted, err := adoptShellJob(tx, kept, mergedDefaults)
	if err != nil {
		return Job{}, fmt.Errorf("adopt shell job %d: %w", kept.ID, err)
	}
	if _, err := tx.Exec(`UPDATE jobs SET timeout_seconds = $1, updated_at = $2 WHERE id = $3`, totalTimeout, now, kept.ID); err != nil {
		return Job{}, fmt.Errorf("set the timeout of job %d: %w", kept.ID, err)
	}
	for _, job := range jobs[1:] {
		note := fmt.Sprintf("Switched off on %s: built-in job %d (%s) runs this now.", now.Format("2006-01-02"), kept.ID, defaults.Task)
		description := note
		if job.Description != "" {
			description = job.Description + "\n\n" + note
		}
		result, err := tx.Exec(`UPDATE jobs SET enabled = false, description = $1, updated_at = $2 WHERE id = $3 AND type = $4`,
			description, now, job.ID, DefaultJobType)
		if err != nil {
			return Job{}, fmt.Errorf("switch off job %d: %w", job.ID, err)
		}
		changed, err := result.RowsAffected()
		if err != nil {
			return Job{}, fmt.Errorf("counting the rows switching off job %d changed: %w", job.ID, err)
		}
		if changed != 1 {
			return Job{}, fmt.Errorf("switching off job %d changed %d rows, not one", job.ID, changed)
		}
	}
	adopted.TimeoutSecs = totalTimeout
	adopted.UpdatedAt = now
	return adopted, nil
}

// adoptShellJob converts job into the built-in job of defaults.Task: its
// name and description become the task's, its command is emptied, and the
// description keeps what it ran, so nothing a person wrote is lost.
func adoptShellJob(tx *sql.Tx, job Job, defaults BuiltinJobDefaults) (Job, error) {
	now := storedNow()
	note := []string{defaults.Description, "",
		fmt.Sprintf("Before %s this was a shell job, which ran:", now.Format("2006-01-02")), job.Command}
	if job.Description != "" {
		note = append(note, "", "Its description was: "+job.Description)
	}
	result, err := tx.Exec(`UPDATE jobs SET type = $1, builtin_task = $2, command = '', name = $3, description = $4, updated_at = $5 WHERE id = $6`,
		JobTypeBuiltin, defaults.Task, defaults.Name, strings.Join(note, "\n"), now, job.ID)
	if err != nil {
		return Job{}, err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return Job{}, fmt.Errorf("counting the rows the adoption changed: %w", err)
	}
	if changed != 1 {
		return Job{}, fmt.Errorf("the adoption changed %d rows, not one", changed)
	}
	return scanJob(tx.QueryRow(`SELECT `+jobColumns+` FROM jobs WHERE id = $1`, job.ID))
}

// listJobsWhere answers the jobs condition selects, by id.
func listJobsWhere(tx *sql.Tx, condition string, arguments ...any) ([]Job, error) {
	rows, err := tx.Query(`SELECT `+jobColumns+` FROM jobs WHERE `+condition+` ORDER BY id`, arguments...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var jobs []Job
	for rows.Next() {
		job, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}

// rollbackUnlessCommitted ends tx when its function returns early. After a
// commit the rollback has nothing to undo and its error says so.
func rollbackUnlessCommitted(tx *sql.Tx) {
	if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
		log.Printf("scheduler: ERROR rolling back: %v", err)
	}
}
