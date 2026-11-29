package logging

import (
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/runstatus"
)

type LogEntry struct {
	Source   string                 `json:"source"`
	Level    string                 `json:"level"`
	Type     string                 `json:"type"`
	Content  string                 `json:"content"`
	Time     string                 `json:"time"`
	Metadata map[string]interface{} `json:"metadata,omitempty"`
}

// outputSnippetBudget is how much of a job's combined output the finish entry
// carries. The whole output is the run's own, in the runs table; the entry is
// one line of this server's log.
const outputSnippetBudget = 500

// truncationMarker is appended to a snippet that did not fit.
const truncationMarker = "... (truncated)"

// EntryWriter is where a Logger writes. It is an interface so that a test can
// read back the entry a Log* call produced; nothing else could observe the
// level a finished run was filed at, which is how the timeout case once went
// unnoticed.
type EntryWriter interface {
	WriteEntry(entry LogEntry)
}

// Logger writes the scheduler's run log: one line per entry in this server's
// own log, which systemd keeps in the journal. Until 2026-11-29 the entries
// went to NATS on logs.scheduler, for logstack.
type Logger struct {
	writer EntryWriter
}

// New writes to this server's log.
func New() *Logger {
	return &Logger{writer: serverLogWriter{}}
}

// NewWritingTo builds a Logger over any writer, so that a package holding a
// *Logger it did not build can read back what was written.
func NewWritingTo(writer EntryWriter) *Logger {
	return &Logger{writer: writer}
}

// serverLogWriter writes each entry as one line of this server's log: its
// level, type and content, then its metadata as JSON, so a line can be found
// by job id or run id with journalctl and grep.
type serverLogWriter struct{}

func (serverLogWriter) WriteEntry(entry LogEntry) {
	metadata, err := json.Marshal(entry.Metadata)
	if err != nil {
		log.Printf("scheduler log: ERROR: the metadata of %q does not encode: %v", entry.Content, err)
		return
	}
	log.Printf("scheduler log: %s %s: %s %s", entry.Level, entry.Type, entry.Content, metadata)
}

func (l *Logger) write(entry LogEntry) {
	l.writer.WriteEntry(entry)
}

// truncateAtRuneBoundary cuts s to at most budget bytes, walking the cut back
// to the start of the rune that straddles it. Cutting at a fixed byte offset
// splits that rune, and nothing downstream reports it: json.Marshal substitutes
// U+FFFD for the partial sequence and returns no error, so the damage is stored
// and never announced.
//
// It never drops more than the width of the straddling rune, so the snippet
// stays within one rune of its budget.
func truncateAtRuneBoundary(s string, budget int) string {
	if len(s) <= budget {
		return s
	}
	cut := budget
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// LogJobStart logs job execution start
func (l *Logger) LogJobStart(jobID int64, jobName, schedule string, runID int64) {
	l.write(LogEntry{
		Source:  "scheduler",
		Level:   "info",
		Type:    "job_execution",
		Content: fmt.Sprintf("Job '%s' started execution", jobName),
		Time:    time.Now().UTC().Format(time.RFC3339),
		Metadata: map[string]interface{}{
			"job_id":   jobID,
			"job_name": jobName,
			"schedule": schedule,
			"run_id":   runID,
			"action":   "start",
		},
	})
}

// LogJobFinish logs job execution completion
func (l *Logger) LogJobFinish(jobID int64, jobName, schedule string, runID int64, status, output string, duration time.Duration) {
	level := "info"
	if runstatus.TerminalStatusIsFailure(status) {
		level = "error"
	}

	outputSnippet := output
	if len(output) > outputSnippetBudget {
		outputSnippet = truncateAtRuneBoundary(output, outputSnippetBudget) + truncationMarker
	}

	l.write(LogEntry{
		Source:  "scheduler",
		Level:   level,
		Type:    "job_execution",
		Content: fmt.Sprintf("Job '%s' finished with status: %s", jobName, status),
		Time:    time.Now().UTC().Format(time.RFC3339),
		Metadata: map[string]interface{}{
			"job_id":         jobID,
			"job_name":       jobName,
			"schedule":       schedule,
			"run_id":         runID,
			"action":         "finish",
			"status":         status,
			"duration_ms":    duration.Milliseconds(),
			"output_snippet": outputSnippet,
		},
	})
}

// LogJobCreated logs job creation
func (l *Logger) LogJobCreated(jobID int64, jobName, schedule, command string) {
	l.write(LogEntry{
		Source:  "scheduler",
		Level:   "info",
		Type:    "job_crud",
		Content: fmt.Sprintf("Job '%s' created", jobName),
		Time:    time.Now().UTC().Format(time.RFC3339),
		Metadata: map[string]interface{}{
			"job_id":   jobID,
			"job_name": jobName,
			"schedule": schedule,
			"command":  command,
			"action":   "create",
		},
	})
}

// LogJobUpdated logs job updates
func (l *Logger) LogJobUpdated(jobID int64, jobName string, field string, value interface{}) {
	l.write(LogEntry{
		Source:  "scheduler",
		Level:   "info",
		Type:    "job_crud",
		Content: fmt.Sprintf("Job '%s' updated: %s = %v", jobName, field, value),
		Time:    time.Now().UTC().Format(time.RFC3339),
		Metadata: map[string]interface{}{
			"job_id":   jobID,
			"job_name": jobName,
			"action":   "update",
			"field":    field,
			"value":    value,
		},
	})
}

// LogJobDeleted logs job deletion
func (l *Logger) LogJobDeleted(jobID int64, jobName string) {
	l.write(LogEntry{
		Source:  "scheduler",
		Level:   "info",
		Type:    "job_crud",
		Content: fmt.Sprintf("Job '%s' deleted", jobName),
		Time:    time.Now().UTC().Format(time.RFC3339),
		Metadata: map[string]interface{}{
			"job_id":   jobID,
			"job_name": jobName,
			"action":   "delete",
		},
	})
}

// LogSchedulerLifecycle logs scheduler start/stop/reload events
func (l *Logger) LogSchedulerLifecycle(action string, details ...string) {
	content := fmt.Sprintf("Scheduler %s", action)
	if len(details) > 0 {
		content = fmt.Sprintf("Scheduler %s: %s", action, strings.Join(details, ", "))
	}

	l.write(LogEntry{
		Source:  "scheduler",
		Level:   "info",
		Type:    "lifecycle",
		Content: content,
		Time:    time.Now().UTC().Format(time.RFC3339),
		Metadata: map[string]interface{}{
			"action": action,
		},
	})
}

// LogError logs errors
func (l *Logger) LogError(errorType, message string, metadata map[string]interface{}) {
	if metadata == nil {
		metadata = make(map[string]interface{})
	}
	metadata["error_type"] = errorType

	l.write(LogEntry{
		Source:   "scheduler",
		Level:    "error",
		Type:     "error",
		Content:  message,
		Time:     time.Now().UTC().Format(time.RFC3339),
		Metadata: metadata,
	})
}
