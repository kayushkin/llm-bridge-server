package postgresstorage_test

import (
	"testing"

	"github.com/kayushkin/llm-bridge-server/postgresstorage"
	"github.com/kayushkin/llm-bridge-server/postgresstorage/postgrestest"
)

// Every pool Open makes is bounded, a bound a module sets afterwards is the
// one reported, and the report sums the bounds.
func TestPoolsReportsEveryOpenedPoolsBound(t *testing.T) {
	database := postgrestest.NewDatabase(t, notesModule, ledgerModule)
	notes := provisionedAndOpened(t, database, notesModule)
	ledger := provisionedAndOpened(t, database, ledgerModule)
	ledger.SetMaxOpenConns(1)

	bounds := map[string]int{}
	report := postgresstorage.Pools()
	for _, pool := range report.Pools {
		bounds[pool.Schema] = pool.MaximumOpenConnections
	}
	if bounds[notesModule.Schema] != postgresstorage.DefaultMaximumConnectionsPerPool || bounds[ledgerModule.Schema] != 1 {
		t.Fatalf("bounds %v; want notes at the default and ledger at 1", bounds)
	}
	if report.Unbounded || report.MaximumOpenConnections < postgresstorage.DefaultMaximumConnectionsPerPool+1 {
		t.Fatalf("report %+v", report)
	}
	_ = notes
}
