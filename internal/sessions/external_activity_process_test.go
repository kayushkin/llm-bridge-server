package sessions

import (
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// Everything a subagent does comes over its parent's stream, so while the
// parent's process runs here the subagent's transcript is not read as well.
func TestProcessHereReports(t *testing.T) {
	running := func(sessionID string) bool { return sessionID == "br_running" }
	for _, test := range []struct {
		name string
		row  store.Session
		want bool
	}{
		{"a session with a process", store.Session{SessionID: "br_running"}, true},
		{"a session with none", store.Session{SessionID: "br_quiet"}, false},
		{"a subagent whose parent has a process", store.Session{SessionID: "br_subagent", ControlledBy: msg.ControlledByHarness, ManagerSessionID: "br_running"}, true},
		{"a subagent whose parent has none", store.Session{SessionID: "br_subagent", ControlledBy: msg.ControlledByHarness, ManagerSessionID: "br_quiet"}, false},
		{"a delegate, which runs in a process of its own", store.Session{SessionID: "br_delegate", ManagerSessionID: "br_running"}, false},
	} {
		if got := processHereReports(&test.row, running); got != test.want {
			t.Errorf("%s: %v, want %v", test.name, got, test.want)
		}
	}
}
