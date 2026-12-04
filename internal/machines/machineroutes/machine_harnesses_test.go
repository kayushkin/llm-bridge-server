package machineroutes

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/harness"
	"github.com/kayushkin/llm-bridge-server/internal/machines"
	"github.com/kayushkin/llm-bridge-server/internal/machines/machinestest"
	"github.com/kayushkin/llm-bridge/msg"
)

// wrapperSources is a host with Claude Code and Codex installed, and one
// connected runner, of machine m_laptop, that reported Codex and Inber.
func wrapperSources() HarnessWrapperSources {
	return HarnessWrapperSources{
		InstalledOnThisHost: func(harnessName msg.Harness) bool {
			return harnessName == msg.HarnessClaudeCode || harnessName == msg.HarnessCodex
		},
		ReportedByConnectedRunner: func(machineID string) ([]msg.HarnessAvailable, bool) {
			if machineID != "m_laptop" {
				return nil, false
			}
			return []msg.HarnessAvailable{
				{Harness: msg.HarnessInber}, {Harness: msg.HarnessCodex}, {Harness: msg.HarnessCodex}, {Harness: "not_in_the_registry"},
			}, true
		},
	}
}

func TestHarnessesOnMachineByTransport(t *testing.T) {
	connected, notConnected := true, false
	cases := []struct {
		name    string
		machine msg.Machine
		want    msg.MachineHarnesses
	}{
		{"local: what this host has installed",
			msg.Machine{ID: "m_server", Transport: msg.TransportLocal},
			msg.MachineHarnesses{MachineID: "m_server", HarnessesKnown: true, Harnesses: []msg.Harness{msg.HarnessClaudeCode, msg.HarnessCodex}}},
		{"connected runner: what it reported, once each, in registry order",
			msg.Machine{ID: "m_laptop", Transport: msg.TransportRunner},
			msg.MachineHarnesses{MachineID: "m_laptop", RunnerConnected: &connected, HarnessesKnown: true, Harnesses: []msg.Harness{msg.HarnessCodex, msg.HarnessInber}}},
		{"runner not connected: not known",
			msg.Machine{ID: "m_desktop", Transport: msg.TransportRunner},
			msg.MachineHarnesses{MachineID: "m_desktop", RunnerConnected: &notConnected, Harnesses: []msg.Harness{}}},
		{"ssh: nothing asks it, so not known",
			msg.Machine{ID: "m_remote", Transport: msg.TransportSSH},
			msg.MachineHarnesses{MachineID: "m_remote", Harnesses: []msg.Harness{}}},
	}
	for _, c := range cases {
		if got := HarnessesOnMachine(c.machine, wrapperSources()); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s:\n got %+v\nwant %+v", c.name, got, c.want)
		}
	}
}

func storeWithMachines(t *testing.T) *machines.Store {
	t.Helper()
	store := machinestest.NewStore(t)
	for _, machine := range []msg.Machine{
		{ID: "m_server", Name: "server", Transport: msg.TransportLocal},
		{ID: "m_laptop", Name: "laptop", Transport: msg.TransportRunner},
		{ID: "m_desktop", Name: "desktop", Transport: msg.TransportRunner},
		{ID: "m_remote", Name: "remote", Transport: msg.TransportSSH},
	} {
		if err := store.CreateMachine(&machine); err != nil {
			t.Fatal(err)
		}
	}
	return store
}

func TestFindOrCreateInstanceMakesOneThenFindsIt(t *testing.T) {
	store := storeWithMachines(t)

	made, created, err := FindOrCreateInstanceOfHarnessOnMachine(store, "m_laptop", msg.HarnessInber, wrapperSources())
	if err != nil || !created {
		t.Fatalf("first call: created=%v err=%v", created, err)
	}
	if made.Name != "laptop/inber" || made.MachineID != "m_laptop" || made.HarnessType != msg.HarnessInber || !made.Enabled || made.MaxConcurrentSessions != 1 {
		t.Fatalf("made %+v", made)
	}
	if made.Machine == nil || made.Machine.ID != "m_laptop" {
		t.Fatalf("the answer does not carry its machine: %+v", made.Machine)
	}

	found, created, err := FindOrCreateInstanceOfHarnessOnMachine(store, "m_laptop", msg.HarnessInber, wrapperSources())
	if err != nil || created || found.ID != made.ID {
		t.Fatalf("second call: id=%v created=%v err=%v, want the instance %s again", found, created, err, made.ID)
	}
	onMachine, err := store.ListInstancesByMachine("m_laptop")
	if err != nil || len(onMachine) != 1 {
		t.Fatalf("the machine has %d instances (%v), want 1", len(onMachine), err)
	}
}

func TestFindOrCreateInstanceFindsOneWhoseRunnerIsNotConnected(t *testing.T) {
	store := storeWithMachines(t)
	existing := &msg.Instance{ID: "inst_desktop_codex", HarnessType: msg.HarnessCodex, Name: "desktop/codex", MachineID: "m_desktop", Enabled: true}
	if err := store.CreateInstance(existing); err != nil {
		t.Fatal(err)
	}
	found, created, err := FindOrCreateInstanceOfHarnessOnMachine(store, "m_desktop", msg.HarnessCodex, wrapperSources())
	if err != nil || created || found.ID != existing.ID {
		t.Fatalf("got %+v created=%v err=%v", found, created, err)
	}
}

func TestFindOrCreateInstanceOnAMachineNothingCanAskMakesIt(t *testing.T) {
	store := storeWithMachines(t)
	made, created, err := FindOrCreateInstanceOfHarnessOnMachine(store, "m_remote", msg.HarnessGoose, wrapperSources())
	if err != nil || !created || made.Name != "remote/goose" {
		t.Fatalf("got %+v created=%v err=%v", made, created, err)
	}
}

func TestFindOrCreateInstanceRefusesNamingWhy(t *testing.T) {
	store := storeWithMachines(t)
	switchedOff := &msg.Instance{ID: "inst_server_codex", HarnessType: msg.HarnessCodex, Name: "server/codex", MachineID: "m_server", Enabled: true}
	if err := store.CreateInstance(switchedOff); err != nil {
		t.Fatal(err)
	}
	switchedOff.Enabled = false
	if err := store.UpdateInstance(switchedOff); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name      string
		machineID string
		harness   msg.Harness
		status    int
		code      string
	}{
		{"a harness the registry does not have", "m_server", "not_in_the_registry", http.StatusBadRequest, "unknown_harness"},
		{"a machine that does not exist", "m_nowhere", msg.HarnessCodex, http.StatusNotFound, "machine_not_found"},
		{"the only instance is switched off", "m_server", msg.HarnessCodex, http.StatusConflict, "instance_disabled"},
		{"the runner is not connected", "m_desktop", msg.HarnessCodex, http.StatusConflict, "runner_not_connected"},
		{"the runner did not report the harness", "m_laptop", msg.HarnessClaudeCode, http.StatusConflict, "harness_not_on_machine"},
		{"this host does not have the wrapper", "m_server", msg.HarnessInber, http.StatusConflict, "harness_not_on_machine"},
	}
	for _, c := range cases {
		instance, created, err := FindOrCreateInstanceOfHarnessOnMachine(store, c.machineID, c.harness, wrapperSources())
		var refusal *InstanceOfHarnessRefusal
		if !errors.As(err, &refusal) {
			t.Errorf("%s: got instance=%v created=%v err=%v, want a refusal", c.name, instance, created, err)
			continue
		}
		if refusal.Status != c.status || refusal.Code != c.code {
			t.Errorf("%s: refused %d %s (%s), want %d %s", c.name, refusal.Status, refusal.Code, refusal.Message, c.status, c.code)
		}
	}
	all, err := store.ListInstances()
	if err != nil || len(all) != 1 {
		t.Fatalf("a refusal made an instance: %d instances (%v), want the 1 that was there", len(all), err)
	}
}

// The routes on a server with no runner connected: the runner machines are
// reported as not connected, and the find-or-create route refuses them with
// the code the menu reads.
func TestMachineHarnessRoutesOverHTTP(t *testing.T) {
	store := storeWithMachines(t)
	service := &Service{Dependencies: Dependencies{
		Harness:      harness.NewManager(nil, "", "", 0, nil),
		HarnessStore: func() *machines.Store { return store },
	}}
	mux := http.NewServeMux()
	service.Mount(mux)

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest("GET", "/machines/harnesses", nil))
	var listed []msg.MachineHarnesses
	if err := json.Unmarshal(response.Body.Bytes(), &listed); err != nil || response.Code != http.StatusOK {
		t.Fatalf("GET /machines/harnesses: %d %s (%v)", response.Code, response.Body, err)
	}
	byMachine := map[string]msg.MachineHarnesses{}
	for _, entry := range listed {
		byMachine[entry.MachineID] = entry
	}
	if len(byMachine) != 4 || !byMachine["m_server"].HarnessesKnown || byMachine["m_server"].RunnerConnected != nil {
		t.Fatalf("listed %+v", listed)
	}
	if laptop := byMachine["m_laptop"]; laptop.RunnerConnected == nil || *laptop.RunnerConnected || laptop.HarnessesKnown {
		t.Fatalf("a runner machine with no runner connected: %+v", laptop)
	}

	response = httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest("POST", "/machines/m_laptop/harnesses/codex/instance", nil))
	var refused struct {
		Error struct{ Code string } `json:"error"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &refused); err != nil || response.Code != http.StatusConflict || refused.Error.Code != "runner_not_connected" {
		t.Fatalf("POST on a machine with no runner: %d %s (%v)", response.Code, response.Body, err)
	}

	response = httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest("POST", "/machines/m_remote/harnesses/codex/instance", nil))
	var made msg.Instance
	if err := json.Unmarshal(response.Body.Bytes(), &made); err != nil || response.Code != http.StatusCreated || made.Name != "remote/codex" || made.Machine == nil {
		t.Fatalf("POST on a machine nothing can ask: %d %s (%v)", response.Code, response.Body, err)
	}
	response = httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest("POST", "/machines/m_remote/harnesses/codex/instance", nil))
	var found msg.Instance
	if err := json.Unmarshal(response.Body.Bytes(), &found); err != nil || response.Code != http.StatusOK || found.ID != made.ID {
		t.Fatalf("the second POST: %d %s (%v), want 200 with %s", response.Code, response.Body, err, made.ID)
	}
}
