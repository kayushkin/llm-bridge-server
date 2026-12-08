package conversationarchives

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/childprocessenv"
	"github.com/kayushkin/llm-bridge-server/internal/harness"
	"github.com/kayushkin/llm-bridge/msg"
)

// How a harness lays its conversations out on disk is its wrapper's business
// alone: this package never names a path under the harness's own folder. It
// asks the wrapper, through these one-off modes, which conversations are old
// enough, for a conversation's files as one tar, to remove them, and to put a
// tar back or rebuild a conversation from this server's event log.
//
// archivableHarnesses are the harnesses whose wrappers have those modes.
var archivableHarnesses = []msg.Harness{msg.HarnessClaudeCode}

func harnessIsArchivable(h msg.Harness) bool {
	for _, archivable := range archivableHarnesses {
		if h == archivable {
			return true
		}
	}
	return false
}

// claudeCodeConfigDirectoryVariable points Claude Code, and its wrapper, at
// another folder than ~/.claude. Only an import sets it: the files it
// imports were unpacked into a folder of their own.
const claudeCodeConfigDirectoryVariable = "CLAUDE_CONFIG_DIR"

// wrapperStandardErrorKept is how much of a failed run's standard error an
// error quotes.
const wrapperStandardErrorKept = 4096

// wrapperCommand is one run of a harness wrapper's one-off mode.
type wrapperCommand struct {
	harness msg.Harness
	// harnessConfigDirectory is the harness's folder to work in instead of
	// its own; empty means its own.
	harnessConfigDirectory string
	arguments              []string
	standardInput          io.Reader
	standardOutput         io.Writer
}

func runWrapper(ctx context.Context, command wrapperCommand) error {
	binary, installed := harness.Available(command.harness)
	if !installed {
		return fmt.Errorf("the %s wrapper is not installed on this machine", command.harness)
	}
	process := exec.CommandContext(ctx, binary, command.arguments...)
	process.Env = childprocessenv.EnvironmentWithoutServerSecrets()
	if command.harnessConfigDirectory != "" {
		process.Env = append(process.Env, claudeCodeConfigDirectoryVariable+"="+command.harnessConfigDirectory)
	}
	process.Stdin = command.standardInput
	process.Stdout = command.standardOutput
	var standardError bytes.Buffer
	process.Stderr = &standardError
	if err := process.Run(); err != nil {
		said := strings.TrimSpace(standardError.String())
		if len(said) > wrapperStandardErrorKept {
			said = "…" + said[len(said)-wrapperStandardErrorKept:]
		}
		return fmt.Errorf("%s %s: %w: %s", filepath.Base(binary), strings.Join(command.arguments, " "), err, said)
	}
	return nil
}

func runWrapperForAnswer(ctx context.Context, command wrapperCommand, answer any) error {
	var output bytes.Buffer
	command.standardOutput = &output
	if err := runWrapper(ctx, command); err != nil {
		return err
	}
	if err := json.Unmarshal(output.Bytes(), answer); err != nil {
		return fmt.Errorf("read the answer of %s %s: %w", command.harness, strings.Join(command.arguments, " "), err)
	}
	return nil
}

type conversationStatusAnswer struct {
	HarnessSessionID string `json:"harness_session_id"`
	Saved            bool   `json:"saved"`
}

// conversationIsOnDisk asks the wrapper whether the harness would find the
// conversation if it resumed it now.
func conversationIsOnDisk(ctx context.Context, h msg.Harness, harnessSessionID string) (bool, error) {
	var answer conversationStatusAnswer
	if err := runWrapperForAnswer(ctx, wrapperCommand{harness: h, arguments: []string{"-conversation-status", harnessSessionID}}, &answer); err != nil {
		return false, err
	}
	if answer.HarnessSessionID != harnessSessionID {
		return false, fmt.Errorf("asked %s about conversation %s and it answered about %q", h, harnessSessionID, answer.HarnessSessionID)
	}
	return answer.Saved, nil
}

// archiveCandidate is a conversation none of whose files changed since the
// cutoff, as -archive-candidates reports it.
type archiveCandidate struct {
	HarnessSessionID   string    `json:"harness_session_id"`
	WorkingDir         string    `json:"working_dir"`
	NewestModification time.Time `json:"newest_modification"`
	TotalBytes         int64     `json:"total_bytes"`
	FileCount          int       `json:"file_count"`
}

func archiveCandidates(ctx context.Context, h msg.Harness, harnessConfigDirectory string, untouchedSince time.Time) ([]archiveCandidate, error) {
	var output bytes.Buffer
	if err := runWrapper(ctx, wrapperCommand{harness: h, harnessConfigDirectory: harnessConfigDirectory,
		arguments: []string{"-archive-candidates", untouchedSince.UTC().Format(time.RFC3339Nano)}, standardOutput: &output}); err != nil {
		return nil, err
	}
	var candidates []archiveCandidate
	lines := bufio.NewScanner(&output)
	lines.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for lines.Scan() {
		line := bytes.TrimSpace(lines.Bytes())
		if len(line) == 0 {
			continue
		}
		var candidate archiveCandidate
		if err := json.Unmarshal(line, &candidate); err != nil {
			return nil, fmt.Errorf("read a line of %s -archive-candidates: %w", h, err)
		}
		if candidate.HarnessSessionID == "" {
			return nil, fmt.Errorf("%s -archive-candidates named a conversation with no id", h)
		}
		candidates = append(candidates, candidate)
	}
	return candidates, lines.Err()
}

func exportConversation(ctx context.Context, h msg.Harness, harnessConfigDirectory, harnessSessionID string, tarOutput io.Writer) error {
	return runWrapper(ctx, wrapperCommand{harness: h, harnessConfigDirectory: harnessConfigDirectory,
		arguments: []string{"-export-conversation", harnessSessionID}, standardOutput: tarOutput})
}

// The two outcomes -remove-conversation answers.
const (
	removeOutcomeRemoved            = "removed"
	removeOutcomeChangedSinceExport = "changed_since_export"
)

type removeConversationAnswer struct {
	Outcome      string   `json:"outcome"`
	RemovedFiles int      `json:"removed_files"`
	ChangedFiles []string `json:"changed_files"`
}

// removeConversation removes a conversation's files unless one changed after
// unchangedSince. It reports which changed when it removed nothing.
func removeConversation(ctx context.Context, h msg.Harness, harnessConfigDirectory, harnessSessionID string, unchangedSince time.Time) (bool, []string, error) {
	var answer removeConversationAnswer
	if err := runWrapperForAnswer(ctx, wrapperCommand{harness: h, harnessConfigDirectory: harnessConfigDirectory,
		arguments: []string{"-remove-conversation", harnessSessionID, "-unchanged-since", unchangedSince.UTC().Format(time.RFC3339Nano)}}, &answer); err != nil {
		return false, nil, err
	}
	switch answer.Outcome {
	case removeOutcomeRemoved:
		return true, nil, nil
	case removeOutcomeChangedSinceExport:
		return false, answer.ChangedFiles, nil
	}
	return false, nil, fmt.Errorf("%s -remove-conversation %s answered the unknown outcome %q", h, harnessSessionID, answer.Outcome)
}

type restoreConversationAnswer struct {
	Outcome       string `json:"outcome"`
	RestoredFiles int    `json:"restored_files"`
}

func restoreConversation(ctx context.Context, h msg.Harness, harnessSessionID string, tarInput io.Reader) (int, error) {
	var answer restoreConversationAnswer
	if err := runWrapperForAnswer(ctx, wrapperCommand{harness: h, arguments: []string{"-restore-conversation", harnessSessionID}, standardInput: tarInput}, &answer); err != nil {
		return 0, err
	}
	if answer.Outcome != "restored" {
		return 0, fmt.Errorf("%s -restore-conversation %s answered the outcome %q", h, harnessSessionID, answer.Outcome)
	}
	return answer.RestoredFiles, nil
}

type rebuildConversationAnswer struct {
	Outcome  string `json:"outcome"`
	Messages int    `json:"messages"`
}

func rebuildConversation(ctx context.Context, h msg.Harness, harnessSessionID, workingDir string, eventLines io.Reader) (int, error) {
	var answer rebuildConversationAnswer
	if err := runWrapperForAnswer(ctx, wrapperCommand{harness: h,
		arguments: []string{"-rebuild-conversation", harnessSessionID, "-working-dir", workingDir}, standardInput: eventLines}, &answer); err != nil {
		return 0, err
	}
	if answer.Outcome != "rebuilt" {
		return 0, fmt.Errorf("%s -rebuild-conversation %s answered the outcome %q", h, harnessSessionID, answer.Outcome)
	}
	return answer.Messages, nil
}
