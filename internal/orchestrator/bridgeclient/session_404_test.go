package bridgeclient

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// llm-bridge-server answers a session it does not have with 404 and the plain
// text "session not found" (http.Error). Go's router answers a route the
// server does not have with 404 "404 page not found", which means the base URL
// or path is wrong. Only the first is a missing session.
func TestOnlyTheBridgesOwn404IsAMissingSession(t *testing.T) {
	for _, c := range []struct {
		name        string
		answer      func(w http.ResponseWriter, r *http.Request)
		wantMissing bool
	}{
		{"the bridge's own miss", func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "session not found", http.StatusNotFound)
		}, true},
		{"Go's router text for an unknown route", http.NotFound, false},
		{"a 404 from something in front of the bridge", func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, `{"error":"no such upstream"}`, http.StatusNotFound)
		}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(c.answer))
			defer server.Close()
			_, err := New(server.URL, server.Client()).Session(context.Background(), "br_1")
			if err == nil {
				t.Fatal("Session returned no error for a 404")
			}
			if got := errors.Is(err, ErrSessionNotFound); got != c.wantMissing {
				t.Fatalf("errors.Is(err, ErrSessionNotFound) = %v, want %v (err: %v)", got, c.wantMissing, err)
			}
			if !c.wantMissing && !strings.Contains(err.Error(), "404") {
				t.Fatalf("error %q does not name the status", err)
			}
		})
	}
}

func TestModelOfRoleReadsTheRolesFirstModelAndRefusesOneWithNoID(t *testing.T) {
	for _, test := range []struct {
		name, body string
		wantID     string
	}{
		{"a model", `{"id":"model-a","provider":"anthropic","name":"A"}`, "model-a"},
		{"no id", `{"provider":"anthropic"}`, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/models/api/roles/best" {
					t.Errorf("path %s, want /models/api/roles/best", r.URL.Path)
				}
				fmt.Fprint(w, test.body)
			}))
			defer server.Close()
			model, err := New(server.URL, server.Client()).ModelOfRole(context.Background(), "best")
			if test.wantID == "" {
				if err == nil {
					t.Fatalf("a model with no id was taken: %+v", model)
				}
				return
			}
			if err != nil || model.ID != test.wantID {
				t.Fatalf("ModelOfRole = %+v, %v; want %s", model, err, test.wantID)
			}
		})
	}
}
