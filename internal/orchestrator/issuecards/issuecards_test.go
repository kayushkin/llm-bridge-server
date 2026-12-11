package issuecards

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The token is an argument, not a read of the environment: main hands New the
// kanban_store_service_token setting. An empty one is left off, not sent blank.
// The base URL is the root of the issues routes, /issues, and the client
// adds nothing of its own before entities/.
func TestCardsForSessionAsksUnderTheBaseURL(t *testing.T) {
	var asked string
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.Path
		w.Write([]byte(`[]`))
	}))
	defer stub.Close()
	if _, err := New(stub.URL+"/issues", stub.Client()).CardsForSession(context.Background(), "br_1"); err != nil {
		t.Fatal(err)
	}
	if asked != "/issues/entities/session/br_1/cards" {
		t.Errorf("asked %q, want /issues/entities/session/br_1/cards", asked)
	}
}
