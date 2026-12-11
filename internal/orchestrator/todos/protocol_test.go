package todos

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// The fixtures in this file are derived from noteboard itself — its routes,
// its SQL and a live probe against the running service on 2026-08-14 — and not
// from this client's own doc comments. That distinction is the whole point: a
// stand-in written from the client agrees with the client by construction and
// can never report that the client is wrong. Each behavior pinned below cites
// where in noteboard it comes from.

// TestTodosReportsTheStatusItGotBack covers the trap the 115th pass measured on
// the auth-store clients: asserting only that "an error happened" does not test
// the status check, because the error body decodes far enough to fail one step
// later for an unrelated reason. Deleting `if resp.StatusCode != 200` must
// redden this, so the assertion is on the status reaching the message.
func TestTodosReportsTheStatusItGotBack(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// noteboard's writeError shape (internal/api/api.go).
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		w.Write([]byte(`{"error":"database is locked"}`))
	}))
	defer srv.Close()

	_, err := New(srv.URL+"/issues/items", srv.Client()).Todos(context.Background())
	if err == nil {
		t.Fatal("want an error when noteboard returns 503, got nil")
	}
	if !strings.Contains(err.Error(), "503") {
		t.Errorf("error %q does not name the status; without it a refused read is reported as a malformed one", err)
	}
}

// TestRevisionsPreservesTheServersNewestFirstOrder pins the ordering against
// noteboard rather than against this client. noteboard's ListRevisions is
// `ORDER BY id DESC` (internal/db/db.go) and its own doc comment says "newest
// first"; probed live, an item edited v0→v1→v2→v3 answers [v2, v1, v0].
//
// This client's comment claimed "oldest first" and nothing had ever checked it.
// The fixture below is that probe's output, so the client cannot quietly start
// reversing the list to match a comment again.
func TestRevisionsPreservesTheServersNewestFirstOrder(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`[
			{"body":"v2","status":"open","reason":"update","replaced_at":"2026-08-14T20:02:41.940Z"},
			{"body":"v1","status":"open","reason":"update","replaced_at":"2026-08-14T20:02:41.937Z"},
			{"body":"v0","status":"open","reason":"update","replaced_at":"2026-08-14T20:02:41.935Z"}
		]`))
	}))
	defer srv.Close()

	revs, err := New(srv.URL+"/issues/items", srv.Client()).Revisions(context.Background(), "item-1")
	if err != nil {
		t.Fatalf("Revisions: %v", err)
	}
	got := make([]string, len(revs))
	for i, r := range revs {
		got[i] = r.Body
	}
	want := []string{"v2", "v1", "v0"}
	for i := range want {
		if i >= len(got) || got[i] != want[i] {
			t.Fatalf("got %v, want %v — noteboard sends newest first and this client must not reorder it", got, want)
		}
	}
	// The fields a caller actually renders must survive the decode. The struct
	// models four of the thirteen columns noteboard sends; these are the four.
	if revs[0].Reason != "update" || revs[0].Status != "open" || revs[0].ReplacedAt == "" {
		t.Errorf("decoded revision lost fields: %+v", revs[0])
	}
}

// TestRevisionsOfAnUnknownItemIsAnEmptyListNotAnError records a measured fact
// about noteboard that its callers keep assuming away. ListRevisions selects by
// item_id with no existence check, so GET /api/items/<nonsense>/revisions
// answers 200 [] — while GET /api/items/<nonsense> answers 404. A typo'd id
// therefore reads as "this card has no history", and the orchestrator's
// /task-history/{item} route passes that through.
//
// This test exists to stop someone "fixing" the ambiguity in the client by
// inventing a 404 the server never sent. Distinguishing the two cases needs a
// second request to noteboard and is a design decision, not a bug fix.
func TestRevisionsOfAnUnknownItemIsAnEmptyListNotAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	revs, err := New(srv.URL+"/issues/items", srv.Client()).Revisions(context.Background(), "no-such-item")
	if err != nil {
		t.Fatalf("Revisions of an unknown item: %v — noteboard answers 200 [] here, so this must not be an error", err)
	}
	if len(revs) != 0 {
		t.Fatalf("got %d revisions, want 0", len(revs))
	}
}

// TestRevisionsAsksForTheItemsRevisionsRoute pins the URL. The fixtures above
// answer every request identically, so nothing in them would notice the client
// calling the wrong path — that is `b9b8dafc`'s warning, and the answer is an
// explicit assertion on the recorded request target rather than a fake that
// refuses to serve the wrong one.
//
// The assertion is on RequestURI, not URL.Path: Go's server decodes %2F back
// into a slash in URL.Path, so a test over URL.Path passes whether or not the
// client escaped the id, and is a test of net/http rather than of this code.
func TestRevisionsAsksForTheItemsRevisionsRoute(t *testing.T) {
	var target string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		target = r.RequestURI
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	// An id that would change route if it were interpolated raw.
	const id = "a/b"
	if _, err := New(srv.URL+"/issues/items", srv.Client()).Revisions(context.Background(), id); err != nil {
		t.Fatalf("Revisions: %v", err)
	}
	want := "/issues/items/" + url.PathEscape(id) + "/revisions"
	if target != want {
		t.Errorf("requested %q, want %q — an unescaped id addresses a different route", target, want)
	}
}

// TestRevisionsReportsTheStatusItGotBack is the Revisions half of the trap
// pinned above for Todos.
func TestRevisionsReportsTheStatusItGotBack(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// noteboard answers 404 with a JSON object for an unrecognized action.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		w.Write([]byte(`{"error":"no such item action: revisions"}`))
	}))
	defer srv.Close()

	_, err := New(srv.URL+"/issues/items", srv.Client()).Revisions(context.Background(), "item-1")
	if err == nil {
		t.Fatal("want an error when noteboard returns 404, got nil")
	}
	if !strings.Contains(err.Error(), "404") {
		t.Errorf("error %q does not name the status; a refused read must not be reported as a malformed one", err)
	}
}

// The todos are issues: the list and an item's revisions are under
// /issues/items.
func TestTodosAndRevisionsAreReadUnderIssues(t *testing.T) {
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Path)
		w.Write([]byte("[]"))
	}))
	defer srv.Close()
	client := New(srv.URL+"/issues/items", srv.Client())
	if _, err := client.Todos(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Revisions(context.Background(), "item-1"); err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(asked, " "), "/issues/items /issues/items/item-1/revisions"; got != want {
		t.Fatalf("asked %q, want %q", got, want)
	}
}
