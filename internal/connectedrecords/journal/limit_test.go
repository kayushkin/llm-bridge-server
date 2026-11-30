package journal

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// A limit over a route's maximum used to come back as a 200 with the
// maximum's worth of rows, so a caller paging until a short page stopped early
// with rows unread. It is now a 400 naming the maximum; the maximum itself and
// no limit are still served.
func TestEveryPagedRouteRefusesALimitOverItsMaximumAndNamesIt(t *testing.T) {
	service := newTestService(t)
	timeline := service.mustCreate(EntryInput{Kind: "timeline", Title: "A trip"})
	item := service.mustAddItems(timeline.ID, TimelineItemInput{OccurredAt: 1700000000, Precision: "day", Title: "left"})[0]

	for _, route := range []struct {
		path    string
		maximum int
	}{
		{"/entries?", maximumPageLimit},
		{"/entries/" + timeline.ID + "/revisions?", maximumPageLimit},
		{"/mentions?ref=person_000012&", maximumPageLimit},
		{"/published?", maximumPageLimit},
		{"/timeline-items?timeline=" + timeline.ID + "&", maximumOverlayLimit},
		{"/timeline-items/" + item.ID + "/revisions?", maximumPageLimit},
	} {
		for _, limit := range []int{route.maximum + 1, 100000} {
			var refused map[string]string
			path := fmt.Sprintf("%slimit=%d", route.path, limit)
			if status := service.call(http.MethodGet, path, nil, &refused); status != http.StatusBadRequest {
				t.Errorf("GET %s = %d, want 400", path, status)
				continue
			}
			if want := fmt.Sprintf("between 1 and %d", route.maximum); !strings.Contains(refused["error"], want) {
				t.Errorf("GET %s: the 400 must name the maximum (%q): %v", path, want, refused)
			}
		}
		for _, path := range []string{fmt.Sprintf("%slimit=%d", route.path, route.maximum), route.path + "limit=1", strings.TrimRight(route.path, "?&")} {
			if status := service.call(http.MethodGet, path, nil, nil); status != http.StatusOK {
				t.Errorf("GET %s = %d, want 200", path, status)
			}
		}
	}
}
