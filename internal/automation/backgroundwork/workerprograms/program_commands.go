package workerprograms

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// A shell job's command is recognized as a program task's only when it does
// exactly what the task's steps do: its programs, in order, are the steps'
// programs, each passed only flags its step knows, with the step's fixed
// flags present, and nothing else runs but the plumbing older jobs wrapped
// their programs in (sourcing an env file, set, cd, echo). A step the task
// gained later (newerThanShellJobs) is not looked for. So a job that does
// more than the task, or other work with the same program, stays a shell job.

// plumbingCommands are the commands an older job ran around its programs,
// which a task does not need.
var plumbingCommands = []string{"set", ".", "source", "cd", "echo", "true"}

// seedValue is one value a command passed for a setting.
type seedValue struct {
	settingKey string
	value      string
	// isList: the setting is a list, and the value one item of it.
	isList bool
	// isDate: the value is a literal date or a $(date …) substitution.
	isDate bool
}

// commandSeeds answers what command passes the task's settings, and whether
// command is the task's at all.
func (task programTask) commandSeeds(command string) ([]seedValue, bool) {
	var programSegments [][]string
	for _, words := range splitCommandSegments(command) {
		if len(words) == 0 || isPlumbing(words) {
			continue
		}
		programSegments = append(programSegments, words)
	}
	steps := slices.DeleteFunc(slices.Clone(task.steps), func(step programStep) bool { return step.newerThanShellJobs })
	if len(programSegments) != len(steps) {
		return nil, false
	}
	var seeds []seedValue
	for index, step := range steps {
		stepSeeds, matches := step.matchSegment(programSegments[index])
		if !matches {
			return nil, false
		}
		seeds = append(seeds, stepSeeds...)
	}
	return seeds, true
}

func isPlumbing(words []string) bool {
	if slices.Contains(plumbingCommands, words[0]) {
		return true
	}
	if words[0] != "export" {
		return false
	}
	for _, word := range words[1:] {
		if !strings.HasPrefix(word, "PATH=") {
			return false
		}
	}
	return true
}

// matchSegment reads one simple command as the step: its NAME=value
// assignments, then exec or nice -n N, then the program and its arguments.
func (step programStep) matchSegment(words []string) ([]seedValue, bool) {
	var seeds []seedValue
	for len(words) > 0 {
		name, value, assigns := strings.Cut(words[0], "=")
		if !assigns || !environmentVariableNamePattern.MatchString(name) {
			break
		}
		variableSeeds, known := step.matchAssignment(name, value)
		if !known {
			return nil, false
		}
		seeds = append(seeds, variableSeeds...)
		words = words[1:]
	}
	for len(words) > 0 {
		switch {
		case words[0] == "exec":
			words = words[1:]
			continue
		case words[0] == "nice" && len(words) >= 3 && words[1] == "-n":
			words = words[3:]
			continue
		}
		break
	}
	if len(words) == 0 {
		return nil, false
	}
	if step.interpreterSettingKey != "" {
		seeds = append(seeds, seedValue{settingKey: step.interpreterSettingKey, value: words[0]})
		words = words[1:]
		if len(words) < len(step.interpreterFlags) || !slices.Equal(words[:len(step.interpreterFlags)], step.interpreterFlags) {
			return nil, false
		}
		words = words[len(step.interpreterFlags):]
		if len(words) == 0 {
			return nil, false
		}
	}
	if !namesFile(words[0], step.fileName) {
		return nil, false
	}
	argumentSeeds, matches := step.matchArguments(words[1:])
	if !matches {
		return nil, false
	}
	return append(seeds, argumentSeeds...), true
}

// namesFile reports whether word runs the file: its name, or a path ending
// in it.
func namesFile(word, fileName string) bool {
	return word == fileName || strings.HasSuffix(word, "/"+fileName)
}

// matchAssignment answers what NAME=value seeds, and whether the step knows
// NAME at all.
func (step programStep) matchAssignment(name, value string) ([]seedValue, bool) {
	for _, argument := range step.arguments {
		switch argument := argument.(type) {
		case seededVariable:
			if argument.name == name {
				return []seedValue{{settingKey: argument.settingKey, value: value}}, true
			}
		case serverSettingVariable:
			if argument.name == name {
				return nil, true
			}
		case serverAddressVariable:
			if argument.name == name {
				return nil, true
			}
		case dashTokenVariable:
			if name == dashTokenVariableName {
				return nil, true
			}
		case fixedFlag, settingFlag, listSettingFlag, perItemSettingFlag, dateSettingFlag, serverSettingFlag, serverAddressFlag, positionalSetting:
			// Flags and positional arguments name no variable.
		}
	}
	return nil, false
}

// matchArguments reads the words after the program as the step's flags and
// positional arguments.
func (step programStep) matchArguments(words []string) ([]seedValue, bool) {
	var seeds []seedValue
	fixedFlagsSeen := map[string]bool{}
	positionalIndex := 0
	for index := 0; index < len(words); index++ {
		word := words[index]
		if !strings.HasPrefix(word, "-") || word == "-" {
			positional := step.positionalArguments()
			if positionalIndex >= len(positional) {
				return nil, false
			}
			seeds = append(seeds, seedValue{settingKey: positional[positionalIndex].settingKey, value: word})
			positionalIndex++
			continue
		}
		flag, inlineValue, hasInlineValue := strings.Cut(word, "=")
		argument, known := step.flagArgument(flag)
		if !known {
			return nil, false
		}
		if fixed, isFixed := argument.(fixedFlag); isFixed {
			if hasInlineValue {
				return nil, false
			}
			fixedFlagsSeen[fixed.flag] = true
			continue
		}
		value := inlineValue
		if !hasInlineValue {
			if index+1 >= len(words) {
				return nil, false
			}
			index++
			value = words[index]
		}
		switch argument := argument.(type) {
		case settingFlag:
			seeds = append(seeds, seedValue{settingKey: argument.settingKey, value: value})
		case listSettingFlag:
			seeds = append(seeds, seedValue{settingKey: argument.settingKey, value: value, isList: true})
		case perItemSettingFlag:
			seeds = append(seeds, seedValue{settingKey: argument.settingKey, value: value, isList: true})
		case dateSettingFlag:
			seeds = append(seeds, seedValue{settingKey: argument.settingKey, value: value, isDate: true})
		case serverSettingFlag, serverAddressFlag:
			// The server passes its own value; the command's is set aside.
		case fixedFlag, positionalSetting, seededVariable, serverSettingVariable, serverAddressVariable, dashTokenVariable:
			// flagArgument answers only flags, and a fixed flag ended this
			// word above.
		}
	}
	for _, argument := range step.arguments {
		if fixed, isFixed := argument.(fixedFlag); isFixed && !fixedFlagsSeen[fixed.flag] {
			return nil, false
		}
	}
	return seeds, true
}

// flagArgument answers the argument a flag names.
func (step programStep) flagArgument(flag string) (stepArgument, bool) {
	for _, argument := range step.arguments {
		var named string
		switch argument := argument.(type) {
		case fixedFlag:
			named = argument.flag
		case settingFlag:
			named = argument.flag
		case listSettingFlag:
			named = argument.flag
		case perItemSettingFlag:
			named = argument.flag
		case dateSettingFlag:
			named = argument.flag
		case serverSettingFlag:
			named = argument.flag
		case serverAddressFlag:
			named = argument.flag
		case positionalSetting, seededVariable, serverSettingVariable, serverAddressVariable, dashTokenVariable:
			// Not a flag.
		}
		if named != "" && named == flag {
			return argument, true
		}
	}
	return nil, false
}

func (step programStep) positionalArguments() []positionalSetting {
	var positional []positionalSetting
	for _, argument := range step.arguments {
		if argument, isPositional := argument.(positionalSetting); isPositional {
			positional = append(positional, argument)
		}
	}
	return positional
}

// splitCommandSegments splits a command into its simple commands, each as
// words: on ; & | ( ) and newlines outside quotes and $( ). Quote marks are
// dropped and the text inside them kept in its word; a $( ) substitution is
// kept whole, quotes and all, in the word it is part of.
func splitCommandSegments(command string) [][]string {
	var segments [][]string
	var words []string
	var word strings.Builder
	inWord := false
	endWord := func() {
		if inWord {
			words = append(words, word.String())
			word.Reset()
			inWord = false
		}
	}
	endSegment := func() {
		endWord()
		if len(words) > 0 {
			segments = append(segments, words)
			words = nil
		}
	}
	characters := []rune(command)
	var quote rune
	substitutionDepth := 0
	for index := 0; index < len(characters); index++ {
		character := characters[index]
		switch {
		case substitutionDepth > 0:
			word.WriteRune(character)
			switch character {
			case '(':
				substitutionDepth++
			case ')':
				substitutionDepth--
			}
		case quote != '\'' && character == '$' && index+1 < len(characters) && characters[index+1] == '(':
			word.WriteString("$(")
			inWord = true
			index++
			substitutionDepth = 1
		case quote != 0 && character == quote:
			quote = 0
		case quote != 0:
			word.WriteRune(character)
		case character == '\'' || character == '"':
			quote = character
			inWord = true
		case character == ' ' || character == '\t':
			endWord()
		case strings.ContainsRune(";&|()\n", character):
			endSegment()
		default:
			word.WriteRune(character)
			inWord = true
		}
	}
	endSegment()
	return segments
}

// relativeDatePattern is the $(date -d '<offset>' +%F) older commands
// computed a day with, -u or not.
var relativeDatePattern = regexp.MustCompile(`^\$\(date (?:-u )?-d ['"]?([+-]\d+ (?:day|days|week|weeks|month|months|year|years))['"]? \+%F\)$`)

var literalDatePattern = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// seededText turns what a command passed into the text a setting keeps:
// for a date, the date or the offset; for anything else, the value with a
// leading ~/ or $HOME made the home folder. Any other shell expansion is
// refused, since the server could only guess what it stood for.
func seededText(seed seedValue, homeDirectory string) (string, error) {
	if seed.isDate {
		if literalDatePattern.MatchString(seed.value) {
			return seed.value, nil
		}
		if match := relativeDatePattern.FindStringSubmatch(seed.value); match != nil {
			return match[1], nil
		}
		return "", fmt.Errorf("%s: %q is neither a date nor $(date -d '<offset>' +%%F)", seed.settingKey, seed.value)
	}
	value := seed.value
	for _, home := range []string{"$HOME", "${HOME}"} {
		if value == home || strings.HasPrefix(value, home+"/") {
			value = homeDirectory + strings.TrimPrefix(value, home)
		}
	}
	if strings.HasPrefix(value, "~/") {
		value = homeDirectory + value[1:]
	}
	if strings.ContainsAny(value, "$`") {
		return "", fmt.Errorf("%s: %q holds a shell expansion the server cannot read", seed.settingKey, seed.value)
	}
	if seed.isList && strings.Contains(value, ",") {
		return "", fmt.Errorf("%s: %q holds a comma, which a list setting cannot keep in one item", seed.settingKey, value)
	}
	if value != strings.TrimSpace(value) {
		return "", fmt.Errorf("%s: %q starts or ends with a blank, which a setting cannot keep", seed.settingKey, value)
	}
	return value, nil
}

// seedSettings keeps what the task's adopted commands passed in its
// settings. Every value is checked first and nothing is written unless all
// pass: the commands agree on each single value, every expansion is one the
// server can read, and no setting already holds something else. A setting
// already holding the same value is left alone, so a seed that runs again
// changes nothing.
func (programs *Programs) seedSettings(task programTask, commands []string) error {
	if programs.dependencies.Settings == nil {
		return errors.New("this server has no settings registry to keep the arguments in")
	}
	collected, problems := collectSeeds(task, commands, programs.dependencies.HomeDirectory)
	current := programs.settingValues()
	var toSet []string
	for _, key := range collected.order {
		value := collected.value(key)
		held := current[key]
		switch held {
		case value:
		case "":
			toSet = append(toSet, key, value)
		default:
			problems = append(problems, fmt.Sprintf("%s holds %q, and the commands pass %q; empty it or make it match, and the next start takes the jobs over", key, held, value))
		}
	}
	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "; "))
	}
	for index := 0; index < len(toSet); index += 2 {
		if err := programs.dependencies.Settings.Set(toSet[index], toSet[index+1]); err != nil {
			return fmt.Errorf("keep %s = %q: %w", toSet[index], toSet[index+1], err)
		}
	}
	return nil
}

// collectedSeeds is what a task's commands pass, by setting key, in the
// order the keys first appear.
type collectedSeeds struct {
	order  []string
	single map[string]string
	lists  map[string][]string
}

// value is the text a setting would hold: its one value, or its list
// joined by commas.
func (collected collectedSeeds) value(key string) string {
	if value, isSingle := collected.single[key]; isSingle {
		return value
	}
	return strings.Join(collected.lists[key], ",")
}

// collectSeeds reads every command's values, and says which commands the
// task cannot read and which values disagree or cannot be read.
func collectSeeds(task programTask, commands []string, homeDirectory string) (collectedSeeds, []string) {
	collected := collectedSeeds{single: map[string]string{}, lists: map[string][]string{}}
	var problems []string
	for _, command := range commands {
		seeds, matches := task.commandSeeds(command)
		if !matches {
			problems = append(problems, fmt.Sprintf("the command %q is not one the task can read", command))
			continue
		}
		for _, seed := range seeds {
			text, err := seededText(seed, homeDirectory)
			if err != nil {
				problems = append(problems, err.Error())
				continue
			}
			if problem := collected.add(seed, text); problem != "" {
				problems = append(problems, problem)
			}
		}
	}
	return collected, problems
}

// add keeps one value, and says when it disagrees with one kept before.
func (collected *collectedSeeds) add(seed seedValue, text string) string {
	_, seenSingle := collected.single[seed.settingKey]
	_, seenList := collected.lists[seed.settingKey]
	if !seenSingle && !seenList {
		collected.order = append(collected.order, seed.settingKey)
	}
	if seed.isList {
		if !slices.Contains(collected.lists[seed.settingKey], text) {
			collected.lists[seed.settingKey] = append(collected.lists[seed.settingKey], text)
		}
		return ""
	}
	if earlier, seen := collected.single[seed.settingKey]; seen && earlier != text {
		return fmt.Sprintf("%s: the commands pass both %q and %q", seed.settingKey, earlier, text)
	}
	collected.single[seed.settingKey] = text
	return ""
}

// settingValues answers the text of every setting in force, by key; a secret
// reads as empty.
func (programs *Programs) settingValues() map[string]string {
	values := map[string]string{}
	for _, setting := range programs.dependencies.Settings.Describe().Settings {
		values[setting.Key] = setting.Value
	}
	return values
}
