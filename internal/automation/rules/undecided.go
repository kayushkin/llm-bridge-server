package rules

import (
	"fmt"
	"slices"
	"strings"
)

// UndecidedSubjects returns the subjects a revision could still match: those its field
// conditions allow and that it has not decided about since they entered their state.
//
// It narrows; it does not decide. EvaluateSession runs on every subject it returns, and
// a condition this query does not know leaves the subject in. The sweep used to read
// every subject in the states a rule names and ask once per subject whether it was
// decided: on 2026-12-28 that was 170,800 queries a minute, a quarter of the server's
// processor time, to find 1,800 subjects.
func (s *Store) UndecidedSubjects(subjectType string, revision RuleRevision) ([]Subject, error) {
	query := &subjectQuery{}
	query.where("subject_type = " + query.argument(subjectType))
	for _, condition := range revision.Definition.Conditions {
		if err := query.whereFieldAllows(condition); err != nil {
			return nil, err
		}
	}
	// The key is Subject.TriggerKey.
	query.where(`NOT EXISTS (SELECT 1 FROM rule_runs WHERE rule_revision_id = ` + query.argument(revision.ID) + `
		AND rule_runs.subject_type = subjects.subject_type AND rule_runs.subject_id = subjects.subject_id
		AND trigger_key = state || '#' || state_episode)`)
	return s.querySubjects("WHERE "+strings.Join(query.conditions, " AND "), query.arguments...)
}

// subjectQuery gathers the conditions of a read of subjects and their arguments.
type subjectQuery struct {
	conditions []string
	arguments  []any
}

func (q *subjectQuery) where(condition string) {
	q.conditions = append(q.conditions, condition)
}

// argument adds a value and returns the placeholder that stands for it.
func (q *subjectQuery) argument(value any) string {
	q.arguments = append(q.arguments, value)
	return fmt.Sprintf("$%d", len(q.arguments))
}

// whereFieldAllows adds a field condition. Other kinds need the clock or kanban-store,
// which EvaluateSession has and this query does not.
func (q *subjectQuery) whereFieldAllows(condition Condition) error {
	membership := ""
	switch condition.Kind {
	case ConditionFieldIn:
		membership = " IN ("
	case ConditionFieldNotIn:
		membership = " NOT IN ("
	default:
		return nil
	}
	field, err := snapshotFieldExpression(condition.Field)
	if err != nil {
		return err
	}
	if len(condition.Values) == 0 {
		return fmt.Errorf("condition on %s names no values", condition.Field)
	}
	placeholders := make([]string, len(condition.Values))
	for i, value := range condition.Values {
		placeholders[i] = q.argument(value)
	}
	q.where(field + membership + strings.Join(placeholders, ", ") + ")")
	return nil
}

// snapshotFieldExpression is SessionSnapshot.Field in SQL: a field the session does not
// carry reads as empty.
func snapshotFieldExpression(name string) (string, error) {
	switch {
	case name == "state":
		return "state", nil // the column holds the snapshot's own state
	case name == "status_reason":
		return `COALESCE(snapshot::json #>> '{status,reason}', '')`, nil
	case slices.Contains(SessionFields, name):
		return `COALESCE(snapshot::json ->> '` + name + `', '')`, nil
	}
	return "", fmt.Errorf("session field %q is not one rule-store reads", name)
}
