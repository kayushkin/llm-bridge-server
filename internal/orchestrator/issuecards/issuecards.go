// Package issuecards reads the cards linked to a session from the issues
// store. The orchestrator uses it to fetch the *summary* of the task tied to a session — the card body is a
// pre-written summary (produced by the autoworker/classifier, not the
// orchestrator), so surfacing it costs the orchestrator nothing to produce.
package issuecards

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
)

// Card is the task tied to a session: a card, whose item is an issue.
type Card struct {
	CardID string `json:"card_id"`
	Item   struct {
		ID     string   `json:"id"`
		Title  string   `json:"title"`
		Body   string   `json:"body"`
		Status string   `json:"status"` // open | done | archived
		Tags   []string `json:"tags"`
	} `json:"item"`
}

type Client struct {
	BaseURL string
	HTTP    *http.Client
}

// New reads the cards linked to a session at baseURL, the root of the
// issues routes (/issues), through httpClient.
func New(baseURL string, httpClient *http.Client) *Client {
	return &Client{BaseURL: baseURL, HTTP: httpClient}
}

// CardsForSession returns the cards linked to a bridge session via the
// entity-link reverse lookup. A session with no card returns an empty slice,
// not an error — most sessions simply have no task card yet.
func (c *Client) CardsForSession(ctx context.Context, sessionID string) ([]Card, error) {
	u := fmt.Sprintf("%s/entities/session/%s/cards", c.BaseURL, url.PathEscape(sessionID))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("kanban cards for %s: %w", sessionID, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("kanban cards for %s: status %d", sessionID, resp.StatusCode)
	}
	var out []Card
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("kanban cards decode: %w", err)
	}
	return out, nil
}
