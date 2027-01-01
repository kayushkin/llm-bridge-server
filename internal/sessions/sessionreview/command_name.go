package sessionreview

import (
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// A command name says which test, build, deploy or render a shell command
// ran, in the words a person would use for it: `go test ./internal/server`,
// `scripts/check.sh`, `cargo build -p client`. Two runs of the same work get
// one name whatever folder, flags, filters or output handling came with them,
// so a run can say that one command of one repository is slow, and a change
// to it can be measured. A command that runs no such work has no name.

const (
	commandNameMaximumCharacters = 120
	// commandNameMaximumArguments is the most packages a name lists; more
	// are counted.
	commandNameMaximumArguments = 3
	// commandNameMaximumDepth bounds commands inside commands: a shell -c
	// inside an ssh inside a queue script.
	commandNameMaximumDepth = 4
)

// commandName is the name of the first piece of work of kind in a shell
// command, empty when none has a name.
func commandName(command string, kind StepKind) string {
	if !heavyStepKind(kind) {
		return ""
	}
	for _, name := range commandNames(command, 0) {
		if sortStep(CommandToolNames[0], name, "") == kind {
			return keepHead(name, commandNameMaximumCharacters)
		}
	}
	return ""
}

// commandNames lists the named work a shell command runs, in order.
func commandNames(command string, depth int) []string {
	names := []string{}
	if depth > commandNameMaximumDepth {
		return names
	}
	for _, words := range simpleCommands(command) {
		names = append(names, namesOfWords(words, depth)...)
	}
	return names
}

// prefixCommands run the command that follows them. The value is how many
// plain words of their own come first.
var prefixCommands = map[string]int{"timeout": 1, "nice": 0, "env": 0, "time": 0, "sudo": 0, "exec": 0, "nohup": 0, "command": 0, "ionice": 0, "stdbuf": 0, "flock": 1}

// shellCommands take a whole command as the word after -c.
var shellCommands = []string{"sh", "bash", "zsh"}

// scriptRunners run the script their first plain word names.
var scriptRunners = []string{"sh", "bash", "zsh", "node", "python", "python3", "npx", "bunx", "tsx"}

var (
	assignmentWord = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
	scriptWord     = regexp.MustCompile(`^[^\s'"$()<>]*[A-Za-z0-9_-]\.(sh|mjs|cjs|js|ts|py)$`)
	numericWord    = regexp.MustCompile(`^-?\d+[smhd]?$`)
	// reservedWords open a shell block; the command follows them.
	reservedWords = []string{"if", "then", "else", "elif", "while", "until", "do", "!", "{", "("}
)

func namesOfWords(words []string, depth int) []string {
	for len(words) > 0 {
		word := words[0]
		switch {
		case assignmentWord.MatchString(word) || slices.Contains(reservedWords, word):
			words = words[1:]
			continue
		}
		own, prefixes := prefixCommands[path.Base(word)]
		if !prefixes {
			break
		}
		words = afterOptions(words[1:])
		words = words[min(own, len(words)):]
	}
	if len(words) == 0 {
		return nil
	}
	program, arguments := path.Base(words[0]), words[1:]
	switch {
	case program == "ssh":
		// ssh <options> host command…
		if rest := afterOptions(arguments); len(rest) > 1 {
			return commandNames(strings.Join(rest[1:], " "), depth+1)
		}
		return nil
	case slices.Contains(shellCommands, program):
		for index, argument := range arguments {
			if strings.HasPrefix(argument, "-") && !strings.HasPrefix(argument, "--") && strings.HasSuffix(argument, "c") && index+1 < len(arguments) {
				return commandNames(arguments[index+1], depth+1)
			}
		}
	}
	if slices.Contains(scriptRunners, program) {
		rest := afterOptions(arguments)
		if len(rest) == 0 {
			return nil
		}
		return namesOfWords(rest, depth+1)
	}
	if scriptWord.MatchString(words[0]) {
		return namesOfScript(words[0], arguments, depth)
	}
	if name := nameOfTool(program, arguments); name != "" {
		return []string{name}
	}
	return nil
}

// namesOfScript is what a script runs when it was handed a command to run
// (a queue, a build machine, a test database), else the script.
func namesOfScript(script string, arguments []string, depth int) []string {
	if depth < commandNameMaximumDepth {
		if handed := namesAfterOptions(arguments, depth+1); len(handed) > 0 {
			return handed
		}
	}
	return []string{scriptName(script)}
}

// namesAfterOptions names the command that follows a script's own options,
// each of which may take the word after it: --fetch target/site ./build.sh.
func namesAfterOptions(words []string, depth int) []string {
	names := namesOfWords(words, depth)
	for len(names) == 0 && len(words) > 0 && strings.HasPrefix(words[0], "-") {
		words = words[1:]
		if names = namesOfWords(words, depth); len(names) == 0 && len(words) > 0 && !strings.HasPrefix(words[0], "-") {
			words = words[1:]
			names = namesOfWords(words, depth)
		}
	}
	return names
}

// scriptName is a script's path inside its repository: from its scripts
// folder on when it is in one, else its file name.
func scriptName(script string) string {
	cleaned := path.Clean(script)
	if index := strings.LastIndex("/"+cleaned, "/scripts/"); index >= 0 {
		return ("/" + cleaned)[index+1:]
	}
	return path.Base(cleaned)
}

// afterOptions drops leading options, with a numeric value after one.
func afterOptions(words []string) []string {
	for len(words) > 0 && strings.HasPrefix(words[0], "-") {
		words = words[1:]
		if len(words) > 0 && numericWord.MatchString(words[0]) {
			words = words[1:]
		}
	}
	for len(words) > 0 && assignmentWord.MatchString(words[0]) {
		words = words[1:]
	}
	return words
}

// nameOfTool names the work of a compiler, a package manager or a test
// runner, empty for a program or a subcommand that does none.
func nameOfTool(program string, arguments []string) string {
	subcommand := ""
	if len(arguments) > 0 {
		subcommand = arguments[0]
	}
	switch program {
	case "go":
		if slices.Contains([]string{"test", "build", "vet", "install"}, subcommand) {
			return withArguments("go "+subcommand, goPackages(arguments[1:]))
		}
	case "cargo":
		if slices.Contains([]string{"test", "nextest", "clippy", "build", "check", "run"}, subcommand) {
			return withArguments("cargo "+subcommand, cargoTargets(arguments[1:]))
		}
	case "npm", "pnpm", "yarn":
		switch {
		case slices.Contains([]string{"test", "ci", "install"}, subcommand):
			return program + " " + subcommand
		case subcommand == "run" && len(arguments) > 1 && plainWord.MatchString(arguments[1]):
			return program + " run " + arguments[1]
		}
	case "playwright":
		if subcommand == "test" {
			return withArguments("playwright test", testFiles(arguments[1:]))
		}
	case "vitest", "pytest":
		return withArguments(program, testFiles(arguments))
	case "tsc", "vite", "golangci-lint", "wasm-pack":
		if plainWord.MatchString(subcommand) {
			return program + " " + subcommand
		}
		return program
	case "make":
		if plainWord.MatchString(subcommand) {
			return "make " + subcommand
		}
		return "make"
	}
	return ""
}

var (
	plainWord    = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9:_-]*$`)
	packageWord  = regexp.MustCompile(`^(\.{1,2}(/[\w./-]*)?|[\w.-]+(/[\w.-]+)+)$`)
	testFileWord = regexp.MustCompile(`^[\w./-]+\.(spec|test)\.\w+$|^[\w./-]+_test\.py$|^(tests?|e2e)/[\w./-]+$`)
)

// withArguments joins a name and its arguments, counting them when there are
// too many to list.
func withArguments(name string, arguments []string) string {
	switch {
	case len(arguments) == 0:
		return name
	case len(arguments) > commandNameMaximumArguments:
		return name + " (" + strconv.Itoa(len(arguments)) + " targets)"
	}
	return name + " " + strings.Join(arguments, " ")
}

// goPackages are the packages a go command names, without the options that
// say how to run them.
func goPackages(arguments []string) []string {
	packages := []string{}
	skip := false
	for _, argument := range arguments {
		switch {
		case skip:
			skip = false
		case slices.Contains([]string{"-run", "-o", "-timeout", "-count", "-p", "-parallel", "-bench", "-tags", "-ldflags", "-skip", "-coverprofile"}, argument):
			skip = true
		case packageWord.MatchString(argument):
			if argument = strings.TrimSuffix(argument, "/"); !slices.Contains(packages, argument) {
				packages = append(packages, argument)
			}
		}
	}
	return packages
}

// cargoTargets are the package and target a cargo command names, as cargo
// writes them.
func cargoTargets(arguments []string) []string {
	targets := []string{}
	for index := 0; index < len(arguments); index++ {
		argument := arguments[index]
		if argument == "--" {
			break
		}
		if argument == "--workspace" {
			targets = append(targets, argument)
			continue
		}
		option, value, joined := strings.Cut(argument, "=")
		if option == "--package" {
			option = "-p"
		}
		if !slices.Contains([]string{"-p", "--test", "--example", "--bin", "--bench", "--profile"}, option) {
			continue
		}
		if !joined {
			if index+1 == len(arguments) {
				break
			}
			index++
			value = arguments[index]
		}
		if plainWord.MatchString(value) {
			targets = append(targets, option+" "+value)
		}
	}
	return targets
}

// testFiles are the test files a runner was given, by file name.
func testFiles(arguments []string) []string {
	files := []string{}
	for _, argument := range arguments {
		if testFileWord.MatchString(argument) {
			files = append(files, path.Base(argument))
		}
	}
	return files
}

var hereDocumentStart = regexp.MustCompile(`<<-?\s*(['"]?)([A-Za-z_][A-Za-z0-9_]*)['"]?`)

// withoutHereDocuments drops the body of every here-document: it is a
// command's input, never a command, even when it holds a script.
func withoutHereDocuments(command string) string {
	if !strings.Contains(command, "<<") {
		return command
	}
	kept := []string{}
	ends := []string{}
	for _, line := range strings.Split(command, "\n") {
		if len(ends) > 0 {
			if strings.TrimSpace(line) == ends[0] {
				ends = ends[1:]
			}
			continue
		}
		for _, start := range hereDocumentStart.FindAllStringSubmatch(line, -1) {
			ends = append(ends, start[2])
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

// commandSplitter collects a shell command's simple commands as its text is
// read.
type commandSplitter struct {
	commands [][]string
	words    []string
	word     strings.Builder
	inWord   bool
}

func (splitter *commandSplitter) add(character rune) {
	splitter.word.WriteRune(character)
	splitter.inWord = true
}

func (splitter *commandSplitter) endWord() {
	if splitter.inWord {
		splitter.words = append(splitter.words, splitter.word.String())
	}
	splitter.dropWord()
}

// dropWord forgets the word being read: the 2 of 2>&1.
func (splitter *commandSplitter) dropWord() {
	splitter.word.Reset()
	splitter.inWord = false
}

func (splitter *commandSplitter) endCommand() {
	splitter.endWord()
	if len(splitter.words) > 0 {
		splitter.commands = append(splitter.commands, splitter.words)
		splitter.words = nil
	}
}

// addQuoted reads the quoted text that opens at index, and answers the index
// of the quote that closes it.
func (splitter *commandSplitter) addQuoted(text []rune, index int) int {
	quote := text[index]
	splitter.inWord = true
	for index++; index < len(text) && text[index] != quote; index++ {
		if quote == '"' && text[index] == '\\' && index+1 < len(text) {
			index++
		}
		splitter.add(text[index])
	}
	return index
}

// lastBefore answers the index of the last character before the first of
// stops after index.
func lastBefore(text []rune, index int, stops string) int {
	for index+1 < len(text) && !strings.ContainsRune(stops, text[index+1]) {
		index++
	}
	return index
}

// simpleCommands splits a shell command into its simple commands, each as
// its words with the quotes taken off. It reads quotes, escapes, comments and
// the operators between commands, which is enough to tell a program that runs
// from a word that names one; it expands nothing.
func simpleCommands(command string) [][]string {
	splitter := commandSplitter{}
	text := []rune(strings.ReplaceAll(withoutHereDocuments(command), "\\\n", " "))
	nextIs := func(index int, character rune) bool { return index+1 < len(text) && text[index+1] == character }
	for index := 0; index < len(text); index++ {
		character := text[index]
		switch {
		case character == '\\' && index+1 < len(text):
			index++
			splitter.add(text[index])
		case character == '\'' || character == '"':
			index = splitter.addQuoted(text, index)
		case character == '#' && !splitter.inWord:
			index = lastBefore(text, index, "\n")
		case (character == '>' || character == '<') && nextIs(index, '&'):
			// 2>&1 is a redirection, not the end of a command.
			splitter.dropWord()
			index = lastBefore(text, index+1, " \t\n;|&)")
		case character == '&' && nextIs(index, '>'):
			splitter.endWord()
			index++
		case strings.ContainsRune("\n;|&()", character):
			splitter.endCommand()
		case character == ' ' || character == '\t':
			splitter.endWord()
		default:
			splitter.add(character)
		}
	}
	splitter.endCommand()
	return splitter.commands
}
