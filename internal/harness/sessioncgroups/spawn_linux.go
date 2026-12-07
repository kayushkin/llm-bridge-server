//go:build linux

package sessioncgroups

import (
	"os/exec"
	"syscall"
)

// StartIn makes cmd's process start inside the cgroup (clone3 with
// CLONE_INTO_CGROUP), keeping whatever else SysProcAttr already asks for. A
// nil cgroup leaves cmd as it is.
func StartIn(cmd *exec.Cmd, cgroup *SessionCgroup) {
	if cgroup == nil || cgroup.file == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.UseCgroupFD = true
	cmd.SysProcAttr.CgroupFD = int(cgroup.file.Fd())
}
