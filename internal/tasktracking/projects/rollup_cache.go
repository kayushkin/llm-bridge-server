package projects

import (
	"context"
	"sync"
	"time"
)

// RollupCacheConcurrency is how many rollups one refresh works out at once.
// Each reads kanban-store, work-graph-store, repo-store, noteboard and this
// store's own Postgres pool, so the refresh leaves room in each for the
// requests that arrive meanwhile.
const RollupCacheConcurrency = 4

// rollupRefreshTimeout bounds one refresh, which no caller's context does:
// callers that leave do not stop the refresh the others wait on.
const rollupRefreshTimeout = 2 * time.Minute

// RollupCache keeps every live project's rollup as last worked out, so the
// projects page draws from one answer at once instead of asking for each
// project in turn. A refresh works them all out again; a refresh asked for
// while one runs waits for that one and shares its answer. The zero value
// holds nothing yet and needs only Store and Owners.
type RollupCache struct {
	Store  *Store
	Owners *Owners

	mutex   sync.Mutex
	answer  *RollupsAnswer
	pending *rollupRefresh
}

// rollupRefresh is one refresh, shared by everyone who asked for it.
type rollupRefresh struct {
	done   chan struct{}
	answer RollupsAnswer
	err    error
}

// Cached is the last refresh's answer, or a refresh's run now when there has
// been none.
func (cache *RollupCache) Cached(ctx context.Context) (RollupsAnswer, error) {
	cache.mutex.Lock()
	answer := cache.answer
	cache.mutex.Unlock()
	if answer != nil {
		return *answer, nil
	}
	return cache.Refresh(ctx)
}

// Refresh works out every live project's rollup again, or joins the refresh
// already running, and keeps the answer for Cached. A refresh that fails
// keeps the previous answer. ctx bounds only this caller's wait.
func (cache *RollupCache) Refresh(ctx context.Context) (RollupsAnswer, error) {
	cache.mutex.Lock()
	refresh := cache.pending
	if refresh == nil {
		refresh = &rollupRefresh{done: make(chan struct{})}
		cache.pending = refresh
		go cache.run(refresh)
	}
	cache.mutex.Unlock()
	select {
	case <-refresh.done:
		return refresh.answer, refresh.err
	case <-ctx.Done():
		return RollupsAnswer{}, ctx.Err()
	}
}

func (cache *RollupCache) run(refresh *rollupRefresh) {
	ctx, cancel := context.WithTimeout(context.Background(), rollupRefreshTimeout)
	defer cancel()
	refresh.answer, refresh.err = cache.workOut(ctx)
	cache.mutex.Lock()
	if refresh.err == nil {
		cache.answer = &refresh.answer
	}
	cache.pending = nil
	cache.mutex.Unlock()
	close(refresh.done)
}

// workOut builds every live project's rollup, RollupCacheConcurrency at a
// time. A project whose rollup fails carries the failure in its slot; only a
// failure to list the projects fails the whole refresh.
func (cache *RollupCache) workOut(ctx context.Context) (RollupsAnswer, error) {
	startedAt := cache.Store.now()
	projects, err := cache.Store.Projects(ProjectFilter{})
	if err != nil {
		return RollupsAnswer{}, err
	}
	slots := make([]ProjectRollupSlot, len(projects))
	indexes := make(chan int)
	var workers sync.WaitGroup
	for range min(RollupCacheConcurrency, len(projects)) {
		workers.Go(func() {
			for index := range indexes {
				id := projects[index].ID
				rollup, err := BuildRollup(ctx, cache.Store, cache.Owners, id)
				if err != nil {
					slots[index] = ProjectRollupSlot{ProjectID: id, Error: err.Error()}
					continue
				}
				slots[index] = ProjectRollupSlot{ProjectID: id, Rollup: &rollup}
			}
		})
	}
	for index := range projects {
		indexes <- index
	}
	close(indexes)
	workers.Wait()
	return RollupsAnswer{ComputedAt: startedAt.Unix(), Rollups: slots}, nil
}
