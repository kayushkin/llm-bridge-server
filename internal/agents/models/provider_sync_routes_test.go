package models

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func postJSON(t *testing.T, url string, body string) (int, []byte) {
	t.Helper()
	resp, err := http.Post(url, "application/json", bytes.NewBufferString(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var answer bytes.Buffer
	if _, err := answer.ReadFrom(resp.Body); err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, answer.Bytes()
}

func TestCostPriorityAndShortNameRoutesSetWhatMsSets(t *testing.T) {
	store, server := newTestServer(t)

	if status, body := postJSON(t, server.URL+"/api/models/cost", `{"model":"claude-fable-5-1","input_cost":2.5,"output_cost":12}`); status != http.StatusOK {
		t.Fatalf("cost: %d %s", status, body)
	}
	if status, body := postJSON(t, server.URL+"/api/models/priority", `{"model":"claude-fable-5-1","priority":42}`); status != http.StatusOK {
		t.Fatalf("priority: %d %s", status, body)
	}
	if status, body := postJSON(t, server.URL+"/api/models/short-name", `{"model":"claude-fable-5-1","short_name":"fable-made-up"}`); status != http.StatusOK {
		t.Fatalf("short name: %d %s", status, body)
	}
	model, err := store.ResolveModel("claude-fable-5-1")
	if err != nil {
		t.Fatal(err)
	}
	if model.InputCost != 2.5 || model.OutputCost != 12 || model.Priority != 42 || model.ShortName != "fable-made-up" {
		t.Fatalf("model after the routes: input %v output %v priority %d short name %q", model.InputCost, model.OutputCost, model.Priority, model.ShortName)
	}
	if status, body := postJSON(t, server.URL+"/api/models/short-name", `{"model":"claude-fable-5-1","short_name":""}`); status != http.StatusOK {
		t.Fatalf("taking the short name away: %d %s", status, body)
	}
	if model, err := store.ResolveModel("claude-fable-5-1"); err != nil || model.ShortName != "" {
		t.Fatalf("after taking it away: %+v %v", model, err)
	}

	for name, request := range map[string][2]string{
		"unknown model":       {"/api/models/cost", `{"model":"no-such-model","input_cost":1,"output_cost":1}`},
		"cost missing":        {"/api/models/cost", `{"model":"claude-fable-5-1","input_cost":1}`},
		"negative cost":       {"/api/models/cost", `{"model":"claude-fable-5-1","input_cost":-1,"output_cost":1}`},
		"misspelled field":    {"/api/models/priority", `{"model":"claude-fable-5-1","prority":3}`},
		"priority missing":    {"/api/models/priority", `{"model":"claude-fable-5-1"}`},
		"unknown for priorty": {"/api/models/priority", `{"model":"no-such-model","priority":3}`},
		"short name missing":  {"/api/models/short-name", `{"model":"claude-fable-5-1"}`},
		"unknown for short":   {"/api/models/short-name", `{"model":"no-such-model","short_name":"x"}`},
	} {
		if status, body := postJSON(t, server.URL+request[0], request[1]); status != http.StatusBadRequest {
			t.Errorf("%s: %d %s, want 400", name, status, body)
		}
	}
}

func TestSyncRouteNamesTheModelsItAddedAndSkipsWhatItCannotAsk(t *testing.T) {
	store, _ := newTestServer(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"data":[
			{"id":"claude-fable-5-1","display_name":"Claude Fable 5.1","max_input_tokens":1000000,"type":"model"},
			{"id":"claude-new-6","display_name":"Claude New 6","max_input_tokens":200000,"type":"model"}],"has_more":false}`)
	}))
	t.Cleanup(upstream.Close)
	anthropicModelsEndpoint = upstream.URL
	t.Cleanup(func() { anthropicModelsEndpoint = "https://api.anthropic.com/v1/models" })
	t.Setenv("ANTHROPIC_API_KEY", "a-key-for-the-stand-in")
	t.Setenv("GOOGLE_API_KEY", "")

	handlers := NewHandlers(store)
	handlers.providerKeys = func() *AuthProfileStore {
		keys, err := NewAuthProfileStore(filepath.Join(t.TempDir(), "auth-profiles.json"))
		if err != nil {
			t.Fatal(err)
		}
		return keys
	}
	mux := http.NewServeMux()
	handlers.Register(mux, "")
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	status, body := postJSON(t, server.URL+"/api/sync", `{"providers":["anthropic","google","cohere"]}`)
	if status != http.StatusOK {
		t.Fatalf("sync: %d %s", status, body)
	}
	var answer providerSyncAnswer
	if err := json.Unmarshal(body, &answer); err != nil {
		t.Fatal(err)
	}
	if len(answer.Results) != 3 {
		t.Fatalf("results: %s", body)
	}
	anthropic, google, cohere := answer.Results[0], answer.Results[1], answer.Results[2]
	if anthropic.Provider != "anthropic" || len(anthropic.AddedModelIDs) != 1 || anthropic.AddedModelIDs[0] != "claude-new-6" || anthropic.UpdatedCount != 1 || anthropic.Error != "" {
		t.Errorf("anthropic: %+v", anthropic)
	}
	if google.SkippedBecause == "" || len(google.AddedModelIDs) != 0 {
		t.Errorf("google with no key was not skipped: %+v", google)
	}
	if cohere.SkippedBecause != "no sync support" {
		t.Errorf("cohere: %+v", cohere)
	}
	if _, err := store.ResolveModel("claude-new-6"); err != nil {
		t.Errorf("the added model is not in the store: %v", err)
	}
}
