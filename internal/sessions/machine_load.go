package sessions

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
	"github.com/kayushkin/llm-bridge/machinestats"
	"github.com/kayushkin/llm-bridge/msg"
)

// How loaded a machine is, and which sessions load it. Placement reads the
// first for a new session (placement.go), and GET /machines/load answers both
// for whoever decides about the sessions already running, which is the
// orchestrator: a busy machine whose sessions use none of it is not helped by
// moving one.

// averageLoad is a machine's load averaged over some of its readings.
type averageLoad struct {
	readings int
	// cpuUsagePercent is negative when no reading carried it.
	cpuUsagePercent      float64
	availableMemoryBytes int64
}

// loadOfReadings averages a machine's recent readings, or is nil for none.
func loadOfReadings(readings []msg.MachineStats) *averageLoad {
	if len(readings) == 0 {
		return nil
	}
	var memorySum int64
	var cpuSum float64
	cpuReadings := 0
	for _, reading := range readings {
		memorySum += readingAvailableMemoryBytes(reading)
		if reading.CPUUsagePercent != nil {
			cpuSum += *reading.CPUUsagePercent
			cpuReadings++
		}
	}
	load := averageLoad{readings: len(readings), cpuUsagePercent: -1, availableMemoryBytes: memorySum / int64(len(readings))}
	if cpuReadings > 0 {
		load.cpuUsagePercent = cpuSum / float64(cpuReadings)
	}
	return &load
}

// busy says what the machine ran short of over the window its load is the
// average of, or is nil when it ran short of nothing, or sent no reading.
func (load *averageLoad) busy(window time.Duration) *msg.MachineBusy {
	if load == nil {
		return nil
	}
	minutes := int(window.Minutes())
	if load.cpuUsagePercent > busyCPUUsagePercent {
		return &msg.MachineBusy{Resource: msg.MachineResourceCPU,
			Because: fmt.Sprintf("it averaged %.0f%% CPU over the last %d minutes", load.cpuUsagePercent, minutes)}
	}
	if load.availableMemoryBytes < busyAvailableMemoryBytes {
		return &msg.MachineBusy{Resource: msg.MachineResourceMemory,
			Because: fmt.Sprintf("it averaged %.1f GiB of free memory over the last %d minutes", float64(load.availableMemoryBytes)/(1<<30), minutes)}
	}
	return nil
}

// machineLoadMaximumWindow bounds one answer: a machine sends 1,440 readings
// a day, and load a day old decides nothing.
const machineLoadMaximumWindow = 24 * time.Hour

// HandleMachinesLoad is GET /machines/load?minutes=: every machine with its
// average load over that many minutes, 5 by default as placement reads it,
// and what each session on it used.
func (s *Service) HandleMachinesLoad(w http.ResponseWriter, r *http.Request) {
	window := placementLoadWindow
	if value := r.URL.Query().Get("minutes"); value != "" {
		minutes, err := strconv.Atoi(value)
		window = time.Duration(minutes) * time.Minute
		if err != nil || window < machinestats.SampleInterval || window > machineLoadMaximumWindow {
			httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_minutes",
				fmt.Sprintf("minutes must be a whole number from 1 to %d", int(machineLoadMaximumWindow.Minutes())))
			return
		}
	}
	loads, err := s.machinesLoad(window, time.Now())
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "machine_load_unavailable", err.Error())
		return
	}
	httpjson.WriteJSON(w, loads)
}

func (s *Service) machinesLoad(window time.Duration, now time.Time) ([]msg.MachineLoad, error) {
	machines, err := s.HarnessStore().ListMachines()
	if err != nil {
		return nil, fmt.Errorf("list the machines: %w", err)
	}
	running, err := s.runningSessionsByMachine()
	if err != nil {
		return nil, err
	}
	loads := make([]msg.MachineLoad, 0, len(machines))
	for _, machine := range machines {
		readings, err := s.Store.MachineStatsSamplesBetween(machine.ID, now.Add(-window), now)
		if err != nil {
			return nil, fmt.Errorf("read the load of machine %s: %w", machine.ID, err)
		}
		load := msg.MachineLoad{MachineID: machine.ID, MachineName: machine.Name, WindowSeconds: int64(window.Seconds())}
		switch machine.Transport {
		case msg.TransportLocal:
			load.IsServerMachine, load.Connected = true, true
		case msg.TransportRunner:
			load.Connected = s.Harness.Runners().Get(machine.Name) != nil
		case msg.TransportSSH:
			// No runner there says it is reachable, and it sends no readings.
		}
		fillMachineLoad(&load, readings, window)
		if load.Sessions, err = s.sessionsOnMachine(readings, load.SessionsMeasured, running[machine.ID]); err != nil {
			return nil, err
		}
		loads = append(loads, load)
	}
	sort.Slice(loads, func(i, j int) bool { return loads[i].MachineName < loads[j].MachineName })
	return loads, nil
}

// fillMachineLoad writes the averages of the readings.
func fillMachineLoad(load *msg.MachineLoad, readings []msg.MachineStats, window time.Duration) {
	average := loadOfReadings(readings)
	if average == nil {
		return
	}
	newest := readings[len(readings)-1]
	load.ReadingCount = average.readings
	load.CPULogicalCores, load.MemoryTotalBytes = newest.CPULogicalCores, newest.MemoryTotalBytes
	load.AvailableMemoryBytes = &average.availableMemoryBytes
	if average.cpuUsagePercent >= 0 {
		load.CPUUsagePercent = &average.cpuUsagePercent
	}
	load.Busy = average.busy(window)
	load.SessionsMeasured = newest.Sessions != nil
}

// runningSessionsByMachine is every session with a harness process, by the
// machine it runs on.
func (s *Service) runningSessionsByMachine() (map[string][]string, error) {
	instances, err := s.HarnessStore().ListInstances()
	if err != nil {
		return nil, fmt.Errorf("list the instances: %w", err)
	}
	machineOfInstance := make(map[string]string, len(instances))
	for _, instance := range instances {
		machineOfInstance[instance.ID] = instance.MachineID
	}
	byMachine := map[string][]string{}
	for _, sessionID := range s.Harness.ListActiveSessions() {
		session, err := s.Store.GetSession(sessionID)
		if errors.Is(err, sql.ErrNoRows) {
			continue // Deleted since the process list was read.
		}
		if err != nil {
			return nil, fmt.Errorf("read session %s: %w", sessionID, err)
		}
		machineID := machineOfInstance[session.InstanceID]
		byMachine[machineID] = append(byMachine[machineID], sessionID)
	}
	return byMachine, nil
}

// sessionsOnMachine names the sessions the readings measured and the ones
// with a harness process there now, with what each used on average over the
// readings that measured sessions, heaviest first. A session in half of those
// counts for half: the machine carried it half the time. A reading that did not
// measure them, from a runner older than the measuring, says nothing about any.
func (s *Service) sessionsOnMachine(readings []msg.MachineStats, measured bool, running []string) ([]msg.MachineLoadSession, error) {
	type usage struct {
		cores  float64
		memory uint64
	}
	used := map[string]*usage{}
	for _, sessionID := range running {
		used[sessionID] = &usage{}
	}
	measuredReadings := 0
	for _, reading := range readings {
		if reading.Sessions != nil {
			measuredReadings++
		}
		for _, session := range reading.Sessions {
			total := used[session.SessionID]
			if total == nil {
				total = &usage{}
				used[session.SessionID] = total
			}
			if session.CPUCoresUsed != nil {
				total.cores += *session.CPUCoresUsed
			}
			total.memory += session.MemoryBytes
		}
	}
	sessions := make([]msg.MachineLoadSession, 0, len(used))
	for sessionID, total := range used {
		session, err := s.Store.GetSession(sessionID)
		if errors.Is(err, sql.ErrNoRows) {
			continue // Deleted, or another server's session on the same machine.
		}
		if err != nil {
			return nil, fmt.Errorf("read session %s: %w", sessionID, err)
		}
		row := msg.MachineLoadSession{SessionID: sessionID, DisplayName: session.DisplayName, Harness: session.Harness, State: msg.SessionState(session.State)}
		if measured {
			cores, memory := total.cores/float64(measuredReadings), total.memory/uint64(measuredReadings)
			row.CPUCoresUsed, row.MemoryBytes = &cores, &memory
		}
		sessions = append(sessions, row)
	}
	sort.Slice(sessions, func(i, j int) bool {
		if first, second := sessions[i].CPUCoresUsed, sessions[j].CPUCoresUsed; first != nil && second != nil && *first != *second {
			return *first > *second
		}
		return sessions[i].SessionID < sessions[j].SessionID
	})
	return sessions, nil
}
