package db

import (
	"context"
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/incomingmessages"
	"github.com/kayushkin/llm-bridge-server/postgresstorage"
	"github.com/kayushkin/llm-bridge-server/postgresstorage/postgrestest"
)

// A trigger stored before migration 0002 names the NATS subject; after it,
// the same conditions on the message kind, and a job with no trigger is left
// as it was.
func TestMigration0002MovesStoredTriggersToTheMessageKind(t *testing.T) {
	module, err := Module()
	if err != nil {
		t.Fatal(err)
	}
	before := module
	before.Migrations = module.Migrations[:1]
	database := postgrestest.NewDatabase(t, before)
	pool := database.Open(before)
	for _, statement := range []string{
		`INSERT INTO jobs (name, schedule, command, type, agent, prompt, event_trigger, enabled, created_at, updated_at)
			VALUES ('answer on discord', '', '', 'agent', 'claude-code', '{{.body}}',
			'{"subject":"messaging.inbound","conditions":[{"field":"platform","equals":"discord"},{"field":"body","regex":"(?i)^@claude"}]}', true, now(), now())`,
		`INSERT INTO jobs (name, schedule, command, type, enabled, created_at, updated_at) VALUES ('nightly', '0 3 * * *', 'true', 'shell', true, now(), now())`,
	} {
		if _, err := pool.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := postgresstorage.Migrate(context.Background(), pool, module); err != nil {
		t.Fatal(err)
	}
	store := New(pool)
	jobs, err := store.ListJobs()
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 2 {
		t.Fatalf("jobs = %+v", jobs)
	}
	for _, job := range jobs {
		switch job.Name {
		case "answer on discord":
			trigger := job.EventTrigger
			if trigger == nil || trigger.MessageKind != incomingmessages.ChatMessageReceivedKind || len(trigger.Conditions) != 2 ||
				trigger.Conditions[0].Field != "platform" || string(trigger.Conditions[0].Equals) != `"discord"` || trigger.Conditions[1].Regex != "(?i)^@claude" {
				t.Fatalf("migrated trigger = %+v", trigger)
			}
		case "nightly":
			if job.EventTrigger != nil || job.Schedule != "0 3 * * *" {
				t.Fatalf("a scheduled job changed: %+v", job)
			}
		}
	}
}

// A trigger on any subject but messaging.inbound stops the migration.
func TestMigration0002RefusesAnotherSubject(t *testing.T) {
	module, err := Module()
	if err != nil {
		t.Fatal(err)
	}
	before := module
	before.Migrations = module.Migrations[:1]
	database := postgrestest.NewDatabase(t, before)
	pool := database.Open(before)
	if _, err := pool.Exec(`INSERT INTO jobs (name, schedule, command, type, agent, prompt, event_trigger, enabled, created_at, updated_at)
		VALUES ('x', '', '', 'agent', 'a', 'p', '{"subject":"bridge.result","conditions":[]}', true, now(), now())`); err != nil {
		t.Fatal(err)
	}
	if _, err := postgresstorage.Migrate(context.Background(), pool, module); err == nil || !strings.Contains(err.Error(), "messaging.inbound") {
		t.Fatalf("migrating a trigger on bridge.result = %v; want a refusal", err)
	}
}

func TestTheImporterMovesAStandaloneTriggerToTheMessageKind(t *testing.T) {
	rewritten, err := EventTriggerOfStandaloneScheduler(`{"subject":"messaging.inbound","conditions":[{"field":"platform","equals":"discord"}]}`)
	if err != nil || rewritten != `{"message_kind":"chat_message_received","conditions":[{"field":"platform","equals":"discord"}]}` {
		t.Fatalf("rewritten = %s, %v", rewritten, err)
	}
	if _, err := EventTriggerOfStandaloneScheduler(`{"subject":"bridge.result","conditions":[]}`); err == nil {
		t.Fatal("a subject no kind carries was rewritten")
	}
	if rewritten, err := EventTriggerOfStandaloneScheduler(""); err != nil || rewritten != "" {
		t.Fatalf("no trigger = %q, %v", rewritten, err)
	}
}
