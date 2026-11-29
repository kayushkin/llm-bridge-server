package sessionspend_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/automation/workers/shared/sessionspend"
	"github.com/kayushkin/llm-bridge-server/internal/automation/workers/shared/sessionspend/sessionspendtest"
)

func TestSpendIsReadFromTheBridgesSpendUSD(t *testing.T) {
	bridgeURL := sessionspendtest.ServeSpend(t, map[string]float64{"s1": 1.25, "s2": 0})
	got, err := sessionspend.NewLookup(http.DefaultClient, bridgeURL).SpendUSDBySessionID([]string{"s1", "s2", "s1"})
	if err != nil {
		t.Fatalf("SpendUSDBySessionID: %v", err)
	}
	want := map[string]float64{"s1": 1.25, "s2": 0}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("spend = %v, want %v", got, want)
	}
}

// The bug this package was written for: log-store stopped serving cost_usd and
// both spend readers decoded every session as $0 for two months. An answer
// without the field must be an error, never a zero.
func TestAnAnswerWithoutSpendUSDIsAnError(t *testing.T) {
	bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"sessions":[{"sessionId":"s1","cost_usd":9}],"next":null}`))
	}))
	t.Cleanup(bridge.Close)

	_, err := sessionspend.NewLookup(http.DefaultClient, bridge.URL).SpendUSDBySessionID([]string{"s1"})
	if err == nil || !strings.Contains(err.Error(), "spendUsd") {
		t.Fatalf("err = %v, want an error naming the missing spendUsd", err)
	}
}

func TestAFailingStatusIsAnErrorEvenWithAWellFormedBody(t *testing.T) {
	bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"sessions":[],"next":null}`))
	}))
	t.Cleanup(bridge.Close)

	if _, err := sessionspend.NewLookup(http.DefaultClient, bridge.URL).SpendUSDBySessionID([]string{"s1"}); err == nil {
		t.Fatal("a 401 was read as a successful answer")
	}
}

func TestASessionTheBridgeDoesNotKnowIsLeftOutAndListed(t *testing.T) {
	bridgeURL := sessionspendtest.ServeSpend(t, map[string]float64{"s1": 2})
	lookup := sessionspend.NewLookup(http.DefaultClient, bridgeURL)
	got, err := lookup.SpendUSDBySessionID([]string{"s1", "gone"})
	if err != nil {
		t.Fatalf("SpendUSDBySessionID: %v", err)
	}
	if _, present := got["gone"]; present || got["s1"] != 2 {
		t.Fatalf("spend = %v, want only s1 at 2", got)
	}
	if unknown := lookup.SessionsUnknownToBridge(); !reflect.DeepEqual(unknown, []string{"gone"}) {
		t.Fatalf("unknown = %v, want [gone]", unknown)
	}
}

// Each session is asked about once per Lookup, and an empty list asks nothing:
// the bridge answers an empty session_ids list with a 400.
func TestEachSessionIsAskedOnceAndNoSessionsAsksNothing(t *testing.T) {
	var asked [][]string
	bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			SessionIDs []string `json:"session_ids"`
		}
		json.NewDecoder(r.Body).Decode(&request)
		asked = append(asked, request.SessionIDs)
		sessions := []map[string]any{}
		for _, id := range request.SessionIDs {
			sessions = append(sessions, map[string]any{"sessionId": id, "spendUsd": 1.0})
		}
		json.NewEncoder(w).Encode(map[string]any{"sessions": sessions, "next": nil})
	}))
	t.Cleanup(bridge.Close)

	lookup := sessionspend.NewLookup(http.DefaultClient, bridge.URL)
	if _, err := lookup.SpendUSDBySessionID(nil); err != nil {
		t.Fatalf("empty lookup: %v", err)
	}
	if _, err := lookup.SpendUSDBySessionID([]string{"s1", "s2"}); err != nil {
		t.Fatalf("first lookup: %v", err)
	}
	got, err := lookup.SpendUSDBySessionID([]string{"s2", "s3"})
	if err != nil {
		t.Fatalf("second lookup: %v", err)
	}
	if !reflect.DeepEqual(got, map[string]float64{"s2": 1, "s3": 1}) {
		t.Fatalf("second lookup = %v", got)
	}
	if !reflect.DeepEqual(asked, [][]string{{"s1", "s2"}, {"s3"}}) {
		t.Fatalf("asked = %v, want [[s1 s2] [s3]]", asked)
	}
}

func TestEveryPageIsRead(t *testing.T) {
	var befores []string
	bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Before string `json:"before"`
		}
		json.NewDecoder(r.Body).Decode(&request)
		befores = append(befores, request.Before)
		if request.Before == "" {
			w.Write([]byte(`{"sessions":[{"sessionId":"s1","spendUsd":1}],"next":"cursor-1"}`))
			return
		}
		w.Write([]byte(`{"sessions":[{"sessionId":"s2","spendUsd":2}],"next":null}`))
	}))
	t.Cleanup(bridge.Close)

	got, err := sessionspend.NewLookup(http.DefaultClient, bridge.URL).SpendUSDBySessionID([]string{"s1", "s2"})
	if err != nil {
		t.Fatalf("SpendUSDBySessionID: %v", err)
	}
	if !reflect.DeepEqual(got, map[string]float64{"s1": 1, "s2": 2}) {
		t.Fatalf("spend = %v", got)
	}
	if !reflect.DeepEqual(befores, []string{"", "cursor-1"}) {
		t.Fatalf("pages asked = %q, want the first and then cursor-1", befores)
	}
}
