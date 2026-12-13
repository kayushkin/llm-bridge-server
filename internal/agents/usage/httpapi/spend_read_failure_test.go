package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// A failed store read inside assembleProvider used to answer 200 with every
// figure at zero, or with the whole credit still left — indistinguishable from
// an account that has spent nothing (card 0e5d003c measured both). Since
// 2026-12-12 a failed read fails the answer and says which read failed.

// unreadableSpendServer returns a server whose store is closed, so every read
// it makes fails. This is measurement (a) from card 0e5d003c.
func unreadableSpendServer(t *testing.T) *Server {
	t.Helper()
	store, pool := newTestUsageStoreAndPool(t)
	srv := New(store, nil, nil, nil, nil, nil, time.Hour, SpendCollectors{})
	saveMeta(t, store, "anthropic", "k1", "primary")
	saveSpend(t, store, "anthropic", "k1", daysAgoDate(0), 250)
	if err := pool.Close(); err != nil {
		t.Fatalf("Close the store's pool: %v", err)
	}
	return srv
}

func TestAFailedSpendReadFailsTheAnswerAndNamesTheRead(t *testing.T) {
	srv := unreadableSpendServer(t)

	response := do(t, srv, "GET", "/api/usage/spend/keys", "")

	if response.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500; body %s", response.Code, response.Body.String())
	}
	var answer struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil {
		t.Fatalf("body is not an error answer: %v: %s", err, response.Body.String())
	}
	// The first read to fail is the 24h per-key totals of the first provider,
	// and the store's own error must reach the reader.
	for _, want := range []string{"anthropic", "per-key spend over 24h", "database is closed"} {
		if !strings.Contains(answer.Error, want) {
			t.Errorf("error %q does not contain %q", answer.Error, want)
		}
	}
	if strings.Contains(response.Body.String(), "total_usd_24h") {
		t.Errorf("a failed read still answered figures: %s", response.Body.String())
	}
}

func TestAHealthySpendReadAnswersItsFigures(t *testing.T) {
	srv, store := newSpendServer(t)
	saveMeta(t, store, "anthropic", "k1", "primary")
	saveSpend(t, store, "anthropic", "k1", daysAgoDate(0), 250)

	response := do(t, srv, "GET", "/api/usage/spend/keys", "")

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body %s", response.Code, response.Body.String())
	}
	var answer SpendKeysResponse
	if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	if answer.Anthropic.Total24h != 250 {
		t.Errorf("anthropic 24h = %v, want 250", answer.Anthropic.Total24h)
	}
}
