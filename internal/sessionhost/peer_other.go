//go:build !linux

package sessionhost

import (
	"errors"
	"net"
)

func CheckPeer(net.Conn, string) error {
	return errors.New("local session hosting requires Linux service cgroups")
}
