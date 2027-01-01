package sessionreview

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/kayushkin/llm-bridge-server/postgresstorage"
)

// The time lens's records: each session's time profile with its slices,
// steps and silences, the repository folders the profiler has seen, and the
// time waste groups of each review run.

// TimeWasteGroupIDPrefix is the type part of a time waste group's public id:
// time_waste_group_000001.
const TimeWasteGroupIDPrefix = "time_waste_group"

// ProfileExclusion is why a session's profile holds no time.
type ProfileExclusion string

const (
	ProfileIncluded ProfileExclusion = ""
	// ProfileExcludedHarnessSubagent is a harness subagent: it runs inside
	// its parent's process, and the parent's profile counts the wait for it
	// as one subagent step.
	ProfileExcludedHarnessSubagent ProfileExclusion = "harness_subagent"
	// ProfileExcludedNoStatusEvents is a session whose events carry no
	// status, so nothing times its steps or states.
	ProfileExcludedNoStatusEvents ProfileExclusion = "no_status_events"
	// ProfileExcludedSessionUnknown is a session the bridge keeps no row for.
	ProfileExcludedSessionUnknown ProfileExclusion = "session_unknown"
)

// StoredTimeProfile is one session's profile as the store keeps it.
type StoredTimeProfile struct {
	SessionTimeProfile `tstype:",extends"`
	InstanceID         string
	// SessionLastActive is the session's last activity as listed before its
	// events were read.
	SessionLastActive time.Time
	ExcludedReason    ProfileExclusion
}

// ProfileMark is how far a stored profile read its session.
type ProfileMark struct {
	SessionLastActive time.Time
	ProfiledAt        time.Time
}

// ProfileMarksOf answers the marks of the stored profiles of the sessions
// named, by session id.
func (s *Store) ProfileMarksOf(sessionIDs []string) (map[string]ProfileMark, error) {
	marks := map[string]ProfileMark{}
	if len(sessionIDs) == 0 {
		return marks, nil
	}
	rows, err := s.db.Query(`SELECT session_id, session_last_active, profiled_at FROM session_time_profiles WHERE session_id = ANY($1)`, sessionIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var sessionID string
		var mark ProfileMark
		if err := rows.Scan(&sessionID, &mark.SessionLastActive, &mark.ProfiledAt); err != nil {
			return nil, err
		}
		marks[sessionID] = mark
	}
	return marks, rows.Err()
}

// ReplaceTimeProfile writes a session's profile in one transaction, in place
// of the one before and its slices, steps and silences.
func (s *Store) ReplaceTimeProfile(profile StoredTimeProfile) error {
	transaction, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer transaction.Rollback()
	if _, err := transaction.Exec(`DELETE FROM session_time_profiles WHERE session_id = $1`, profile.SessionID); err != nil {
		return err
	}
	if _, err := transaction.Exec(`
		INSERT INTO session_time_profiles (session_id, profiled_through_event_id, session_last_active, machine_id, instance_id, harness,
			repository_id, first_event_at, last_event_at, status_event_count, excluded_reason)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
		profile.SessionID, profile.ProfiledThroughEventID, profile.SessionLastActive.UTC(), profile.MachineID, profile.InstanceID,
		profile.Harness, profile.RepositoryID, nullableTime(profile.FirstEventAt), nullableTime(profile.LastEventAt),
		profile.StatusEventCount, string(profile.ExcludedReason)); err != nil {
		return fmt.Errorf("profile of %s: %w", profile.SessionID, err)
	}
	if err := insertSlices(transaction, profile.SessionID, profile.Slices); err != nil {
		return fmt.Errorf("slices of %s: %w", profile.SessionID, err)
	}
	if err := insertSteps(transaction, profile.SessionID, profile.Steps); err != nil {
		return fmt.Errorf("steps of %s: %w", profile.SessionID, err)
	}
	if err := insertSilences(transaction, profile.SessionID, profile.Silences); err != nil {
		return fmt.Errorf("silences of %s: %w", profile.SessionID, err)
	}
	return transaction.Commit()
}

func nullableTime(at time.Time) any {
	if at.IsZero() {
		return nil
	}
	return at.UTC()
}

const dayLayout = "2006-01-02"

func insertSlices(transaction *sql.Tx, sessionID string, slices []TimeSlice) error {
	if len(slices) == 0 {
		return nil
	}
	days, measures, categories := make([]string, len(slices)), make([]string, len(slices)), make([]string, len(slices))
	repositoryIDs, seconds := make([]int64, len(slices)), make([]float64, len(slices))
	for index, slice := range slices {
		days[index], measures[index], categories[index] = slice.Day.UTC().Format(dayLayout), string(slice.Measure), slice.Category
		repositoryIDs[index], seconds[index] = slice.RepositoryID, slice.Seconds
	}
	_, err := transaction.Exec(`
		INSERT INTO session_time_slices (session_id, day, measure, category, repository_id, seconds)
		SELECT $1, day::date, measure, category, repository_id, seconds
		FROM unnest($2::text[], $3::text[], $4::text[], $5::bigint[], $6::double precision[]) AS slice (day, measure, category, repository_id, seconds)`,
		sessionID, days, measures, categories, repositoryIDs, seconds)
	return err
}

func insertSteps(transaction *sql.Tx, sessionID string, steps []TimeStep) error {
	if len(steps) == 0 {
		return nil
	}
	count := len(steps)
	toolIDs, toolNames, kinds, labels, digests, names, endings, repeats := make([]string, count), make([]string, count), make([]string, count),
		make([]string, count), make([]string, count), make([]string, count), make([]string, count), make([]string, count)
	inBackground, startedAt, endedAt, repositoryIDs := make([]bool, count), make([]time.Time, count), make([]time.Time, count), make([]int64, count)
	for index, step := range steps {
		toolIDs[index], toolNames[index], kinds[index], labels[index] = step.ToolID, step.ToolName, string(step.Kind), step.Label
		digests[index], names[index], endings[index], repeats[index] = step.CommandDigest, step.CommandName, string(step.EndedAs), step.RepeatsToolID
		inBackground[index], startedAt[index], endedAt[index], repositoryIDs[index] = step.InBackground, step.StartedAt.UTC(), step.EndedAt.UTC(), step.RepositoryID
	}
	_, err := transaction.Exec(`
		INSERT INTO session_time_steps (session_id, tool_id, tool_name, kind, in_background, started_at, ended_at, repository_id, label,
			command_digest, command_name, ended_as, repeats_tool_id)
		SELECT $1, tool_id, tool_name, kind, in_background, started_at, ended_at, repository_id, label, command_digest, command_name, ended_as, repeats_tool_id
		FROM unnest($2::text[], $3::text[], $4::text[], $5::boolean[], $6::timestamptz[], $7::timestamptz[], $8::bigint[], $9::text[],
			$10::text[], $11::text[], $12::text[], $13::text[])
			AS step (tool_id, tool_name, kind, in_background, started_at, ended_at, repository_id, label, command_digest, command_name, ended_as, repeats_tool_id)`,
		sessionID, toolIDs, toolNames, kinds, inBackground, startedAt, endedAt, repositoryIDs, labels, digests, names, endings, repeats)
	return err
}

func insertSilences(transaction *sql.Tx, sessionID string, silences []Silence) error {
	if len(silences) == 0 {
		return nil
	}
	startedAt, endedAt, states := make([]time.Time, len(silences)), make([]time.Time, len(silences)), make([]string, len(silences))
	for index, silence := range silences {
		startedAt[index], endedAt[index], states[index] = silence.StartedAt.UTC(), silence.EndedAt.UTC(), silence.State
	}
	_, err := transaction.Exec(`
		INSERT INTO session_time_silences (session_id, started_at, ended_at, state)
		SELECT $1, started_at, ended_at, state FROM unnest($2::timestamptz[], $3::timestamptz[], $4::text[]) AS silence (started_at, ended_at, state)`,
		sessionID, startedAt, endedAt, states)
	return err
}

// ProfiledSession is the facts of one profiled session as a window's reads
// carry them.
type ProfiledSession struct {
	SessionID    string
	MachineID    string
	Harness      string
	RepositoryID int64
}

// WindowSlice is one stored slice with its session's facts.
type WindowSlice struct {
	ProfiledSession `tstype:",extends"`
	TimeSlice       `tstype:",extends"`
}

// WindowStep is one stored step with its session's facts.
type WindowStep struct {
	ProfiledSession `tstype:",extends"`
	TimeStep        `tstype:",extends"`
}

// WindowSilence is one stored silence with its session's facts.
type WindowSilence struct {
	ProfiledSession `tstype:",extends"`
	Silence         `tstype:",extends"`
}

// TimeSlicesOfDays answers every slice of the UTC days from firstDay up to,
// not including, endDay.
func (s *Store) TimeSlicesOfDays(firstDay, endDay time.Time) ([]WindowSlice, error) {
	rows, err := s.db.Query(`
		SELECT profile.session_id, profile.machine_id, profile.harness, profile.repository_id,
			slice.day, slice.measure, slice.category, slice.repository_id, slice.seconds
		FROM session_time_slices slice JOIN session_time_profiles profile ON profile.session_id = slice.session_id
		WHERE slice.day >= $1::date AND slice.day < $2::date
		ORDER BY slice.day, profile.session_id, slice.measure, slice.category, slice.repository_id`,
		firstDay.UTC().Format(dayLayout), endDay.UTC().Format(dayLayout))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	slices := []WindowSlice{}
	for rows.Next() {
		var slice WindowSlice
		var measure string
		if err := rows.Scan(&slice.SessionID, &slice.MachineID, &slice.Harness, &slice.ProfiledSession.RepositoryID,
			&slice.Day, &measure, &slice.Category, &slice.TimeSlice.RepositoryID, &slice.Seconds); err != nil {
			return nil, err
		}
		slice.Day = slice.Day.UTC()
		slice.Measure = SliceMeasure(measure)
		slices = append(slices, slice)
	}
	return slices, rows.Err()
}

// TimeStepsStartedBetween answers every stored step that started in
// [from, to), oldest first.
func (s *Store) TimeStepsStartedBetween(from, to time.Time) ([]WindowStep, error) {
	rows, err := s.db.Query(`
		SELECT profile.session_id, profile.machine_id, profile.harness, profile.repository_id,
			step.tool_id, step.tool_name, step.kind, step.in_background, step.started_at, step.ended_at, step.repository_id, step.label,
			step.command_digest, step.command_name, step.ended_as, step.repeats_tool_id
		FROM session_time_steps step JOIN session_time_profiles profile ON profile.session_id = step.session_id
		WHERE step.started_at >= $1 AND step.started_at < $2
		ORDER BY step.started_at, step.session_id, step.tool_id`, from.UTC(), to.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	steps := []WindowStep{}
	for rows.Next() {
		var step WindowStep
		var kind, endedAs string
		if err := rows.Scan(&step.SessionID, &step.MachineID, &step.Harness, &step.ProfiledSession.RepositoryID,
			&step.ToolID, &step.ToolName, &kind, &step.InBackground, &step.StartedAt, &step.EndedAt, &step.TimeStep.RepositoryID, &step.Label,
			&step.CommandDigest, &step.CommandName, &endedAs, &step.RepeatsToolID); err != nil {
			return nil, err
		}
		step.Kind, step.EndedAs = StepKind(kind), StepEnding(endedAs)
		step.StartedAt, step.EndedAt = step.StartedAt.UTC(), step.EndedAt.UTC()
		steps = append(steps, step)
	}
	return steps, rows.Err()
}

// TimeSilencesStartedBetween answers every stored silence that started in
// [from, to), oldest first.
func (s *Store) TimeSilencesStartedBetween(from, to time.Time) ([]WindowSilence, error) {
	rows, err := s.db.Query(`
		SELECT profile.session_id, profile.machine_id, profile.harness, profile.repository_id, silence.started_at, silence.ended_at, silence.state
		FROM session_time_silences silence JOIN session_time_profiles profile ON profile.session_id = silence.session_id
		WHERE silence.started_at >= $1 AND silence.started_at < $2
		ORDER BY silence.started_at, silence.session_id`, from.UTC(), to.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	silences := []WindowSilence{}
	for rows.Next() {
		var silence WindowSilence
		if err := rows.Scan(&silence.SessionID, &silence.MachineID, &silence.Harness, &silence.RepositoryID,
			&silence.StartedAt, &silence.EndedAt, &silence.State); err != nil {
			return nil, err
		}
		silence.StartedAt, silence.EndedAt = silence.StartedAt.UTC(), silence.EndedAt.UTC()
		silences = append(silences, silence)
	}
	return silences, rows.Err()
}

// ProfileCounts is how many sessions active in a window have a profile, by
// why each was left out ("" for those that were not).
type ProfileCounts map[ProfileExclusion]int

// CountProfilesActiveBetween counts the profiles of sessions active in
// [from, to), by exclusion: a profile that holds time by its events' span,
// and one left out, whose events were not all read, by its last activity.
func (s *Store) CountProfilesActiveBetween(from, to time.Time) (ProfileCounts, error) {
	rows, err := s.db.Query(`
		SELECT excluded_reason, count(*) FROM session_time_profiles
		WHERE (excluded_reason = '' AND last_event_at >= $1 AND first_event_at < $2)
		   OR (excluded_reason <> '' AND session_last_active >= $1 AND session_last_active < $2)
		GROUP BY excluded_reason`, from.UTC(), to.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := ProfileCounts{}
	for rows.Next() {
		var reason string
		var count int
		if err := rows.Scan(&reason, &count); err != nil {
			return nil, err
		}
		counts[ProfileExclusion(reason)] = count
	}
	return counts, rows.Err()
}

// EarliestProfiledEventAt is the first event of the oldest session with a
// profile that holds time; found is false while there is none.
func (s *Store) EarliestProfiledEventAt() (time.Time, bool, error) {
	var earliest sql.NullTime
	if err := s.db.QueryRow(`SELECT min(first_event_at) FROM session_time_profiles WHERE excluded_reason = ''`).Scan(&earliest); err != nil {
		return time.Time{}, false, err
	}
	return earliest.Time.UTC(), earliest.Valid, nil
}

// RememberRepositoryFolders records the folders a machine reports now, or
// updates when each was last seen and the repository it matched.
func (s *Store) RememberRepositoryFolders(folders []RepositoryFolder, seenAt time.Time) error {
	if len(folders) == 0 {
		return nil
	}
	machineIDs, paths, repositoryIDs := make([]string, len(folders)), make([]string, len(folders)), make([]int64, len(folders))
	for index, folder := range folders {
		machineIDs[index], paths[index], repositoryIDs[index] = folder.MachineID, folder.Path, folder.RepositoryID
	}
	_, err := s.db.Exec(`
		INSERT INTO repository_folders_seen (machine_id, path, repository_id, first_seen_at, last_seen_at)
		SELECT DISTINCT ON (machine_id, path) machine_id, path, repository_id, $4, $4
		FROM unnest($1::text[], $2::text[], $3::bigint[]) AS folder (machine_id, path, repository_id)
		ORDER BY machine_id, path
		ON CONFLICT (machine_id, path) DO UPDATE SET repository_id = excluded.repository_id, last_seen_at = excluded.last_seen_at`,
		machineIDs, paths, repositoryIDs, seenAt.UTC())
	return err
}

// RepositoryFoldersSeen answers every folder ever recorded.
func (s *Store) RepositoryFoldersSeen() ([]RepositoryFolder, error) {
	rows, err := s.db.Query(`SELECT machine_id, path, repository_id FROM repository_folders_seen ORDER BY machine_id, path`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	folders := []RepositoryFolder{}
	for rows.Next() {
		var folder RepositoryFolder
		if err := rows.Scan(&folder.MachineID, &folder.Path, &folder.RepositoryID); err != nil {
			return nil, err
		}
		folders = append(folders, folder)
	}
	return folders, rows.Err()
}

// TimeWasteKey is what one time waste group counts: a kind of wasted time for
// one command of a repository (with the step kind for a slow step), a
// repository, a machine or a harness.
type TimeWasteKey struct {
	WasteKind    WasteKind `json:"waste_kind"`
	RepositoryID int64     `json:"repository_id,omitempty"`
	StepKind     StepKind  `json:"step_kind,omitempty"`
	// CommandName is the command, as a step's command_name; empty for the
	// steps of the repository that have none, and for a kind that is not
	// counted per command.
	CommandName string `json:"command_name,omitempty"`
	MachineID   string `json:"machine_id,omitempty"`
	Harness     string `json:"harness,omitempty"`
}

// TimeWasteGroup is the wasted time of one key in one run.
type TimeWasteGroup struct {
	ID           string `json:"id"`
	ReviewRunID  string `json:"review_run_id"`
	TimeWasteKey `tstype:",extends"`
	// RepositoryName and MachineName name the key's repository and machine
	// for display, read when the group is answered.
	RepositoryName string  `json:"repository_name,omitempty"`
	MachineName    string  `json:"machine_name,omitempty"`
	Seconds        float64 `json:"seconds"`
	// SessionCount is the sessions that each lost at least the kind's
	// per-session minimum.
	SessionCount int `json:"session_count"`
	// EarnsProposal is whether the group passed its kind's bar when the run
	// counted it.
	EarnsProposal bool `json:"earns_proposal"`
	// ChangeProposalID is the proposal this group started, or the standing
	// one for its key that already covered it; absent when it led to none.
	ChangeProposalID string `json:"change_proposal_id,omitempty"`
	// Evidence is present when one run is read, absent in a list of runs.
	Evidence *TimeWasteEvidence `json:"evidence,omitempty"`

	seq int64
}

// TimeWasteEvidence is what a reader and the investigating agent see of a
// group: how often and how long its steps ran, the sessions that lost the
// most, and its longest steps or silences.
type TimeWasteEvidence struct {
	// Runs is how many steps the group counts, and MedianStepSeconds the
	// length of the middle one; both absent for a group of silences and on a
	// group recorded before runs were counted.
	Runs              int                `json:"runs,omitempty"`
	MedianStepSeconds float64            `json:"median_step_seconds,omitempty"`
	Sessions          []TimeWasteSession `json:"sessions"`
	Steps             []TimeWasteStep    `json:"steps"`
	Silences          []TimeWasteSilence `json:"silences"`
}

// TimeWasteSession is one session's share of a group.
type TimeWasteSession struct {
	SessionID string  `json:"session_id"`
	Seconds   float64 `json:"seconds"`
}

// TimeWasteStep is one step of a group.
type TimeWasteStep struct {
	SessionID string `json:"session_id"`
	// ToolID finds the call, and so its whole command, in the session's
	// log.
	ToolID    string     `json:"tool_id"`
	ToolName  string     `json:"tool_name"`
	Kind      StepKind   `json:"kind"`
	Label     string     `json:"label"`
	StartedAt time.Time  `json:"started_at"`
	Seconds   float64    `json:"seconds"`
	EndedAs   StepEnding `json:"ended_as"`
	// RepeatsToolID is the earlier run this step repeats, for a rerun.
	RepeatsToolID string `json:"repeats_tool_id,omitempty"`
}

// TimeWasteSilence is one silence of a group.
type TimeWasteSilence struct {
	SessionID string    `json:"session_id"`
	StartedAt time.Time `json:"started_at"`
	Seconds   float64   `json:"seconds"`
	State     string    `json:"state"`
}

// NewTimeWasteGroup is one time waste group of a run to record.
type NewTimeWasteGroup struct {
	TimeWasteKey  `tstype:",extends"`
	Seconds       float64
	SessionCount  int
	EarnsProposal bool
	Evidence      TimeWasteEvidence
}

func insertTimeWasteGroup(transaction *sql.Tx, runSeq int64, runID string, group NewTimeWasteGroup) (TimeWasteGroup, error) {
	evidence, err := json.Marshal(group.Evidence)
	if err != nil {
		return TimeWasteGroup{}, err
	}
	created := TimeWasteGroup{ReviewRunID: runID, TimeWasteKey: group.TimeWasteKey, Seconds: group.Seconds, SessionCount: group.SessionCount,
		EarnsProposal: group.EarnsProposal, Evidence: &group.Evidence}
	err = transaction.QueryRow(`
		INSERT INTO time_waste_groups (review_run_seq, waste_kind, repository_id, step_kind, command_name, machine_id, harness, seconds, session_count,
			earns_proposal, evidence)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11) RETURNING seq`,
		runSeq, string(group.WasteKind), group.RepositoryID, string(group.StepKind), group.CommandName, group.MachineID, group.Harness, group.Seconds,
		group.SessionCount, group.EarnsProposal, evidence,
	).Scan(&created.seq)
	if err != nil {
		return TimeWasteGroup{}, err
	}
	created.ID = postgresstorage.FormatRecordID(TimeWasteGroupIDPrefix, created.seq)
	return created, nil
}

const timeWasteGroupColumns = `seq, review_run_seq, waste_kind, repository_id, step_kind, command_name, machine_id, harness, seconds, session_count,
	earns_proposal, change_proposal_seq`

func scanTimeWasteGroup(row rowScanner, withEvidence bool) (TimeWasteGroup, int64, error) {
	var group TimeWasteGroup
	var runSeq, proposalSeq int64
	var wasteKind, stepKind string
	var evidence []byte
	destinations := []any{&group.seq, &runSeq, &wasteKind, &group.RepositoryID, &stepKind, &group.CommandName, &group.MachineID, &group.Harness,
		&group.Seconds, &group.SessionCount, &group.EarnsProposal, &proposalSeq}
	if withEvidence {
		destinations = append(destinations, &evidence)
	}
	if err := row.Scan(destinations...); err != nil {
		return TimeWasteGroup{}, 0, err
	}
	group.WasteKind, group.StepKind = WasteKind(wasteKind), StepKind(stepKind)
	group.ID = postgresstorage.FormatRecordID(TimeWasteGroupIDPrefix, group.seq)
	group.ReviewRunID = postgresstorage.FormatRecordID(ReviewRunIDPrefix, runSeq)
	if proposalSeq != 0 {
		group.ChangeProposalID = postgresstorage.FormatRecordID(ChangeProposalIDPrefix, proposalSeq)
	}
	if withEvidence {
		group.Evidence = &TimeWasteEvidence{}
		if err := json.Unmarshal(evidence, group.Evidence); err != nil {
			return TimeWasteGroup{}, 0, fmt.Errorf("time waste group %d: evidence: %w", group.seq, err)
		}
	}
	return group, runSeq, nil
}

// attachTimeWasteGroups fills in each run's time waste groups, the most
// seconds first.
func (s *Store) attachTimeWasteGroups(runs []ReviewRun, withEvidence bool) error {
	if len(runs) == 0 {
		return nil
	}
	seqs := make([]int64, 0, len(runs))
	position := map[int64]int{}
	for index, run := range runs {
		seqs = append(seqs, run.seq)
		position[run.seq] = index
	}
	columns := timeWasteGroupColumns
	if withEvidence {
		columns += `, evidence`
	}
	rows, err := s.db.Query(`SELECT `+columns+` FROM time_waste_groups WHERE review_run_seq = ANY($1) ORDER BY seconds DESC, seq`, seqs)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		group, runSeq, err := scanTimeWasteGroup(rows, withEvidence)
		if err != nil {
			return err
		}
		runs[position[runSeq]].TimeWasteGroups = append(runs[position[runSeq]].TimeWasteGroups, group)
	}
	return rows.Err()
}

// GetTimeWasteGroup answers one group with its evidence.
func (s *Store) GetTimeWasteGroup(id string) (TimeWasteGroup, error) {
	seq, err := postgresstorage.ParseRecordID(TimeWasteGroupIDPrefix, id)
	if err != nil {
		return TimeWasteGroup{}, ErrNotFound
	}
	group, _, err := scanTimeWasteGroup(s.db.QueryRow(`SELECT `+timeWasteGroupColumns+`, evidence FROM time_waste_groups WHERE seq = $1`, seq), true)
	if errors.Is(err, sql.ErrNoRows) {
		return TimeWasteGroup{}, ErrNotFound
	}
	return group, err
}

// SetTimeWasteGroupProposal records the proposal a group started or was
// covered by.
func (s *Store) SetTimeWasteGroupProposal(group TimeWasteGroup, proposal ChangeProposal) error {
	return expectOneRow(s.db.Exec(`UPDATE time_waste_groups SET change_proposal_seq = $2 WHERE seq = $1`, group.seq, proposal.seq))
}
