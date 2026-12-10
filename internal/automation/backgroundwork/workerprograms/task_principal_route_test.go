package workerprograms

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/access/principals"
	"github.com/kayushkin/llm-bridge-server/internal/access/requestcaller"
	"github.com/kayushkin/llm-bridge-server/internal/store"
)

const testAdministratorID = "principal_000001"

// putTaskPrincipal calls the route as the administrator, or as the bare
// service token when administratorID is empty.
func putTaskPrincipal(programs *Programs, administratorID, taskKey, body string) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	programs.Mount(mux)
	request := httptest.NewRequest(http.MethodPut, "/background-work/tasks/"+taskKey+"/principal", strings.NewReader(body))
	request = requestcaller.WithCaller(request, requestcaller.Caller{PrincipalID: administratorID, IsAdministrator: true})
	answer := httptest.NewRecorder()
	mux.ServeHTTP(answer, request)
	return answer
}

func (f *fixture) createPrincipal(t *testing.T, kind, displayName string) *principals.Principal {
	t.Helper()
	created, err := f.principals.Create(context.Background(), &principals.Principal{Kind: kind, DisplayName: displayName})
	if err != nil {
		t.Fatal(err)
	}
	return created
}

func expectRefusal(t *testing.T, answer *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if answer.Code != status || !strings.Contains(answer.Body.String(), `"`+code+`"`) {
		t.Fatalf("%d %s, want %d %s", answer.Code, answer.Body.String(), status, code)
	}
}

// The route refuses what it cannot record: no administrator named, a task
// that runs no program, a principal that is not a service, a disabled one, a
// body with a field it does not know.
func TestTheTaskPrincipalRouteRefusesWhatItCannotRecord(t *testing.T) {
	f := newFixture(t)
	programs := f.programsStartedAt(t, time.Now())
	service := f.createPrincipal(t, principals.KindService, "a program of this host")
	person := f.createPrincipal(t, principals.KindHuman, "Dana Example")
	disabled := f.createPrincipal(t, principals.KindService, "a retired program")
	if _, err := f.principals.Disable(context.Background(), disabled.ID); err != nil {
		t.Fatal(err)
	}

	expectRefusal(t, putTaskPrincipal(programs, "", "model_poll", `{"principal_id":"`+service.ID+`"}`), http.StatusForbidden, "background_work_change_requires_a_principal")
	expectRefusal(t, putTaskPrincipal(programs, testAdministratorID, "postgres_dump", `{"principal_id":"`+service.ID+`"}`), http.StatusNotFound, "unknown_task")
	expectRefusal(t, putTaskPrincipal(programs, testAdministratorID, "model_poll", `{"principal_id":"`+person.ID+`"}`), http.StatusForbidden, "principal_does_not_hold_service_principal_tokens")
	expectRefusal(t, putTaskPrincipal(programs, testAdministratorID, "model_poll", `{"principal_id":"`+disabled.ID+`"}`), http.StatusBadRequest, "principal_disabled")
	expectRefusal(t, putTaskPrincipal(programs, testAdministratorID, "model_poll", `{"principal_id":"principal_000999"}`), http.StatusBadRequest, "unknown_principal")
	expectRefusal(t, putTaskPrincipal(programs, testAdministratorID, "model_poll", `{"principal":"`+service.ID+`"}`), http.StatusBadRequest, "invalid_request")
	expectRefusal(t, putTaskPrincipal(programs, testAdministratorID, "model_poll", `{}`), http.StatusBadRequest, "invalid_request")

	if _, found, err := f.store.BackgroundWorkPrincipalOf("model_poll"); err != nil || found {
		t.Fatalf("a refused call recorded a principal (%v)", err)
	}
}

// An administrator names a task's principal: the record names them, the
// token held for the former principal is revoked, and the next run issues
// one for the new principal and makes no principal of its own.
func TestAnAdministratorNamesATasksPrincipal(t *testing.T) {
	f := newFixture(t)
	f.installEnvironmentRecorder(t, "reminder-coordinator")
	programs := f.programsStartedAt(t, time.Now())
	runTask(t, programs, "reminder_coordinator")
	former := programs.heldTokens["reminder_coordinator"]
	chosen := f.createPrincipal(t, principals.KindService, "the reminder coordinator")

	answer := putTaskPrincipal(programs, testAdministratorID, "reminder_coordinator", `{"principal_id":"`+chosen.ID+`"}`)
	if answer.Code != http.StatusOK {
		t.Fatalf("%d %s", answer.Code, answer.Body.String())
	}
	var recorded store.BackgroundWorkPrincipal
	if err := json.Unmarshal(answer.Body.Bytes(), &recorded); err != nil {
		t.Fatal(err)
	}
	if recorded.TaskKey != "reminder_coordinator" || recorded.PrincipalID != chosen.ID || recorded.RecordedBy != testAdministratorID {
		t.Fatalf("answered %+v", recorded)
	}
	revoked, err := f.store.GetServicePrincipalToken(former.recordID)
	if err != nil {
		t.Fatal(err)
	}
	if revoked.RevokedAt == nil || !strings.Contains(revoked.RevokeReason, chosen.ID) {
		t.Fatalf("the former principal's token was left live: %+v", revoked)
	}

	runTask(t, programs, "reminder_coordinator")
	if held := programs.heldTokens["reminder_coordinator"]; held.principalID != chosen.ID || held.recordID == former.recordID {
		t.Fatalf("the next run carries a token for %s", held.principalID)
	}
	everyService, err := f.principals.List(context.Background(), principals.Filter{Kind: principals.KindService})
	if err != nil {
		t.Fatal(err)
	}
	if len(everyService) != 2 {
		t.Fatalf("%d service principals, want the one the first run made and the one chosen", len(everyService))
	}
}
