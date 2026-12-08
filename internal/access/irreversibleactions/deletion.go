package irreversibleactions

import (
	"path"
	"strings"
)

// resolvePath turns a word from a command into an absolute path: ~ and $HOME
// become home, a relative path joins directory, and a glob is cut back to the
// directory it lists (glob reports that it was one). It fails for a word
// holding any other expansion, or when the home or directory it needs is
// unknown.
func resolvePath(word, directory, home string) (resolved string, ok bool) {
	resolved, _, ok = resolvePathOrGlob(word, directory, home)
	return resolved, ok
}

func resolvePathOrGlob(word, directory, home string) (resolved string, glob, ok bool) {
	switch {
	case word == "~" || strings.HasPrefix(word, "~/"):
		if home == "" {
			return "", false, false
		}
		word = home + word[1:]
	case word == "$HOME" || strings.HasPrefix(word, "$HOME/"):
		if home == "" {
			return "", false, false
		}
		word = home + strings.TrimPrefix(word, "$HOME")
	}
	if word == "" || strings.ContainsAny(word, "$`") || strings.HasPrefix(word, "~") {
		return "", false, false
	}
	if i := strings.IndexAny(word, "*?[{"); i >= 0 {
		glob = true
		word = word[:strings.LastIndex(word[:i], "/")+1]
		if word == "" {
			word = "."
		}
	}
	if !path.IsAbs(word) {
		if directory == "" {
			return "", false, false
		}
		word = path.Join(directory, word)
	}
	return path.Clean(word), glob, true
}

// isWithin reports whether p is root or below it.
func isWithin(p, root string) bool {
	return p == root || root == "/" || strings.HasPrefix(p, strings.TrimSuffix(root, "/")+"/")
}

// judgeDeletion says which rule, if any, deleting target falls under. A glob
// deletes what its directory holds, so it is judged as the inside of that
// directory.
func judgeDeletion(target, directory string, call Call, remote, fromInput bool) (Rule, string, bool) {
	if fromInput {
		return RuleDeleteTargetUnknown, target, true
	}
	home := call.HomeDirectory
	if remote {
		// On another machine only an absolute path can be judged, and only
		// against the disposable directories: its working tree is not known.
		directory, home = "", ""
	}
	resolved, glob, ok := resolvePathOrGlob(target, directory, home)
	if !ok {
		return RuleDeleteTargetUnknown, target, true
	}
	if isDisposable(resolved, glob, call.DisposableDirectories) {
		return "", resolved, false
	}
	if remote || len(call.WorkingDirectories) == 0 {
		return RuleDeleteTargetUnknown, resolved, true
	}
	return judgeAgainstWorkingDirectories(resolved, glob, call.WorkingDirectories)
}

// judgeAgainstWorkingDirectories finds a delete of a working directory, or
// of a directory holding one, before it lets a delete inside another pass.
func judgeAgainstWorkingDirectories(resolved string, glob bool, workingDirectories []string) (Rule, string, bool) {
	inside := false
	for _, directory := range workingDirectories {
		directory = path.Clean(directory)
		if isWithin(directory, resolved) && (!glob || resolved == directory) {
			return RuleDeleteWorkingTreeRoot, resolved, true
		}
		inside = inside || isWithin(resolved, directory)
	}
	if inside {
		return "", resolved, false
	}
	return RuleDeleteOutsideWorkingTree, resolved, true
}

// isDisposable reports whether a delete of resolved loses nothing: it lies
// inside a disposable directory, or is a glob over one's contents. Deleting
// the directory itself is not disposable.
func isDisposable(resolved string, glob bool, disposableDirectories []string) bool {
	for _, disposable := range disposableDirectories {
		if isWithin(resolved, disposable) && (glob || resolved != path.Clean(disposable)) {
			return true
		}
	}
	return false
}

var shredOptionsWithValue = words("-n", "-s", "--iterations", "--size", "--random-source")

// deletionTargets returns what a command deletes, and whether it deletes at
// all. A find without -delete or -exec rm, or an rsync without --delete,
// deletes nothing.
func deletionTargets(command shellCommand) ([]string, bool) {
	args := command.argv[1:]
	switch path.Base(command.argv[0]) {
	case "rm", "unlink":
		return operandsOf(args, nil), true
	case "shred":
		return operandsOf(args, shredOptionsWithValue), true
	case "find":
		return findDeletionTargets(args)
	case "rsync":
		return rsyncDeletionTargets(args)
	}
	return nil, false
}

// findDeletionTargets returns find's starting points when its expression
// deletes: -delete, or -exec/-execdir/-ok running rm, unlink or shred.
func findDeletionTargets(args []string) ([]string, bool) {
	var starts []string
	expression := len(args)
	for i, arg := range args {
		if strings.HasPrefix(arg, "-") || arg == "(" || arg == "!" || arg == "," {
			expression = i
			break
		}
		starts = append(starts, arg)
	}
	deletes := false
	for i := expression; i < len(args); i++ {
		switch args[i] {
		case "-delete":
			deletes = true
		case "-exec", "-execdir", "-ok", "-okdir":
			if i+1 < len(args) {
				switch path.Base(args[i+1]) {
				case "rm", "unlink", "shred":
					deletes = true
				}
			}
		}
	}
	if !deletes {
		return nil, false
	}
	if len(starts) == 0 {
		starts = []string{"."}
	}
	return starts, true
}

var rsyncOptionsWithValue = words("-e", "--rsh", "--exclude", "--include", "--filter", "-f", "--exclude-from", "--include-from", "--files-from", "--log-file", "--partial-dir", "--temp-dir", "-T", "--chmod", "--chown", "--rsync-path", "--password-file", "--backup-dir", "--suffix", "--max-size", "--min-size", "--bwlimit", "--timeout", "--port", "--compare-dest", "--copy-dest", "--link-dest")

// rsyncDeletionTargets returns the destination of an rsync that deletes there
// (--delete and its kin), and the sources of one that removes them after
// copying (--remove-source-files).
func rsyncDeletionTargets(args []string) ([]string, bool) {
	deletesAtDestination := false
	for _, arg := range args {
		if strings.HasPrefix(arg, "--delete") || arg == "--del" {
			deletesAtDestination = true
		}
	}
	removesSources := hasOption(args, "--remove-source-files", 0)
	operands := operandsOf(args, rsyncOptionsWithValue)
	if len(operands) < 2 || (!deletesAtDestination && !removesSources) {
		return nil, false
	}
	var targets []string
	if deletesAtDestination {
		targets = append(targets, operands[len(operands)-1])
	}
	if removesSources {
		targets = append(targets, operands[:len(operands)-1]...)
	}
	return targets, true
}

func classifyDeletion(command shellCommand, call Call) []Finding {
	targets, deletes := deletionTargets(command)
	if !deletes {
		return nil
	}
	if len(targets) == 0 && command.argumentsFromInput {
		return []Finding{newFinding(RuleDeleteTargetUnknown, command.line, "")}
	}
	var findings []Finding
	for _, target := range targets {
		target = substituteVariables(target, command.variables)
		if rule, resolved, found := judgeDeletion(target, command.directory, call, command.remote || isRemoteTarget(target), command.argumentsFromInput); found {
			findings = append(findings, newFinding(rule, command.line, resolved))
		}
	}
	return findings
}

// isRemoteTarget reports an rsync or scp style host:path target.
func isRemoteTarget(target string) bool {
	host, _, found := strings.Cut(target, ":")
	return found && host != "" && !strings.Contains(host, "/")
}

// classifyPatch finds the files a Codex apply_patch deletes.
func classifyPatch(patch string, call Call) []Finding {
	var findings []Finding
	for _, line := range strings.Split(patch, "\n") {
		target, found := strings.CutPrefix(strings.TrimSpace(line), "*** Delete File:")
		if !found {
			continue
		}
		target = strings.TrimSpace(target)
		if rule, resolved, flagged := judgeDeletion(target, call.CurrentDirectory, call, false, false); flagged {
			findings = append(findings, newFinding(rule, "apply_patch delete "+target, resolved))
		}
	}
	return findings
}
