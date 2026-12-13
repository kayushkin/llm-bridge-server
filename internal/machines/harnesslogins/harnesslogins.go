// Package harnesslogins asks each harness CLI on this machine whether it is
// signed in to its provider. A runner reports the answers, and the server asks
// for its own machine, so placement skips a machine whose Claude Code login has
// expired instead of starting a session there that fails at its first turn, as
// one on sscitadel did on 2026-12-07.
//
// It runs each status command in `bash -l`, the shell an agent's commands run
// in, for the same reason package toolchains does.
package harnesslogins

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/childprocessenv"
	"github.com/kayushkin/llm-bridge-server/internal/machines/runnerprotocol"
	"github.com/kayushkin/llm-bridge/msg"
)

// checkTimeout bounds one status command, which starts node for Claude Code.
const checkTimeout = 30 * time.Second

// CheckInterval is how often a machine asks again. A login rarely changes,
// and asking Claude Code starts node.
const CheckInterval = 5 * time.Minute

// commandNotFound is the exit status bash gives a command it cannot find.
const commandNotFound = 127

// statusCommandOutput is what one status command printed and how it exited.
type statusCommandOutput struct {
	output     []byte
	exitStatus int
}

// checks is every harness this package asks, and how.
var checks = []struct {
	harness msg.Harness
	check   func(context.Context) runnerprotocol.HarnessLogin
}{
	{msg.HarnessClaudeCode, checkClaudeCode},
	{msg.HarnessCodex, checkCodex},
	{msg.HarnessDevin, checkDevin},
}

// Check asks every harness this package knows, one after another.
func Check(ctx context.Context) []runnerprotocol.HarnessLogin {
	logins := make([]runnerprotocol.HarnessLogin, 0, len(checks))
	for _, harnessCheck := range checks {
		logins = append(logins, harnessCheck.check(ctx))
	}
	return logins
}

// Checked says whether Check asks about harness. A harness it does not ask
// about has no login a machine could report.
func Checked(harness msg.Harness) bool {
	for _, harnessCheck := range checks {
		if harnessCheck.harness == harness {
			return true
		}
	}
	return false
}

func checkClaudeCode(ctx context.Context) runnerprotocol.HarnessLogin {
	ran, err := runStatusCommand(ctx, "claude auth status")
	if err != nil {
		return unknown(msg.HarnessClaudeCode, err)
	}
	return claudeCodeLogin(ran, time.Now())
}

func checkCodex(ctx context.Context) runnerprotocol.HarnessLogin {
	ran, err := runStatusCommand(ctx, "codex login status")
	if err != nil {
		return unknown(msg.HarnessCodex, err)
	}
	return codexLogin(ran, time.Now())
}

// checkDevin runs the status in-process, so asking does not leave a Devin
// daemon running on a machine that had none.
func checkDevin(ctx context.Context) runnerprotocol.HarnessLogin {
	ran, err := runStatusCommand(ctx, "devin auth status --process-model in-process")
	if err != nil {
		return unknown(msg.HarnessDevin, err)
	}
	return devinLogin(ran, time.Now())
}

// runStatusCommand runs the command in a login shell. A non-zero exit is an
// answer, not an error: both CLIs exit 1 when signed out.
func runStatusCommand(ctx context.Context, command string) (statusCommandOutput, error) {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	shell := exec.CommandContext(ctx, "bash", "-l", "-c", command)
	shell.Env = childprocessenv.EnvironmentWithoutServerSecrets()
	var output bytes.Buffer
	shell.Stdout = &output
	shell.Stderr = &output
	err := shell.Run()
	var exitError *exec.ExitError
	switch {
	case err == nil:
		return statusCommandOutput{output: output.Bytes()}, nil
	case ctx.Err() != nil:
		return statusCommandOutput{}, fmt.Errorf("%s did not finish within %s", command, checkTimeout)
	case errors.As(err, &exitError):
		return statusCommandOutput{output: output.Bytes(), exitStatus: exitError.ExitCode()}, nil
	default:
		return statusCommandOutput{}, fmt.Errorf("run %s in a login shell: %w", command, err)
	}
}

// claudeCodeStatus is the part of `claude auth status` this reads.
type claudeCodeStatus struct {
	LoggedIn       bool   `json:"loggedIn"`
	AuthMethod     string `json:"authMethod"`
	LoginExpiresAt string `json:"loginExpiresAt"`
}

func claudeCodeLogin(ran statusCommandOutput, now time.Time) runnerprotocol.HarnessLogin {
	if ran.exitStatus == commandNotFound {
		return loggedOut(msg.HarnessClaudeCode, "a login shell finds no claude command", now)
	}
	start := bytes.IndexByte(ran.output, '{')
	if start < 0 {
		return unknown(msg.HarnessClaudeCode, fmt.Errorf("claude auth status printed no JSON (exit %d): %s", ran.exitStatus, firstLine(ran.output)))
	}
	var status claudeCodeStatus
	if err := json.NewDecoder(bytes.NewReader(ran.output[start:])).Decode(&status); err != nil {
		return unknown(msg.HarnessClaudeCode, fmt.Errorf("read claude auth status: %w", err))
	}
	if !status.LoggedIn {
		return loggedOut(msg.HarnessClaudeCode, "claude auth status says it is not signed in", now)
	}
	if status.LoginExpiresAt == "" {
		return loggedIn(msg.HarnessClaudeCode, fmt.Sprintf("signed in with %s", status.AuthMethod), now)
	}
	expiresAt, err := time.Parse(time.RFC3339, status.LoginExpiresAt)
	if err != nil {
		return unknown(msg.HarnessClaudeCode, fmt.Errorf("read loginExpiresAt %q: %w", status.LoginExpiresAt, err))
	}
	if !expiresAt.After(now) {
		login := loggedOut(msg.HarnessClaudeCode, fmt.Sprintf("its %s login expired at %s", status.AuthMethod, status.LoginExpiresAt), now)
		login.ExpiresAt = &expiresAt
		return login
	}
	login := loggedIn(msg.HarnessClaudeCode, fmt.Sprintf("signed in with %s until %s", status.AuthMethod, status.LoginExpiresAt), now)
	login.ExpiresAt = &expiresAt
	return login
}

func codexLogin(ran statusCommandOutput, now time.Time) runnerprotocol.HarnessLogin {
	switch ran.exitStatus {
	case 0:
		return loggedIn(msg.HarnessCodex, firstLine(ran.output), now)
	case commandNotFound:
		return loggedOut(msg.HarnessCodex, "a login shell finds no codex command", now)
	default:
		return loggedOut(msg.HarnessCodex, fmt.Sprintf("codex login status exited %d: %s", ran.exitStatus, firstLine(ran.output)), now)
	}
}

// devinLogin reads the first line of `devin auth status`, which exits 0
// whether or not it is signed in (measured on devin 3000.17.16): "Logged in
// (via Devin)." or "Not logged in."
func devinLogin(ran statusCommandOutput, now time.Time) runnerprotocol.HarnessLogin {
	if ran.exitStatus == commandNotFound {
		return loggedOut(msg.HarnessDevin, "a login shell finds no devin command", now)
	}
	line := firstLine(ran.output)
	switch {
	case ran.exitStatus != 0:
		return unknown(msg.HarnessDevin, fmt.Errorf("devin auth status exited %d: %s", ran.exitStatus, line))
	case strings.HasPrefix(line, "Logged in"):
		return loggedIn(msg.HarnessDevin, line, now)
	case strings.HasPrefix(line, "Not logged in"):
		return loggedOut(msg.HarnessDevin, line, now)
	default:
		return unknown(msg.HarnessDevin, fmt.Errorf("devin auth status said neither logged in nor not: %s", line))
	}
}

func firstLine(output []byte) string {
	line, _, _ := strings.Cut(strings.TrimSpace(string(output)), "\n")
	return line
}

func loggedIn(harness msg.Harness, detail string, now time.Time) runnerprotocol.HarnessLogin {
	return runnerprotocol.HarnessLogin{Harness: harness, State: runnerprotocol.HarnessLoggedIn, Detail: detail, CheckedAt: now.UTC()}
}

func loggedOut(harness msg.Harness, detail string, now time.Time) runnerprotocol.HarnessLogin {
	return runnerprotocol.HarnessLogin{Harness: harness, State: runnerprotocol.HarnessLoggedOut, Detail: detail, CheckedAt: now.UTC()}
}

func unknown(harness msg.Harness, err error) runnerprotocol.HarnessLogin {
	return runnerprotocol.HarnessLogin{Harness: harness, State: runnerprotocol.HarnessLoginUnknown, Detail: err.Error(), CheckedAt: time.Now().UTC()}
}

// Of returns the login reported for harness, and false when none was.
func Of(logins []runnerprotocol.HarnessLogin, harness msg.Harness) (runnerprotocol.HarnessLogin, bool) {
	for _, login := range logins {
		if login.Harness == harness {
			return login, true
		}
	}
	return runnerprotocol.HarnessLogin{}, false
}
