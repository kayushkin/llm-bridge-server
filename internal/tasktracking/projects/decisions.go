package projects

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/kayushkin/llm-bridge-server/postgresstorage"
)

// DecisionIDPrefix is the type part of a decision's public id: decision_000001.
const DecisionIDPrefix = "decision"

func formatDecisionID(number int64) string {
	return postgresstorage.FormatRecordID(DecisionIDPrefix, number)
}

// A decision is a question that had to be settled for work to go on, what was
// decided and who decided it. The log answers two questions a person asks
// later: why does this work the way it does, and did I decide that or did an
// orchestrator. A decision is never rewritten; a wrong one is reversed and
// stays on the log.

// Kinds of decider.
const (
	// DeciderPerson: a person decided, in a chat or on a page.
	DeciderPerson = "person"
	// DeciderOrchestrator: the orchestrator that watches every project decided.
	DeciderOrchestrator = "orchestrator"
	// DeciderProjectOrchestrator: the orchestrator of one project decided.
	DeciderProjectOrchestrator = "project_orchestrator"
)

// DeciderKinds lists every kind of decider.
var DeciderKinds = []string{DeciderPerson, DeciderOrchestrator, DeciderProjectOrchestrator}

// deciderKindsThatAreOrchestrators are the kinds ?decided_by_an_orchestrator=
// narrows to.
var deciderKindsThatAreOrchestrators = []string{DeciderOrchestrator, DeciderProjectOrchestrator}

// States of a decision.
const (
	DecisionStands   = "stands"
	DecisionReversed = "reversed"
)

// DecisionStates lists every state of a decision.
var DecisionStates = []string{DecisionStands, DecisionReversed}

// Where a captured decision was read from in llm-bridge-server.
const (
	// DecisionSourceSignal: a question signal that was answered; the signal's id.
	DecisionSourceSignal = "signal"
	// DecisionSourceLooseEnd: a loose end a person answered; the loose end's id.
	DecisionSourceLooseEnd = "loose_end"
)

// DecisionSourceTypes lists every source a decision can cite.
var DecisionSourceTypes = []string{DecisionSourceSignal, DecisionSourceLooseEnd}

// Decision is one decision on the log.
type Decision struct {
	ID string `json:"id"`
	// Question is what had to be decided, and Answer what was decided.
	Question string `json:"question"`
	Answer   string `json:"answer"`
	// Why is the decider's reason; "" when none was given.
	Why string `json:"why"`
	// DeciderKind is person, orchestrator or project_orchestrator.
	DeciderKind string `json:"decider_kind"`
	// DecidedBy is a principal-store id for a person and the deciding
	// session's llm-bridge-server id for an orchestrator. It is "" when the
	// source of a person's decision does not say who answered.
	DecidedBy string `json:"decided_by"`
	// SessionID is the session the question arose in; "" when none.
	SessionID string `json:"session_id"`
	// ProjectID is the project it was decided for; "" when none was named. A
	// decision with a goal carries the goal's project.
	ProjectID string `json:"project_id"`
	// GoalID is the goal it serves; "" when none.
	GoalID string `json:"goal_id"`
	// SourceType and SourceRef say where a captured decision was read from in
	// this server; both "" for one recorded directly.
	SourceType string `json:"source_type"`
	SourceRef  string `json:"source_ref"`
	State      string `json:"state"`
	// DecidedAt is unix seconds.
	DecidedAt  int64  `json:"decided_at"`
	RecordedBy string `json:"recorded_by"`
	CreatedAt  int64  `json:"created_at"`
	// ReversedBy, ReversedAt and ReversedBecause are set on a reversed decision.
	ReversedBy      string `json:"reversed_by"`
	ReversedAt      int64  `json:"reversed_at"`
	ReversedBecause string `json:"reversed_because"`
}

const decisionColumns = `number, question, answer, why, decider_kind, decided_by, session_id, project_number, goal_number, source_type, source_ref, state, decided_at, recorded_by, created_at, reversed_by, reversed_at, reversed_because`

func scanDecision(row scanner) (Decision, error) {
	var decision Decision
	var number int64
	var project, goal sql.NullInt64
	err := row.Scan(&number, &decision.Question, &decision.Answer, &decision.Why, &decision.DeciderKind, &decision.DecidedBy, &decision.SessionID,
		&project, &goal, &decision.SourceType, &decision.SourceRef, &decision.State, &decision.DecidedAt, &decision.RecordedBy,
		&decision.CreatedAt, &decision.ReversedBy, &decision.ReversedAt, &decision.ReversedBecause)
	if err != nil {
		return Decision{}, err
	}
	decision.ID = formatDecisionID(number)
	decision.ProjectID = projectIDOf(project)
	decision.GoalID = goalIDOf(goal)
	return decision, nil
}

// ErrDecisionAlreadyRecorded is a decision whose source another decision
// already cites. It wraps ErrConflict.
var ErrDecisionAlreadyRecorded = fmt.Errorf("%w: a decision already cites this source", ErrConflict)

// RecordDecision writes a decision to the log. It checks what this store
// owns: the kind, the project, the goal and the source. The caller checks the
// session and the decider with their own stores first.
//
// A decision names at least one of a session, a project and a goal, so it
// shows on some log. One with a goal is filed under the goal's project. An
// orchestrator's decision names the session that decided; a person's may
// leave decided_by empty when its source does not say who answered.
func (store *Store) RecordDecision(decision Decision) (Decision, error) {
	decision.Question = strings.TrimSpace(decision.Question)
	decision.Answer = strings.TrimSpace(decision.Answer)
	if decision.Question == "" || decision.Answer == "" {
		return Decision{}, fmt.Errorf("%w: question and answer are required", ErrInvalid)
	}
	if !contains(DeciderKinds, decision.DeciderKind) {
		return Decision{}, fmt.Errorf("%w: decider_kind %q is not one of %s", ErrInvalid, decision.DeciderKind, strings.Join(DeciderKinds, ", "))
	}
	if decision.DeciderKind != DeciderPerson && decision.DecidedBy == "" {
		return Decision{}, fmt.Errorf("%w: decided_by is required for a %s: the id of the session that decided", ErrInvalid, decision.DeciderKind)
	}
	if decision.SessionID == "" && decision.ProjectID == "" && decision.GoalID == "" {
		return Decision{}, fmt.Errorf("%w: a decision names at least one of session_id, project_id and goal_id", ErrInvalid)
	}
	if (decision.SourceType == "") != (decision.SourceRef == "") {
		return Decision{}, fmt.Errorf("%w: source_type and source_ref go together", ErrInvalid)
	}
	if decision.SourceType != "" && !contains(DecisionSourceTypes, decision.SourceType) {
		return Decision{}, fmt.Errorf("%w: source_type %q is not one of %s", ErrInvalid, decision.SourceType, strings.Join(DecisionSourceTypes, ", "))
	}
	if decision.DecidedAt < 0 {
		return Decision{}, fmt.Errorf("%w: decided_at must be unix seconds", ErrInvalid)
	}
	var goalNumber any
	if decision.GoalID != "" {
		goal, err := store.Goal(decision.GoalID)
		if errors.Is(err, ErrNotFound) {
			return Decision{}, fmt.Errorf("%w: goal_id %s names no goal", ErrInvalid, decision.GoalID)
		}
		if err != nil {
			return Decision{}, err
		}
		if decision.ProjectID != "" && decision.ProjectID != goal.ProjectID {
			return Decision{}, fmt.Errorf("%w: %s is a goal of %s, not of %s", ErrInvalid, goal.ID, goal.ProjectID, decision.ProjectID)
		}
		decision.ProjectID = goal.ProjectID
		number, _ := recordNumberOf(GoalIDPrefix, goal.ID)
		goalNumber = number
	}
	var projectNumber any
	if decision.ProjectID != "" {
		if _, err := store.Project(decision.ProjectID); errors.Is(err, ErrNotFound) {
			return Decision{}, fmt.Errorf("%w: project_id %s names no project", ErrInvalid, decision.ProjectID)
		} else if err != nil {
			return Decision{}, err
		}
		number, _ := recordNumberOf(ProjectIDPrefix, decision.ProjectID)
		projectNumber = number
	}
	now := store.now().Unix()
	if decision.DecidedAt == 0 {
		decision.DecidedAt = now
	}
	var number int64
	err := store.inTransaction(func(transaction *sql.Tx) error {
		if decision.SourceType != "" {
			var existing int64
			err := transaction.QueryRow(`SELECT number FROM decisions WHERE source_type = $1 AND source_ref = $2`, decision.SourceType, decision.SourceRef).Scan(&existing)
			if err == nil {
				return fmt.Errorf("%w: %s cites %s %s", ErrDecisionAlreadyRecorded, formatDecisionID(existing), decision.SourceType, decision.SourceRef)
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		// A decision written between the check and the insert, citing the
		// same source, leaves the insert with no row.
		err := transaction.QueryRow(`INSERT INTO decisions (question, answer, why, decider_kind, decided_by, session_id, project_number, goal_number, source_type, source_ref, state, decided_at, recorded_by, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
			ON CONFLICT (source_type, source_ref) WHERE source_type <> '' DO NOTHING RETURNING number`,
			decision.Question, decision.Answer, strings.TrimSpace(decision.Why), decision.DeciderKind, decision.DecidedBy, decision.SessionID, projectNumber,
			goalNumber, decision.SourceType, decision.SourceRef, DecisionStands, decision.DecidedAt, decision.RecordedBy, now).Scan(&number)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: %s %s", ErrDecisionAlreadyRecorded, decision.SourceType, decision.SourceRef)
		}
		return err
	})
	if err != nil {
		return Decision{}, err
	}
	return store.Decision(formatDecisionID(number))
}

// Decision returns one decision.
func (store *Store) Decision(id string) (Decision, error) {
	number, ok := recordNumberOf(DecisionIDPrefix, id)
	if !ok {
		return Decision{}, fmt.Errorf("decision %s: %w", id, ErrNotFound)
	}
	decision, err := scanDecision(store.database.QueryRow(`SELECT `+decisionColumns+` FROM decisions WHERE number = $1`, number))
	if errors.Is(err, sql.ErrNoRows) {
		return Decision{}, fmt.Errorf("decision %s: %w", id, ErrNotFound)
	}
	return decision, err
}

// DecisionBySource returns the decision that cites a source, and whether
// there is one.
func (store *Store) DecisionBySource(sourceType, sourceRef string) (Decision, bool, error) {
	decision, err := scanDecision(store.database.QueryRow(`SELECT `+decisionColumns+` FROM decisions WHERE source_type = $1 AND source_ref = $2`, sourceType, sourceRef))
	if errors.Is(err, sql.ErrNoRows) {
		return Decision{}, false, nil
	}
	return decision, err == nil, err
}

// ReverseDecision marks a decision reversed. Who and why are required; a
// decision already reversed is a conflict.
func (store *Store) ReverseDecision(id, reversedBy, because string) (Decision, error) {
	reversedBy, because = strings.TrimSpace(reversedBy), strings.TrimSpace(because)
	if reversedBy == "" || because == "" {
		return Decision{}, fmt.Errorf("%w: reversed_by and because are required", ErrInvalid)
	}
	decision, err := store.Decision(id)
	if err != nil {
		return Decision{}, err
	}
	if decision.State == DecisionReversed {
		return Decision{}, fmt.Errorf("%w: %s was reversed already, by %s", ErrConflict, id, decision.ReversedBy)
	}
	number, _ := recordNumberOf(DecisionIDPrefix, id)
	result, err := store.database.Exec(`UPDATE decisions SET state = $1, reversed_by = $2, reversed_at = $3, reversed_because = $4 WHERE number = $5 AND state = $6`,
		DecisionReversed, reversedBy, store.now().Unix(), because, number, DecisionStands)
	if err != nil {
		return Decision{}, err
	}
	if changed, err := result.RowsAffected(); err != nil {
		return Decision{}, err
	} else if changed == 0 {
		return Decision{}, fmt.Errorf("%w: %s was reversed already", ErrConflict, id)
	}
	return store.Decision(id)
}

// DecisionFilter narrows Decisions. Empty fields do not narrow.
type DecisionFilter struct {
	SessionID string
	// ProjectIDs narrows to the decisions of these projects: one made for the
	// project or for a goal of it, and one made in a session that is filed
	// under the project or serves one of its goals.
	ProjectIDs []string
	GoalID     string
	// DeciderKinds narrows to these kinds of decider.
	DeciderKinds []string
	State        string
	// Since is unix seconds: only decisions decided at or after it.
	Since int64
	// Limit is the most decisions returned; 0 means all.
	Limit int
}

// Decisions lists decisions, newest first. A project or goal id that is not
// of the form the store writes names nothing, so the list is empty.
func (store *Store) Decisions(filter DecisionFilter) ([]Decision, error) {
	var conditions []string
	var arguments []any
	placeholder := func(value any) string {
		arguments = append(arguments, value)
		return "$" + strconv.Itoa(len(arguments))
	}
	if filter.SessionID != "" {
		conditions = append(conditions, "session_id = "+placeholder(filter.SessionID))
	}
	if len(filter.ProjectIDs) > 0 {
		var numbers []int64
		for _, id := range filter.ProjectIDs {
			if number, ok := recordNumberOf(ProjectIDPrefix, id); ok {
				numbers = append(numbers, number)
			}
		}
		if len(numbers) == 0 {
			return []Decision{}, nil
		}
		projectNumbers := placeholder(numbers)
		session := placeholder(EntitySession)
		conditions = append(conditions, `(project_number = ANY(`+projectNumbers+`)
			OR (session_id <> '' AND session_id IN (SELECT entity_ref FROM project_links WHERE entity_type = `+session+` AND project_number = ANY(`+projectNumbers+`)))
			OR (session_id <> '' AND session_id IN (SELECT goal_links.entity_ref FROM goal_links JOIN goals ON goals.number = goal_links.goal_number
				WHERE goal_links.entity_type = `+session+` AND goals.project_number = ANY(`+projectNumbers+`))))`)
	}
	if filter.GoalID != "" {
		number, ok := recordNumberOf(GoalIDPrefix, filter.GoalID)
		if !ok {
			return []Decision{}, nil
		}
		conditions = append(conditions, "goal_number = "+placeholder(number))
	}
	if len(filter.DeciderKinds) > 0 {
		conditions = append(conditions, "decider_kind = ANY("+placeholder(filter.DeciderKinds)+")")
	}
	if filter.State != "" {
		conditions = append(conditions, "state = "+placeholder(filter.State))
	}
	if filter.Since > 0 {
		conditions = append(conditions, "decided_at >= "+placeholder(filter.Since))
	}
	query := `SELECT ` + decisionColumns + ` FROM decisions`
	if len(conditions) > 0 {
		query += " WHERE " + strings.Join(conditions, " AND ")
	}
	query += " ORDER BY decided_at DESC, number DESC"
	if filter.Limit > 0 {
		query += " LIMIT " + placeholder(filter.Limit)
	}
	rows, err := store.database.Query(query, arguments...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	decisions := []Decision{}
	for rows.Next() {
		decision, err := scanDecision(rows)
		if err != nil {
			return nil, err
		}
		decisions = append(decisions, decision)
	}
	return decisions, rows.Err()
}

// ProjectAndDescendantIDs returns a project's id and the ids of every project
// below it, archived ones too: a decision made for a sub-project before it
// was archived is still part of the project's history.
func (store *Store) ProjectAndDescendantIDs(projectID string) ([]string, error) {
	number, err := projectNumberOf(projectID)
	if err != nil {
		return nil, err
	}
	rows, err := store.database.Query(`WITH RECURSIVE tree (number) AS (
			SELECT number FROM projects WHERE number = $1
			UNION
			SELECT projects.number FROM projects JOIN tree ON projects.parent_number = tree.number
		) SELECT number FROM tree ORDER BY number`, number)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var descendant int64
		if err := rows.Scan(&descendant); err != nil {
			return nil, err
		}
		ids = append(ids, formatProjectID(descendant))
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, fmt.Errorf("project %s: %w", projectID, ErrNotFound)
	}
	return ids, nil
}

// DecisionCaptureRecordedBy is recorded_by on a decision the capture wrote.
const DecisionCaptureRecordedBy = "project-store decision capture"

// DecisionCaptureReport says what one pass read and wrote.
type DecisionCaptureReport struct {
	// Since is unix seconds: the start of the window.
	Since int64 `json:"since"`
	// AnsweredSignals and AnsweredLooseEnds count what the bridge held in the
	// window.
	AnsweredSignals   int `json:"answered_signals"`
	AnsweredLooseEnds int `json:"answered_loose_ends"`
	// AlreadyRecorded counts those a decision cited before this pass.
	AlreadyRecorded int `json:"already_recorded"`
	// Recorded are the decisions this pass wrote.
	Recorded []Decision `json:"recorded"`
}
