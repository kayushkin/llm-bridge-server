package sessions

import (
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge-server/internal/store/storetest"
	"github.com/kayushkin/llm-bridge/msg"
)

func pointerTo[Value any](value Value) *Value { return &value }

// A session that used a machine for half of the window counts for half of
// what it used, a deleted session is left out, one with a process and no
// reading yet is still named, and a reading from before the runner measured
// sessions does not count as one where they used nothing.
func TestSessionsOnMachineAveragesOverTheWholeWindowHeaviestFirst(t *testing.T) {
	bridgeStore := storetest.New(t)
	for _, session := range []*store.Session{
		{SessionID: "br_build", DisplayName: "Build the game", Harness: msg.HarnessClaudeCode, State: string(msg.SessionToolRunning)},
		{SessionID: "br_chat", Harness: msg.HarnessCodex, State: string(msg.SessionIdle)},
		{SessionID: "br_just_started", Harness: msg.HarnessCodex, State: string(msg.SessionStarting)},
	} {
		if err := bridgeStore.CreateSession(session); err != nil {
			t.Fatal(err)
		}
	}
	service := &Service{Dependencies: Dependencies{Store: bridgeStore}}
	readings := []msg.MachineStats{
		{Sessions: nil},
		{Sessions: []msg.MachineSessionUsage{
			{SessionID: "br_chat", CPUCoresUsed: pointerTo(0.5), MemoryBytes: 200},
			{SessionID: "br_deleted", CPUCoresUsed: pointerTo(9.0), MemoryBytes: 900},
		}},
		{Sessions: []msg.MachineSessionUsage{
			{SessionID: "br_chat", CPUCoresUsed: pointerTo(0.5), MemoryBytes: 200},
			{SessionID: "br_build", CPUCoresUsed: pointerTo(8.0), MemoryBytes: 1000},
		}},
	}
	sessions, err := service.sessionsOnMachine(readings, true, []string{"br_just_started", "br_chat"})
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 3 || sessions[0].SessionID != "br_build" || sessions[1].SessionID != "br_chat" || sessions[2].SessionID != "br_just_started" {
		t.Fatalf("sessions: %+v", sessions)
	}
	if build := sessions[0]; *build.CPUCoresUsed != 4 || *build.MemoryBytes != 500 || build.DisplayName != "Build the game" || build.State != msg.SessionToolRunning {
		t.Errorf("the build: %+v", build)
	}
	if chat := sessions[1]; *chat.CPUCoresUsed != 0.5 || *chat.MemoryBytes != 200 {
		t.Errorf("the chat: %+v", chat)
	}

	unmeasured, err := service.sessionsOnMachine([]msg.MachineStats{{}}, false, []string{"br_chat"})
	if err != nil {
		t.Fatal(err)
	}
	if len(unmeasured) != 1 || unmeasured[0].CPUCoresUsed != nil || unmeasured[0].MemoryBytes != nil {
		t.Errorf("a session nobody measured must carry no number: %+v", unmeasured)
	}
}

func TestFillMachineLoadSaysWhichResourceRanShort(t *testing.T) {
	const gibibytes = uint64(1) << 30
	reading := func(cpuUsagePercent float64, availableGibibytes uint64) msg.MachineStats {
		return msg.MachineStats{CPUUsagePercent: &cpuUsagePercent, CPULogicalCores: 8, MemoryTotalBytes: 32 * gibibytes,
			MemoryAvailableBytes: availableGibibytes * gibibytes, Sessions: []msg.MachineSessionUsage{}}
	}
	for _, test := range []struct {
		name         string
		readings     []msg.MachineStats
		wantResource msg.MachineResource
	}{
		{"calm", []msg.MachineStats{reading(95, 20), reading(20, 20)}, ""},
		{"short of CPU", []msg.MachineStats{reading(95, 20), reading(85, 20)}, msg.MachineResourceCPU},
		{"short of memory", []msg.MachineStats{reading(10, 1), reading(10, 2)}, msg.MachineResourceMemory},
		{"no reading", nil, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			var load msg.MachineLoad
			fillMachineLoad(&load, test.readings, 10*time.Minute)
			var resource msg.MachineResource
			if load.Busy != nil {
				resource = load.Busy.Resource
				if !strings.Contains(load.Busy.Because, "over the last 10 minutes") {
					t.Errorf("because %q does not name the window", load.Busy.Because)
				}
			}
			if resource != test.wantResource {
				t.Errorf("busy with %q, want %q", resource, test.wantResource)
			}
			if load.SessionsMeasured != (len(test.readings) > 0) || load.ReadingCount != len(test.readings) {
				t.Errorf("load: %+v", load)
			}
		})
	}
}
