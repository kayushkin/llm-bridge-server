package harness

import (
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/machines/runnerprotocol"
	"github.com/kayushkin/llm-bridge/msg"
)

func TestRepositoryCopiesAreFiledUnderTheConnectionsMachine(t *testing.T) {
	conn := testRunnerConnection()
	type filed struct {
		machineID string
		report    msg.RepositoryCopiesReport
	}
	var received []filed
	conn.registry.SetRepositoryCopiesReceiver(func(machineID string, report msg.RepositoryCopiesReport) {
		received = append(received, filed{machineID, report})
	})
	report := msg.RepositoryCopiesReport{RepositoriesFolder: "/tmp/repos", ReadAt: time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC),
		Copies: []msg.RepositoryCopy{{Path: "/tmp/repos/project", Branch: "main"}}}

	conn.handleRepositoryCopies(&runnerprotocol.RunnerMessage{Type: runnerprotocol.RunnerMsgRepositoryCopies, RepositoryCopies: &report})
	conn.handleRepositoryCopies(&runnerprotocol.RunnerMessage{Type: runnerprotocol.RunnerMsgRepositoryCopies})

	if len(received) != 1 || received[0].machineID != "m_remote" || received[0].report.Copies[0].Path != "/tmp/repos/project" {
		t.Fatalf("received %+v, want the one report with a payload, under the connection's machine", received)
	}
}
