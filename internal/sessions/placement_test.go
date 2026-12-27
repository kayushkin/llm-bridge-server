package sessions

import (
	"net/http"
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/machines/runnerprotocol"
	"github.com/kayushkin/llm-bridge/msg"
)

const gibibyte = int64(1) << 30

func withCargo() []runnerprotocol.Toolchain {
	return []runnerprotocol.Toolchain{{Name: "cargo", Path: "/home/user/.cargo/bin/cargo"}, {Name: "go", Path: "/usr/bin/go"}}
}

func nvidiaReading() *msg.MachineStats {
	return &msg.MachineStats{GPUs: []msg.MachineGPU{{Name: "NVIDIA GeForce RTX 4080"}}}
}

func calmLoad() *placementLoad {
	return &placementLoad{cpuUsagePercent: 12, availableMemoryBytes: 14 * gibibyte}
}

func busyCPULoad() *placementLoad {
	return &placementLoad{cpuUsagePercent: 97, availableMemoryBytes: 9 * gibibyte}
}

func shortOfMemoryLoad() *placementLoad {
	return &placementLoad{cpuUsagePercent: 30, availableMemoryBytes: 1 * gibibyte}
}

// The three machines placement weighs here: this server's (small, no GPU,
// no cargo), a Windows PC with a GPU and cargo, and a media server with a
// GPU and no cargo.
func placementOptionsForTest() []placementOption {
	return []placementOption{
		{instance: msg.Instance{ID: "inst_server", MachineID: "m_server"}, machineName: "server", local: true, connected: true,
			toolchains: []runnerprotocol.Toolchain{{Name: "go", Path: "/usr/bin/go"}}, availableMemoryBytes: 3 * gibibyte, sessions: 9},
		{instance: msg.Instance{ID: "inst_pc", MachineID: "m_pc"}, machineName: "pc", connected: true,
			toolchains: withCargo(), reading: nvidiaReading(), availableMemoryBytes: 20 * gibibyte, sessions: 1},
		{instance: msg.Instance{ID: "inst_media", MachineID: "m_media"}, machineName: "media", connected: true,
			toolchains: []runnerprotocol.Toolchain{}, reading: nvidiaReading(), availableMemoryBytes: 28 * gibibyte},
	}
}

func chosenInstance(t *testing.T, decision placementDecision, options []placementOption) string {
	t.Helper()
	if decision.chosen < 0 {
		t.Fatalf("no machine chosen; candidates %+v", decision.candidates)
	}
	if len(decision.candidates) != len(options) {
		t.Fatalf("%d candidates for %d options", len(decision.candidates), len(options))
	}
	return options[decision.chosen].instance.ID
}

func TestPlacementWithoutNeedsStaysOnThisServerUnlessItsManagerIsElsewhere(t *testing.T) {
	options := placementOptionsForTest()
	if got := chosenInstance(t, decidePlacement(nil, "", options), options); got != "inst_server" {
		t.Errorf("no needs, no manager: placed on %s, want this server's machine", got)
	}
	if got := chosenInstance(t, decidePlacement(nil, "m_pc", options), options); got != "inst_pc" {
		t.Errorf("no needs, manager on the PC: placed on %s, want the PC", got)
	}
	options[1].connected = false
	if got := chosenInstance(t, decidePlacement(nil, "m_pc", options), options); got != "inst_server" {
		t.Errorf("manager's machine disconnected: placed on %s, want this server's machine", got)
	}
}

func TestPlacementWithNeedsPrefersTheOtherMachineWithMostFreeMemory(t *testing.T) {
	options := placementOptionsForTest()
	if got := chosenInstance(t, decidePlacement([]msg.PlacementNeed{msg.PlacementNeedGPU}, "", options), options); got != "inst_media" {
		t.Errorf("gpu: placed on %s, want the media server, which has the most free memory", got)
	}
	decision := decidePlacement([]msg.PlacementNeed{msg.PlacementNeedRust, msg.PlacementNeedGPU}, "", options)
	if got := chosenInstance(t, decision, options); got != "inst_pc" {
		t.Errorf("rust and gpu: placed on %s, want the PC, the only machine with both", got)
	}
	if decision.candidates[2].Eligible || !strings.Contains(decision.candidates[2].Reason, "no cargo") {
		t.Errorf("the media server's candidate should say it lacks cargo: %+v", decision.candidates[2])
	}
	if got := chosenInstance(t, decidePlacement([]msg.PlacementNeed{msg.PlacementNeedLargeMemory}, "", options), options); got != "inst_media" {
		t.Errorf("large_memory: placed on %s, want the media server", got)
	}
}

func TestPlacementWithNeedsFallsBackToThisServerOnlyWhenItMeetsThem(t *testing.T) {
	options := placementOptionsForTest()
	options[1].connected, options[2].connected = false, false
	options[0].toolchains = withCargo()
	if got := chosenInstance(t, decidePlacement([]msg.PlacementNeed{msg.PlacementNeedRust}, "", options), options); got != "inst_server" {
		t.Errorf("rust with both runners gone: placed on %s, want this server, which has cargo", got)
	}
	decision := decidePlacement([]msg.PlacementNeed{msg.PlacementNeedGPU}, "", options)
	if decision.chosen >= 0 {
		t.Fatalf("gpu with both runners gone: placed on %s, want no machine", options[decision.chosen].instance.ID)
	}
	answer := noPlacementAnswer(msg.HarnessClaudeCode, []msg.PlacementNeed{msg.PlacementNeedGPU}, decision.candidates)
	if answer.Status != http.StatusConflict || !strings.Contains(string(answer.Body), "no_machine_meets_needs") || !strings.Contains(string(answer.Body), "pc: its runner is not connected") {
		t.Errorf("answer %d %s", answer.Status, answer.Body)
	}
}

func TestPlacementSkipsWhatTheGrantsRefuseAndWhatItCannotJudge(t *testing.T) {
	options := placementOptionsForTest()
	options[2].refusedByGrants = "the principal's grants do not allow it"
	options[1].reading = nil
	decision := decidePlacement([]msg.PlacementNeed{msg.PlacementNeedGPU}, "", options)
	if decision.chosen >= 0 {
		t.Fatalf("placed on %s; the media server is refused and the PC sent no fresh reading", options[decision.chosen].instance.ID)
	}
	if !strings.Contains(decision.candidates[1].Reason, "no machine reading") {
		t.Errorf("the PC's candidate should say it sent no reading: %+v", decision.candidates[1])
	}

	options = placementOptionsForTest()
	options[1].toolchains = nil
	options[1].reading = &msg.MachineStats{GPUs: []msg.MachineGPU{{Name: "Apple M2"}}}
	if why := options[1].whyNot([]msg.PlacementNeed{msg.PlacementNeedRust}); !strings.Contains(why, "reported no toolchains") {
		t.Errorf("rust on a runner that reported nothing: %q", why)
	}
	if why := options[1].whyNot([]msg.PlacementNeed{msg.PlacementNeedGPU}); !strings.Contains(why, "no NVIDIA GPU") {
		t.Errorf("gpu on a machine with only an Apple GPU: %q", why)
	}
	options[0].availableMemoryBytes = -1
	if why := options[0].whyNot([]msg.PlacementNeed{msg.PlacementNeedLargeMemory}); !strings.Contains(why, "not known") {
		t.Errorf("large_memory with free memory unknown: %q", why)
	}
}

func TestReadingAvailableMemoryInWSLIsTheLowerOfTheVMAndWindows(t *testing.T) {
	reading := msg.MachineStats{MemoryAvailableBytes: uint64(30 * gibibyte), WSL: &msg.MachineStats{MemoryAvailableBytes: uint64(12 * gibibyte)}}
	if got := readingAvailableMemoryBytes(reading); got != 12*gibibyte {
		t.Errorf("got %d GiB, want 12", got/gibibyte)
	}
	reading.WSL.MemoryAvailableBytes = uint64(40 * gibibyte)
	if got := readingAvailableMemoryBytes(reading); got != 30*gibibyte {
		t.Errorf("got %d GiB, want Windows' 30", got/gibibyte)
	}
}

func TestCheckPlacementNeedsRefusesWhatCreateCannotHonor(t *testing.T) {
	cases := map[string]CreateSessionRequest{
		"placement_needs_with_instance": {InstanceID: "inst_pc", PlacementNeeds: []msg.PlacementNeed{msg.PlacementNeedRust}},
		"unknown_placement_need":        {PlacementNeeds: []msg.PlacementNeed{"quantum"}},
		"repeated_placement_need":       {PlacementNeeds: []msg.PlacementNeed{msg.PlacementNeedGPU, msg.PlacementNeedGPU}},
	}
	for code, req := range cases {
		answer, ok := checkPlacementNeeds(req)
		if ok || answer.Status != http.StatusBadRequest || !strings.Contains(string(answer.Body), code) {
			t.Errorf("%s: ok=%v %d %s", code, ok, answer.Status, answer.Body)
		}
	}
	if _, ok := checkPlacementNeeds(CreateSessionRequest{PlacementNeeds: []msg.PlacementNeed{msg.PlacementNeedRust, msg.PlacementNeedLargeMemory}}); !ok {
		t.Error("two known needs and no instance were refused")
	}
}

func TestPlacementSkipsARunnerWhoseHarnessIsNotSignedIn(t *testing.T) {
	options := placementOptionsForTest()
	options[2].harnessLogin = &runnerprotocol.HarnessLogin{Harness: msg.HarnessClaudeCode, State: runnerprotocol.HarnessLoggedOut, Detail: "claude auth status says it is not signed in"}
	decision := decidePlacement([]msg.PlacementNeed{msg.PlacementNeedGPU}, "", options)
	if got := chosenInstance(t, decision, options); got != "inst_pc" {
		t.Errorf("gpu with the media server signed out: placed on %s, want the PC", got)
	}
	if !strings.Contains(decision.candidates[2].Reason, "claude_code is not signed in") {
		t.Errorf("the media server's candidate should say it is signed out: %+v", decision.candidates[2])
	}
	options[2].harnessLogin.State = runnerprotocol.HarnessLoginUnknown
	if got := chosenInstance(t, decidePlacement([]msg.PlacementNeed{msg.PlacementNeedGPU}, "", options), options); got != "inst_media" {
		t.Errorf("a login nobody could check is not a refusal: placed on %s, want the media server", got)
	}
}

func TestPlacementSkipsThisServerWhenItsHarnessIsNotSignedIn(t *testing.T) {
	options := placementOptionsForTest()
	options[0].harnessLogin = &runnerprotocol.HarnessLogin{Harness: msg.HarnessDevin, State: runnerprotocol.HarnessLoggedOut, Detail: "Not logged in."}
	decision := decidePlacement(nil, "", options)
	if decision.chosen >= 0 {
		t.Errorf("no needs with this server signed out: placed on %s, want no machine", options[decision.chosen].instance.ID)
	}
	if !strings.Contains(decision.candidates[0].Reason, "devin is not signed in: Not logged in.") {
		t.Errorf("this server's candidate should say it is signed out: %+v", decision.candidates[0])
	}
}

func TestAMachineIsBusyByItsAverageNotByOneReading(t *testing.T) {
	reading := func(cpu float64, gibibytes int64) msg.MachineStats {
		return msg.MachineStats{CPUUsagePercent: &cpu, MemoryAvailableBytes: uint64(gibibytes * gibibyte)}
	}
	for name, c := range map[string]struct {
		readings []msg.MachineStats
		want     string
	}{
		"one full minute in five":   {[]msg.MachineStats{reading(100, 12), reading(10, 12), reading(10, 12), reading(10, 12), reading(10, 12)}, ""},
		"full all along":            {[]msg.MachineStats{reading(100, 12), reading(95, 12), reading(96, 12)}, "it averaged 97% CPU over the last 5 minutes"},
		"idle but short of memory":  {[]msg.MachineStats{reading(5, 1), reading(5, 1)}, "it averaged 1.0 GiB of free memory over the last 5 minutes"},
		"no reading":                {nil, ""},
		"memory only, and plenty":   {[]msg.MachineStats{{MemoryAvailableBytes: uint64(12 * gibibyte)}}, ""},
		"Windows short, WSL plenty": {[]msg.MachineStats{{MemoryAvailableBytes: uint64(1 * gibibyte), WSL: &msg.MachineStats{MemoryAvailableBytes: uint64(16 * gibibyte)}}}, "it averaged 1.0 GiB of free memory over the last 5 minutes"},
	} {
		option := placementOption{load: loadOfReadings(c.readings)}
		if got := option.whyBusy(); got != c.want {
			t.Errorf("%s: busy because %q, want %q", name, got, c.want)
		}
	}
}

func TestPlacementWithNeedsTakesABusyMachineWhenNoOtherMeetsThem(t *testing.T) {
	options := placementOptionsForTest()
	options[1].load, options[2].load = calmLoad(), busyCPULoad()
	if got := chosenInstance(t, decidePlacement([]msg.PlacementNeed{msg.PlacementNeedGPU}, "", options), options); got != "inst_pc" {
		t.Errorf("gpu with the media server busy: placed on %s, want the PC", got)
	}
	options[1].load, options[2].load = busyCPULoad(), calmLoad()
	if got := chosenInstance(t, decidePlacement([]msg.PlacementNeed{msg.PlacementNeedRust}, "", options), options); got != "inst_pc" {
		t.Errorf("rust with the PC busy: placed on %s, want the PC, the only machine with cargo", got)
	}
}
