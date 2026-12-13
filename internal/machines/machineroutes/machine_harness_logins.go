package machineroutes

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/harness"
	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
	"github.com/kayushkin/llm-bridge-server/internal/machines/runnerprotocol"
	"github.com/kayushkin/llm-bridge/msg"
)

// Harness logins: whether each harness CLI on a machine is signed in, as its
// runner last reported or as this server last found on its own machine, and
// a Claude Code login walked from here on a runner machine when it is not.
// The runner runs `claude auth login --claudeai` and hands back the address
// to open; the person signs in there and sends back the one-time code the
// page shows. All routes are operator routes.

// claudeLoginStepTimeout bounds a wait for the runner's next step: the login
// command prints its address in a second or two, and a code is redeemed in a
// few more.
const claudeLoginStepTimeout = 60 * time.Second

// MachineHarnessLoginsView answers GET /machines/{id}/harness-logins.
type MachineHarnessLoginsView struct {
	MachineID string `json:"machine_id"`
	// Connected is always true for this server's own machine, and for a
	// runner machine says whether its runner is connected.
	Connected bool `json:"connected"`
	// Reported is false when no report has arrived: the runner is not
	// connected or is older than the report, or the first check is not done.
	Reported bool                          `json:"reported"`
	Logins   []runnerprotocol.HarnessLogin `json:"logins"`
}

// ClaudeLoginStarted answers POST /machines/{id}/claude-login.
type ClaudeLoginStarted struct {
	MachineID        string `json:"machine_id"`
	RecoveryID       string `json:"recovery_id"`
	AuthorizationURL string `json:"authorization_url"`
}

// ClaudeLoginFinished answers POST /machines/{id}/claude-login/{recovery_id}/code.
type ClaudeLoginFinished struct {
	MachineID  string `json:"machine_id"`
	RecoveryID string `json:"recovery_id"`
	Message    string `json:"message"`
}

type claudeLoginCode struct {
	Code string `json:"code"`
}

// runnerMachine finds the machine and its connected runner, or writes the
// error and returns false.
func (s *Service) runnerMachine(w http.ResponseWriter, r *http.Request) (*msg.Machine, *harness.RunnerConnection, bool) {
	machine, err := s.HarnessStore().GetMachine(r.PathValue("id"))
	if err != nil || machine == nil {
		httpjson.WriteJSONError(w, http.StatusNotFound, "machine_not_found", "no machine "+r.PathValue("id"))
		return nil, nil, false
	}
	if machine.Transport != msg.TransportRunner {
		httpjson.WriteJSONError(w, http.StatusConflict, "not_a_runner_machine", fmt.Sprintf(
			"%s is reached by %s, not by a runner; its harness logins are not reported here", machine.Name, machine.Transport))
		return nil, nil, false
	}
	connection := s.Harness.Runners().Get(machine.Name)
	if connection == nil || connection.MachineID != machine.ID {
		return machine, nil, true
	}
	return machine, connection, true
}

// HandleMachineHarnessLogins serves GET /machines/{id}/harness-logins.
func (s *Service) HandleMachineHarnessLogins(w http.ResponseWriter, r *http.Request) {
	machine, err := s.HarnessStore().GetMachine(r.PathValue("id"))
	if err != nil || machine == nil {
		httpjson.WriteJSONError(w, http.StatusNotFound, "machine_not_found", "no machine "+r.PathValue("id"))
		return
	}
	if machine.Transport != msg.TransportRunner && machine.Transport != msg.TransportLocal {
		httpjson.WriteJSONError(w, http.StatusConflict, "logins_not_reported", fmt.Sprintf(
			"%s is reached by %s; only this server's machine and runner machines report their harness logins", machine.Name, machine.Transport))
		return
	}
	logins, connected := s.Harness.MachineHarnessLogins(machine)
	view := MachineHarnessLoginsView{MachineID: machine.ID, Connected: connected, Logins: []runnerprotocol.HarnessLogin{}}
	if logins != nil {
		view.Reported, view.Logins = true, logins
	}
	httpjson.WriteJSON(w, view)
}

// HandleStartClaudeLogin serves POST /machines/{id}/claude-login: the runner
// starts a Claude Code login and the answer carries the address to open.
func (s *Service) HandleStartClaudeLogin(w http.ResponseWriter, r *http.Request) {
	machine, connection, ok := s.connectedRunnerMachine(w, r)
	if !ok {
		return
	}
	recoveryID, err := harness.NewClaudeLoginRecoveryID()
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "claude_login_id_failed", err.Error())
		return
	}
	answer, ok := claudeLoginStep(w, r, connection, runnerprotocol.RunnerClaudeOAuthRecovery{RecoveryID: recoveryID, Action: "start"}, "ready")
	if !ok {
		return
	}
	httpjson.WriteJSON(w, ClaudeLoginStarted{MachineID: machine.ID, RecoveryID: recoveryID, AuthorizationURL: answer.AuthorizationURL})
}

// HandleSendClaudeLoginCode serves POST /machines/{id}/claude-login/{recovery_id}/code
// {"code"}: the runner hands the code to the waiting login command.
func (s *Service) HandleSendClaudeLoginCode(w http.ResponseWriter, r *http.Request) {
	machine, connection, ok := s.connectedRunnerMachine(w, r)
	if !ok {
		return
	}
	var body claudeLoginCode
	if err := decodeStrictJSON(r, &body); err != nil || strings.TrimSpace(body.Code) == "" {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_body", `send {"code":"…"}, the code the sign-in page showed`)
		return
	}
	recoveryID := r.PathValue("recovery_id")
	answer, ok := claudeLoginStep(w, r, connection, runnerprotocol.RunnerClaudeOAuthRecovery{RecoveryID: recoveryID, Action: "code", Code: strings.TrimSpace(body.Code)}, "succeeded")
	if !ok {
		return
	}
	httpjson.WriteJSON(w, ClaudeLoginFinished{MachineID: machine.ID, RecoveryID: recoveryID, Message: answer.Message})
}

func (s *Service) connectedRunnerMachine(w http.ResponseWriter, r *http.Request) (*msg.Machine, *harness.RunnerConnection, bool) {
	machine, connection, ok := s.runnerMachine(w, r)
	if !ok {
		return nil, nil, false
	}
	if connection == nil {
		httpjson.WriteJSONError(w, http.StatusConflict, "runner_not_connected", fmt.Sprintf("the runner on %s is not connected", machine.Name))
		return nil, nil, false
	}
	return machine, connection, true
}

// claudeLoginStep sends one step and writes the error unless the runner
// answers with the action wanted.
func claudeLoginStep(w http.ResponseWriter, r *http.Request, connection *harness.RunnerConnection, step runnerprotocol.RunnerClaudeOAuthRecovery, wanted string) (*runnerprotocol.RunnerClaudeOAuthRecovery, bool) {
	ctx, cancel := context.WithTimeout(r.Context(), claudeLoginStepTimeout)
	defer cancel()
	answer, err := connection.ClaudeLoginStep(ctx, step)
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusBadGateway, "runner_did_not_answer", err.Error())
		return nil, false
	}
	if answer.Action != wanted {
		httpjson.WriteJSONError(w, http.StatusConflict, "claude_login_failed", fmt.Sprintf(
			"the runner on %s answered %q to %q: %s", connection.MachineName, answer.Action, step.Action, answer.Message))
		return nil, false
	}
	return answer, true
}
