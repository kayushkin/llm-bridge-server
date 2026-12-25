package sessions

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge-server/internal/store/storetest"
	"github.com/kayushkin/llm-bridge/msg"
)

func TestHandleSessionPlacementDistinguishesARecordedPlacementFromAnUnplacedOrMissingSession(t *testing.T) {
	bridgeStore := storetest.New(t)
	if err := bridgeStore.CreateSession(&store.Session{SessionID: "br_unplaced", Harness: msg.HarnessCodex}); err != nil {
		t.Fatal(err)
	}
	placement := msg.SessionPlacement{SessionID: "br_placed", InstanceID: "inst_server", MachineID: "m_server", MachineName: "server", DecidedBy: msg.PlacementDecidedByServer, Reason: "server", DecidedAt: time.Now().UTC()}
	if err := bridgeStore.RecordSessionPlacement(placement); err != nil {
		t.Fatal(err)
	}
	if err := bridgeStore.CreateSession(&store.Session{SessionID: placement.SessionID, Harness: msg.HarnessCodex, InstanceID: placement.InstanceID}); err != nil {
		t.Fatal(err)
	}
	service := &Service{Dependencies: Dependencies{Store: bridgeStore}}

	cases := []struct {
		name       string
		sessionID  string
		wantStatus int
		wantBody   string
	}{
		{name: "recorded", sessionID: placement.SessionID, wantStatus: http.StatusOK, wantBody: `"session_id":"br_placed"`},
		{name: "unplaced", sessionID: "br_unplaced", wantStatus: http.StatusNoContent},
		{name: "missing", sessionID: "br_missing", wantStatus: http.StatusNotFound, wantBody: `"code":"session_not_found"`},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/sessions/"+testCase.sessionID+"/placement", nil)
			request.SetPathValue("id", testCase.sessionID)
			response := httptest.NewRecorder()

			service.HandleSessionPlacement(response, request)

			if response.Code != testCase.wantStatus {
				t.Fatalf("status %d, want %d: %s", response.Code, testCase.wantStatus, response.Body.String())
			}
			if testCase.wantBody != "" && !strings.Contains(response.Body.String(), testCase.wantBody) {
				t.Errorf("body %q does not contain %q", response.Body.String(), testCase.wantBody)
			}
			if testCase.wantStatus == http.StatusNoContent && response.Body.Len() != 0 {
				t.Errorf("204 body %q, want empty", response.Body.String())
			}
		})
	}
}
