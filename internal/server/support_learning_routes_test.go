package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/config"
	supportlearningdb "github.com/kayushkin/llm-bridge-server/internal/tasktracking/supportlearning/db"
	"github.com/kayushkin/llm-bridge-server/postgresstorage/postgrestest"
)

// codeOfStoreAnswer is the code of a store's own refusal, {"code":…}.
func codeOfStoreAnswer(t *testing.T, response *httptest.ResponseRecorder) string {
	t.Helper()
	var answer struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil {
		t.Fatalf("decode %s: %v", response.Body, err)
	}
	return answer.Code
}

// The support learning store answers under /support-learning/ as the caller
// request authorization verified, held to the board a route names by the
// caller's board grants as issues holds it, with each part off until its
// stored setting is on; and every route answers 503 until main enables it.
func TestSupportLearningAnswersAsTheVerifiedCallerOnceEnabled(t *testing.T) {
	test := newKanbanTestServer(t)
	vocabulary := "/support-learning/classification-learning-vocabulary"
	if response := test.call(t, callerServiceTokenAlone, "GET", vocabulary, ""); response.Code != http.StatusServiceUnavailable {
		t.Fatalf("before EnableSupportLearning: %d %s", response.Code, response.Body)
	}
	module, err := supportlearningdb.Module()
	if err != nil {
		t.Fatal(err)
	}
	if err := test.server.EnableSupportLearning(supportlearningdb.New(postgrestest.NewDatabase(t, module).Open(module))); err != nil {
		t.Fatal(err)
	}

	var described struct {
		Switches []struct {
			Setting string `json:"setting"`
			On      bool   `json:"on"`
		} `json:"switches"`
	}
	test.mustDecode(t, test.call(t, callerServiceTokenAlone, "GET", vocabulary, ""), http.StatusOK, &described)
	if len(described.Switches) != 3 || described.Switches[0].Setting != config.SettingSupportLearningClassificationEnabled || described.Switches[0].On {
		t.Fatalf("switches: %+v", described.Switches)
	}

	seen := "/support-learning/boards/" + test.seenBoardID + "/classification/datasets"
	unseen := "/support-learning/boards/" + test.unseenBoardID + "/classification/datasets"
	if response := test.call(t, callerWithNoCredential, "GET", seen, ""); response.Code != http.StatusUnauthorized {
		t.Fatalf("no credential: %d %s", response.Code, response.Body)
	}
	if response := test.call(t, callerMemberThroughDash, "GET", unseen, ""); response.Code != http.StatusNotFound {
		t.Fatalf("a board the member may not view: %d %s", response.Code, response.Body)
	}
	if response := test.call(t, callerMemberThroughDash, "POST", seen, `{"name":"categories","axis_ids":["axis-1"]}`); response.Code != http.StatusForbidden {
		t.Fatalf("a viewer makes a dataset: %d %s", response.Code, response.Body)
	}
	response := test.call(t, callerMemberThroughDash, "GET", seen, "")
	if response.Code != http.StatusServiceUnavailable || codeOfStoreAnswer(t, response) != "classification_learning_off" {
		t.Fatalf("with learning off: %d %s", response.Code, response.Body)
	}

	if response := test.call(t, callerAdministratorThroughDash, "PUT", "/settings/"+config.SettingSupportLearningClassificationEnabled, `{"value":"true"}`); response.Code != http.StatusOK {
		t.Fatalf("turn learning on: %d %s", response.Code, response.Body)
	}
	var datasets struct {
		Datasets []json.RawMessage `json:"datasets"`
	}
	test.mustDecode(t, test.call(t, callerMemberThroughDash, "GET", seen, ""), http.StatusOK, &datasets)
	if datasets.Datasets == nil || len(datasets.Datasets) != 0 {
		t.Fatalf("datasets on a new board: %+v", datasets)
	}
}
