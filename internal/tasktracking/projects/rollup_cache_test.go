package projects

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// countingKanban is kanban-store that counts the card reads a rollup makes,
// can fail one project's, and can hold every read until released.
type countingKanban struct {
	Kanban
	reads          atomic.Int64
	failingProject string
	hold           chan struct{}
}

func (kanban *countingKanban) ProjectCards(ctx context.Context, projectID string) ([]LinkedKanbanCard, error) {
	kanban.reads.Add(1)
	if kanban.hold != nil {
		<-kanban.hold
	}
	if projectID == kanban.failingProject {
		return nil, fmt.Errorf("%w: kanban-store answered 500 for %s", ErrOwnerUnavailable, projectID)
	}
	return kanban.Kanban.ProjectCards(ctx, projectID)
}

func newRollupsClient(t *testing.T) (client, *countingKanban, *RollupCache) {
	store := newTestStore(t)
	owners := fakeOwners(t)
	kanban := &countingKanban{Kanban: owners.Kanban}
	owners.Kanban = kanban
	c := newClientWithOwners(t, store, owners)
	return c, kanban, &RollupCache{Store: store, Owners: owners}
}

func slotProjectIDs(answer map[string]any) []string {
	var ids []string
	for _, slot := range answer["rollups"].([]any) {
		ids = append(ids, slot.(map[string]any)["project_id"].(string))
	}
	return ids
}

func TestRollupsAnswerEveryLiveProjectFromMemoryUntilAskedFresh(t *testing.T) {
	c, kanban, _ := newRollupsClient(t)
	c.do("POST", "/projects", `{"name":"Ticketing"}`, http.StatusCreated)
	c.do("POST", "/projects", `{"name":"Email to ticket","parent_id":"project_000001"}`, http.StatusCreated)
	c.do("POST", "/projects", `{"name":"Archived"}`, http.StatusCreated)
	c.do("PATCH", "/projects/project_000003", `{"archived":true,"changed_by":"test"}`, http.StatusOK)

	first := c.do("GET", "/rollups", "", http.StatusOK)
	if ids := fmt.Sprint(slotProjectIDs(first)); ids != "[project_000002 project_000001]" {
		t.Fatalf("rollups of %s, want the live projects in GET /projects's order (by name)", ids)
	}
	if first["computed_at"].(float64) <= 0 {
		t.Errorf("computed_at = %v", first["computed_at"])
	}
	slot := first["rollups"].([]any)[1].(map[string]any)
	if slot["error"] != "" || slot["rollup"].(map[string]any)["project"].(map[string]any)["id"] != "project_000001" {
		t.Errorf("slot = %v", slot)
	}
	if children := slot["rollup"].(map[string]any)["children"].([]any); len(children) != 1 {
		t.Errorf("children = %v; the batch must carry the same rollup GET /projects/{id}/rollup does", children)
	}
	readsAfterFirst := kanban.reads.Load()
	if readsAfterFirst != 2 {
		t.Errorf("the first answer read kanban-store %d times, want once per live project", readsAfterFirst)
	}

	// A project made after the refresh is not there until a refresh is asked for.
	c.do("POST", "/projects", `{"name":"Agent party"}`, http.StatusCreated)
	if ids := slotProjectIDs(c.do("GET", "/rollups", "", http.StatusOK)); len(ids) != 2 || kanban.reads.Load() != readsAfterFirst {
		t.Fatalf("a second read answered %v and read kanban-store again; it must answer from memory", ids)
	}
	if ids := fmt.Sprint(slotProjectIDs(c.do("GET", "/rollups?fresh=true", "", http.StatusOK))); ids != "[project_000004 project_000002 project_000001]" {
		t.Fatalf("fresh rollups of %s", ids)
	}
	if ids := slotProjectIDs(c.do("GET", "/rollups", "", http.StatusOK)); len(ids) != 3 {
		t.Errorf("the read after a fresh one answered %v, want what the fresh one worked out", ids)
	}

	c.do("GET", "/rollups?colour=red", "", http.StatusBadRequest)
	c.do("GET", "/rollups?fresh=yes", "", http.StatusBadRequest)
}

func TestARollupThatFailsIsCarriedInItsSlotAndTheOthersStillAnswer(t *testing.T) {
	c, kanban, _ := newRollupsClient(t)
	c.do("POST", "/projects", `{"name":"Ticketing"}`, http.StatusCreated)
	c.do("POST", "/projects", `{"name":"Messaging"}`, http.StatusCreated)
	kanban.failingProject = "project_000002"

	slots := c.do("GET", "/rollups", "", http.StatusOK)["rollups"].([]any)
	failed, worked := slots[0].(map[string]any), slots[1].(map[string]any)
	// The single route fails the whole call for the same project, as before,
	// and the slot carries that failure word for word.
	single := c.do("GET", "/projects/project_000002/rollup", "", http.StatusBadGateway)
	if failed["project_id"] != "project_000002" || failed["rollup"] != nil || failed["error"] != single["error"] {
		t.Errorf("failed slot = %v, want the error %q", failed, single["error"])
	}
	if worked["project_id"] != "project_000001" || worked["rollup"] == nil || worked["error"] != "" {
		t.Errorf("working slot = %v", worked)
	}
}

func TestRefreshesAskedForWhileOneRunsShareIt(t *testing.T) {
	c, kanban, cache := newRollupsClient(t)
	c.do("POST", "/projects", `{"name":"Ticketing"}`, http.StatusCreated)
	c.do("POST", "/projects", `{"name":"Messaging"}`, http.StatusCreated)
	kanban.hold = make(chan struct{})

	const callers = 5
	answers := make([]RollupsAnswer, callers)
	var waiting sync.WaitGroup
	for index := range callers {
		waiting.Go(func() {
			answer, err := cache.Refresh(context.Background())
			if err != nil {
				t.Error(err)
			}
			answers[index] = answer
		})
	}
	// Let every caller arrive before the one refresh may finish.
	for deadline := time.Now().Add(5 * time.Second); kanban.reads.Load() < 2; {
		if time.Now().After(deadline) {
			t.Fatal("the refresh never started")
		}
		time.Sleep(time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	close(kanban.hold)
	waiting.Wait()
	if reads := kanban.reads.Load(); reads != 2 {
		t.Errorf("%d callers caused %d card reads, want one refresh's 2", callers, reads)
	}
	for _, answer := range answers {
		if len(answer.Rollups) != 2 || answer.ComputedAt != answers[0].ComputedAt {
			t.Errorf("answer = %+v, want every caller to get the one refresh's answer", answer)
		}
	}
}

func TestACallerThatLeavesDoesNotStopTheRefreshTheOthersWaitOn(t *testing.T) {
	c, kanban, cache := newRollupsClient(t)
	c.do("POST", "/projects", `{"name":"Ticketing"}`, http.StatusCreated)
	kanban.hold = make(chan struct{})

	leaving, leave := context.WithCancel(context.Background())
	left := make(chan error, 1)
	go func() {
		_, err := cache.Refresh(leaving)
		left <- err
	}()
	for kanban.reads.Load() < 1 {
		time.Sleep(time.Millisecond)
	}
	leave()
	if err := <-left; !errors.Is(err, context.Canceled) {
		t.Fatalf("the leaving caller got %v, want its own context's end", err)
	}
	close(kanban.hold)
	answer, err := cache.Cached(context.Background())
	if err != nil || len(answer.Rollups) != 1 || answer.Rollups[0].Error != "" {
		t.Fatalf("answer = %+v, %v; the refresh must have carried on", answer, err)
	}
	if reads := kanban.reads.Load(); reads != 1 {
		t.Errorf("card reads = %d, want the one refresh's", reads)
	}
}
