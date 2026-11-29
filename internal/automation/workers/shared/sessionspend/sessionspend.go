// Package sessionspend asks llm-bridge-server what sessions have spent.
//
// The spend ceiling's two halves (the autoworker's per-session cap and
// spend-ceiling-guard's hold) both price a task tree by the sessions linked to
// its cards. A session's whole-life cost belongs to llm-bridge-server: it is
// `spendUsd` on the session summary. log-store's /sessions/aggregates used to
// carry a `cost_usd` copy, and dropped it on 2026-09-16 because it
// double-counted; both halves went on decoding that missing field as $0 for two
// months, so no ceiling could be reached. This package reads the owner's field
// and refuses an answer that does not carry it, so the same drift fails loudly
// next time.
package sessionspend

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
)

// SummaryLookupPath is llm-bridge-server's session summary lookup. Its POST
// form takes the session ids in the body, because a long id list outgrows a
// URL.
const SummaryLookupPath = "/sessions/summary"

// summaryLookupRequest is the slice of llm-bridge-server's SummaryLookupRequest
// this package sends.
type summaryLookupRequest struct {
	SessionIDs []string `json:"session_ids"`
	Limit      int      `json:"limit"`
	Before     string   `json:"before,omitempty"`
}

// summaryLookupResponse is the slice of llm-bridge-server's SummaryResponse
// this package reads. SpendUSD is a pointer so an answer without the field is
// told apart from a session that spent nothing.
type summaryLookupResponse struct {
	Sessions []struct {
		SessionID string   `json:"sessionId"`
		SpendUSD  *float64 `json:"spendUsd"`
	} `json:"sessions"`
	Next *string `json:"next"`
}

// Lookup answers what sessions have spent, and remembers each answer for its
// own lifetime. Make one per tick: spend grows, so a remembered answer is only
// good for the tick that asked.
type Lookup struct {
	httpClient       *http.Client
	bridgeURL        string
	spendBySessionID map[string]float64
	unknownToBridge  map[string]bool
}

// NewLookup returns a Lookup that asks the llm-bridge-server at bridgeURL.
// The client carries the bridge's service token (internal/bridgeauth).
func NewLookup(httpClient *http.Client, bridgeURL string) *Lookup {
	return &Lookup{
		httpClient:       httpClient,
		bridgeURL:        bridgeURL,
		spendBySessionID: map[string]float64{},
		unknownToBridge:  map[string]bool{},
	}
}

// SpendUSDBySessionID returns what each named session has spent in its whole
// life, in US dollars. A session the bridge does not know is left out of the
// map: it has billed nothing through the bridge. Every other session is in it.
//
// It fails when the bridge cannot be read, answers with a status other than
// 200, or answers a session without `spendUsd`.
func (lookup *Lookup) SpendUSDBySessionID(sessionIDs []string) (map[string]float64, error) {
	var notYetAsked []string
	seen := map[string]bool{}
	for _, sessionID := range sessionIDs {
		if seen[sessionID] {
			continue
		}
		seen[sessionID] = true
		if _, known := lookup.spendBySessionID[sessionID]; known {
			continue
		}
		if lookup.unknownToBridge[sessionID] {
			continue
		}
		notYetAsked = append(notYetAsked, sessionID)
	}
	if len(notYetAsked) > 0 {
		answered, err := lookup.fetch(notYetAsked)
		if err != nil {
			return nil, err
		}
		for _, sessionID := range notYetAsked {
			spend, ok := answered[sessionID]
			if !ok {
				lookup.unknownToBridge[sessionID] = true
				continue
			}
			lookup.spendBySessionID[sessionID] = spend
		}
	}
	spendBySessionID := make(map[string]float64, len(seen))
	for sessionID := range seen {
		if spend, ok := lookup.spendBySessionID[sessionID]; ok {
			spendBySessionID[sessionID] = spend
		}
	}
	return spendBySessionID, nil
}

// SessionsUnknownToBridge lists, sorted, the sessions asked about that the
// bridge does not know.
func (lookup *Lookup) SessionsUnknownToBridge() []string {
	out := make([]string, 0, len(lookup.unknownToBridge))
	for sessionID := range lookup.unknownToBridge {
		out = append(out, sessionID)
	}
	sort.Strings(out)
	return out
}

// fetch asks the bridge for the named sessions, following its pages until it
// says there are no more.
func (lookup *Lookup) fetch(sessionIDs []string) (map[string]float64, error) {
	answered := make(map[string]float64, len(sessionIDs))
	before := ""
	for {
		body, err := json.Marshal(summaryLookupRequest{SessionIDs: sessionIDs, Limit: len(sessionIDs), Before: before})
		if err != nil {
			return nil, fmt.Errorf("encode session summary lookup: %w", err)
		}
		response, err := lookup.httpClient.Post(lookup.bridgeURL+SummaryLookupPath, "application/json", bytes.NewReader(body))
		if err != nil {
			return nil, fmt.Errorf("session summary lookup: %w", err)
		}
		var page summaryLookupResponse
		decodeErr := func() error {
			defer response.Body.Close()
			if response.StatusCode != http.StatusOK {
				return fmt.Errorf("session summary lookup: %s", response.Status)
			}
			if err := json.NewDecoder(response.Body).Decode(&page); err != nil {
				return fmt.Errorf("decode session summary lookup: %w", err)
			}
			return nil
		}()
		if decodeErr != nil {
			return nil, decodeErr
		}
		for _, session := range page.Sessions {
			if session.SpendUSD == nil {
				return nil, fmt.Errorf("session summary lookup answered session %s without spendUsd, so its spend is unknown", session.SessionID)
			}
			answered[session.SessionID] = *session.SpendUSD
		}
		if page.Next == nil || *page.Next == "" {
			return answered, nil
		}
		before = *page.Next
	}
}
