package sessioncgroups

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/childprocessenv"
)

// startCheckMaximumBytes is the limit of the cgroup the start check runs in.
const startCheckMaximumBytes = 64 << 20

// startOneProcessInASessionCgroup starts `true` the way a session's harness
// is started, in a session cgroup of its own, waits for it, and removes the
// cgroup. Every local spawn depends on that working, and nothing else tries it
// before the first session does: a hierarchy that cannot do it would refuse
// every session, where one reported unavailable runs them all without limits
// of their own and says so.
func (h *Hierarchy) startOneProcessInASessionCgroup() error {
	truePath, err := exec.LookPath("true")
	if err != nil {
		return fmt.Errorf("find a program to start for the check: %w", err)
	}
	cgroup, err := h.ForSession("start-check-"+strconv.Itoa(os.Getpid()), Limits{MaximumBytes: startCheckMaximumBytes})
	if err != nil {
		return err
	}
	command := exec.Command(truePath)
	command.Env = childprocessenv.EnvironmentWithoutServerSecrets()
	StartIn(command, cgroup)
	runErr := command.Run()
	cgroup.CloseDirectory()
	removeErr := removeWhenEmpty(cgroup.directory)
	if runErr != nil {
		return fmt.Errorf("start %s in cgroup %s: %w", truePath, cgroup.directory, runErr)
	}
	return removeErr
}

// removeWhenEmpty removes a cgroup whose processes have all been waited for,
// giving the kernel a moment to mark it empty.
func removeWhenEmpty(directory string) error {
	for range 50 {
		removed, err := removeIfEmpty(directory)
		if err != nil || removed {
			return err
		}
		time.Sleep(10 * time.Millisecond)
	}
	return fmt.Errorf("cgroup %s still holds a process after the check's process ended", directory)
}
