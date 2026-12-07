//go:build !linux

package sessioncgroups

import "os/exec"

// StartIn does nothing off Linux, where Discover never finds a hierarchy and
// so no cgroup is ever handed to it.
func StartIn(cmd *exec.Cmd, cgroup *SessionCgroup) {}
