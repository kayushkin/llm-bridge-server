package budget

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A list route answers a limit above its maximum with a 400 naming the
// maximum. It used to drop such a limit to the route's default, so a caller
// paging until a short page read the default-sized page as the last one and
// stopped with rows unread.
func TestEveryListRouteRefusesALimitAboveItsMaximumAndTakesTheMaximum(t *testing.T) {
	store := newTestStore(t)
	mux := http.NewServeMux()
	RegisterHandlers(mux, store)
	get := func(path string) (int, string) {
		recorder := httptest.NewRecorder()
		mux.ServeHTTP(recorder, asCaller(httptest.NewRequest(http.MethodGet, path, nil), testOwnerPrincipalID))
		return recorder.Code, recorder.Body.String()
	}
	routes := []struct {
		path    string
		maximum int
	}{
		{"/transactions?", 1000},
		{"/category-suggestions/candidates?", 2000},
		{"/category-suggestions?", 5000},
		{"/marketplace-orders?", 1000},
	}
	for _, route := range routes {
		if status, body := get(route.path); status != http.StatusOK {
			t.Fatalf("GET %s = %d %s", route.path, status, body)
		}
		if status, body := get(fmt.Sprintf("%slimit=%d", route.path, route.maximum)); status != http.StatusOK {
			t.Fatalf("GET %slimit=%d = %d %s", route.path, route.maximum, status, body)
		}
		status, body := get(fmt.Sprintf("%slimit=%d", route.path, route.maximum+1))
		if status != http.StatusBadRequest || !strings.Contains(body, fmt.Sprintf("at most %d", route.maximum)) {
			t.Fatalf("GET %slimit=%d = %d %s, want a 400 naming %d", route.path, route.maximum+1, status, body, route.maximum)
		}
	}
}
