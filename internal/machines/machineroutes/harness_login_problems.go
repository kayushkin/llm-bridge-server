package machineroutes

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
	"github.com/kayushkin/llm-bridge-server/internal/machines/harnesslogins"
	"github.com/kayushkin/llm-bridge-server/internal/machines/runnerprotocol"
	"github.com/kayushkin/llm-bridge/msg"
)

// GET /machines/harness-login-problems: the harness logins that stop, or are
// about to stop, every session of a harness on a machine. healthcheck calls it
// and posts to Discord while it answers 503, since a login that ends takes
// every session of that harness there with it, and nothing renews it: a
// Claude Code login ends at its refresh token's expiry however often the
// access token is refreshed.

// harnessLoginEndingWithin is how far ahead a login's end counts as a problem:
// enough for a person to sign in again before it ends.
const harnessLoginEndingWithin = 72 * time.Hour

// HarnessLoginProblem is one harness on one machine whose login is signed
// out or ends within harnessLoginEndingWithin.
type HarnessLoginProblem struct {
	MachineID   string                           `json:"machine_id"`
	MachineName string                           `json:"machine_name"`
	Harness     msg.Harness                      `json:"harness"`
	State       runnerprotocol.HarnessLoginState `json:"state"`
	Detail      string                           `json:"detail"`
	ExpiresAt   *time.Time                       `json:"expires_at,omitempty"`
	CheckedAt   time.Time                        `json:"checked_at"`
	// Problem is one plain sentence naming the machine and what is wrong.
	Problem string `json:"problem"`
}

// HarnessLoginProblemsView answers the route. Summary comes first because
// healthcheck quotes the start of the body in its alert.
type HarnessLoginProblemsView struct {
	Summary  string                `json:"summary"`
	Problems []HarnessLoginProblem `json:"problems"`
}

// HandleHarnessLoginProblems serves GET /machines/harness-login-problems:
// 200 when no harness with an enabled instance on a reporting machine is
// signed out or about to be, else 503 naming each one. A runner that is not
// connected, has not reported yet, or predates a harness's check reports
// nothing and is not judged; an `unknown` answer is not judged either.
func (s *Service) HandleHarnessLoginProblems(w http.ResponseWriter, r *http.Request) {
	problems, err := s.harnessLoginProblems(time.Now())
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "harness_logins_unreadable", err.Error())
		return
	}
	view := HarnessLoginProblemsView{Summary: summarizeHarnessLoginProblems(problems), Problems: problems}
	if len(problems) == 0 {
		httpjson.WriteJSON(w, view)
		return
	}
	httpjson.WriteJSONWithStatus(w, http.StatusServiceUnavailable, view)
}

func (s *Service) harnessLoginProblems(now time.Time) ([]HarnessLoginProblem, error) {
	instances, err := s.HarnessStore().ListInstances()
	if err != nil {
		return nil, fmt.Errorf("list instances: %w", err)
	}
	harnessesByMachineID := map[string]map[msg.Harness]bool{}
	for _, instance := range instances {
		if !instance.Enabled || !harnesslogins.Checked(instance.HarnessType) {
			continue
		}
		if harnessesByMachineID[instance.MachineID] == nil {
			harnessesByMachineID[instance.MachineID] = map[msg.Harness]bool{}
		}
		harnessesByMachineID[instance.MachineID][instance.HarnessType] = true
	}
	problems := []HarnessLoginProblem{}
	for machineID, harnesses := range harnessesByMachineID {
		machine, err := s.HarnessStore().GetMachine(machineID)
		if err != nil {
			return nil, fmt.Errorf("read machine %s: %w", machineID, err)
		}
		logins, _ := s.Harness.MachineHarnessLogins(machine)
		for _, login := range logins {
			if !harnesses[login.Harness] {
				continue
			}
			if problem := harnessLoginProblemOf(login, now); problem != "" {
				problems = append(problems, HarnessLoginProblem{
					MachineID: machine.ID, MachineName: machine.Name, Harness: login.Harness, State: login.State,
					Detail: login.Detail, ExpiresAt: login.ExpiresAt, CheckedAt: login.CheckedAt,
					Problem: machine.Name + ": " + problem,
				})
			}
		}
	}
	sort.Slice(problems, func(i, j int) bool {
		if problems[i].MachineName != problems[j].MachineName {
			return problems[i].MachineName < problems[j].MachineName
		}
		return problems[i].Harness < problems[j].Harness
	})
	return problems, nil
}

// harnessLoginProblemOf says what is wrong with one login, or is empty.
func harnessLoginProblemOf(login runnerprotocol.HarnessLogin, now time.Time) string {
	switch {
	case login.State == runnerprotocol.HarnessLoggedOut:
		return fmt.Sprintf("%s is signed out (%s)", login.Harness, login.Detail)
	case login.State == runnerprotocol.HarnessLoggedIn && login.ExpiresAt != nil && login.ExpiresAt.Sub(now) < harnessLoginEndingWithin:
		return fmt.Sprintf("%s's login ends %s, in %s; sign in again before then", login.Harness,
			login.ExpiresAt.UTC().Format("2006-01-02 15:04 UTC"), login.ExpiresAt.Sub(now).Round(time.Hour))
	default:
		return ""
	}
}

func summarizeHarnessLoginProblems(problems []HarnessLoginProblem) string {
	if len(problems) == 0 {
		return "every harness login on a reporting machine is signed in and not about to end"
	}
	sentences := make([]string, 0, len(problems))
	for _, problem := range problems {
		sentences = append(sentences, problem.Problem)
	}
	return strings.Join(sentences, "; ")
}
