package bridgeauth

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestOnlyTheBridgeHostGetsTheToken pins the host check: reminder-coordinator
// calls dash with the same default transport, and this token must never reach
// it or anything else that is not the bridge.
func TestOnlyTheBridgeHostGetsTheToken(t *testing.T) {
	const token = "llm-bridge-service-principal-token-v1.worker-0123456789"
	seen := make(chan string, 2)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.Header.Get(AuthorizationHeader)
		w.Write([]byte(`{}`))
	})
	bridge := httptest.NewServer(handler)
	defer bridge.Close()
	somethingElse := httptest.NewServer(handler)
	defer somethingElse.Close()

	originalTransport, originalClientTransport := http.DefaultTransport, http.DefaultClient.Transport
	t.Cleanup(func() {
		http.DefaultTransport, http.DefaultClient.Transport = originalTransport, originalClientTransport
	})

	if err := StampRequestsToBridge(bridge.URL, token); err != nil {
		t.Fatal(err)
	}
	if _, err := http.Get(bridge.URL + "/sessions"); err != nil {
		t.Fatal(err)
	}
	if got := <-seen; got != "Bearer "+token {
		t.Fatalf("the bridge should get the token, got %q", got)
	}
	if _, err := http.Get(somethingElse.URL + "/api/calendar/google"); err != nil {
		t.Fatal(err)
	}
	if got := <-seen; got != "" {
		t.Fatalf("another service must not see the bridge token, got %q", got)
	}
	if err := StampRequestsToBridge("not a url", token); err == nil {
		t.Fatal("a bridge URL with no host must be refused, not ignored")
	}
}

// TestAClientLeftOnTheDefaultTransportGetsTheToken pins where the stamp goes.
// http.Get uses http.DefaultClient, so the test above passes when the stamp is put
// on DefaultClient alone. issuesclient and the other clients here build their own
// http.Client with Transport nil, which uses http.DefaultTransport, and only a
// stamp on DefaultTransport reaches them.
func TestAClientLeftOnTheDefaultTransportGetsTheToken(t *testing.T) {
	const token = "llm-bridge-service-principal-token-v1.worker-0123456789"
	seen := make(chan string, 1)
	bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.Header.Get(AuthorizationHeader)
		w.Write([]byte(`{}`))
	}))
	defer bridge.Close()

	originalTransport, originalClientTransport := http.DefaultTransport, http.DefaultClient.Transport
	t.Cleanup(func() {
		http.DefaultTransport, http.DefaultClient.Transport = originalTransport, originalClientTransport
	})

	if err := StampRequestsToBridge(bridge.URL, token); err != nil {
		t.Fatal(err)
	}
	clientOfItsOwn := &http.Client{}
	if _, err := clientOfItsOwn.Get(bridge.URL + "/sessions"); err != nil {
		t.Fatal(err)
	}
	if got := <-seen; got != "Bearer "+token {
		t.Fatalf("a client with Transport nil should send the token, got %q", got)
	}
}

// TestAnUnsetTokenLeavesTheDefaultTransportAlone pins the early return. The
// package promises that with no token the bridge's 401 names the missing
// credential; without the early return every call would send "Bearer " with
// nothing after it instead of no credential at all.
func TestAnUnsetTokenLeavesTheDefaultTransportAlone(t *testing.T) {
	originalTransport, originalClientTransport := http.DefaultTransport, http.DefaultClient.Transport
	t.Cleanup(func() {
		http.DefaultTransport, http.DefaultClient.Transport = originalTransport, originalClientTransport
	})

	if err := StampRequestsToBridge("http://127.0.0.1:8160", ""); err != nil {
		t.Fatal(err)
	}
	if http.DefaultTransport != originalTransport || http.DefaultClient.Transport != originalClientTransport {
		t.Fatal("an unset token replaced the default transport; it should leave it alone")
	}
}
