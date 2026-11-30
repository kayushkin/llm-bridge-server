package postgresstorage

import (
	"database/sql"
	"sort"
	"sync"
	"weak"
)

// DefaultMaximumConnectionsPerPool is how many connections a module's pool may
// open when nothing set another number. database/sql's own default is no
// limit, and about fifty pools with no limit could open more connections than
// any max_connections allows, so every pool is bounded and the bound is
// reported (Pools).
const DefaultMaximumConnectionsPerPool = 10

var (
	poolLimitMutex            sync.Mutex
	maximumConnectionsPerPool = DefaultMaximumConnectionsPerPool
	openedPoolsMutex          sync.Mutex
	openedPools               []openedPool
)

type openedPool struct {
	schema string
	role   string
	pool   weak.Pointer[sql.DB]
}

// SetMaximumConnectionsPerPool sets the bound every pool Open makes from now
// on starts with. A module that needs another bound sets it on its pool after
// Open, and Pools reports what each pool's bound is then.
func SetMaximumConnectionsPerPool(maximum int) {
	poolLimitMutex.Lock()
	defer poolLimitMutex.Unlock()
	maximumConnectionsPerPool = maximum
}

func currentMaximumConnectionsPerPool() int {
	poolLimitMutex.Lock()
	defer poolLimitMutex.Unlock()
	return maximumConnectionsPerPool
}

func recordOpenedPool(module Module, pool *sql.DB) {
	openedPoolsMutex.Lock()
	defer openedPoolsMutex.Unlock()
	openedPools = append(openedPools, openedPool{schema: module.Schema, role: module.Role, pool: weak.Make(pool)})
}

// PoolReport is one pool this process opened with Open.
type PoolReport struct {
	Schema string `json:"schema"`
	Role   string `json:"role"`
	// MaximumOpenConnections is the pool's bound; 0 means none.
	MaximumOpenConnections int `json:"maximum_open_connections"`
	OpenConnections        int `json:"open_connections"`
	InUse                  int `json:"in_use"`
}

// PoolsReport is every pool this process opened and still holds.
type PoolsReport struct {
	Pools []PoolReport `json:"pools"`
	// MaximumOpenConnections is the sum of the pools' bounds: the most
	// connections this process can hold open to Postgres through them.
	// Unbounded is set when a pool has no bound, and then the sum means
	// nothing.
	MaximumOpenConnections int  `json:"maximum_open_connections"`
	Unbounded              bool `json:"unbounded"`
	OpenConnections        int  `json:"open_connections"`
}

// Pools reports every pool Open made that is still in use, by schema. A pool
// closed but still referenced counts until it is collected.
func Pools() PoolsReport {
	openedPoolsMutex.Lock()
	live := openedPools[:0]
	var report PoolsReport
	for _, opened := range openedPools {
		pool := opened.pool.Value()
		if pool == nil {
			continue
		}
		live = append(live, opened)
		stats := pool.Stats()
		report.Pools = append(report.Pools, PoolReport{Schema: opened.schema, Role: opened.role,
			MaximumOpenConnections: stats.MaxOpenConnections, OpenConnections: stats.OpenConnections, InUse: stats.InUse})
		if stats.MaxOpenConnections == 0 {
			report.Unbounded = true
		}
		report.MaximumOpenConnections += stats.MaxOpenConnections
		report.OpenConnections += stats.OpenConnections
	}
	openedPools = live
	openedPoolsMutex.Unlock()
	sort.SliceStable(report.Pools, func(i, j int) bool { return report.Pools[i].Schema < report.Pools[j].Schema })
	return report
}
