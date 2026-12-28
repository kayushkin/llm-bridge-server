package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// answering is a server that gives each path's answer and keeps the queries
// it was asked.
func answering(t *testing.T, answers map[string]string) (server string, asked *[]string) {
	t.Helper()
	asked = &[]string{}
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*asked = append(*asked, r.URL.Path+"?"+r.URL.Query().Encode())
		answer, found := answers[r.URL.Path]
		if !found {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(answer))
	}))
	t.Cleanup(fake.Close)
	t.Setenv(postingTokenEnvironmentVariable, "token")
	return fake.URL, asked
}

func runFor(t *testing.T, arguments ...string) string {
	t.Helper()
	var out bytes.Buffer
	if err := run(arguments, &out); err != nil {
		t.Fatalf("bridge-sessions %q: %v", arguments, err)
	}
	return out.String()
}

func TestSearchAsksOnceAndPrintsWhatTheHitsCarry(t *testing.T) {
	server, asked := answering(t, map[string]string{"/sessions/search": `[{"session_id":"br_1","harness":"codex","display_name":"Kiln plans","state":"idle",
		"updated_at":"2026-06-01T19:00:00Z","match_count":3,"excerpt":{"event_id":7,"sent_at":"2026-06-01T18:00:00Z","text":"fire the kiln"}}]`})
	out := runFor(t, "search", "kiln", "--server", server, "--since", "2026-06-01", "--until", "2026-06-02", "--project", "Pottery", "--repo", "kiln-firmware", "--machine", "attic", "--harness", "codex", "--all", "--limit", "5")
	want := "/sessions/search?every_session=true&harness=codex&limit=5&machine=attic&project=Pottery&q=kiln&repo=kiln-firmware&since=2026-06-01T00%3A00%3A00-07%3A00&until=2026-06-03T00%3A00%3A00-07%3A00"
	if len(*asked) != 1 || (*asked)[0] != want {
		t.Errorf("asked %q, want only %q", *asked, want)
	}
	for _, part := range []string{"br_1", "Kiln plans", "(3 matches)", "Jun 01 12:00", "Jun 01 11:00: fire the kiln"} {
		if !strings.Contains(out, part) {
			t.Errorf("printed %q, want it to hold %q", out, part)
		}
	}
}

func TestDeepSearchSaysHowFarBackItRead(t *testing.T) {
	server, asked := answering(t, map[string]string{
		"/sessions/deep-search": `{"hits":[{"session_id":"br_1","match_count":2},{"session_id":"br_gone","match_count":1}],"complete":false,"read_back_to":"2026-06-01T19:00:00Z"}`,
		"/sessions/br_1":        `{"session_id":"br_1","display_name":"Kiln plans"}`,
	})
	out := runFor(t, "deep-search", "kiln", "--server", server, "--time-limit", "30")
	if want := "/sessions/deep-search?limit=20&q=kiln&time_limit_seconds=30"; (*asked)[0] != want {
		t.Errorf("asked %q, want %q", (*asked)[0], want)
	}
	for _, part := range []string{"Kiln plans", "br_gone", "read back to Jun 01 2026 12:00 only", "--until 2026-06-01T19:00:00Z"} {
		if !strings.Contains(out, part) {
			t.Errorf("printed %q, want it to hold %q", out, part)
		}
	}
}

func TestASearchForNothingIsRefused(t *testing.T) {
	server, asked := answering(t, nil)
	for _, arguments := range [][]string{{"search"}, {"search", "kiln", "--since", "June"}, {"deep-search"}, {"deep-search", "kiln", "--repo", "kiln-firmware"}} {
		if err := run(append(arguments, "--server", server), &bytes.Buffer{}); err == nil {
			t.Errorf("bridge-sessions %q: want an error", arguments)
		}
	}
	if len(*asked) != 0 {
		t.Errorf("asked %q, want nothing", *asked)
	}
}
