package orchestrator

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/agents/usage"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/bridgeclient"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/inputhealth"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/orchestratorstore"
	"github.com/kayushkin/llm-bridge-server/postgresstorage"
	"github.com/kayushkin/llm-bridge-server/postgresstorage/postgrestest"
	"github.com/kayushkin/llm-bridge/msg"
)

func pointerTo[Value any](value Value) *Value { return &value }

const testGibibyte = 1 << 30

func machineLoad(id string, cpuUsagePercent float64, busy *msg.MachineBusy, sessions ...msg.MachineLoadSession) msg.MachineLoad {
	return msg.MachineLoad{MachineID: "m_" + id, MachineName: id, Connected: true, ReadingCount: 10, CPUUsagePercent: &cpuUsagePercent, CPULogicalCores: 20,
		AvailableMemoryBytes: pointerTo(int64(8 * testGibibyte)), MemoryTotalBytes: 32 * testGibibyte, Busy: busy, SessionsMeasured: true, Sessions: sessions}
}

func loadSession(id string, cores float64, gibibytesUsed uint64) msg.MachineLoadSession {
	return msg.MachineLoadSession{SessionID: id, DisplayName: "Chat " + id, Harness: msg.HarnessClaudeCode, State: msg.SessionToolRunning,
		CPUCoresUsed: &cores, MemoryBytes: pointerTo(gibibytesUsed * testGibibyte)}
}

var (
	shortOfCPU    = &msg.MachineBusy{Resource: msg.MachineResourceCPU, Because: "it averaged 90% CPU over the last 10 minutes"}
	shortOfMemory = &msg.MachineBusy{Resource: msg.MachineResourceMemory, Because: "it averaged 1.0 GiB of free memory over the last 10 minutes"}
)

func TestWhyNotWorthMoving(t *testing.T) {
	calm := machineLoad("calm", 5, nil)
	unmeasured := machineLoad("desk", 90, shortOfCPU, msg.MachineLoadSession{SessionID: "br_a"})
	unmeasured.SessionsMeasured = false
	disconnected := calm
	disconnected.Connected = false
	for _, test := range []struct {
		name   string
		busy   msg.MachineLoad
		others []msg.MachineLoad
		want   string
	}{
		{"its sessions load it", machineLoad("desk", 90, shortOfCPU, loadSession("br_a", 9, 2)), []msg.MachineLoad{calm}, ""},
		{"nobody measured what they use", unmeasured, []msg.MachineLoad{calm}, ""},
		{"something else loads it", machineLoad("desk", 90, shortOfCPU, loadSession("br_a", 0.5, 2)), []msg.MachineLoad{calm}, "its sessions use 0.5 of the 18.0 cores in use"},
		{"its sessions hold its memory", machineLoad("desk", 5, shortOfMemory, loadSession("br_a", 0.1, 12)), []msg.MachineLoad{calm}, ""},
		{"something else holds its memory", machineLoad("desk", 5, shortOfMemory, loadSession("br_a", 0.1, 2)), []msg.MachineLoad{calm}, "its sessions use 2.0 of the 24.0 GiB of memory in use"},
		{"no session", machineLoad("desk", 90, shortOfCPU), []msg.MachineLoad{calm}, "no session runs there"},
		{"nowhere to go", machineLoad("desk", 90, shortOfCPU, loadSession("br_a", 9, 2)), []msg.MachineLoad{disconnected, machineLoad("server", 95, shortOfCPU)}, "every other connected machine is busy too"},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := whyNotWorthMoving(test.busy, append(test.others, test.busy))
			if test.want == "" && got != "" || !strings.Contains(got, test.want) {
				t.Errorf("got %q, want %q", got, test.want)
			}
		})
	}
}

func TestTheMachinesPartNamesTheSessionsOfBusyMachinesWithinItsBudget(t *testing.T) {
	loads := []msg.MachineLoad{
		machineLoad("desk", 90, shortOfCPU, loadSession("br_a", 9, 2), loadSession("br_b", 1, 1)),
		machineLoad("server", 5, nil, loadSession("br_c", 0.1, 1)),
		{MachineID: "m_laptop", MachineName: "laptop"},
	}
	subscriptions := renderSubscriptions(map[string]*usage.ProviderLimits{
		"devin": nil,
		"anthropic": {Windows: map[string]*usage.LimitWindow{
			"seven_day": {UsedPercent: 13, ResetsAt: pointerTo(int64(1798776000))}, "five_hour": {UsedPercent: 62.4}}},
	}, nil)
	whole := renderMachines(loads, subscriptions, 2000, testListCall)
	for _, want := range []string{
		"- desk [m_desk]: CPU 90% of 20 cores, 8.0 of 32.0 GiB free, 2 session(s) using 10.0 cores and 3.0 GiB. BUSY: short of cpu\n    - [tool_running] 9.0 cores, 2.0 GiB: Chat br_a (claude_code) [session:br_a]\n",
		"- laptop [m_laptop]: not connected\n",
		"- anthropic: five_hour 62%, seven_day 13% until 01-01 04:00Z\n",
	} {
		if !strings.Contains(whole, want) {
			t.Errorf("the part lacks %q:\n%s", want, whole)
		}
	}
	if strings.Contains(whole, "br_c") || strings.Contains(whole, "devin") || strings.Contains(whole, "not shown") {
		t.Errorf("the part names a calm machine's session, or a subscription nobody has:\n%s", whole)
	}
	const smallBudget = 740
	small := renderMachines(loads, subscriptions, smallBudget, testListCall)
	if len(small) > smallBudget || !strings.Contains(small, "+1 session(s) on busy machines not shown. List them: "+testListCall) {
		t.Errorf("%d bytes for a budget of %d:\n%s", len(small), smallBudget, small)
	}
	if text := renderSubscriptions(nil, errors.New("status 503")); !strings.Contains(text, "WARNING") || !strings.Contains(text, "status 503") {
		t.Errorf("unread subscriptions: %q", text)
	}
}

func TestTheMachineWatchMessageNamesWhatLoadsItAndWhereThereIsRoom(t *testing.T) {
	desk := machineLoad("desk", 90, shortOfCPU, loadSession("br_a", 9, 2))
	message := machineWatchMessage([]msg.MachineLoad{desk}, []msg.MachineLoad{desk, machineLoad("server", 5, nil)}, testNow)
	for _, want := range []string{`kind="machine-watch"`, `title="desk: busy with sessions"`, "[session:br_a]", "Not busy:\n- server [m_server]", "*Where sessions run*"} {
		if !strings.Contains(message, want) {
			t.Errorf("the message lacks %q:\n%s", want, message)
		}
	}
}

// While autonomous mode is off the home session is not told, the spell says
// so, and the next look tries again on the same spell.
func TestTheMachineWatchRecordsWhyItStayedQuiet(t *testing.T) {
	module, err := orchestratorstore.Module()
	if err != nil {
		t.Fatal(err)
	}
	store := orchestratorstore.New(postgrestest.NewDatabase(t, module).Open(module, postgresstorage.ScanTimestampsInUTC))
	loads := []msg.MachineLoad{machineLoad("desk", 90, shortOfCPU, loadSession("br_a", 9, 2)), machineLoad("server", 5, nil)}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /machines/load", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("minutes") != "10" {
			t.Errorf("asked for %s", r.URL)
		}
		writeJSONWithStatus(w, http.StatusOK, loads)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	service := &Service{store: store, bridge: bridgeclient.New(server.URL, server.Client()), health: inputhealth.NewBoard(store, inputs, testNow)}
	for range 2 {
		spells, err := service.WatchMachines(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(spells) != 1 || spells[0].MachineName != "desk" || !spells[0].RaisedAt.IsZero() || spells[0].NotRaisedBecause != "autonomous mode is off" {
			t.Fatalf("spells: %+v", spells)
		}
	}
	recorded, err := store.MachineBusySpells(context.Background(), 10)
	if err != nil || len(recorded) != 1 || recorded[0].NotRaisedBecause != "autonomous mode is off" {
		t.Fatalf("recorded: %+v %v", recorded, err)
	}
	loads = []msg.MachineLoad{machineLoad("desk", 5, nil), machineLoad("server", 5, nil)}
	if spells, err := service.WatchMachines(context.Background()); err != nil || len(spells) != 0 || summarizeBusySpells(spells) != "No machine is busy." {
		t.Fatalf("calm: %+v %v", spells, err)
	}
}
