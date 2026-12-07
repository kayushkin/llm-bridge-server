// Package toolchains finds the build tools a login shell on this machine can
// run. A runner reports them in its Hello, and the server finds its own, so
// placement can send a session that builds Rust to a machine with cargo.
//
// It asks `bash -l` rather than this process's own PATH: a runner or the
// server runs as a service with a short PATH, while an agent's shell commands
// run with the PATH the user's login sets up, where rustup and mise put their
// tools.
package toolchains

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/childprocessenv"
	"github.com/kayushkin/llm-bridge-server/internal/machines/runnerprotocol"
)

// Cargo is the tool a session that builds Rust needs.
const Cargo = "cargo"

// Names are the tools looked for. Each must be a plain command name, since
// it is written into the shell command.
var Names = []string{Cargo, "rustc", "go", "node", "python3", "uv", "nvcc"}

// detectTimeout bounds the login shell, which runs the user's profile.
const detectTimeout = 15 * time.Second

// Detect runs one login shell and returns each of Names it finds, in Names'
// order.
func Detect(ctx context.Context) ([]runnerprotocol.Toolchain, error) {
	ctx, cancel := context.WithTimeout(ctx, detectTimeout)
	defer cancel()
	script := `for name in ` + strings.Join(Names, " ") + `; do path=$(command -v "$name") && printf '%s\t%s\n' "$name" "$path"; done; exit 0`
	var stderr bytes.Buffer
	command := exec.CommandContext(ctx, "bash", "-l", "-c", script)
	command.Env = childprocessenv.EnvironmentWithoutServerSecrets()
	command.Stderr = &stderr
	output, err := command.Output()
	if err != nil {
		return nil, fmt.Errorf("find toolchains with a login shell: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return parse(output), nil
}

func parse(output []byte) []runnerprotocol.Toolchain {
	known := map[string]bool{}
	for _, name := range Names {
		known[name] = true
	}
	// Never nil: an empty list says "looked and found none", which a runner
	// that did not look (nil) cannot be mistaken for.
	found := []runnerprotocol.Toolchain{}
	scanner := bufio.NewScanner(bytes.NewReader(output))
	for scanner.Scan() {
		name, path, ok := strings.Cut(scanner.Text(), "\t")
		// A profile may print to standard output; only our own lines count.
		if ok && known[name] && strings.HasPrefix(path, "/") {
			found = append(found, runnerprotocol.Toolchain{Name: name, Path: path})
		}
	}
	return found
}

// Has reports whether name is among found.
func Has(found []runnerprotocol.Toolchain, name string) bool {
	for _, toolchain := range found {
		if toolchain.Name == name {
			return true
		}
	}
	return false
}
