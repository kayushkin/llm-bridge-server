package references

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// predictionOfSize is prediction_000001's record, exactly size bytes long:
// the padding is in its claim.
func predictionOfSize(t *testing.T, size int) json.RawMessage {
	t.Helper()
	const head, tail = `{"id":"prediction_000001","title":"Rain today","claim":"`, `"}`
	padding := size - len(head) - len(tail)
	if padding < 0 {
		t.Fatalf("a prediction cannot be %d bytes", size)
	}
	return json.RawMessage(head + strings.Repeat("a", padding) + tail)
}

// predictionReads are the two ways a record reaches the resolver: read by a
// Go call from a store in this process, and fetched from a store that runs
// apart. Each builds a resolver whose prediction-store answers record, and
// counts the reads.
var predictionReads = []struct {
	name     string
	resolver func(t *testing.T, record json.RawMessage, reads *atomic.Int32) *Resolver
}{
	{"in process", func(_ *testing.T, record json.RawMessage, reads *atomic.Int32) *Resolver {
		return &Resolver{
			Types: Types,
			InProcess: InProcessServices{
				Services: []string{"prediction-store"},
				Readers: map[string]InProcessReader{"prediction": {
					Record: func(context.Context, string, InProcessAsker) (json.RawMessage, error) {
						reads.Add(1)
						return record, nil
					},
				}},
			},
			Credentials: &Credentials{},
			Access:      &AccessChecker{Directory: fakeAccess{}, TTL: time.Minute},
			RecordTTL:   time.Minute, MissTTL: time.Minute, LookupTimeout: 10 * time.Second, Concurrency: 2,
		}
	}},
	{"over HTTP", func(t *testing.T, record json.RawMessage, reads *atomic.Int32) *Resolver {
		store := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			reads.Add(1)
			w.Write(record)
		}))
		t.Cleanup(store.Close)
		return &Resolver{
			Types: Types, ServiceURLs: map[string]string{"prediction-store": store.URL},
			Credentials: &Credentials{HTTPClient: http.DefaultClient},
			Access:      &AccessChecker{Directory: fakeAccess{}, TTL: time.Minute},
			HTTPClient:  http.DefaultClient, RecordTTL: time.Minute, MissTTL: time.Minute, LookupTimeout: 10 * time.Second, Concurrency: 2,
		}
	}},
}

const predictionPage = "/predictions?id=prediction_000001"

// A record as large as an answer carries is answered whole, as any smaller
// one is.
func TestARecordAtTheCarriedLimitIsAnsweredWhole(t *testing.T) {
	record := predictionOfSize(t, maxCarriedRecordSize)
	for _, read := range predictionReads {
		t.Run(read.name, func(t *testing.T) {
			var reads atomic.Int32
			resolver := read.resolver(t, record, &reads)
			results, errs := resolver.Resolve(context.Background(), Caller{Unchecked: true}, []string{"prediction_000001"})
			if len(errs) != 0 {
				t.Fatalf("errors: %+v", errs)
			}
			matches := results["prediction_000001"]
			if len(matches) != 1 {
				t.Fatalf("matches: %d", len(matches))
			}
			match := matches[0]
			if string(match.Data) != string(record) {
				t.Errorf("the data is %d bytes, want the record's %d unchanged", len(match.Data), len(record))
			}
			if match.DataTooLargeBytes != 0 || match.Refused || match.Label != "Rain today" || match.PageURL != predictionPage {
				t.Errorf("too large %d, refused %v, label %q, page %q", match.DataTooLargeBytes, match.Refused, match.Label, match.PageURL)
			}
		})
	}
}

// A record one byte larger still resolves: its name, its page and its size,
// without its data and with no error. Until 2026-12-04 it was a lookup error,
// so a chip for a long note never drew.
func TestARecordOverTheCarriedLimitIsAnsweredWithoutItsData(t *testing.T) {
	record := predictionOfSize(t, maxCarriedRecordSize+1)
	for _, read := range predictionReads {
		t.Run(read.name, func(t *testing.T) {
			var reads atomic.Int32
			resolver := read.resolver(t, record, &reads)
			// Asked twice: the second answer comes from what was kept of the
			// first, which is the answer and not the record.
			for ask := 1; ask <= 2; ask++ {
				results, errs := resolver.Resolve(context.Background(), Caller{Unchecked: true}, []string{"prediction_000001"})
				if len(errs) != 0 {
					t.Fatalf("ask %d: errors: %+v", ask, errs)
				}
				matches := results["prediction_000001"]
				if len(matches) != 1 {
					t.Fatalf("ask %d: matches: %d", ask, len(matches))
				}
				match := matches[0]
				if match.Data != nil {
					t.Errorf("ask %d: the answer carries %d bytes of data", ask, len(match.Data))
				}
				if match.DataTooLargeBytes != len(record) {
					t.Errorf("ask %d: too large by %d bytes, want the record's %d", ask, match.DataTooLargeBytes, len(record))
				}
				if match.Refused || match.Type != "prediction" || match.Service != "prediction-store" || match.Label != "Rain today" || match.PageURL != predictionPage {
					t.Errorf("ask %d: %+v", ask, match)
				}
				written, err := json.Marshal(match)
				if err != nil {
					t.Fatal(err)
				}
				want := fmt.Sprintf(`{"type":"prediction","service":"prediction-store","label":"Rain today","page_url":%q,"data_too_large_bytes":%d}`, predictionPage, len(record))
				if string(written) != want {
					t.Errorf("ask %d: written as %s, want %s", ask, written, want)
				}
			}
			if got := reads.Load(); got != 1 {
				t.Errorf("prediction-store was read %d times, want 1", got)
			}
			for key, kept := range resolver.cache {
				if kept.data != nil {
					t.Errorf("the cache keeps %d bytes of %q", len(kept.data), key)
				}
			}
		})
	}
}

// Who may see a record does not depend on its size: a caller with no grant
// learns that it exists and nothing of it, and one with the grant gets the
// same answer the internal service does.
func TestAccessToALargeRecordIsDecidedAsForASmallOne(t *testing.T) {
	record := predictionOfSize(t, maxCarriedRecordSize+1)
	for _, read := range predictionReads {
		t.Run(read.name, func(t *testing.T) {
			var reads atomic.Int32
			resolver := read.resolver(t, record, &reads)
			refused, errs := resolver.Resolve(context.Background(), Caller{PrincipalID: "principal_000003"}, []string{"prediction_000001"})
			if len(errs) != 0 {
				t.Fatalf("errors: %+v", errs)
			}
			if m := refused["prediction_000001"]; len(m) != 1 || !m[0].Refused || m[0].Data != nil || m[0].Label != "" || m[0].PageURL != "" || m[0].DataTooLargeBytes != 0 {
				t.Errorf("a caller with no grant: %+v", m)
			}
			granted, errs := resolver.Resolve(context.Background(), Caller{PrincipalID: "principal_000002"}, []string{"prediction_000001"})
			if len(errs) != 0 {
				t.Fatalf("errors: %+v", errs)
			}
			if m := granted["prediction_000001"]; len(m) != 1 || m[0].Refused || m[0].Data != nil || m[0].Label != "Rain today" || m[0].DataTooLargeBytes != len(record) {
				t.Errorf("a caller with the type grant: %+v", m)
			}
		})
	}
}

// A record larger than is read at all is a lookup error that names the limit,
// never a miss: its name could only be read from all of it.
func TestARecordOverTheReadableLimitIsALookupError(t *testing.T) {
	record := predictionOfSize(t, maxReadableRecordSize+1)
	for _, read := range predictionReads {
		t.Run(read.name, func(t *testing.T) {
			var reads atomic.Int32
			resolver := read.resolver(t, record, &reads)
			results, errs := resolver.Resolve(context.Background(), Caller{Unchecked: true}, []string{"prediction_000001"})
			if len(results["prediction_000001"]) != 0 {
				t.Errorf("matches: %+v", results["prediction_000001"])
			}
			want := fmt.Sprintf("prediction-store answered more than %d bytes", maxReadableRecordSize)
			if len(errs) != 1 || errs[0].ID != "prediction_000001" || errs[0].Type != "prediction" || errs[0].Error != want {
				t.Fatalf("errors: %+v, want one saying %q", errs, want)
			}
			if len(resolver.cache) != 0 {
				t.Errorf("a lookup error was kept: %d cached", len(resolver.cache))
			}
		})
	}
}

// A large record that is not JSON is still an error: its size excuses nothing
// else.
func TestALargeRecordThatIsNotJSONIsALookupError(t *testing.T) {
	record := json.RawMessage(strings.Repeat("a", maxCarriedRecordSize+1))
	for _, read := range predictionReads {
		t.Run(read.name, func(t *testing.T) {
			var reads atomic.Int32
			resolver := read.resolver(t, record, &reads)
			results, errs := resolver.Resolve(context.Background(), Caller{Unchecked: true}, []string{"prediction_000001"})
			if len(results["prediction_000001"]) != 0 || len(errs) != 1 || errs[0].Error != "prediction-store answered something that is not JSON" {
				t.Fatalf("results %+v, errors %+v", results["prediction_000001"], errs)
			}
		})
	}
}
