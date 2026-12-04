package machineroutes

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/harness"
	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
	"github.com/kayushkin/llm-bridge-server/internal/machines"
	"github.com/kayushkin/llm-bridge/msg"
)

// HarnessWrapperSources is where the server learns which harness wrappers a
// machine has. Nothing asks a machine reached by ssh, so it has no source.
type HarnessWrapperSources struct {
	// InstalledOnThisHost says whether a harness's wrapper is installed on the
	// host this server runs on, which is where a local machine's sessions run.
	InstalledOnThisHost func(msg.Harness) bool
	// ReportedByConnectedRunner answers the harnesses the machine's runner
	// reported when it connected, and connected false when it has no runner
	// connected now.
	ReportedByConnectedRunner func(machineID string) (reported []msg.HarnessAvailable, connected bool)
}

// harnessWrapperSources reads the sources of the running server: this host's
// PATH, and the hello of each connected runner.
func (s *Service) harnessWrapperSources() HarnessWrapperSources {
	return HarnessWrapperSources{
		InstalledOnThisHost: func(harnessName msg.Harness) bool {
			_, installed := harness.Available(harnessName)
			return installed
		},
		ReportedByConnectedRunner: func(machineID string) ([]msg.HarnessAvailable, bool) {
			for _, connection := range s.Harness.Runners().List() {
				if connection.MachineID != machineID {
					continue
				}
				if connection.Hello == nil {
					return nil, true
				}
				return connection.Hello.AvailableHarnesses, true
			}
			return nil, false
		},
	}
}

// HarnessesOnMachine says which harnesses a session can be started with on
// one machine, as far as the sources can tell now. The harnesses come in the
// order of msg.AllHarnesses, and one no registry entry names is left out.
func HarnessesOnMachine(machine msg.Machine, sources HarnessWrapperSources) msg.MachineHarnesses {
	answer := msg.MachineHarnesses{MachineID: machine.ID, Harnesses: []msg.Harness{}}
	switch machine.Transport {
	case msg.TransportLocal:
		answer.HarnessesKnown = true
		for _, harnessName := range msg.AllHarnesses {
			if sources.InstalledOnThisHost(harnessName) {
				answer.Harnesses = append(answer.Harnesses, harnessName)
			}
		}
	case msg.TransportRunner:
		reported, connected := sources.ReportedByConnectedRunner(machine.ID)
		answer.RunnerConnected = &connected
		if !connected {
			return answer
		}
		answer.HarnessesKnown = true
		for _, harnessName := range msg.AllHarnesses {
			if slices.ContainsFunc(reported, func(available msg.HarnessAvailable) bool { return available.Harness == harnessName }) {
				answer.Harnesses = append(answer.Harnesses, harnessName)
			}
		}
	}
	return answer
}

// HandleListMachineHarnesses serves GET /machines/harnesses: for every
// machine, the harnesses a session can be started with there. The new-session
// menu reads it to offer any harness on any machine and dim the rest.
func (s *Service) HandleListMachineHarnesses(w http.ResponseWriter, r *http.Request) {
	listed, err := s.HarnessStore().ListMachines()
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "machines_unavailable", err.Error())
		return
	}
	sources := s.harnessWrapperSources()
	answers := make([]msg.MachineHarnesses, 0, len(listed))
	for _, machine := range listed {
		answers = append(answers, HarnessesOnMachine(machine, sources))
	}
	httpjson.WriteJSON(w, answers)
}

// InstanceOfHarnessRefusal is why FindOrCreateInstanceOfHarnessOnMachine made
// and found no instance. Code is the error code the route answers with.
type InstanceOfHarnessRefusal struct {
	Status  int
	Code    string
	Message string
}

func (refusal *InstanceOfHarnessRefusal) Error() string { return refusal.Message }

// newDefaultInstance is the instance a machine gets for a harness when nobody
// has set one up by hand: named for the pair, one session at a time, in the
// machine's own working directory. Enrollment and the find-or-create route
// both make it, so an instance made by either looks the same.
func newDefaultInstance(machine *msg.Machine, harnessName msg.Harness) *msg.Instance {
	return &msg.Instance{
		ID:                    fmt.Sprintf("inst_%d", time.Now().UnixNano()),
		HarnessType:           harnessName,
		Name:                  fmt.Sprintf("%s/%s", machine.Name, harnessName),
		MachineID:             machine.ID,
		MaxConcurrentSessions: 1,
		Enabled:               true,
	}
}

// FindOrCreateInstanceOfHarnessOnMachine answers the instance a session of
// this harness on this machine starts on: the enabled one the machine already
// has (the first by name when it has several), or a new default one.
//
// It makes none, and says why, when the operator switched the machine's only
// instances of the harness off, when the machine's runner is not connected,
// or when the machine is known not to have the harness's wrapper. A machine
// nothing can ask (ssh) gets the instance: the first session will say whether
// the wrapper is there.
//
// The caller holds the lock that keeps two calls from making the same
// instance twice.
func FindOrCreateInstanceOfHarnessOnMachine(store *machines.Store, machineID string, harnessName msg.Harness, sources HarnessWrapperSources) (instance *msg.Instance, created bool, err error) {
	if !slices.Contains(msg.AllHarnesses, harnessName) {
		return nil, false, &InstanceOfHarnessRefusal{http.StatusBadRequest, "unknown_harness", fmt.Sprintf("%q is not a harness this server knows", harnessName)}
	}
	machine, err := store.GetMachine(machineID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, &InstanceOfHarnessRefusal{http.StatusNotFound, "machine_not_found", fmt.Sprintf("machine %s not found", machineID)}
	}
	if err != nil {
		return nil, false, err
	}
	onMachine, err := store.ListInstancesByMachine(machine.ID)
	if err != nil {
		return nil, false, err
	}
	var switchedOff *msg.Instance
	for index := range onMachine {
		candidate := &onMachine[index]
		if candidate.HarnessType != harnessName {
			continue
		}
		if candidate.Enabled {
			candidate.Machine = machine
			return candidate, false, nil
		}
		if switchedOff == nil {
			switchedOff = candidate
		}
	}
	if switchedOff != nil {
		return nil, false, &InstanceOfHarnessRefusal{http.StatusConflict, "instance_disabled",
			fmt.Sprintf("instance %s (%s) is switched off; switch it on to start %s on %s", switchedOff.ID, switchedOff.Name, harnessName, machine.Name)}
	}
	has := HarnessesOnMachine(*machine, sources)
	if has.RunnerConnected != nil && !*has.RunnerConnected {
		return nil, false, &InstanceOfHarnessRefusal{http.StatusConflict, "runner_not_connected",
			fmt.Sprintf("the runner of %s is not connected, so nothing can start there", machine.Name)}
	}
	if has.HarnessesKnown && !slices.Contains(has.Harnesses, harnessName) {
		return nil, false, &InstanceOfHarnessRefusal{http.StatusConflict, "harness_not_on_machine",
			fmt.Sprintf("%s has no %s wrapper (%s) installed", machine.Name, harnessName, msg.HarnessBinaryName(harnessName))}
	}
	instance = newDefaultInstance(machine, harnessName)
	if err := store.CreateInstance(instance); err != nil {
		return nil, false, err
	}
	instance.Machine = machine
	return instance, true, nil
}

// HandleFindOrCreateInstanceOfHarnessOnMachine serves
// POST /machines/{id}/harnesses/{harness}/instance: the instance to start a
// session of that harness on that machine, made when the machine has none.
// 200 with an instance that was there, 201 with one just made.
func (s *Service) HandleFindOrCreateInstanceOfHarnessOnMachine(w http.ResponseWriter, r *http.Request) {
	s.instanceCreation.Lock()
	defer s.instanceCreation.Unlock()
	instance, created, err := FindOrCreateInstanceOfHarnessOnMachine(s.HarnessStore(), r.PathValue("id"), msg.Harness(r.PathValue("harness")), s.harnessWrapperSources())
	var refusal *InstanceOfHarnessRefusal
	if errors.As(err, &refusal) {
		httpjson.WriteJSONError(w, refusal.Status, refusal.Code, refusal.Message)
		return
	}
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "instance_unavailable", err.Error())
		return
	}
	if created {
		w.WriteHeader(http.StatusCreated)
	}
	httpjson.WriteJSON(w, instance)
}
