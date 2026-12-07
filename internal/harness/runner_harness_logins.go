package harness

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"slices"

	"github.com/kayushkin/llm-bridge-server/internal/machines/runnerprotocol"
)

// Harness logins over the runner connection: the runner reports whether each
// harness CLI on its machine is signed in (runnerprotocol/harness_logins.go),
// and the server can walk a Claude Code login there step by step
// (runnerprotocol.RunnerClaudeOAuthRecovery).

// HarnessLogins is the runner's latest report, or nil when it has sent none:
// a runner built before 2026-12-07, or one that has not finished its first
// check since connecting.
func (c *RunnerConnection) HarnessLogins() []runnerprotocol.HarnessLogin {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.harnessLogins)
}

func (c *RunnerConnection) handleHarnessLogins(m *runnerprotocol.RunnerMessage) {
	if m.HarnessLogins == nil {
		log.Printf("[runner-server] harness_logins from %s with no payload", c.MachineName)
		return
	}
	logins := m.HarnessLogins.Logins
	c.mu.Lock()
	previous := c.harnessLogins
	c.harnessLogins = slices.Clone(logins)
	c.mu.Unlock()
	for _, login := range logins {
		if before, ok := harnessLoginOf(previous, login); !ok || before.State != login.State {
			log.Printf("[runner-server] %s: %s is %s: %s", c.MachineName, login.Harness, login.State, login.Detail)
		}
	}
}

func harnessLoginOf(logins []runnerprotocol.HarnessLogin, like runnerprotocol.HarnessLogin) (runnerprotocol.HarnessLogin, bool) {
	for _, login := range logins {
		if login.Harness == like.Harness {
			return login, true
		}
	}
	return runnerprotocol.HarnessLogin{}, false
}

// NewClaudeLoginRecoveryID mints the id that ties a login's steps together.
// The bridge mints it, never a runner.
func NewClaudeLoginRecoveryID() (string, error) {
	idBytes := make([]byte, 12)
	if _, err := rand.Read(idBytes); err != nil {
		return "", err
	}
	return "claude_login_" + hex.EncodeToString(idBytes), nil
}

// ClaudeLoginStep sends one step of a Claude Code login to the runner and
// waits for the runner's next frame about the same login: "ready" with the
// authorization address after "start", "succeeded" after "code", or
// "failed" after either.
func (c *RunnerConnection) ClaudeLoginStep(ctx context.Context, step runnerprotocol.RunnerClaudeOAuthRecovery) (*runnerprotocol.RunnerClaudeOAuthRecovery, error) {
	answers := make(chan *runnerprotocol.RunnerClaudeOAuthRecovery, 1)
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, fmt.Errorf("the runner on %s disconnected", c.MachineName)
	}
	if c.claudeLoginWaiters == nil {
		c.claudeLoginWaiters = map[string]chan *runnerprotocol.RunnerClaudeOAuthRecovery{}
	}
	if _, waiting := c.claudeLoginWaiters[step.RecoveryID]; waiting {
		c.mu.Unlock()
		return nil, fmt.Errorf("a step of login %s is already waiting for the runner on %s", step.RecoveryID, c.MachineName)
	}
	c.claudeLoginWaiters[step.RecoveryID] = answers
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.claudeLoginWaiters, step.RecoveryID)
		c.mu.Unlock()
	}()

	if err := c.Send(&runnerprotocol.RunnerMessage{Type: runnerprotocol.RunnerMsgClaudeOAuthRecovery, ClaudeOAuthRecovery: &step}); err != nil {
		return nil, fmt.Errorf("send to the runner on %s: %w", c.MachineName, err)
	}
	select {
	case answer := <-answers:
		return answer, nil
	case <-c.closedSignal:
		return nil, fmt.Errorf("the runner on %s disconnected before it answered", c.MachineName)
	case <-ctx.Done():
		return nil, fmt.Errorf("the runner on %s did not answer: %w", c.MachineName, ctx.Err())
	}
}

func (c *RunnerConnection) handleClaudeLoginStep(m *runnerprotocol.RunnerMessage) {
	step := m.ClaudeOAuthRecovery
	if step == nil {
		log.Printf("[runner-server] claude_oauth_recovery from %s with no payload", c.MachineName)
		return
	}
	c.mu.Lock()
	waiter := c.claudeLoginWaiters[step.RecoveryID]
	c.mu.Unlock()
	if waiter == nil {
		log.Printf("[runner-server] %s sent step %q of Claude login %s, which nobody is waiting for: %s", c.MachineName, step.Action, step.RecoveryID, step.Message)
		return
	}
	select {
	case waiter <- step:
	default:
	}
}
