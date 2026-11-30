package agents

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// GET /prompt-collections/{id}/revisions and /prompt-sections/{id}/revisions
// answer a limit above the maximum, or one that is not a positive whole
// number, with a 400. They used to read such a limit as no limit and answer
// the default 200 rows, so a caller paging until a short page stopped with
// revisions unread.
func TestPromptRevisionListsRefuseALimitAboveTheMaximum(t *testing.T) {
	f := newPromptFixture(t)
	collectionID := f.importHost()
	view, err := f.store.GetPromptCollectionView(collectionID)
	if err != nil {
		t.Fatal(err)
	}
	sectionID := view.Sections[0].ID
	mux := http.NewServeMux()
	RegisterHandlers(mux, f.store)
	get := func(path string) (int, string) {
		recorder := httptest.NewRecorder()
		mux.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		return recorder.Code, recorder.Body.String()
	}
	for _, base := range []string{
		fmt.Sprintf("/prompt-collections/%d/revisions", collectionID),
		fmt.Sprintf("/prompt-sections/%d/revisions", sectionID),
	} {
		for _, query := range []string{"", fmt.Sprintf("?limit=%d", maximumPromptRevisionsListed)} {
			if status, body := get(base + query); status != http.StatusOK {
				t.Fatalf("GET %s%s = %d %.200s", base, query, status, body)
			}
		}
		for _, limit := range []string{fmt.Sprint(maximumPromptRevisionsListed + 1), "abc", "-1"} {
			status, body := get(base + "?limit=" + limit)
			if status != http.StatusBadRequest {
				t.Fatalf("GET %s?limit=%s = %d %.200s, want 400", base, limit, status, body)
			}
			if limit != "abc" && limit != "-1" && !strings.Contains(body, fmt.Sprintf("at most %d", maximumPromptRevisionsListed)) {
				t.Fatalf("GET %s?limit=%s = %s, want the maximum named", base, limit, body)
			}
		}
	}
	if _, err := f.store.ListPromptSectionRevisions(collectionID, 0, maximumPromptRevisionsListed+1); err == nil {
		t.Fatal("ListPromptSectionRevisions above the maximum returned no error")
	}
}
