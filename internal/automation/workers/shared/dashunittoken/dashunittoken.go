// Package dashunittoken reads dash's token out of its running unit, for the
// programs and tasks that call dash, rather than keeping a copy. A rotated
// token is picked up on the next read, and there is no second place for it
// to go stale.
package dashunittoken

import (
	"context"
	"fmt"
	"os/exec"
	"strings"

	"github.com/kayushkin/llm-bridge-server/internal/childprocessenv"
)

// Read asks the user's service manager for dash-server.service's environment
// and answers its DASH_TOKEN. runtimeDirectory and sessionBusAddress are
// handed to `systemctl --user` so it finds this user's manager from a process
// that systemd did not start in the user's session.
func Read(ctx context.Context, runtimeDirectory, sessionBusAddress string) (string, error) {
	command := exec.CommandContext(ctx, "systemctl", "--user", "show", "dash-server.service", "-p", "Environment")
	// The child takes this process's environment without the server's secrets,
	// with the two variables it needs set to the values in force.
	command.Env = append(childprocessenv.EnvironmentWithoutServerSecrets(),
		"XDG_RUNTIME_DIR="+runtimeDirectory,
		"DBUS_SESSION_BUS_ADDRESS="+sessionBusAddress,
	)
	output, err := command.Output()
	if err != nil {
		return "", fmt.Errorf("read dash-server.service environment: %w", err)
	}
	return fromSystemdEnvironmentProperty(string(output))
}

// fromSystemdEnvironmentProperty pulls DASH_TOKEN out of what
// `systemctl show -p Environment` prints. That is one line per property, and the
// whole space-separated variable list is the VALUE of a single `Environment=`
// property:
//
//	Environment=DASH_PORT=8101 DASH_TOKEN=abc HOME=/home/…
//
// So the first field is `Environment=DASH_PORT=8101`, not `DASH_PORT=8101`.
// Splitting on whitespace and asking each field for a `DASH_TOKEN=` prefix
// cannot see the token when it is the FIRST variable in the unit — that one
// field is `Environment=DASH_TOKEN=abc`. Strip the property name first, then
// split.
func fromSystemdEnvironmentProperty(output string) (string, error) {
	for _, line := range strings.Split(output, "\n") {
		value, isEnvironment := strings.CutPrefix(strings.TrimSpace(line), "Environment=")
		if !isEnvironment {
			continue
		}
		for _, field := range strings.Fields(value) {
			if token, found := strings.CutPrefix(field, "DASH_TOKEN="); found {
				return token, nil
			}
		}
	}
	// Loud: without this, every dash call would 401 and the caller would look
	// like it simply had nothing to do.
	return "", fmt.Errorf("dash-server.service declares no DASH_TOKEN — refusing to guess")
}
