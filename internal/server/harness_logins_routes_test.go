package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/authstoreclient"
	"github.com/kayushkin/llm-bridge-server/internal/machines/runnerprotocol"
	"github.com/kayushkin/llm-bridge/msg"
)

type harnessLoginProblemsAnswer struct {
	Summary  string `json:"summary"`
	Problems []struct {
		MachineID string      `json:"machine_id"`
		Harness   msg.Harness `json:"harness"`
		Problem   string      `json:"problem"`
	} `json:"problems"`
}

func readHarnessLoginProblems(t *testing.T, srv *Server) (int, harnessLoginProblemsAnswer) {
	t.Helper()
	response := doJSON(t, srv, "GET", "/machines/harness-login-problems", nil)
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	var answer harnessLoginProblemsAnswer
	if err := json.Unmarshal(body, &answer); err != nil {
		t.Fatalf("status %d, body %s: %v", response.StatusCode, body, err)
	}
	return response.StatusCode, answer
}

// This server's own machine reports its logins like a runner's, and the
// problems route names a harness with an enabled instance there that is
// signed out, and one whose login ends within three days.
func TestThisServersHarnessLoginsAreServedAndJudged(t *testing.T) {
	srv, _, _ := testServerWithInstance(t, msg.HarnessClaudeCode)
	if status, answer := readHarnessLoginProblems(t, srv); status != http.StatusOK || len(answer.Problems) != 0 {
		t.Fatalf("before any check: %d %+v, want 200 and no problems", status, answer)
	}

	soon := time.Now().Add(30 * time.Hour)
	srv.harness.RecordLocalHarnessLogins([]runnerprotocol.HarnessLogin{
		{Harness: msg.HarnessClaudeCode, State: runnerprotocol.HarnessLoggedIn, Detail: "signed in with claude.ai", ExpiresAt: &soon, CheckedAt: time.Now()},
		{Harness: msg.HarnessDevin, State: runnerprotocol.HarnessLoggedOut, Detail: "Not logged in.", CheckedAt: time.Now()},
	})
	status, answer := readHarnessLoginProblems(t, srv)
	if status != http.StatusServiceUnavailable || len(answer.Problems) != 1 || answer.Problems[0].Harness != msg.HarnessClaudeCode {
		t.Fatalf("claude_code ending soon, devin signed out with no instance: %d %+v, want 503 naming claude_code only", status, answer)
	}
	if !strings.HasPrefix(answer.Summary, "test-machine: claude_code's login ends") {
		t.Errorf("summary %q should lead with the machine and the problem", answer.Summary)
	}

	response := doJSON(t, srv, "GET", "/machines/m_test/harness-logins", nil)
	defer response.Body.Close()
	var view struct {
		Connected bool                          `json:"connected"`
		Reported  bool                          `json:"reported"`
		Logins    []runnerprotocol.HarnessLogin `json:"logins"`
	}
	if err := json.NewDecoder(response.Body).Decode(&view); err != nil || response.StatusCode != http.StatusOK {
		t.Fatalf("this machine's logins: status %d, %v", response.StatusCode, err)
	}
	if !view.Connected || !view.Reported || len(view.Logins) != 2 || view.Logins[0].ExpiresAt == nil {
		t.Errorf("this machine's logins: %+v", view)
	}
}

func TestBindingACredentialNeedsAHarnessThatReadsOneAndACredentialAuthStoreHas(t *testing.T) {
	auth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/credentials/cred_known" {
			w.Header().Set("Content-Type", "application/json")
			if _, err := io.WriteString(w, `{"id":"cred_known","provider":"anthropic"}`); err != nil {
				t.Error(err)
			}
			return
		}
		http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
	}))
	defer auth.Close()
	bind := func(srv *Server, instanceID, credentialID string) (int, string) {
		response := doJSON(t, srv, "POST", "/instances/"+instanceID+"/credentials", map[string]string{"credential_id": credentialID})
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		return response.StatusCode, string(body)
	}

	claudeCode, _, claudeCodeInstance := testServerWithInstance(t, msg.HarnessClaudeCode)
	claudeCode.authClient = authstoreclient.New(auth.URL, "", "")
	if status, body := bind(claudeCode, claudeCodeInstance, "cred_known"); status != http.StatusConflict || !strings.Contains(body, "harness_ignores_bound_credentials") {
		t.Errorf("bind to claude_code: %d %s, want 409 harness_ignores_bound_credentials", status, body)
	}

	inber, _, inberInstance := testServerWithInstance(t, msg.HarnessInber)
	inber.authClient = authstoreclient.New(auth.URL, "", "")
	if status, body := bind(inber, inberInstance, "anthropic:api"); status != http.StatusBadRequest || !strings.Contains(body, "unknown_credential") {
		t.Errorf("bind a credential auth-store lacks: %d %s, want 400 unknown_credential", status, body)
	}
	if status, body := bind(inber, inberInstance, "cred_known"); status != http.StatusCreated {
		t.Errorf("bind a credential auth-store has: %d %s, want 201", status, body)
	}
}
