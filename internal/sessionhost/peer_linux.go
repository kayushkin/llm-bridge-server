// Package sessionhost authenticates the two ends of the local runner socket.
package sessionhost

import (
	"fmt"
	"net"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// CheckPeer requires the service process itself. A harness runs under the
// same uid but in a different cgroup, so uid alone cannot identify a peer.
func CheckPeer(connection net.Conn, unit string) error {
	socket, ok := connection.(*net.UnixConn)
	if !ok {
		return fmt.Errorf("expected a Unix socket for %s", unit)
	}
	raw, err := socket.SyscallConn()
	if err != nil {
		return err
	}
	var peer *unix.Ucred
	var credentialError error
	if err := raw.Control(func(fd uintptr) {
		peer, credentialError = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return err
	}
	if credentialError != nil {
		return credentialError
	}
	if int(peer.Uid) != os.Geteuid() {
		return fmt.Errorf("wrong uid for %s", unit)
	}
	group, err := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", peer.Pid))
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(group)) != "0::/system.slice/"+unit+"/server" {
		return fmt.Errorf("pid %d is outside %s's server cgroup", peer.Pid, unit)
	}
	return nil
}
