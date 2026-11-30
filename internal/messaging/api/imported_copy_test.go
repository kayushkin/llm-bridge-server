package api

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/messaging/db"
	"github.com/kayushkin/llm-bridge-server/internal/messaging/matrix"
	"github.com/kayushkin/llm-bridge-server/postgresstorage"
)

// The flags of TestAnImportedCopyAnswersAsTheStandaloneService. The
// standalone service's bearer is read from MESSAGING_STANDALONE_TOKEN, so it
// is never on a command line.
var (
	importedCopyPostgresURL = flag.String("messaging-imported-copy-postgres-url", "", "a database whose messaging module holds an imported copy")
	standaloneURL           = flag.String("messaging-standalone-url", "", "the standalone multichat the copy was made from, its /api included (GET only)")
	standaloneMatrixUserID  = flag.String("messaging-standalone-matrix-user-id", "", "the Matrix account the standalone multichat acts as, which a stand-in whoami answers")
	copiedBefore            = flag.String("messaging-copied-before", "", "an RFC 3339 time before the copy was made: the message log is compared up to it")
)

// TestAnImportedCopyAnswersAsTheStandaloneService asks the routes that read
// only multichat's own records the same questions of both, and compares the
// answers. Synapse is not asked: a stand-in answers whoami alone. Each
// reaction group's reacted_by_me is left out, since it reads our puppets from
// the bridges' files. Skipped without the flags.
func TestAnImportedCopyAnswersAsTheStandaloneService(t *testing.T) {
	token := os.Getenv("MESSAGING_STANDALONE_TOKEN")
	if *importedCopyPostgresURL == "" || *standaloneURL == "" || token == "" || *copiedBefore == "" {
		t.Skip("no -messaging-imported-copy-postgres-url, -messaging-standalone-url, -messaging-copied-before and MESSAGING_STANDALONE_TOKEN")
	}
	module, err := db.Module()
	if err != nil {
		t.Fatal(err)
	}
	database, err := postgresstorage.Open(context.Background(), *importedCopyPostgresURL, module, postgresstorage.ScanTimestampsInUTC)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	whoami := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/_matrix/client/v3/account/whoami" {
			t.Errorf("the stand-in was asked %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, `{"user_id":%q}`, *standaloneMatrixUserID)
	}))
	defer whoami.Close()
	router := NewRouter(Options{Database: database, Matrix: matrix.NewClient(whoami.URL, "made-up")})
	ask := func(path string) (int, []byte) {
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		return recorder.Code, recorder.Body.Bytes()
	}
	askStandalone := func(path string) (int, []byte) {
		request, _ := http.NewRequest(http.MethodGet, *standaloneURL+path, nil)
		request.Header.Set("Authorization", "Bearer "+token)
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, _ := io.ReadAll(response.Body)
		return response.StatusCode, body
	}
	normalized := func(body []byte) []byte {
		var value any
		if json.Unmarshal(body, &value) != nil {
			return body
		}
		var drop func(any)
		drop = func(node any) {
			switch typed := node.(type) {
			case map[string]any:
				delete(typed, "reacted_by_me")
				for _, child := range typed {
					drop(child)
				}
			case []any:
				for _, child := range typed {
					drop(child)
				}
			}
		}
		drop(value)
		encoded, _ := json.Marshal(value)
		return encoded
	}
	before := url.QueryEscape(*copiedBefore)
	paths := []string{"/tags", "/contacts/tags/bulk", "/conversations/tags/bulk", "/conversations/links", "/conversations/visibility-settings",
		"/awaiting-reply/settings", "/inbound-platforms",
		"/message-log?limit=1000&before=" + before, "/message-log?limit=1000&include_edits=true&before=" + before,
		"/message-log?limit=1000&deleted=true&before=" + before}
	for _, platform := range matrix.KnownPlatforms {
		paths = append(paths, "/message-log?limit=200&platform="+platform+"&before="+before)
	}
	_, page := askStandalone("/message-log?limit=1000&before=" + before)
	var listed db.MessageLogPage
	if err := json.Unmarshal(page, &listed); err != nil {
		t.Fatal(err)
	}
	for index, message := range listed.Messages {
		if index%5 == 0 {
			paths = append(paths, "/message-log/"+message.Ref)
		}
	}
	matched := 0
	for _, path := range paths {
		standaloneStatus, standaloneBody := askStandalone(path)
		status, body := ask(path)
		if status != standaloneStatus || !bytes.Equal(normalized(body), normalized(standaloneBody)) {
			t.Errorf("GET %s: the copy answered %d, the standalone service %d, and the bodies differ (%d and %d bytes)", path, status, standaloneStatus, len(body), len(standaloneBody))
			continue
		}
		matched++
	}
	t.Logf("%d of %d answers matched", matched, len(paths))
}
