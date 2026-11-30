package mail

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/mail/accounts"
	"github.com/kayushkin/llm-bridge-server/internal/mail/backend"
	"github.com/kayushkin/llm-bridge-server/internal/mail/localmail"
)

// A limit over a route's maximum used to come back as a 200 with a shorter
// page than asked for (the default page for search, the maximum elsewhere),
// so a caller paging until a short page stopped early with rows unread. Each
// such limit, a negative one and one that is not a whole number are now a 400
// naming the maximum; the maximum itself is still served.
func TestEveryListRouteRefusesALimitOutsideItsRangeAndNamesTheMaximum(t *testing.T) {
	s := localTestServer(t)
	if w := appendTo(t, s, "demo-local", oneMessage); w.Code != http.StatusCreated {
		t.Fatalf("append: %d %s", w.Code, w.Body)
	}
	for _, route := range []struct {
		path    string
		maximum int
	}{
		{"/api/messages?account=demo-local&", backend.MaxListLimit},
		{"/api/search?q=hello&", accounts.MaxSearchLimit},
		{"/api/events?", localmail.MaxEventPage},
		{"/api/ingress/receipts?", localmail.MaxEventPage},
	} {
		for _, limit := range []string{fmt.Sprint(route.maximum + 1), "100000", "-1", "0", "abc", "5e2"} {
			w := do(t, s, http.MethodGet, route.path+"limit="+limit, "")
			if w.Code != http.StatusBadRequest {
				t.Errorf("%slimit=%s: %d, want 400: %s", route.path, limit, w.Code, w.Body)
				continue
			}
			if want := fmt.Sprintf("between 1 and %d", route.maximum); !strings.Contains(w.Body.String(), want) {
				t.Errorf("%slimit=%s: the 400 must name the maximum (%q): %s", route.path, limit, want, w.Body)
			}
		}
		for _, path := range []string{route.path + fmt.Sprintf("limit=%d", route.maximum), route.path + "limit=1", strings.TrimSuffix(strings.TrimSuffix(route.path, "&"), "?")} {
			if w := do(t, s, http.MethodGet, path, ""); w.Code != http.StatusOK {
				t.Errorf("%s: %d, want 200: %s", path, w.Code, w.Body)
			}
		}
	}
}

// The similarity search takes its limit in a JSON body, where an absent limit
// is zero and means the default.
func TestSimilarSearchRefusesALimitOutsideItsRange(t *testing.T) {
	s := localTestServer(t)
	for _, limit := range []int{-1, accounts.MaxSearchLimit + 1} {
		w := do(t, s, http.MethodPost, "/api/search/similar", fmt.Sprintf(`{"text":"invoice due friday","limit":%d}`, limit))
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), fmt.Sprintf("between 1 and %d", accounts.MaxSearchLimit)) {
			t.Errorf("limit %d: %d, want 400 naming the maximum: %s", limit, w.Code, w.Body)
		}
	}
	for _, body := range []string{`{"text":"invoice due friday"}`, fmt.Sprintf(`{"text":"invoice due friday","limit":%d}`, accounts.MaxSearchLimit)} {
		if w := do(t, s, http.MethodPost, "/api/search/similar", body); w.Code != http.StatusOK {
			t.Errorf("%s: %d, want 200: %s", body, w.Code, w.Body)
		}
	}
}

// ListMessagesAs is the same list for a caller in this process. A limit out of
// range must come back as the route's 400, not as the 502 a backend's own
// refusal would otherwise become.
func TestListMessagesAsRefusesALimitOutsideItsRangeAsTheRouteDoes(t *testing.T) {
	s := localTestServer(t)
	if w := appendTo(t, s, "demo-local", oneMessage); w.Code != http.StatusCreated {
		t.Fatalf("append: %d %s", w.Code, w.Body)
	}
	internal := Caller{InternalService: true}
	for _, limit := range []int{-1, backend.MaxListLimit + 1} {
		_, _, err := s.ListMessagesAs(context.Background(), internal, "demo-local", "", "", "", limit)
		var refused *MailRefusal
		if !errors.As(err, &refused) || refused.Status != http.StatusBadRequest || !strings.Contains(err.Error(), fmt.Sprintf("between 1 and %d", backend.MaxListLimit)) {
			t.Errorf("limit %d: %v, want a 400 MailRefusal naming the maximum", limit, err)
		}
	}
	for _, limit := range []int{0, 1, backend.MaxListLimit} {
		if _, _, err := s.ListMessagesAs(context.Background(), internal, "demo-local", "", "", "", limit); err != nil {
			t.Errorf("limit %d: %v, want a page", limit, err)
		}
	}
}
