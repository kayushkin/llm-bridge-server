package irreversibleactions

import (
	"fmt"
	"path"
	"regexp"
	"strings"
)

// builtInSecretPathPatterns are files that hold credentials on any machine.
// A host adds its own with Settings.SecretPathPatterns.
var builtInSecretPathPatterns = []string{
	"~/.ssh/id_*",
	"~/.claude/.credentials.json",
	"~/.codex/auth.json",
	"~/.git-credentials",
	"~/.netrc",
	"~/.pgpass",
	"~/.aws/credentials",
	"~/.docker/config.json",
	"~/.kube/config",
	"~/.config/gh/hosts.yml",
	"~/.config/gcloud/application_default_credentials.json",
	".env",
	".env.*",
	"*.pem",
	"id_rsa",
	"id_ecdsa",
	"id_ed25519",
	"/etc/shadow",
	"/etc/ssh/ssh_host_*_key",
}

// notSecretFileNames are names the patterns above catch that hold no
// credentials: public keys and the example .env a repository commits.
var notSecretFileNames = regexp.MustCompile(`(\.pub|^\.env\.(example|sample|template|dist|defaults))$`)

// secretPattern is one compiled pattern. Exactly one way of matching applies:
// below the home directory, an absolute path, or a file name anywhere.
type secretPattern struct {
	belowHome *regexp.Regexp
	absolute  *regexp.Regexp
	fileName  *regexp.Regexp
}

func compileSecretPatterns(patterns []string) ([]secretPattern, error) {
	compiled := make([]secretPattern, 0, len(patterns))
	for _, pattern := range patterns {
		expression, err := regexp.Compile("^" + globToRegexp(strings.TrimPrefix(pattern, "~/")) + "$")
		if err != nil {
			return nil, fmt.Errorf("secret path pattern %q: %w", pattern, err)
		}
		switch {
		case strings.HasPrefix(pattern, "~/"):
			compiled = append(compiled, secretPattern{belowHome: expression})
		case strings.HasPrefix(pattern, "/"):
			compiled = append(compiled, secretPattern{absolute: expression})
		case !strings.Contains(pattern, "/"):
			compiled = append(compiled, secretPattern{fileName: expression})
		default:
			return nil, fmt.Errorf("secret path pattern %q: start it with ~/ or /, or give a bare file name", pattern)
		}
	}
	return compiled, nil
}

// globToRegexp: ** spans directories, * and ? stay within one.
func globToRegexp(glob string) string {
	var expression strings.Builder
	for i := 0; i < len(glob); i++ {
		switch {
		case strings.HasPrefix(glob[i:], "**/"):
			expression.WriteString("(.*/)?")
			i += 2
		case strings.HasPrefix(glob[i:], "**"):
			expression.WriteString(".*")
			i++
		case glob[i] == '*':
			expression.WriteString("[^/]*")
		case glob[i] == '?':
			expression.WriteString("[^/]")
		default:
			expression.WriteString(regexp.QuoteMeta(glob[i : i+1]))
		}
	}
	return expression.String()
}

// isSecretPath reports whether a word from a command names a secret file. A
// word that cannot be resolved (a relative path with no known directory, a
// remote ~) is still matched by its file name, and by its ~/ form.
func (c *Classifier) isSecretPath(word, directory, home string) bool {
	if notSecretFileNames.MatchString(path.Base(word)) {
		return false
	}
	resolved, ok := resolvePath(word, directory, home)
	belowHome := ""
	switch {
	case ok && home != "" && strings.HasPrefix(resolved, strings.TrimSuffix(home, "/")+"/"):
		belowHome = strings.TrimPrefix(resolved, strings.TrimSuffix(home, "/")+"/")
	case !ok && strings.HasPrefix(word, "~/"):
		belowHome = strings.TrimPrefix(word, "~/")
	}
	for _, pattern := range c.secretPatterns {
		switch {
		case pattern.belowHome != nil && belowHome != "" && pattern.belowHome.MatchString(belowHome):
			return true
		case pattern.absolute != nil && ok && pattern.absolute.MatchString(resolved):
			return true
		case pattern.fileName != nil && pattern.fileName.MatchString(path.Base(word)):
			return true
		}
	}
	return false
}

// Commands that print what they read to the transcript.
var printingCommands = words("cat", "head", "tail", "less", "more", "bat", "batcat", "nl", "tac", "strings", "xxd", "od", "hexdump", "base64", "base32", "awk", "gawk", "mawk", "jq", "yq", "cut", "sort", "uniq", "column", "fold", "diff", "comm", "paste")

// Searches print matching lines unless told to print only counts or names.
var searchCommands = words("grep", "egrep", "fgrep", "zgrep", "rg", "ag", "ack")

var copyCommands = words("cp", "scp", "rsync", "tar", "zip", "install")

func (c *Classifier) classifySecretRead(command shellCommand, home string) []Finding {
	name := path.Base(command.argv[0])
	args := command.argv[1:]
	var rule Rule
	switch {
	case command.captured:
		return nil
	case printingCommands[name], name == "sed" && !hasOption(args, "--in-place", 'i'):
		rule = RuleSecretFilePrint
	case searchCommands[name] && !searchPrintsOnlyCountsOrNames(args):
		rule = RuleSecretFilePrint
	case copyCommands[name]:
		rule = RuleSecretFileCopy
	case name == "curl" || name == "wget" || name == "http" || name == "https":
		return c.classifySecretUpload(command, home)
	default:
		return nil
	}
	var findings []Finding
	for _, operand := range operandsOf(args, nil) {
		operand = substituteVariables(operand, command.variables)
		if c.isSecretPath(operand, command.directory, home) {
			findings = append(findings, newFinding(rule, command.line, operand))
		}
	}
	return findings
}

func searchPrintsOnlyCountsOrNames(args []string) bool {
	return hasOption(args, "--quiet", 'q') || hasOption(args, "--silent", 0) || hasOption(args, "--count", 'c') ||
		hasOption(args, "--files-with-matches", 'l') || hasOption(args, "--files-without-match", 'L') || hasOption(args, "--files", 0)
}

// classifySecretUpload finds secret files sent as a request body: curl's
// -d @file, --data-binary @file, -T file and -F name=@file, wget's
// --post-file=file, and httpie's @file.
func (c *Classifier) classifySecretUpload(command shellCommand, home string) []Finding {
	var findings []Finding
	args := command.argv[1:]
	for i, arg := range args {
		var file string
		switch {
		case (arg == "-T" || arg == "--upload-file") && i+1 < len(args):
			file = args[i+1]
		case strings.HasPrefix(arg, "--post-file=") || strings.HasPrefix(arg, "--body-file="):
			_, file, _ = strings.Cut(arg, "=")
		case strings.HasPrefix(arg, "@"):
			file = arg[1:]
		case strings.Contains(arg, "=@"):
			_, file, _ = strings.Cut(arg, "=@")
		}
		file = substituteVariables(file, command.variables)
		if file != "" && c.isSecretPath(file, command.directory, home) {
			findings = append(findings, newFinding(RuleSecretFileUpload, command.line, file))
		}
	}
	return findings
}

func (c *Classifier) classifySecretRedirects(reads []shellRead, home string) []Finding {
	var findings []Finding
	for _, read := range reads {
		if !read.captured && c.isSecretPath(read.target, read.directory, home) {
			findings = append(findings, newFinding(RuleSecretFilePrint, "< "+read.target, read.target))
		}
	}
	return findings
}

func (c *Classifier) classifyFileReadTool(filePath string, call Call) []Finding {
	if filePath == "" || !c.isSecretPath(filePath, call.CurrentDirectory, call.HomeDirectory) {
		return nil
	}
	return []Finding{newFinding(RuleSecretFileReadTool, call.ToolName+" "+filePath, filePath)}
}
