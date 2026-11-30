package shortnames

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/kayushkin/llm-bridge-server/postgresstorage"
)

// importedCopyPostgresURL and standaloneLiveURL compare a module that holds an
// imported copy with the standalone store it was copied from, route by route.
var (
	importedCopyPostgresURL = flag.String("short-names-imported-copy-postgres-url", "", "a database whose short_names module holds an imported copy")
	standaloneLiveURL       = flag.String("short-names-standalone-url", "", "the standalone short-name-store the copy was made from (GET only)")
)

// TestAnImportedCopyAnswersAsTheStandaloneStore asks both, for every route
// that reads, the same questions and compares the answers. Run with both
// flags; skipped otherwise.
func TestAnImportedCopyAnswersAsTheStandaloneStore(t *testing.T) {
	if *importedCopyPostgresURL == "" || *standaloneLiveURL == "" {
		t.Skip("no -short-names-imported-copy-postgres-url and -short-names-standalone-url")
	}
	module, err := Module()
	if err != nil {
		t.Fatal(err)
	}
	database, err := postgresstorage.Open(context.Background(), *importedCopyPostgresURL, module)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	mux := http.NewServeMux()
	RegisterHandlers(mux, New(database))
	ask := func(path string) (int, string) {
		recorder := httptest.NewRecorder()
		mux.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		return recorder.Code, recorder.Body.String()
	}
	askLive := func(path string) (int, string) {
		response, err := http.Get(*standaloneLiveURL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, _ := io.ReadAll(response.Body)
		return response.StatusCode, string(body)
	}
	same := func(left, right string) bool {
		var a, b any
		if json.Unmarshal([]byte(left), &a) != nil || json.Unmarshal([]byte(right), &b) != nil {
			return left == right
		}
		encodedA, _ := json.Marshal(a)
		encodedB, _ := json.Marshal(b)
		return bytes.Equal(encodedA, encodedB)
	}
	paths := []string{"/namespaces", "/namespaces/messages", "/short-names?namespace=messages&include_superseded=true&limit=1000"}
	_, listed := askLive(paths[2])
	var names []ShortName
	if err := json.Unmarshal([]byte(listed), &names); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		paths = append(paths, "/short-names/"+name.ID, "/short-names/resolve?namespace=messages&path="+url.QueryEscape(name.Path),
			"/short-names?entity_type="+name.EntityType+"&entity_id="+url.QueryEscape(name.EntityID))
	}
	paths = append(paths, "/short-names/short_name_999999", "/short-names/resolve?namespace=messages&path=nobody-has-this")
	matched := 0
	for _, path := range paths {
		liveStatus, liveBody := askLive(path)
		status, body := ask(path)
		if status != liveStatus || !same(body, liveBody) {
			t.Errorf("GET %s: the copy answered %d %.200s; the standalone store %d %.200s", path, status, body, liveStatus, liveBody)
			continue
		}
		matched++
	}
	t.Logf("%d of %d answers matched (%d names)", matched, len(paths), len(names))
}
