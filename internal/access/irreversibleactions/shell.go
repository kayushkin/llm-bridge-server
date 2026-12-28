package irreversibleactions

import (
	"errors"
	"fmt"
	"maps"
	"path"
	"regexp"
	"strings"

	"github.com/kayushkin/llm-bridge-server/internal/access/permissions/splitter"
)

// shellCommand is one command of a shell line with its wrappers (sudo, env,
// timeout, xargs...) taken off.
type shellCommand struct {
	argv []string
	// line is the command as written, wrappers included.
	line string
	// directory is where it runs, as far as the line shows: the call's
	// directory moved by each cd before it. Empty when unknown.
	directory string
	// remote is set for a command an ssh line runs on another machine.
	remote bool
	// argumentsFromInput is set under xargs, which adds arguments read from
	// standard input that the line does not show.
	argumentsFromInput bool
	// captured is set inside $(...), whose output becomes a word, not text
	// printed to the transcript.
	captured bool
	// variables are the paths the line assigned before this command, by name.
	variables map[string]string
}

// shellRead is a < redirect: a file whose contents a command reads.
type shellRead struct {
	target    string
	directory string
	captured  bool
}

type shellLine struct {
	commands []shellCommand
	reads    []shellRead
	// variables holds what the line has assigned so far. It is replaced,
	// never changed, so each command keeps the map it saw.
	variables map[string]string
	// directories is where each subshell of the line stands, by the name the
	// splitter gives it, once a cd has run in it.
	directories map[string]string
}

// directoryOf is where a subshell stands: where its own last cd took it, else
// where the shell around it stands. So a cd in ( ... ) ends with it.
func (line *shellLine) directoryOf(subshell string) string {
	for {
		if directory, moved := line.directories[subshell]; moved || subshell == "" {
			return directory
		}
		subshell = subshell[:max(strings.LastIndex(subshell, "/"), 0)]
	}
}

// ErrCommandUnparseable is returned for a shell command the parser cannot
// read. The classifier cannot say what such a command runs, so it says that
// instead of reporting nothing.
var ErrCommandUnparseable = errors.New("shell command cannot be parsed")

// parseShellLine splits a command line into the commands it runs, in order,
// following cd so each knows its directory.
func parseShellLine(command, directory, home string, remote bool) (shellLine, error) {
	line := shellLine{directories: map[string]string{"": directory}}
	for _, atom := range splitter.SplitWith(command, splitter.Options{Reads: true, Assignments: true, Subshells: true}) {
		switch atom.Kind {
		case splitter.AtomUnparseable:
			return shellLine{}, fmt.Errorf("%w: %s", ErrCommandUnparseable, atom.Reason)
		case splitter.AtomReadRedirect:
			target := substituteVariables(atom.Target, line.variables)
			line.reads = append(line.reads, shellRead{target: target, directory: line.directoryOf(atom.Subshell), captured: atom.InCommandSubstitution})
		case splitter.AtomRedirect:
			// A write redirect replaces a file's contents. Like the Write
			// tool, that is ordinary work, not one of the actions this
			// package names.
		case splitter.AtomAssignment:
			line.assign(atom)
		case splitter.AtomCall:
			if err := line.addCall(atom, home, remote); err != nil {
				return shellLine{}, err
			}
		}
	}
	return line, nil
}

// addCall records one command, or follows it when it is a cd.
func (line *shellLine) addCall(atom splitter.Atom, home string, remote bool) error {
	argv, fromInput := unwrapCommand(atom.Argv)
	if len(argv) == 0 {
		return nil
	}
	directory := line.directoryOf(atom.Subshell)
	switch path.Base(argv[0]) {
	case "cd", "pushd":
		line.directories[atom.Subshell] = changedDirectory(argv, line.variables, directory, home)
		return nil
	case "popd":
		line.directories[atom.Subshell] = ""
		return nil
	case "ssh":
		if remoteCommand := sshRemoteCommand(argv); remoteCommand != "" {
			nested, err := parseShellLine(remoteCommand, "", "", true)
			if err != nil {
				return fmt.Errorf("ssh remote command: %w", err)
			}
			line.commands = append(line.commands, nested.commands...)
			line.reads = append(line.reads, nested.reads...)
		}
		return nil
	}
	line.commands = append(line.commands, shellCommand{
		argv:               argv,
		line:               atom.Line,
		directory:          directory,
		remote:             remote,
		argumentsFromInput: fromInput,
		captured:           atom.InCommandSubstitution,
		variables:          line.variables,
	})
	return nil
}

// assign records the path a bare NAME=value gives NAME: the value itself
// when it is plain text, a path inside the temporary directory for
// $(mktemp ...), and nothing for any other value, which also forgets what
// NAME held before.
func (line *shellLine) assign(atom splitter.Atom) {
	variables := maps.Clone(line.variables)
	if variables == nil {
		variables = map[string]string{}
	}
	switch {
	case len(atom.SubstitutedArgv) > 0 && path.Base(atom.SubstitutedArgv[0]) == "mktemp":
		variables[atom.Name] = path.Join(mktempDirectory(atom.SubstitutedArgv[1:]), "mktemp.XXXXXXXXXX")
	case atom.Value != "" && !strings.ContainsAny(atom.Value, "$`"):
		variables[atom.Name] = atom.Value
	default:
		delete(variables, atom.Name)
	}
	line.variables = variables
}

// mktempDirectory is where mktemp makes its file or directory: -p DIR or
// --tmpdir=DIR, the directory of a template that names one, else /tmp
// (mktemp's default when TMPDIR is unset).
func mktempDirectory(args []string) string {
	for i, arg := range args {
		switch {
		case (arg == "-p" || arg == "--tmpdir") && i+1 < len(args):
			return args[i+1]
		case strings.HasPrefix(arg, "--tmpdir="):
			return strings.TrimPrefix(arg, "--tmpdir=")
		case !strings.HasPrefix(arg, "-") && strings.Contains(arg, "/"):
			return path.Dir(arg)
		}
	}
	return "/tmp"
}

// parameterReference matches $NAME and the one-character special
// parameters as the splitter flattens them (${NAME} becomes $NAME).
var parameterReference = regexp.MustCompile(`\$([A-Za-z_][A-Za-z0-9_]*|[$!?#])`)

// numericParameters expand to digits only, so they cannot move a path out
// of the directory it names.
var numericParameters = words("$", "!", "?", "#", "RANDOM", "PPID", "BASHPID", "UID", "EUID", "EPOCHSECONDS", "SECONDS", "LINENO")

// substituteVariables puts each variable the line assigned into word, and a
// digit for each numeric parameter. Any other reference stays, and the
// caller treats the word as unknown.
func substituteVariables(word string, variables map[string]string) string {
	if !strings.Contains(word, "$") {
		return word
	}
	return parameterReference.ReplaceAllStringFunc(word, func(reference string) string {
		name := reference[1:]
		if numericParameters[name] {
			return "0"
		}
		if value, known := variables[name]; known {
			return value
		}
		return reference
	})
}

func changedDirectory(argv []string, variables map[string]string, directory, home string) string {
	if len(argv) == 1 {
		return home
	}
	target := substituteVariables(argv[len(argv)-1], variables)
	if target == "-" {
		return ""
	}
	resolved, ok := resolvePath(target, directory, home)
	if !ok {
		return ""
	}
	return resolved
}

// commandWrapper describes a command that runs the rest of its line as
// another command.
type commandWrapper struct {
	// optionsWithValue are options that take the next word as their value.
	optionsWithValue map[string]bool
	// operands is how many words follow the options before the command
	// (timeout's duration, flock's file, chroot's directory).
	operands int
	// assignments: NAME=value words may come before the command.
	assignments bool
	// argumentsFromInput: the command gets more arguments from standard input.
	argumentsFromInput bool
	// lookupOptions are options with which the wrapper only looks the
	// command up and runs nothing (command -v).
	lookupOptions map[string]bool
}

func words(list ...string) map[string]bool {
	set := make(map[string]bool, len(list))
	for _, word := range list {
		set[word] = true
	}
	return set
}

var commandWrappers = map[string]commandWrapper{
	"sudo":        {optionsWithValue: words("-u", "-g", "-C", "-h", "-p", "-r", "-t", "-D", "-R", "-T", "-U", "--user", "--group", "--host", "--prompt", "--role", "--type", "--chdir", "--chroot", "--command-timeout", "--other-user", "--close-from"), assignments: true, lookupOptions: words("-l", "--list", "-v", "--validate", "-k", "-K")},
	"doas":        {optionsWithValue: words("-u", "-C")},
	"env":         {optionsWithValue: words("-u", "-C", "-S", "--unset", "--chdir", "--split-string"), assignments: true},
	"timeout":     {optionsWithValue: words("-s", "-k", "--signal", "--kill-after"), operands: 1},
	"nohup":       {},
	"nice":        {optionsWithValue: words("-n", "--adjustment")},
	"ionice":      {optionsWithValue: words("-c", "-n", "--class", "--classdata")},
	"time":        {optionsWithValue: words("-f", "-o", "--format", "--output")},
	"command":     {lookupOptions: words("-v", "-V")},
	"exec":        {optionsWithValue: words("-a")},
	"xargs":       {optionsWithValue: words("-a", "-d", "-E", "-I", "-L", "-n", "-P", "-s", "--arg-file", "--delimiter", "--eof", "--replace", "--max-lines", "--max-args", "--max-procs", "--max-chars", "--process-slot-var"), argumentsFromInput: true},
	"stdbuf":      {optionsWithValue: words("-i", "-o", "-e", "--input", "--output", "--error")},
	"setsid":      {},
	"flock":       {optionsWithValue: words("-w", "-E", "--timeout", "--conflict-exit-code"), operands: 1},
	"chronic":     {},
	"unbuffer":    {},
	"caffeinate":  {optionsWithValue: words("-t", "-w")},
	"watch":       {optionsWithValue: words("-n", "--interval")},
	"runuser":     {optionsWithValue: words("-u", "-g", "-G", "--user", "--group", "--supp-group")},
	"chroot":      {optionsWithValue: words("--userspec", "--groups"), operands: 1},
	"systemd-run": {optionsWithValue: words("-u", "--unit", "-p", "--property", "-E", "--setenv", "--uid", "--gid", "--nice", "-D", "--working-directory", "--description", "--slice", "-M", "--machine", "-H", "--host", "--on-calendar", "--on-active", "--timer-property", "--path-property", "--socket-property")},
}

// unwrapCommand takes wrappers off the front of argv, repeatedly (sudo env
// FOO=1 timeout 5 git push), and reports whether xargs was among them. It
// returns nil for a wrapper that runs nothing (command -v, sudo -l).
func unwrapCommand(argv []string) ([]string, bool) {
	fromInput := false
	for len(argv) > 0 {
		wrapper, ok := commandWrappers[path.Base(argv[0])]
		if !ok {
			return argv, fromInput
		}
		rest, runs := wrapper.wrappedCommand(argv[1:])
		if !runs {
			return nil, fromInput
		}
		fromInput = fromInput || wrapper.argumentsFromInput
		argv = rest
	}
	return nil, fromInput
}

// wrappedCommand skips the wrapper's options, assignments and operands and
// returns the command after them.
func (wrapper commandWrapper) wrappedCommand(args []string) ([]string, bool) {
	i := 0
	for i < len(args) {
		word := args[i]
		switch {
		case word == "--":
			i++
			return skipOperands(args[i:], wrapper.operands), true
		case wrapper.lookupOptions[word]:
			return nil, false
		case wrapper.optionsWithValue[word]:
			i += 2
		case strings.HasPrefix(word, "-") && len(word) > 1:
			i++
		case wrapper.assignments && isAssignment(word):
			i++
		default:
			return skipOperands(args[i:], wrapper.operands), true
		}
	}
	return nil, true
}

func skipOperands(args []string, operands int) []string {
	if operands >= len(args) {
		return nil
	}
	return args[operands:]
}

func isAssignment(word string) bool {
	name, _, found := strings.Cut(word, "=")
	if !found || name == "" {
		return false
	}
	for i, r := range name {
		letter := r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		if !letter && (i == 0 || r < '0' || r > '9') {
			return false
		}
	}
	return true
}

var sshOptionsWithValue = words("-B", "-b", "-c", "-D", "-E", "-e", "-F", "-I", "-i", "-J", "-L", "-l", "-m", "-O", "-o", "-p", "-Q", "-R", "-S", "-W", "-w")

// sshRemoteCommand returns the command an ssh line runs on the other
// machine: every word after the host, joined, as the remote shell reads it.
func sshRemoteCommand(argv []string) string {
	i := 1
	for i < len(argv) {
		word := argv[i]
		if word == "--" {
			i++
			break
		}
		if !strings.HasPrefix(word, "-") || word == "-" {
			break
		}
		if sshOptionsWithValue[word] {
			i += 2
			continue
		}
		i++
	}
	if i+1 >= len(argv) {
		return ""
	}
	return strings.Join(argv[i+1:], " ")
}

// hasOption reports whether args, before any "--", hold the long option
// (exactly, or as --name=value) or the short letter alone or in a cluster.
// A short of 0 checks only the long form.
func hasOption(args []string, long string, short byte) bool {
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		if long != "" && (arg == long || strings.HasPrefix(arg, long+"=")) {
			return true
		}
		if short != 0 && len(arg) > 1 && arg[0] == '-' && arg[1] != '-' && strings.IndexByte(arg[1:], short) >= 0 {
			return true
		}
	}
	return false
}

// operandsOf returns the words of args that are not options: everything
// after "--", and before it every word that does not start with "-", leaving
// out the values of the options named.
func operandsOf(args []string, optionsWithValue map[string]bool) []string {
	var operands []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			return append(operands, args[i+1:]...)
		case optionsWithValue[arg]:
			i++
		case strings.HasPrefix(arg, "-") && len(arg) > 1:
		default:
			operands = append(operands, arg)
		}
	}
	return operands
}
