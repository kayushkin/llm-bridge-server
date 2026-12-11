package todos

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// TestTodosAsksTheServerToFilterAndOrder is the regression guard for a read
// that quietly lost a quarter of the open backlog.
//
// Todos used to omit status entirely, pull 500 rows and drop the closed ones
// here. noteboard does apply status — it always has — so the limit was being
// spent on done and archived rows: measured against the live board, that read
// returned 88 of 121 open todos, and the 33 it lost included both of the
// highest-priority items on the board. Ordering is the server's job for the
// same reason: noteboard defaults to newest-created-first, so the rows a limit
// drops are the oldest ones whatever their priority.
func TestTodosAsksTheServerToFilterAndOrder(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`[{"id":"a","title":"a todo","status":"open","priority":4}]`))
	}))
	defer srv.Close()

	todos, err := New(srv.URL+"/issues/items", srv.Client()).Todos(context.Background())
	if err != nil {
		t.Fatalf("Todos: %v", err)
	}
	if len(todos) != 1 || todos[0].ID != "a" {
		t.Fatalf("got %+v, want the single todo the server returned", todos)
	}

	q, err := url.ParseQuery(got)
	if err != nil {
		t.Fatalf("parse query %q: %v", got, err)
	}
	for key, want := range map[string]string{
		"type":        "todo",
		"status":      "open",
		"sort":        "priority",
		"exclude_tag": "autoworker",
	} {
		if q.Get(key) != want {
			t.Errorf("query %s=%q, want %q (full query: %s)", key, q.Get(key), want, got)
		}
	}
	if q.Get("include_held") != "" {
		t.Errorf("query asked for held work (%s); held todos are parked and must stay hidden", got)
	}
}

// TestTodosDoesNotSecondGuessTheServer covers the other half: the client no
// longer re-filters, so whatever noteboard says is open is what the Orchestrator
// sees. A client-side filter here would be a second, divergent definition of
// "open" layered over the store's own.
func TestTodosDoesNotSecondGuessTheServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`[{"id":"a","status":"open"},{"id":"b","status":"blocked"}]`))
	}))
	defer srv.Close()

	todos, err := New(srv.URL+"/issues/items", srv.Client()).Todos(context.Background())
	if err != nil {
		t.Fatalf("Todos: %v", err)
	}
	if len(todos) != 2 {
		t.Fatalf("got %d todos, want both rows the server returned", len(todos))
	}
}

func TestTodosReportsAServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()

	if _, err := New(srv.URL+"/issues/items", srv.Client()).Todos(context.Background()); err == nil {
		t.Fatal("want an error when noteboard returns 500, got nil")
	}
}

// pageOf renders a page of n todos whose ids start at first, in the shape
// noteboard returns.
func pageOf(first, n int) []byte {
	var b strings.Builder
	b.WriteByte('[')
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"id":"todo-%d","status":"open"}`, first+i)
	}
	b.WriteByte(']')
	return []byte(b.String())
}

// pagingServer serves open todos out of one flat backlog, honoring limit and
// offset the way noteboard's ListItems does. It records the offset of every
// request so a test can assert the client actually walked.
//
// The recorded offsets are asserted in the test body, never in the handler: the
// handler runs on the server's own goroutine, where t.Fatalf is illegal and
// stops the test reporting properly.
type pagingServer struct {
	mu      sync.Mutex
	offsets []int
	total   int
}

func (p *pagingServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	p.mu.Lock()
	p.offsets = append(p.offsets, offset)
	p.mu.Unlock()

	n := p.total - offset
	if n < 0 {
		n = 0
	}
	if n > limit {
		n = limit
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(pageOf(offset, n))
}

// TestTodosFollowsPagesPastTheFirstFullOne is the regression guard for the
// second truncation in this function's life.
//
// The first was a limit spent on closed rows; the fix moved the status filter
// server-side and left a fixed limit of 500 behind. The backlog then outgrew
// it: measured against the live board, that read returned exactly 500 of 635
// open todos, and later 500 of 638. Nothing in the response distinguishes a
// full page from a complete one, so the loss was silent both times.
//
// A backlog larger than one page is therefore the case that matters, and it is
// the case a stub returning a handful of rows cannot exercise at all.
func TestTodosFollowsPagesPastTheFirstFullOne(t *testing.T) {
	backlog := &pagingServer{total: pageSize + 138}
	srv := httptest.NewServer(backlog)
	defer srv.Close()

	todos, err := New(srv.URL+"/issues/items", srv.Client()).Todos(context.Background())
	if err != nil {
		t.Fatalf("Todos: %v", err)
	}
	if len(todos) != backlog.total {
		t.Fatalf("got %d todos, want all %d: a full first page was read as a complete board, losing %d",
			len(todos), backlog.total, backlog.total-len(todos))
	}
	if got, want := todos[len(todos)-1].ID, fmt.Sprintf("todo-%d", backlog.total-1); got != want {
		t.Errorf("last todo is %q, want %q — the tail of the board is what a fixed limit drops", got, want)
	}
	if want := []int{0, pageSize}; !slices.Equal(backlog.offsets, want) {
		t.Errorf("requested offsets %v, want %v", backlog.offsets, want)
	}
}

// TestTodosStopsAtTheFirstShortPage pins the other half: a short page means the
// board is exhausted, so the client must not spend a round trip proving it.
func TestTodosStopsAtTheFirstShortPage(t *testing.T) {
	backlog := &pagingServer{total: 3}
	srv := httptest.NewServer(backlog)
	defer srv.Close()

	todos, err := New(srv.URL+"/issues/items", srv.Client()).Todos(context.Background())
	if err != nil {
		t.Fatalf("Todos: %v", err)
	}
	if len(todos) != 3 {
		t.Fatalf("got %d todos, want 3", len(todos))
	}
	if want := []int{0}; !slices.Equal(backlog.offsets, want) {
		t.Errorf("requested offsets %v, want %v — a short page already says the board is done", backlog.offsets, want)
	}
}

// TestTodosPagesLandExactlyOnTheBoundary covers the case where the backlog is a
// whole number of pages: the last full page is not the end, and only the empty
// page after it says so.
func TestTodosPagesLandExactlyOnTheBoundary(t *testing.T) {
	backlog := &pagingServer{total: 2 * pageSize}
	srv := httptest.NewServer(backlog)
	defer srv.Close()

	todos, err := New(srv.URL+"/issues/items", srv.Client()).Todos(context.Background())
	if err != nil {
		t.Fatalf("Todos: %v", err)
	}
	if len(todos) != backlog.total {
		t.Fatalf("got %d todos, want %d", len(todos), backlog.total)
	}
	if want := []int{0, pageSize, 2 * pageSize}; !slices.Equal(backlog.offsets, want) {
		t.Errorf("requested offsets %v, want %v", backlog.offsets, want)
	}
}

// TestTodosRefusesToReportAPartialBoard pins the fail-loud guard. A server that
// never returns a short page is a bug somewhere, and the one answer this
// function must never give is a quietly truncated board — that is the defect it
// was rewritten to remove, so it must not reappear as the loop's own exit.
func TestTodosRefusesToReportAPartialBoard(t *testing.T) {
	var requests int
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.Write(pageOf(0, pageSize))
	}))
	defer srv.Close()

	todos, err := New(srv.URL+"/issues/items", srv.Client()).Todos(context.Background())
	if err == nil {
		t.Fatalf("got %d todos and no error; want an error rather than a silently partial board", len(todos))
	}
	if todos != nil {
		t.Errorf("got %d todos alongside the error; a partial board must not be returned at all", len(todos))
	}
	if requests != maxPages {
		t.Errorf("made %d requests, want maxPages=%d", requests, maxPages)
	}
}

// TestTodosDoesNotRepeatARowShiftedAcrossAPageBoundary covers the live board.
// Offset paging reads a table that other agents are writing to, and a row
// inserted above the window between two requests pushes one row down into the
// next page, where it is returned a second time. The duplicate is an artifact
// of paging here, not something noteboard said, so it does not reach the
// caller.
func TestTodosDoesNotRepeatARowShiftedAcrossAPageBoundary(t *testing.T) {
	var requests int
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		n := requests
		requests++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if n == 0 {
			w.Write(pageOf(0, pageSize))
			return
		}
		// An insert shifted the window back by one, so the last row of the
		// first page arrives again at the head of the second.
		w.Write(pageOf(pageSize-1, 2))
	}))
	defer srv.Close()

	todos, err := New(srv.URL+"/issues/items", srv.Client()).Todos(context.Background())
	if err != nil {
		t.Fatalf("Todos: %v", err)
	}
	seen := map[string]int{}
	for _, todo := range todos {
		seen[todo.ID]++
	}
	for id, n := range seen {
		if n > 1 {
			t.Errorf("todo %s returned %d times; a shifted window must not duplicate a row", id, n)
		}
	}
	if len(todos) != pageSize+1 {
		t.Fatalf("got %d todos, want %d distinct rows", len(todos), pageSize+1)
	}
}
