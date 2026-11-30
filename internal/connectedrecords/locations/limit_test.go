package locations

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// A limit over a list route's maximum is a 400 naming the maximum, never a
// shorter page with a 200: a caller paging until a short page would read the
// shorter page as the end and leave rows unread.
func TestEveryListRouteRefusesALimitOverItsMaximum(t *testing.T) {
	s := newTestService(t)
	var place Place
	s.must(http.MethodPost, "/places", map[string]any{"name": "A", "latitude": 10.0, "longitude": 20.0, "kind": "other"}, &place, http.StatusCreated)

	routes := []struct {
		path    string
		maximum int
	}{
		{"/places", maximumLimit},
		{"/visits", maximumLimit},
		{"/trips", maximumLimit},
		{"/journeys", maximumLimit},
		{"/calendar-event-links", maximumLimit},
		{"/calendar-series-places", maximumLimit},
		{"/unnamed-places", maximumLimit},
		{"/place-suggestions", maximumLimit},
		{"/imports", maximumLimit},
		{"/places/" + place.ID + "/revisions", maximumLimit},
		{"/timeline?from=0&to=100", maximumTimelineLimit},
		{"/points?from=0&to=100", maximumPointLimit},
	}
	for _, route := range routes {
		separator := "?"
		if strings.Contains(route.path, "?") {
			separator = "&"
		}
		t.Run(route.path, func(t *testing.T) {
			for _, allowed := range []string{"", fmt.Sprintf("limit=%d", route.maximum), "limit=1"} {
				path := route.path
				if allowed != "" {
					path += separator + allowed
				}
				if status, body := s.call(http.MethodGet, path, nil, nil); status != http.StatusOK {
					t.Errorf("GET %s = %d %s, want 200", path, status, body)
				}
			}
			over := fmt.Sprintf("%s%slimit=%d", route.path, separator, route.maximum+1)
			status, body := s.call(http.MethodGet, over, nil, nil)
			if status != http.StatusBadRequest {
				t.Fatalf("GET %s = %d %s, want 400", over, status, body)
			}
			if want := fmt.Sprintf("between 1 and %d", route.maximum); !strings.Contains(string(body), want) {
				t.Errorf("GET %s said %s, want it to name the maximum (%q)", over, body, want)
			}
		})
	}
}
