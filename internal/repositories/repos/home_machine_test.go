package repos

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

// homeMachineTestServer answers the home-machine route with a check that
// knows two machines: m_runner, which takes sessions, and m_ssh, which does
// not. m_broken stands for a harness-store that cannot answer.
func homeMachineTestServer(t *testing.T) (*httptest.Server, *Store) {
	t.Helper()
	s := openTest(t)
	mux := http.NewServeMux()
	RegisterHandlers(mux, s)
	RegisterHomeMachineHandlers(mux, s, func(machineID string) error {
		switch machineID {
		case "m_runner":
			return nil
		case "m_ssh":
			return fmt.Errorf("%w: machine m_ssh is reached over ssh", ErrNotAHomeMachine)
		case "m_broken":
			return errors.New("harness-store did not answer")
		}
		return fmt.Errorf("%w: harness-store has no machine %s", ErrNotAHomeMachine, machineID)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, s
}

func TestAHomeMachineIsSetClearedAndSurvivesATagRefresh(t *testing.T) {
	srv, s := homeMachineTestServer(t)
	r := &Repo{Name: "game", Path: "/x/game"}
	mustUpsertRepo(t, s, r)
	if r.HomeMachineID != "" {
		t.Fatalf("a new repo has home %q, want none: an empty home is this server's own machine", r.HomeMachineID)
	}
	url := srv.URL + "/repos/" + strconv.FormatInt(r.ID, 10) + "/home-machine"

	status, body := do(t, http.MethodPut, url, `{"machine_id":"m_runner"}`)
	if status != http.StatusOK {
		t.Fatalf("set home: %d %s", status, body)
	}
	var answered Repo
	if err := json.Unmarshal(body, &answered); err != nil {
		t.Fatal(err)
	}
	if answered.HomeMachineID != "m_runner" {
		t.Fatalf("answered home %q, want m_runner", answered.HomeMachineID)
	}

	refreshed := &Repo{Name: "game", Path: "/x/game", Tags: []string{"rust"}}
	mustUpsertRepo(t, s, refreshed)
	if refreshed.HomeMachineID != "m_runner" {
		t.Fatalf("a tag refresh read back home %q, want m_runner: the refresh must not blank a field it never mentions", refreshed.HomeMachineID)
	}

	if status, body := do(t, http.MethodPut, url, `{"machine_id":""}`); status != http.StatusOK {
		t.Fatalf("clear home: %d %s", status, body)
	}
	cleared, err := s.GetRepo(r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cleared.HomeMachineID != "" {
		t.Fatalf("home after clearing is %q, want none", cleared.HomeMachineID)
	}
}

func TestTheHomeMachineRouteRefusesWhatItCannotStore(t *testing.T) {
	srv, s := homeMachineTestServer(t)
	r := &Repo{Name: "game", Path: "/x/game"}
	mustUpsertRepo(t, s, r)
	url := srv.URL + "/repos/" + strconv.FormatInt(r.ID, 10) + "/home-machine"

	cases := []struct {
		name, body string
		status     int
	}{
		{"no machine_id at all", `{}`, http.StatusBadRequest},
		{"a misspelled field", `{"machine":"m_runner"}`, http.StatusBadRequest},
		{"a machine sessions cannot start on", `{"machine_id":"m_ssh"}`, http.StatusBadRequest},
		{"a machine harness-store does not have", `{"machine_id":"m_unknown"}`, http.StatusBadRequest},
		{"a harness-store that cannot answer", `{"machine_id":"m_broken"}`, http.StatusBadGateway},
	}
	for _, c := range cases {
		if status, body := do(t, http.MethodPut, url, c.body); status != c.status {
			t.Errorf("%s: answered %d %s, want %d", c.name, status, body, c.status)
		}
	}
	stored, err := s.GetRepo(r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.HomeMachineID != "" {
		t.Fatalf("a refused request stored home %q", stored.HomeMachineID)
	}
	if status, _ := do(t, http.MethodPut, srv.URL+"/repos/999999/home-machine", `{"machine_id":"m_runner"}`); status != http.StatusNotFound {
		t.Fatalf("an unknown repo answered %d, want 404", status)
	}
}
