package atstake

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/childprocessenv"
)

// repository runs git in the folder the judged command would run in.
type repository struct{ directory string }

// readingOptions come before every subcommand. The repo is the agent's, and
// this runs before the gate has answered, so its config may not make these
// commands start a program (a file system monitor, a signature check), and
// git may not take the index lock to save a refreshed index. A clean filter
// the repo configures still runs in git status, which needs it to compare.
var readingOptions = []string{"--no-optional-locks", "-c", "core.fsmonitor=false", "-c", "log.showSignature=false"}

func (repo repository) command(ctx context.Context, args []string) *exec.Cmd {
	command := exec.CommandContext(ctx, "git", append(append([]string{"-C", repo.directory}, readingOptions...), args...)...)
	command.Env = append(childprocessenv.EnvironmentWithoutServerSecrets(),
		// No protocol is allowed, so nothing here can reach a remote: the
		// gate has not said the session may.
		"LC_ALL=C", "GIT_ALLOW_PROTOCOL=none")
	command.WaitDelay = time.Second
	return command
}

// git returns what a git command prints. Its error names the subcommand and
// git's own first line, not the arguments, which are the agent's words.
func (repo repository) git(ctx context.Context, args ...string) (string, error) {
	return repo.gitReading(ctx, nil, args...)
}

func (repo repository) gitReading(ctx context.Context, input []byte, args ...string) (string, error) {
	command := repo.command(ctx, args)
	var stdout, stderr bytes.Buffer
	command.Stdin, command.Stdout, command.Stderr = bytes.NewReader(input), &stdout, &stderr
	if err := command.Run(); err != nil {
		return "", gitError(args[0], err, stderr.String())
	}
	return stdout.String(), nil
}

func gitError(subcommand string, err error, stderr string) error {
	firstLine, _, _ := strings.Cut(strings.TrimSpace(stderr), "\n")
	return fmt.Errorf("git %s: %w: %s", subcommand, err, firstLine)
}

// succeeds runs a git command that answers by its exit status: 0 for yes and
// 1 for no. Any other status is a failure.
func (repo repository) succeeds(ctx context.Context, input []byte, args ...string) (bool, error) {
	_, err := repo.gitReading(ctx, input, args...)
	if exit, exited := errors.AsType[*exec.ExitError](err); exited && exit.ExitCode() == 1 {
		return false, nil
	}
	return err == nil, err
}

// lines splits output on newlines, and records on NUL; neither returns a
// last empty one.
func lines(output string) []string   { return split(output, "\n") }
func records(output string) []string { return split(output, "\x00") }

func split(output, separator string) []string {
	output = strings.TrimSuffix(output, separator)
	if output == "" {
		return nil
	}
	return strings.Split(output, separator)
}

// afterPaths ends the options and names the pathspecs; none adds nothing.
func afterPaths(args []string, paths []string) []string {
	return append(append(args, "--"), paths...)
}
