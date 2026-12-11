// Package todos reads the open todos and a todo's revisions from the issues
// store (/issues/items). The orchestrator treats it as the source of truth for
// todos.
package todos

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Todo mirrors the fields noteboard returns from GET /issues/items?type=todo that
// the Orchestrator cares about. Fields absent when unset (hold, schedule) are
// captured as raw JSON so we never crash on a shape we did not model.
type Todo struct {
	ID        string          `json:"id"`
	Title     string          `json:"title"`
	Body      string          `json:"body"`
	Tags      []string        `json:"tags"`
	Priority  int             `json:"priority"`
	Status    string          `json:"status"`
	DueAt     string          `json:"due_at,omitempty"` // present only when the todo has a due date
	UpdatedAt time.Time       `json:"updated_at"`
	Schedule  json.RawMessage `json:"schedule,omitempty"`
	Hold      json.RawMessage `json:"hold,omitempty"`
}

type Client struct {
	// TodoItemsURL is where items are listed and an item's revisions read:
	// the issues store's /issues/items.
	TodoItemsURL string
	HTTP         *http.Client
}

// New reads the items at todoItemsURL, sending bearerToken as Authorization:
// Bearer unless it is empty.
func New(todoItemsURL string, httpClient *http.Client) *Client {
	return &Client{TodoItemsURL: strings.TrimRight(todoItemsURL, "/"), HTTP: httpClient}
}

// pageSize is how many rows one /issues/items request asks for.
//
// It is a page size, not a ceiling. Todos follows pages until one comes back
// short, so this number bounds a single request rather than the whole backlog,
// and it can be tuned for round-trip cost without ever deciding how much of the
// board the Orchestrator is allowed to see.
const pageSize = 500

// maxPages bounds the follow loop so a server that never returns a short page
// cannot spin here forever. Reaching it is a bug — in the issues store, in this loop,
// or in an assumption about offset — and it is reported as an error rather than
// papered over with a partial read, because a partial read is exactly the
// failure this whole function exists to remove.
const maxPages = 200

// Todos returns every open todo, following pages until the issues store runs out.
//
// the issues store applies status, so it does the filtering: asking for everything and
// dropping the closed ones here spends the whole limit on done and archived
// rows and loses the open todos that fall off the end. Held todos are excluded
// by the issues store's default (fail-safe), and the autoworker tag — the box's
// documented session-tracking noise — is excluded too. Ordering is by priority,
// since a caller that reads the top of this list wants the most important
// todos, not the newest ones.
//
// This used to be a single request for a fixed 500 rows, and that stopped being
// enough: measured against the live board on 2026-08-17 it returned exactly 500
// of 635 open todos, and on 2026-08-21 exactly 500 of 638. A full page and a
// complete page look identical on the wire, so the Orchestrator — the box's single
// point of contact across every todo — was blind to 138 of them and nothing
// said so. A constant chosen to sit comfortably above a population is a dated
// measurement in the same way a stale comment is; raising it would only reset
// the clock. Following pages has no ceiling to outgrow.
//
// Paging by offset is sound here because the issues store's ordering is total:
// sort=priority is "ORDER BY priority DESC, created_at DESC, id", and the id
// tiebreak — which no two rows can share — is there precisely so that a limited
// read cannot silently return a different slice each time. Ties in priority
// alone would let SQLite reorder rows between requests, and pages over a
// reordering sort skip rows.
//
// The board is live, so a row inserted or deleted between two requests still
// shifts the window under us: an insert can hand the same row back on the next
// page. That is an artifact of this loop, not something the issues store said, so the
// loop resolves it by id. A delete can still cost one row, which is the residue
// offset paging cannot remove without a cursor; the issues store's list response
// carries neither a cursor nor a total.
func (c *Client) Todos(ctx context.Context) ([]Todo, error) {
	var (
		all  []Todo
		seen = map[string]bool{}
	)
	for page := 0; page < maxPages; page++ {
		batch, err := c.todoPage(ctx, page*pageSize)
		if err != nil {
			return nil, err
		}
		for _, todo := range batch {
			if seen[todo.ID] {
				continue
			}
			seen[todo.ID] = true
			all = append(all, todo)
		}
		if len(batch) < pageSize {
			return all, nil
		}
	}
	return nil, fmt.Errorf("todos: still returning full pages after %d requests of %d rows; refusing to report a partial board", maxPages, pageSize)
}

// todoPage fetches one page of open todos starting at offset.
func (c *Client) todoPage(ctx context.Context, offset int) ([]Todo, error) {
	u := c.TodoItemsURL + "?" + url.Values{
		"type":        {"todo"},
		"status":      {"open"},
		"sort":        {"priority"},
		"limit":       {strconv.Itoa(pageSize)},
		"offset":      {strconv.Itoa(offset)},
		"exclude_tag": {"autoworker"},
	}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("todos: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("todos: status %d", resp.StatusCode)
	}
	var todos []Todo
	if err := json.NewDecoder(resp.Body).Decode(&todos); err != nil {
		return nil, fmt.Errorf("todos decode: %w", err)
	}
	return todos, nil
}

// Revision is one prior state of an item (e.g. a kanban card's summary body as
// it was before a later update replaced it).
type Revision struct {
	Body       string `json:"body"`
	Status     string `json:"status"`
	ReplacedAt string `json:"replaced_at"`
	Reason     string `json:"reason"`
}

// Revisions returns the prior states of an item, newest first, exactly as
// the issues store orders them (ListRevisions is ORDER BY id DESC).
//
// Two things about the answer are easy to assume wrong, so they are written
// down here rather than left to the reader:
//
//   - It is newest first, not oldest first. Read as a progression it runs
//     backwards.
//   - Every element is a state the item has already left. the issues store snapshots
//     the old row on write, so the item's CURRENT body is not in this list at
//     all — a card updated three times returns three revisions, and the text it
//     says right now is none of them.
//
// An unknown item id is not an error: the issues store answers 200 with an empty
// array, the same as a real item nobody has edited yet. This client cannot tell
// those apart and neither can its caller.
func (c *Client) Revisions(ctx context.Context, itemID string) ([]Revision, error) {
	u := fmt.Sprintf("%s/%s/revisions", c.TodoItemsURL, url.PathEscape(itemID))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("todo revisions: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("todo revisions: status %d", resp.StatusCode)
	}
	var out []Revision
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("todo revisions decode: %w", err)
	}
	return out, nil
}
