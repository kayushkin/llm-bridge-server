// replay-irreversible-actions runs past tool calls through the classifier
// and counts what each rule would have stopped. It decides nothing: it
// measures, so a person can choose which rules to enforce.
//
// Each line of standard input is one call, in the shape the permission
// prehook receives plus the session's working directory, which the gate
// reads from the session row:
//
//	{"session_id":"br_1","harness":"claude_code","tool_name":"Bash",
//	 "tool_input":{"command":"git push -f"},"cwd":"/srv/app",
//	 "working_directories":["/srv/app","/srv/app-wt-fix"],
//	 "home_directory":"/home/agent"}
//
// home_directory may be left out for calls made on the machine -home is from.
//
// It prints a table of rules to standard output, and with -stops writes
// every stopped call to a file as one JSON line, for review.
//
//	replay-irreversible-actions -home /home/agent -disposable /tmp,/var/tmp \
//	  -secret-pattern '~/.config/*-tokens.env' -stops stops.jsonl < calls.jsonl
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/kayushkin/llm-bridge-server/internal/access/irreversibleactions"
)

type replayCall struct {
	SessionID string          `json:"session_id"`
	Harness   string          `json:"harness"`
	ToolName  string          `json:"tool_name"`
	ToolInput json.RawMessage `json:"tool_input"`
	CWD       string          `json:"cwd"`
	// WorkingDirectories are the session's working directory and its repo's
	// worktrees, as the gate would read them.
	WorkingDirectories []string `json:"working_directories"`
	// HomeDirectory is the home of the machine the call ran on, when it is
	// not -home (a runner machine's, say).
	HomeDirectory string `json:"home_directory,omitempty"`
	// Reference is passed through to the stops file unread, so a reviewer
	// can find the call in the session log.
	Reference json.RawMessage `json:"reference,omitempty"`
}

type stoppedCall struct {
	SessionID string                        `json:"session_id"`
	Harness   string                        `json:"harness"`
	ToolName  string                        `json:"tool_name"`
	Findings  []irreversibleactions.Finding `json:"findings"`
	Reference json.RawMessage               `json:"reference,omitempty"`
}

// unclassifiedCall is a call the classifier returned an error for.
type unclassifiedCall struct {
	SessionID string          `json:"session_id"`
	Harness   string          `json:"harness"`
	ToolName  string          `json:"tool_name"`
	Error     string          `json:"error"`
	Reference json.RawMessage `json:"reference,omitempty"`
}

type stringList []string

func (list *stringList) String() string { return strings.Join(*list, ",") }

func (list *stringList) Set(value string) error {
	*list = append(*list, value)
	return nil
}

type options struct {
	home                  string
	disposableDirectories []string
	settings              irreversibleactions.Settings
	stopsPath             string
	unclassifiedPath      string
}

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "replay-irreversible-actions:", err)
		os.Exit(1)
	}
}

func parseOptions(arguments []string) (options, error) {
	flags := flag.NewFlagSet("replay-irreversible-actions", flag.ContinueOnError)
	home := flags.String("home", "", "the home directory ~ stands for in the replayed calls (required)")
	disposable := flags.String("disposable", "/tmp,/var/tmp,/dev/shm", "comma-separated directories where a delete loses nothing; ~/ means the call's home")
	stopsPath := flags.String("stops", "", "file to write every stopped call to, one JSON line each")
	unclassifiedPath := flags.String("unclassified", "", "file to write every call the classifier could not read to, with its error")
	var secretPatterns, messageTools stringList
	flags.Var(&secretPatterns, "secret-pattern", "a secret path pattern beside the built-in ones (repeatable)")
	flags.Var(&messageTools, "message-tool", "a tool name that sends a message to people (repeatable)")
	if err := flags.Parse(arguments); err != nil {
		return options{}, err
	}
	if *home == "" {
		return options{}, errors.New("-home is required")
	}
	var directories []string
	for _, directory := range strings.Split(*disposable, ",") {
		if directory = strings.TrimSpace(directory); directory != "" {
			directories = append(directories, directory)
		}
	}
	return options{
		home:                  *home,
		disposableDirectories: directories,
		settings:              irreversibleactions.Settings{SecretPathPatterns: secretPatterns, MessageSendingToolNames: messageTools},
		stopsPath:             *stopsPath,
		unclassifiedPath:      *unclassifiedPath,
	}, nil
}

func run(arguments []string, in io.Reader, out io.Writer) error {
	opts, err := parseOptions(arguments)
	if err != nil {
		return err
	}
	classifier, err := irreversibleactions.NewClassifier(opts.settings)
	if err != nil {
		return err
	}
	stops, err := openOutput(opts.stopsPath)
	if err != nil {
		return err
	}
	unclassified, err := openOutput(opts.unclassifiedPath)
	if err != nil {
		return errors.Join(err, stops.close())
	}
	counts, err := replay(in, classifier, opts, outputs{stops: stops.encoder, unclassified: unclassified.encoder})
	if err = errors.Join(err, stops.close(), unclassified.close()); err != nil {
		return err
	}
	return counts.print(out)
}

// output is a JSON-lines file, or nowhere when no path was given.
type output struct {
	encoder  *json.Encoder
	buffered *bufio.Writer
	file     *os.File
}

func openOutput(path string) (output, error) {
	if path == "" {
		return output{encoder: json.NewEncoder(io.Discard)}, nil
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return output{}, err
	}
	buffered := bufio.NewWriter(file)
	return output{encoder: json.NewEncoder(buffered), buffered: buffered, file: file}, nil
}

func (o output) close() error {
	if o.file == nil {
		return nil
	}
	return errors.Join(o.buffered.Flush(), o.file.Close())
}

type outputs struct {
	stops        *json.Encoder
	unclassified *json.Encoder
}

// ruleTally counts what one rule stopped.
type ruleTally struct {
	calls     int
	sessions  map[string]bool
	byHarness map[string]int
}

type tally struct {
	calls          int
	callsByHarness map[string]int
	stoppedCalls   int
	rules          map[irreversibleactions.Rule]*ruleTally
	errors         map[string]int
}

func newTally() *tally {
	return &tally{callsByHarness: map[string]int{}, rules: map[irreversibleactions.Rule]*ruleTally{}, errors: map[string]int{}}
}

func replay(in io.Reader, classifier *irreversibleactions.Classifier, opts options, written outputs) (*tally, error) {
	counts := newTally()
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 1024*1024), 64*1024*1024)
	for lineNumber := 1; scanner.Scan(); lineNumber++ {
		var call replayCall
		if err := json.Unmarshal(scanner.Bytes(), &call); err != nil {
			return nil, fmt.Errorf("line %d: %w", lineNumber, err)
		}
		counts.calls++
		counts.callsByHarness[call.Harness]++
		home := opts.home
		if call.HomeDirectory != "" {
			home = call.HomeDirectory
		}
		disposable := make([]string, 0, len(opts.disposableDirectories))
		for _, directory := range opts.disposableDirectories {
			disposable = append(disposable, strings.Replace(directory, "~", home, 1))
		}
		findings, err := classifier.Classify(irreversibleactions.Call{
			ToolName:              call.ToolName,
			ToolInput:             call.ToolInput,
			CurrentDirectory:      call.CWD,
			WorkingDirectories:    call.WorkingDirectories,
			DisposableDirectories: disposable,
			HomeDirectory:         home,
		})
		if err != nil {
			counts.errors[errorKind(err)]++
			if err := written.unclassified.Encode(unclassifiedCall{SessionID: call.SessionID, Harness: call.Harness, ToolName: call.ToolName, Error: err.Error(), Reference: call.Reference}); err != nil {
				return nil, err
			}
			continue
		}
		if len(findings) == 0 {
			continue
		}
		counts.add(call, findings)
		if err := written.stops.Encode(stoppedCall{SessionID: call.SessionID, Harness: call.Harness, ToolName: call.ToolName, Findings: findings, Reference: call.Reference}); err != nil {
			return nil, err
		}
	}
	return counts, scanner.Err()
}

func errorKind(err error) string {
	if errors.Is(err, irreversibleactions.ErrCommandUnparseable) {
		return "command cannot be parsed"
	}
	return "tool input cannot be read"
}

func (counts *tally) add(call replayCall, findings []irreversibleactions.Finding) {
	counts.stoppedCalls++
	seen := map[irreversibleactions.Rule]bool{}
	for _, finding := range findings {
		if seen[finding.Rule] {
			continue
		}
		seen[finding.Rule] = true
		rule := counts.rules[finding.Rule]
		if rule == nil {
			rule = &ruleTally{sessions: map[string]bool{}, byHarness: map[string]int{}}
			counts.rules[finding.Rule] = rule
		}
		rule.calls++
		rule.sessions[call.SessionID] = true
		rule.byHarness[call.Harness]++
	}
}

func (counts *tally) print(out io.Writer) error {
	table := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintf(table, "calls replayed\t%d\t%s\n", counts.calls, harnessCounts(counts.callsByHarness))
	fmt.Fprintf(table, "calls any rule stops\t%d\t\n", counts.stoppedCalls)
	for kind, count := range counts.errors {
		fmt.Fprintf(table, "not classified: %s\t%d\t\n", kind, count)
	}
	fmt.Fprintln(table, "\ncategory\trule\tcalls\tsessions\tby harness")
	rules := make([]irreversibleactions.Rule, 0, len(counts.rules))
	for rule := range counts.rules {
		rules = append(rules, rule)
	}
	sort.Slice(rules, func(i, j int) bool {
		if rules[i].Category() != rules[j].Category() {
			return rules[i].Category() < rules[j].Category()
		}
		return rules[i] < rules[j]
	})
	for _, rule := range rules {
		each := counts.rules[rule]
		fmt.Fprintf(table, "%s\t%s\t%d\t%d\t%s\n", rule.Category(), rule, each.calls, len(each.sessions), harnessCounts(each.byHarness))
	}
	return table.Flush()
}

func harnessCounts(byHarness map[string]int) string {
	names := make([]string, 0, len(byHarness))
	for name := range byHarness {
		names = append(names, name)
	}
	sort.Strings(names)
	parts := make([]string, 0, len(names))
	for _, name := range names {
		parts = append(parts, fmt.Sprintf("%s %d", name, byHarness[name]))
	}
	return strings.Join(parts, ", ")
}
