package sessionusage

import (
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/access/login"
	"github.com/kayushkin/llm-bridge/msg"
)

func TestTheVariableIsTheOneTheServerSets(t *testing.T) {
	if sessionActionsURLEnvironmentVariable != login.SessionActionsURLEnvironmentVariable {
		t.Fatalf("this package reads %s, and the server sets %s", sessionActionsURLEnvironmentVariable, login.SessionActionsURLEnvironmentVariable)
	}
}

type fakeProcess struct {
	id, parent       int
	session          string
	own, waitedFor   uint64
	resident, shared uint64
	startTick        uint64
	command          string
}

// fakeProcesses writes the files of /proc this package reads.
func fakeProcesses(t *testing.T, processes ...fakeProcess) string {
	t.Helper()
	directory := t.TempDir()
	for _, name := range []string{"self", "sys"} {
		if err := os.Mkdir(filepath.Join(directory, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, process := range processes {
		own := filepath.Join(directory, fmt.Sprint(process.id))
		if err := os.Mkdir(own, 0o755); err != nil {
			t.Fatal(err)
		}
		environment := "PATH=/usr/bin\x00"
		if process.session != "" {
			environment += "LLM_BRIDGE_SESSION_ACTIONS_URL=http://localhost:8160/sessions/" + process.session + "/actions\x00"
		}
		command := process.command
		if command == "" {
			command = "work"
		}
		files := map[string]string{
			"environ": environment,
			"stat": fmt.Sprintf("%d (%s) S %d 1 1 0 -1 4194304 1 2 3 4 %d 0 %d 0 20 0 1 0 %d 1000 10", process.id, command, process.parent,
				process.own, process.waitedFor, process.startTick),
			"statm": fmt.Sprintf("9999 %d %d 1 0 1 0", process.resident, process.shared),
		}
		for name, content := range files {
			if err := os.WriteFile(filepath.Join(own, name), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	return directory
}

func readFake(t *testing.T, at time.Time, processes ...fakeProcess) *processReading {
	t.Helper()
	reading, err := readSessionProcesses(fakeProcesses(t, processes...), at)
	if err != nil {
		t.Fatal(err)
	}
	return reading
}

func coresBySession(usages []msg.MachineSessionUsage) map[string]float64 {
	cores := map[string]float64{}
	for _, usage := range usages {
		if usage.CPUCoresUsed != nil {
			cores[usage.SessionID] = *usage.CPUCoresUsed
		}
	}
	return cores
}

func TestUsageIsSummedBySession(t *testing.T) {
	start := time.Unix(1000, 0)
	first := readFake(t, start,
		fakeProcess{id: 10, session: "br_1", own: 100, resident: 30, shared: 10},
		fakeProcess{id: 11, parent: 10, session: "br_1", own: 200, resident: 5, shared: 5, command: "a (b) c"},
		fakeProcess{id: 12, session: "br_2", own: 50, resident: 7, shared: 1},
		fakeProcess{id: 13, own: 90000, resident: 9000})
	usages := usageBetween(nil, first)
	if len(usages) != 2 || usages[0].SessionID != "br_1" || usages[0].ProcessCount != 2 ||
		usages[0].MemoryBytes != 20*uint64(os.Getpagesize()) || usages[0].CPUCoresUsed != nil {
		t.Fatalf("the first reading: %+v", usages)
	}

	// Over 10 seconds, br_2 takes 25 seconds of processor time and br_1 one.
	second := readFake(t, start.Add(10*time.Second),
		fakeProcess{id: 10, session: "br_1", own: 150},
		fakeProcess{id: 11, parent: 10, session: "br_1", own: 250},
		fakeProcess{id: 12, session: "br_2", own: 2550},
		fakeProcess{id: 14, session: "br_3", own: 40})
	usages = usageBetween(first, second)
	cores := coresBySession(usages)
	if usages[0].SessionID != "br_2" || cores["br_2"] != 2.5 || math.Abs(cores["br_1"]-0.1) > 1e-9 {
		t.Fatalf("the second reading: %+v", usages)
	}
	if _, counted := cores["br_3"]; counted {
		t.Fatalf("br_3 was first seen in this reading, so it has nothing to count from: %+v", usages)
	}
}

func TestTimeOfAnEndedProcessIsCountedOnce(t *testing.T) {
	start := time.Unix(1000, 0)
	first := readFake(t, start,
		fakeProcess{id: 10, session: "br_1", own: 100},
		fakeProcess{id: 11, parent: 10, session: "br_1", own: 0},
		fakeProcess{id: 12, parent: 11, session: "br_1", own: 1000},
		fakeProcess{id: 20, session: "br_1", own: 5000})
	// 12 and then its parent 11 ended after two more seconds of work, and 10
	// waited for them. 20 was left to init, which is no session's.
	second := readFake(t, start.Add(10*time.Second),
		fakeProcess{id: 10, session: "br_1", own: 100, waitedFor: 1200})
	if cores := coresBySession(usageBetween(first, second)); math.Abs(cores["br_1"]-0.2) > 1e-9 {
		t.Fatalf("br_1 used %v cores, want 0.2", cores["br_1"])
	}
	// The number 10 is another process now.
	third := readFake(t, start.Add(20*time.Second), fakeProcess{id: 10, session: "br_1", own: 300, startTick: 7})
	if cores := coresBySession(usageBetween(second, third)); math.Abs(cores["br_1"]-0.3) > 1e-9 {
		t.Fatalf("br_1 used %v cores, want 0.3", cores["br_1"])
	}
}

func TestARealProcessIsMeasured(t *testing.T) {
	command := exec.Command("sh", "-c", "while :; do :; done")
	command.Env = []string{"LLM_BRIDGE_SESSION_ACTIONS_URL=http://localhost:1/sessions/br_measured/actions"}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = command.Process.Kill()
		_ = command.Wait()
	}()
	collector := NewCollector()
	for attempt := range 2 {
		if attempt > 0 {
			time.Sleep(500 * time.Millisecond)
		}
		var stats msg.MachineStats
		collector.AddTo(&stats)
		if len(stats.CollectionErrors) > 0 {
			t.Fatal(stats.CollectionErrors)
		}
		for _, usage := range stats.Sessions {
			if usage.SessionID != "br_measured" {
				continue
			}
			if usage.ProcessCount != 1 || usage.MemoryBytes == 0 {
				t.Fatalf("%+v", usage)
			}
			if attempt == 1 && (usage.CPUCoresUsed == nil || *usage.CPUCoresUsed <= 0 || *usage.CPUCoresUsed > 1.2) {
				t.Fatalf("a loop kept %v cores busy, want up to one", usage.CPUCoresUsed)
			}
			if attempt == 1 {
				return
			}
		}
	}
	t.Fatal("the process was not found")
}
