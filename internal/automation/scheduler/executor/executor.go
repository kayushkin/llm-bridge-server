package executor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os/exec"
	"syscall"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/runstatus"
	"github.com/kayushkin/llm-bridge-server/internal/childprocessenv"
)

// DefaultTimeout applies to any job that has not set its own timeout.
const DefaultTimeout = 5 * time.Minute

// waitDelay bounds how long Run waits for the output pipes to drain after the
// child has been killed. A grandchild that outlives its parent inherits the
// write end of those pipes, and cmd.Wait blocks until every writer closes them
// — which is why the old 5-minute context timeout never actually bounded a run.
const waitDelay = 10 * time.Second

type Result struct {
	Status string
	Output string
}

// Run runs a shell job's command with `sh -c`, without the server's secrets in
// its environment, for at most timeout.
func Run(command string, timeout time.Duration) Result {
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	output, err := RunProgramInItsOwnProcessGroup(ctx, "sh", []string{"-c", command}, nil)
	if err != nil {
		// ctx.Err() is the reliable signal here: on timeout the child is killed,
		// so cmd.Run reports a signal error rather than anything timeout-shaped.
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return Result{Status: runstatus.Timeout, Output: output + "\ntimed out after " + timeout.String()}
		}
		return Result{Status: runstatus.Error, Output: output + err.Error()}
	}
	return Result{Status: runstatus.Success, Output: output}
}

// RunProgramInItsOwnProcessGroup runs program with arguments in the server's
// environment without its secrets, plus the NAME=value pairs in
// environmentAdditions, which replace a variable of the same name; a secret
// among them is dropped too. It answers what the program wrote to stdout and
// stderr together.
// The program leads a process group of its own, and the whole group is killed
// when ctx ends and again when the program exits, so no grandchild outlives
// the run holding its pipes. A program that does not start, exits non-zero or
// is killed is an error; the output it wrote is answered with it.
func RunProgramInItsOwnProcessGroup(ctx context.Context, program string, arguments []string, environmentAdditions []string) (string, error) {
	cmd := exec.CommandContext(ctx, program, arguments...)
	// exec keeps the last value of a name that appears twice, so an addition
	// replaces the server's own.
	cmd.Env = childprocessenv.RemoveServerSecrets(append(childprocessenv.EnvironmentWithoutServerSecrets(), environmentAdditions...))
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf

	// Put the child in its own process group so we can signal the whole tree.
	// Killing only the direct child leaves grandchildren alive, holding the
	// pipes open and stranding the run as "running" forever.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return killGroup(cmd.Process.Pid) }
	cmd.WaitDelay = waitDelay

	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("start %s: %w", program, err)
	}
	// The child is the group leader, so its pid is the pgid. Sweep the group
	// once the run is over, however it ended: a grandchild that outlives a
	// normally-exited parent is never signalled by Cancel (there is no live
	// leader left to cancel), and would otherwise be orphaned to PID 1 — the
	// leak that had claude processes accumulating on this host.
	pgid := cmd.Process.Pid
	defer func() {
		if err := killGroup(pgid); err != nil {
			log.Printf("[executor] ERROR sweeping process group %d of %s: %v", pgid, program, err)
		}
	}()

	err := cmd.Wait()
	return buf.String(), err
}

// killGroup SIGKILLs an entire process group. ESRCH just means the group is
// already gone, which is the normal case for a job that exited cleanly.
func killGroup(pgid int) error {
	if pgid <= 0 {
		return nil
	}
	err := syscall.Kill(-pgid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}
