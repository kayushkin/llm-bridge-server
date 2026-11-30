package matrix

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// A client set to refuse writes sends no write to Synapse, and still reads.
func TestRefuseWritesStopsEveryWriteBeforeItLeavesAndKeepsReads(t *testing.T) {
	var writes, reads atomic.Int32
	synapse := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			reads.Add(1)
			_, _ = w.Write([]byte(`{"user_id":"@someone:example.org"}`))
			return
		}
		writes.Add(1)
		_, _ = w.Write([]byte(`{"event_id":"$made-up","content_uri":"mxc://example.org/made-up","room_id":"!made-up:example.org"}`))
	}))
	defer synapse.Close()

	client := NewClient(synapse.URL, "made-up-token")
	client.RefuseWrites("a test")

	if _, err := client.SendMessage("!room:example.org", "hello"); !errors.Is(err, ErrWritesRefused) {
		t.Fatalf("SendMessage: want ErrWritesRefused, got %v", err)
	}
	if _, err := client.SendReaction("!room:example.org", "$event", "👍"); !errors.Is(err, ErrWritesRefused) {
		t.Fatalf("SendReaction: want ErrWritesRefused, got %v", err)
	}
	if _, err := client.UploadMedia([]byte("x"), "text/plain", "x.txt"); !errors.Is(err, ErrWritesRefused) {
		t.Fatalf("UploadMedia: want ErrWritesRefused, got %v", err)
	}
	if _, err := client.Redact("!room:example.org", "$event"); !errors.Is(err, ErrWritesRefused) {
		t.Fatalf("Redact: want ErrWritesRefused, got %v", err)
	}
	if _, err := client.CreateDM("@someone:example.org"); !errors.Is(err, ErrWritesRefused) {
		t.Fatalf("CreateDM: want ErrWritesRefused, got %v", err)
	}
	if writes.Load() != 0 {
		t.Fatalf("%d writes reached Synapse", writes.Load())
	}
	if _, err := client.request(http.MethodGet, "/_matrix/client/v3/account/whoami", nil); err != nil {
		t.Fatalf("a read was refused: %v", err)
	}
	if reads.Load() != 1 {
		t.Fatalf("want 1 read at Synapse, got %d", reads.Load())
	}
}

// A client never told to refuse writes sends them, as before.
func TestAClientNotToldToRefuseSendsWrites(t *testing.T) {
	var writes atomic.Int32
	synapse := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writes.Add(1)
		}
		_, _ = w.Write([]byte(`{"event_id":"$made-up"}`))
	}))
	defer synapse.Close()
	if _, err := NewClient(synapse.URL, "made-up-token").SendMessage("!room:example.org", "hello"); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	if writes.Load() != 1 {
		t.Fatalf("want 1 write at Synapse, got %d", writes.Load())
	}
}
