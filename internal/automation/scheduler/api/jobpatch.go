package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/kayushkin/llm-bridge-server/internal/automation/backgroundwork"
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/db"
)

// jobPatchRequest is the JSON body of PATCH /api/jobs/{id}. Every field is a
// pointer so an absent field ("leave it alone") is distinguishable from a zero
// value ("set it to empty") — clearing a job's model role or session id is a real
// edit and has to be expressible.
//
// It must name every column db.PatchableColumns() reports; a column the request
// cannot carry is a field the API silently refuses to change.
// TestJobPatchRequestCoversEveryPatchableColumn holds the two in step.
type jobPatchRequest struct {
	Name        *string `json:"name"`
	Description *string `json:"description"`
	Schedule    *string `json:"schedule"`
	Command     *string `json:"command"`
	Type        *string `json:"type"`
	Agent       *string `json:"agent"`
	Prompt      *string `json:"prompt"`
	ModelRole   *string `json:"model_role"`
	// SessionPrincipalID is the principal the job's sessions run as.
	SessionPrincipalID *string `json:"session_principal_id"`
	Orchestrator       *string `json:"orchestrator"`
	SessionID          *string `json:"session_id"`
	WorkspaceID        *string `json:"workspace_id"`
	// BuiltinTask is taken only to refuse a change to it (409
	// builtin_job_field), so a client that sends a whole job back is not
	// refused for an unknown field.
	BuiltinTask *string `json:"builtin_task"`
	// EventTrigger is raw so that null, which removes the trigger, differs
	// from leaving the field out: a pointer decodes both as nil.
	EventTrigger json.RawMessage `json:"event_trigger"`
	TimeoutSecs  *int            `json:"timeout_seconds"`
	Enabled      *bool           `json:"enabled"`
}

// toJobPatch converts the request; an event_trigger that does not decode is
// an error for the caller's 400.
func (r jobPatchRequest) toJobPatch() (db.JobPatch, error) {
	var eventTrigger *string
	if r.EventTrigger != nil {
		trigger, err := db.DecodeEventTrigger(string(r.EventTrigger))
		if err != nil {
			return db.JobPatch{}, err
		}
		encoded, err := db.EncodeEventTrigger(trigger)
		if err != nil {
			return db.JobPatch{}, err
		}
		eventTrigger = &encoded
	}
	return db.JobPatch{
		Name:         r.Name,
		Description:  r.Description,
		Schedule:     r.Schedule,
		Command:      r.Command,
		Type:         r.Type,
		Agent:        r.Agent,
		Prompt:       r.Prompt,
		ModelRole:    r.ModelRole,
		Orchestrator: r.Orchestrator,

		SessionPrincipalID: r.SessionPrincipalID,
		SessionID:          r.SessionID,
		WorkspaceID:        r.WorkspaceID,
		BuiltinTask:        r.BuiltinTask,
		EventTrigger:       eventTrigger,
		TimeoutSecs:        r.TimeoutSecs,
		Enabled:            r.Enabled,
	}, nil
}

// applyJobPatch returns the job the patch would produce. Used to validate the
// result rather than the patch — most of the rules below are cross-field, and a
// patch read alone cannot see the fields it is not changing.
func applyJobPatch(job db.Job, patch db.JobPatch) db.Job {
	assign(&job.Name, patch.Name)
	assign(&job.Description, patch.Description)
	assign(&job.Schedule, patch.Schedule)
	assign(&job.Command, patch.Command)
	assign(&job.Type, patch.Type)
	assign(&job.Agent, patch.Agent)
	assign(&job.Prompt, patch.Prompt)
	assign(&job.ModelRole, patch.ModelRole)
	assign(&job.SessionPrincipalID, patch.SessionPrincipalID)
	assign(&job.Orchestrator, patch.Orchestrator)
	assign(&job.SessionID, patch.SessionID)
	assign(&job.WorkspaceID, patch.WorkspaceID)
	assign(&job.BuiltinTask, patch.BuiltinTask)
	if patch.EventTrigger != nil {
		// toJobPatch wrote this string from a trigger it had just decoded.
		job.EventTrigger, _ = db.DecodeEventTrigger(*patch.EventTrigger)
	}
	assign(&job.TimeoutSecs, patch.TimeoutSecs)
	assign(&job.Enabled, patch.Enabled)
	return job
}

func assign[T any](target *T, value *T) {
	if value != nil {
		*target = *value
	}
}

// decodeStrict rejects a body carrying a field the request type does not have,
// instead of dropping it and answering 200. Silently ignoring `prompt` on a
// PATCH is what let a prompt edit report success and change nothing.
func decodeStrict(r *http.Request, target any) error {
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	return decoder.Decode(target)
}

// refuseBuiltinJobChange answers the refusal of an edit that turns current
// into patched, or "" when the edit is one a person may make. A built-in
// job's type, task, name and description are the server's: its schedule,
// on/off, hold and timeout stay editable. No other job may become one.
func refuseBuiltinJobChange(current, patched db.Job) (code, problem string) {
	if current.Type != db.JobTypeBuiltin {
		if patched.Type == db.JobTypeBuiltin || patched.BuiltinTask != "" {
			return ErrorCodeBuiltinJob, "only the server makes a built-in job; a job cannot be made into one"
		}
		return "", ""
	}
	var changed []string
	for _, field := range []struct {
		name            string
		before, patched string
	}{
		{"type", current.Type, patched.Type},
		{"builtin_task", current.BuiltinTask, patched.BuiltinTask},
		{"name", current.Name, patched.Name},
		{"description", current.Description, patched.Description},
	} {
		if field.before != field.patched {
			changed = append(changed, field.name)
		}
	}
	if len(changed) == 0 {
		return "", ""
	}
	return ErrorCodeBuiltinJobField, fmt.Sprintf("job %d is the built-in job of task %s, whose %s the server sets; change its schedule, enabled, hold or timeout_seconds instead",
		current.ID, current.BuiltinTask, strings.Join(changed, " and "))
}

// runsTaskOfThisServer answers whether job is the built-in job of a
// scheduled task this server has, which it would create again if deleted. A
// built-in job whose task the server no longer has may be deleted.
func (s *Server) runsTaskOfThisServer(job db.Job) bool {
	if job.Type != db.JobTypeBuiltin {
		return false
	}
	registry := s.scheduler.BuiltinTasks()
	if registry == nil {
		return false
	}
	task, known := registry.Task(job.BuiltinTask)
	return known && task.Kind == backgroundwork.KindScheduled
}
