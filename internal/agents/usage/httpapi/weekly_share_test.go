package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/agents/usage"
	sessionlogstore "github.com/kayushkin/llm-bridge-server/internal/sessionlog/store"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge-server/postgresstorage/postgrestest"
	"github.com/kayushkin/llm-bridge/msg"
)

func TestSessionWeeklySharePricesEachPartAtItsOwnRate(t *testing.T) {
	bridgeModule, err := store.Module()
	if err != nil {
		t.Fatal(err)
	}
	logModule, err := sessionlogstore.Module()
	if err != nil {
		t.Fatal(err)
	}
	db := postgrestest.NewDatabase(t, bridgeModule, logModule)
	core := db.Open(bridgeModule)
	sessions, err := store.New(core, db.Open(bridgeModule))
	if err != nil {
		t.Fatal(err)
	}
	logDB := db.Open(logModule)
	logs := sessionlogstore.New(logDB, db.Open(logModule))
	defer logs.Close()
	limits := newTestUsageStore(t)
	server := New(limits, nil, nil, nil, nil, nil, 2*time.Hour, SpendCollectors{})
	server.UseSessionCosts(sessions, logs)
	h := int64(3600)
	start := time.Now().Truncate(time.Hour).Unix() - 4*h
	for id, harness := range map[string]msg.Harness{"first": msg.HarnessClaudeCode, "second": msg.HarnessClaudeCode, "other": msg.HarnessCodex} {
		if err = sessions.CreateSession(&store.Session{SessionID: id, Harness: harness, State: "idle"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = core.Exec("UPDATE sessions SET created_at=to_timestamp($1)", start); err != nil {
		t.Fatal(err)
	}
	// The first session resumes. Only $30 of its $40 belongs to the new tier.
	if _, err = logDB.Exec(`INSERT INTO session_usage_by_hour (session_id,hour_start_unix,session_cost_total_usd)
		VALUES ('first',$1,10), ('first',$2,40), ('second',$2,20), ('other',$2,999)`, start, start+3*h); err != nil {
		t.Fatal(err)
	}
	if _, err = logDB.Exec(`INSERT INTO events (session_id,type,data,created_at) VALUES
		('first','session_cost','{"session_cost":{"total_usd":10}}',to_timestamp($1)),
		('first','session_cost','{"session_cost":{"total_usd":40}}',to_timestamp($2))`, start+1, start+3*h); err != nil {
		t.Fatal(err)
	}
	reset := start + 7*24*h
	for i, pct := range []float64{0, 10, 10, 10, 15} {
		tier := "old"
		if i >= 2 {
			tier = "new"
		}
		if err = limits.SaveLimits(usage.ProviderLimits{Provider: "anthropic", Tier: tier, PlanType: "max", SnapshotAt: start + int64(i)*h, Source: "api", Windows: map[string]*usage.LimitWindow{
			"seven_day": {UsedPercent: pct, ResetsAt: &reset}, "seven_day_opus": {UsedPercent: 90, ResetsAt: &reset},
		}}, nil); err != nil {
			t.Fatal(err)
		}
	}
	request := func(id string) *httptest.ResponseRecorder {
		answer := httptest.NewRecorder()
		server.ServeHTTP(answer, httptest.NewRequest(http.MethodGet, "/api/usage/sessions/"+id+"/weekly-share", nil))
		return answer
	}
	answer := request("first")
	var share usage.SessionWeeklyShare
	if answer.Code != 200 || json.Unmarshal(answer.Body.Bytes(), &share) != nil || share.WeeklyUSD == nil || *share.WeeklyUSD != 1000 || share.PreviousUSD != 10 || share.PreviousPercent == nil || *share.PreviousPercent != 10 || share.AccountPercent != 15 {
		t.Fatalf("first session response %d %s", answer.Code, answer.Body)
	}
	answer = request("second")
	var second usage.SessionWeeklyShare
	if answer.Code != 200 || json.Unmarshal(answer.Body.Bytes(), &second) != nil || second.PreviousUSD != 0 {
		t.Fatalf("second session got first session's costs: %s", answer.Body)
	}
	if request("other").Code != 204 || request("unknown").Code != 404 {
		t.Fatal("expected no data for the other provider and a missing session to be unknown")
	}
	server.limitsStaleAge = 0
	if request("first").Code != 204 {
		t.Fatal("stale snapshot still visible")
	}
}
