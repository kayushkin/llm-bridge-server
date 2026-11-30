package server

import (
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/agents"
	"github.com/kayushkin/llm-bridge-server/postgresstorage/postgrestest"
)

// openTestAgentStore gives the test an empty agent-store on a Postgres
// database of its own, whose home directory is a temporary folder: nothing a
// test scans, renders or writes can reach this machine's real home, repos or
// prompt files.
func openTestAgentStore(t *testing.T) *agents.Store {
	t.Helper()
	module, err := agents.Module()
	if err != nil {
		t.Fatalf("agent-store module: %v", err)
	}
	store, err := agents.New(postgrestest.NewDatabase(t, module).Open(module), t.TempDir())
	if err != nil {
		t.Fatalf("agent-store: %v", err)
	}
	return store
}
