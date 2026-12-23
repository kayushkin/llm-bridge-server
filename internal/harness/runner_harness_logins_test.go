package harness

import (
	"context"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/machines/runnerprotocol"
	"github.com/kayushkin/llm-bridge/msg"
)

func testRunnerConnection() *RunnerConnection {
	registry := NewRunnerRegistry()
	conn := &RunnerConnection{
		MachineName: "remote", MachineID: "m_remote", registry: registry,
		outgoing: make(chan *runnerprotocol.RunnerMessage, 4), sessions: map[string]*RunnerProcess{},
		closedSignal: make(chan struct{}),
	}
	registry.registerUnlessOvertaken(conn)
	return conn
}

func TestHarnessLoginsAreNilUntilTheRunnerReportsAndThenItsLatest(t *testing.T) {
	conn := testRunnerConnection()
	if conn.HarnessLogins() != nil {
		t.Fatal("a runner that reported nothing must read as not reported")
	}
	report := func(state runnerprotocol.HarnessLoginState) {
		conn.handleHarnessLogins(&runnerprotocol.RunnerMessage{Type: runnerprotocol.RunnerMsgHarnessLogins, HarnessLogins: &runnerprotocol.RunnerHarnessLogins{
			Logins: []runnerprotocol.HarnessLogin{{Harness: msg.HarnessClaudeCode, State: state, Detail: "test"}},
		}})
	}
	report(runnerprotocol.HarnessLoggedOut)
	report(runnerprotocol.HarnessLoggedIn)
	logins := conn.HarnessLogins()
	if len(logins) != 1 || logins[0].State != runnerprotocol.HarnessLoggedIn {
		t.Fatalf("logins %+v, want the latest report", logins)
	}
}

func TestClaudeLoginStepPairsTheRunnersAnswerWithItsLogin(t *testing.T) {
	conn := testRunnerConnection()
	go func() {
		sent := <-conn.outgoing
		// A step of some other login is not this one's.
		conn.handleClaudeLoginStep(&runnerprotocol.RunnerMessage{Type: runnerprotocol.RunnerMsgClaudeOAuthRecovery, ClaudeOAuthRecovery: &runnerprotocol.RunnerClaudeOAuthRecovery{RecoveryID: "someone-else", Action: "failed"}})
		conn.handleClaudeLoginStep(&runnerprotocol.RunnerMessage{Type: runnerprotocol.RunnerMsgClaudeOAuthRecovery, ClaudeOAuthRecovery: &runnerprotocol.RunnerClaudeOAuthRecovery{
			RecoveryID: sent.ClaudeOAuthRecovery.RecoveryID, Action: "ready", AuthorizationURL: "https://claude.com/cai/oauth/authorize?code=true",
		}})
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	recoveryID, err := NewClaudeLoginRecoveryID()
	if err != nil {
		t.Fatal(err)
	}
	answer, err := conn.ClaudeLoginStep(ctx, runnerprotocol.RunnerClaudeOAuthRecovery{RecoveryID: recoveryID, Action: "start"})
	if err != nil {
		t.Fatal(err)
	}
	if answer.Action != "ready" || answer.AuthorizationURL == "" {
		t.Fatalf("answer %+v", answer)
	}
	if len(conn.claudeLoginWaiters) != 0 {
		t.Fatalf("a waiter was left behind: %v", conn.claudeLoginWaiters)
	}
}
