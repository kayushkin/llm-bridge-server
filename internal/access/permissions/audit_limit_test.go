package permissions

import "testing"

// The audit list read limit and offset with the parse error thrown away, so
// ?limit=abc or ?offset=-1 became the default page with a 200 and the caller
// could not tell its value had been ignored. Both now refuse it.
func TestAuditRefusesALimitOrOffsetThatIsNotAWholeNumber(t *testing.T) {
	server := newHandlersTestServer(t)

	for _, path := range []string{"/audit?limit=abc", "/audit?limit=-5", "/audit?offset=abc", "/audit?offset=-1"} {
		if status, body := call(t, server, "GET", path, nil); status != 400 {
			t.Errorf("GET %s = %d, want 400 (body %s)", path, status, body)
		}
	}
	for _, path := range []string{"/audit", "/audit?limit=5&offset=0"} {
		if status, body := call(t, server, "GET", path, nil); status != 200 {
			t.Errorf("GET %s = %d, want 200 (body %s)", path, status, body)
		}
	}
}
