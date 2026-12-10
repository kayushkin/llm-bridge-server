package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/childprocessenv"

	"github.com/kayushkin/llm-bridge-server/internal/machines/runnerprotocol"
)

// claudeAuthorizationURL finds the sign-in address `claude auth login
// --claudeai` prints. Older Claude Code printed it on claude.com under
// /cai/oauth/authorize; 2.1.337 prints it on claude.ai under /oauth/authorize.
var claudeAuthorizationURL = regexp.MustCompile(`https://claude\.(?:com/cai|ai)/oauth/authorize\?[^[:space:]]+`)

// claudeLoginDeadline ends a login nobody finished, so an abandoned one does
// not hold a waiting process until the runner restarts.
const claudeLoginDeadline = 15 * time.Minute

// ClaudeOAuthRecovery owns login subprocesses that must survive a failed
// Claude Code session. The bridge is the only caller: runners accept no
// command text, only the fixed subscription-login flow and its one-time code.
type ClaudeOAuthRecovery struct {
	mu        sync.Mutex
	processes map[string]io.WriteCloser
	outgoing  chan<- *runnerprotocol.RunnerMessage
	// afterRecoveryEnds runs when a recovery succeeds or fails, so the
	// bridge hears the login as it now is.
	afterRecoveryEnds func()
}

func NewClaudeOAuthRecovery(outgoing chan<- *runnerprotocol.RunnerMessage) *ClaudeOAuthRecovery {
	return &ClaudeOAuthRecovery{processes: make(map[string]io.WriteCloser), outgoing: outgoing}
}

func (r *ClaudeOAuthRecovery) Start(recoveryID string) {
	if recoveryID == "" {
		r.Failed(recoveryID, fmt.Errorf("recovery id is required"))
		return
	}
	r.mu.Lock()
	if _, exists := r.processes[recoveryID]; exists {
		r.mu.Unlock()
		r.Failed(recoveryID, fmt.Errorf("recovery is already running"))
		return
	}
	r.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), claudeLoginDeadline)
	// A login shell, as the login check uses, so both find the same claude.
	command := exec.CommandContext(ctx, "bash", "-l", "-c", "exec claude auth login --claudeai")
	command.Env = childprocessenv.EnvironmentWithoutServerSecrets()
	stdin, err := command.StdinPipe()
	if err != nil {
		cancel()
		r.Failed(recoveryID, err)
		return
	}
	stdout, err := command.StdoutPipe()
	if err != nil {
		cancel()
		r.Failed(recoveryID, err)
		return
	}
	if err := command.Start(); err != nil {
		cancel()
		r.Failed(recoveryID, err)
		return
	}
	r.mu.Lock()
	r.processes[recoveryID] = stdin
	r.mu.Unlock()

	go func() {
		defer cancel()
		defer func() { r.mu.Lock(); delete(r.processes, recoveryID); r.mu.Unlock() }()
		scanner := bufio.NewScanner(stdout)
		ready := false
		for scanner.Scan() {
			line := scanner.Text()
			if !ready {
				if url := claudeAuthorizationURL.FindString(line); url != "" {
					ready = true
					r.send(recoveryID, "ready", url, "")
				}
			}
		}
		if err := scanner.Err(); err != nil {
			r.Failed(recoveryID, err)
			return
		}
		if err := command.Wait(); err != nil {
			if ctx.Err() != nil {
				err = fmt.Errorf("claude login not finished within %s: %w", claudeLoginDeadline, err)
			}
			r.Failed(recoveryID, err)
			return
		}
		if !ready {
			r.Failed(recoveryID, fmt.Errorf("Claude login ended without an authorization URL"))
			return
		}
		r.send(recoveryID, "succeeded", "", "Claude login succeeded")
	}()
}

func (r *ClaudeOAuthRecovery) SubmitCode(recoveryID, code string) error {
	if strings.TrimSpace(code) == "" {
		return fmt.Errorf("authorization code is required")
	}
	r.mu.Lock()
	stdin := r.processes[recoveryID]
	r.mu.Unlock()
	if stdin == nil {
		return fmt.Errorf("no running recovery %s", recoveryID)
	}
	_, err := io.WriteString(stdin, code+"\n")
	return err
}

func (r *ClaudeOAuthRecovery) Failed(recoveryID string, err error) {
	r.send(recoveryID, "failed", "", err.Error())
}

func (r *ClaudeOAuthRecovery) send(recoveryID, action, url, message string) {
	r.outgoing <- &runnerprotocol.RunnerMessage{Type: runnerprotocol.RunnerMsgClaudeOAuthRecovery, ClaudeOAuthRecovery: &runnerprotocol.RunnerClaudeOAuthRecovery{RecoveryID: recoveryID, Action: action, AuthorizationURL: url, Message: message}}
	if (action == "succeeded" || action == "failed") && r.afterRecoveryEnds != nil {
		r.afterRecoveryEnds()
	}
}
