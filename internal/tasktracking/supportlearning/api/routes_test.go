package api

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/httproutes"
	issuesapi "github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/api"
)

// Every route Mount puts on the server's mux is one Handler answers at the
// path after MountPrefix, so a route added to one list and not the other
// fails here instead of answering 404 behind a route the access table opened.
func TestHandlerAnswersEveryMountedRoute(t *testing.T) {
	mounted := httproutes.NewRecordingMux()
	Mount(mounted, func(http.ResponseWriter, *http.Request) {})
	off := Switch{Enabled: func() bool { return false }, SettingName: "test.part.enabled"}
	handler, isServeMux := New(nil, issuesapi.SupportLearningReads{}, nil, Switches{Learning: off, Promotion: off, Intelligence: off}).Handler().(*http.ServeMux)
	if !isServeMux {
		t.Fatal("Handler is not an *http.ServeMux")
	}
	if len(mounted.Patterns()) == 0 {
		t.Fatal("Mount registered no route")
	}
	wildcard := regexp.MustCompile(`\{[a-z]+\}`)
	for _, pattern := range mounted.Patterns() {
		method, path, _ := strings.Cut(pattern, " ")
		tail, underPrefix := strings.CutPrefix(path, MountPrefix+"/")
		if !underPrefix {
			t.Errorf("%s is not under %s/", pattern, MountPrefix)
			continue
		}
		request := httptest.NewRequest(method, "/"+wildcard.ReplaceAllString(tail, "x"), nil)
		if _, matched := handler.Handler(request); matched != method+" /"+tail {
			t.Errorf("%s: Handler matched %q", pattern, matched)
		}
	}
}
