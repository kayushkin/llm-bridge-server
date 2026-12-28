package sessions

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/inprocesshttp"
)

// A deep search reads the events for up to two minutes. When the person who asked
// for it leaves, the session log must hear of it.
func TestADeepSearchHearsThatItsCallerHasGone(t *testing.T) {
	searching, stopped := make(chan struct{}), make(chan struct{})
	sessionLog := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(searching)
		<-r.Context().Done()
		close(stopped)
	})
	module := &SessionLogModule{Handler: sessionLog, Client: inprocesshttp.Client(sessionLog)}
	service := &Service{Dependencies: Dependencies{SessionLog: func() *SessionLogModule { return module }}}

	caller, leave := context.WithCancel(context.Background())
	defer leave()
	go service.HandleDeepSearchSessions(httptest.NewRecorder(), httptest.NewRequest("GET", "/sessions/deep-search?q=needle", nil).WithContext(caller))
	<-searching
	leave()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the session log was still searching after the caller left")
	}
}
