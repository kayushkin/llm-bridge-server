package grantclient

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestTheServiceTokenIsSentOnlyWhenConfigured(t *testing.T) {
	var mutex sync.Mutex
	var seen []http.Header
	grantStore := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mutex.Lock()
		seen = append(seen, r.Header.Clone())
		mutex.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	}))
	defer grantStore.Close()

	if _, err := New(grantStore.URL, "grant-store-service-token").EffectiveResourceIDs(t.Context(), "principal_000001", "can_dispatch_on", "instance"); err != nil {
		t.Fatal(err)
	}
	if _, err := New(grantStore.URL, "grant-store-service-token").EffectiveResourceIDs(t.Context(), "principal_000001", "can_use", "tool"); err != nil {
		t.Fatal(err)
	}
	if _, err := New(grantStore.URL, "").EffectiveResourceIDs(t.Context(), "principal_000001", "can_dispatch_on", "instance"); err != nil {
		t.Fatal(err)
	}

	if len(seen) != 3 {
		t.Fatalf("grant-store saw %d requests, want 3", len(seen))
	}
	for index, header := range seen[:2] {
		if got := header.Values(ServiceTokenHeader); len(got) != 1 || got[0] != "grant-store-service-token" {
			t.Errorf("call %d with a token configured sent %s %v, want the token", index, ServiceTokenHeader, got)
		}
	}
	if _, present := seen[2][http.CanonicalHeaderKey(ServiceTokenHeader)]; present {
		t.Errorf("a client with no token configured sent %s", ServiceTokenHeader)
	}
}

// grant-store answers 404 on the effective route only for a principal
// principal-store does not know, in its own JSON error. A router's plain-text
// 404 means the URL is not a grant-store route, which says nothing about the
// principal. Both bodies are as measured from a live grant-store on 2026-11-30.
func TestOnlyGrantStoresOwn404MeansThePrincipalIsUnknown(t *testing.T) {
	for _, answer := range []struct {
		name, contentType, body string
		principalUnknown        bool
	}{
		{"grant-store's own answer", "application/json", `{"error":"not found: principal principal_999999 does not exist in principal-store"}` + "\n", true},
		{"a router's answer for a route it does not serve", "text/plain; charset=utf-8", "404 page not found\n", false},
		{"a JSON body that is not grant-store's error", "application/json", `{"message":"no such route"}`, false},
	} {
		t.Run(answer.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", answer.contentType)
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(answer.body))
			}))
			defer server.Close()
			_, err := New(server.URL, "").EffectiveResourceIDs(t.Context(), "principal_999999", "can_use", "tool")
			if err == nil {
				t.Fatal("a 404 answered no error")
			}
			if got := errors.Is(err, ErrPrincipalUnknown); got != answer.principalUnknown {
				t.Fatalf("errors.Is(err, ErrPrincipalUnknown) = %v, want %v: %v", got, answer.principalUnknown, err)
			}
			if !strings.Contains(err.Error(), strings.TrimSpace(answer.body)) {
				t.Errorf("the error does not carry the answer's body: %v", err)
			}
		})
	}
}
