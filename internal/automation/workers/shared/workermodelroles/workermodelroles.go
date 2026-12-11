// Package workermodelroles names the model roles the worker programs read
// from llm-bridge-server's own settings (GET /settings) when they start, and
// the role each starts at. internal/config declares them; this package keeps
// only their names and first values, so a program can name them without
// building the server's whole configuration into itself.
package workermodelroles

import "github.com/kayushkin/llm-bridge/msg"

// The keys of the settings, as GET /settings names them.
const (
	AutoworkerAnthropic  = "background_work.autoworker.anthropic_model_role"
	AutoworkerCodex      = "background_work.autoworker.codex_model_role"
	KanbanClassifier     = "background_work.kanban_classifier.model_role"
	KanbanScoper         = "background_work.kanban_scoper.model_role"
	KanbanDispatcher     = "background_work.kanban_dispatcher.model_role"
	EmailClassifier      = "background_work.email_classifier.model_role"
	EmailClassifierMerge = "background_work.email_classifier.merge_model_role"
	DemoMailGenerator    = "background_work.demo_work_loop.mail_generator_model_role"
	DemoWorker           = "background_work.demo_work_loop.worker_model_role"
)

// The role each setting starts at. Each is the role whose models are closest
// to the model the program asked for before it named a role.
const (
	// email-classifier filed with claude-sonnet-4-6, deliberately a better
	// model than its siblings': 44-50% of the mail that reaches the model
	// becomes a new card, and telling a task from a record is the judgment
	// the cheap model got wrong.
	DefaultEmailClassifier = string(msg.ModelRoleDefault)
	// Not efficient: on 2026-09-24 the efficient tier answered fifty-card
	// batches with an empty list and found one group where balanced found four.
	DefaultEmailClassifierMerge = string(msg.ModelRoleBalanced)
	// kanban-classifier and kanban-scoper ran on the cheap tier.
	DefaultKanbanClassifier  = string(msg.ModelRoleEfficient)
	DefaultKanbanScoper      = string(msg.ModelRoleEfficient)
	DefaultDemoMailGenerator = string(msg.ModelRoleDefault)
	// The sessions below named no model and ran on the bridge's per-harness
	// default: the first models of default and balanced on 2026-09-30.
	DefaultAutoworkerAnthropic = string(msg.ModelRoleDefault)
	DefaultAutoworkerCodex     = string(msg.ModelRoleBalanced)
	DefaultKanbanDispatcher    = string(msg.ModelRoleDefault)
	DefaultDemoWorker          = string(msg.ModelRoleDefault)
)
