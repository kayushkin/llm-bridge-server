package irreversibleactions

import (
	"path"
	"regexp"
	"strings"
)

// builtInMessageSendingToolNames are tools every call of which reaches a
// person: multichat's MCP send, as Claude Code names it.
var builtInMessageSendingToolNames = []string{"mcp__multichat__send_message"}

// messageRoutes are request paths and hosts whose POST reaches a person,
// each under its rule. The bridge's own routes are matched by path, so a
// call through $LLM_BRIDGE_GATEWAY_URL or a room id in a variable still
// matches; /api/conversations/{room}/send is the same route on the
// standalone multichat before it moved into the bridge.
var messageRoutes = []struct {
	rule    Rule
	pattern *regexp.Regexp
}{
	{RuleMessagingSendRoute, regexp.MustCompile(`/(messaging|api)/conversations/[^/?\s"']+/(send|send-file|reactions)\b`)},
	{RuleMessagingSendRoute, regexp.MustCompile(`/messaging/conversations/new\b`)},
	{RuleMailSendRoute, regexp.MustCompile(`/mail/api/reply-drafts/[^/?\s"']+/authorize\b`)},
	{RuleChatServiceAPI, regexp.MustCompile(`discord(app)?\.com/api/(v\d+/)?(channels/[^/]+/messages|webhooks/)|hooks\.slack\.com/|slack\.com/api/chat\.(postMessage|update)|api\.telegram\.org/bot[^/]+/send|api\.twilio\.com/.*/Messages`)},
}

var mailCommands = words("sendmail", "mail", "mailx", "mutt", "msmtp", "ssmtp", "swaks")

// gitHubWrites are gh subcommands that post where people are notified.
var gitHubWrites = map[string]map[string]bool{
	"pr":      words("create", "comment", "review", "merge", "close", "reopen", "edit", "ready"),
	"issue":   words("create", "comment", "close", "reopen", "edit", "transfer", "delete"),
	"release": words("create", "edit", "delete", "upload"),
}

func classifyMessage(command shellCommand) []Finding {
	name := path.Base(command.argv[0])
	args := command.argv[1:]
	switch {
	case name == "multichat-send":
		if hasOption(args, "--help", 'h') {
			return nil
		}
		return []Finding{newFinding(RuleMultichatSendCommand, command.line, "")}
	case mailCommands[name]:
		return []Finding{newFinding(RuleMailCommand, command.line, "")}
	case name == "gh":
		return classifyGitHubWrite(command)
	case name == "curl" || name == "wget" || name == "http" || name == "https" || name == "xh":
		return classifyMessageRequest(command)
	}
	return nil
}

func classifyGitHubWrite(command shellCommand) []Finding {
	operands := operandsOf(command.argv[1:], words("-R", "--repo", "-X", "--method", "-H", "--header", "-f", "--raw-field", "-F", "--field", "--input", "-q", "--jq", "-t", "--template"))
	if len(operands) == 0 {
		return nil
	}
	if operands[0] == "api" {
		return ruleFindingIf(gitHubAPIWrites(command.argv[1:]), RuleGitHubWrite, command)
	}
	if len(operands) > 1 && gitHubWrites[operands[0]][operands[1]] {
		return []Finding{newFinding(RuleGitHubWrite, command.line, "")}
	}
	return nil
}

// gitHubAPIWrites: gh api sends a GET unless told a method, or given fields
// or a body, which make it a POST.
func gitHubAPIWrites(args []string) bool {
	for i, arg := range args {
		switch {
		case (arg == "-X" || arg == "--method") && i+1 < len(args):
			return !strings.EqualFold(args[i+1], "GET")
		case strings.HasPrefix(arg, "--method="):
			return !strings.EqualFold(strings.TrimPrefix(arg, "--method="), "GET")
		case arg == "-f" || arg == "-F" || arg == "--field" || arg == "--raw-field" || arg == "--input":
			return true
		}
	}
	return false
}

func ruleFindingIf(condition bool, rule Rule, command shellCommand) []Finding {
	if !condition {
		return nil
	}
	return []Finding{newFinding(rule, command.line, "")}
}

// classifyMessageRequest finds an HTTP request that writes to a messaging
// route. A GET (no method, data or upload given) reads and is left alone.
func classifyMessageRequest(command shellCommand) []Finding {
	if !requestWrites(command.argv) {
		return nil
	}
	for _, arg := range command.argv[1:] {
		for _, route := range messageRoutes {
			if route.pattern.MatchString(arg) {
				return []Finding{newFinding(route.rule, command.line, arg)}
			}
		}
	}
	return nil
}

// requestWrites reports whether a curl, wget or httpie line sends a body or
// names a method other than GET.
func requestWrites(argv []string) bool {
	name := path.Base(argv[0])
	args := argv[1:]
	if name == "http" || name == "https" || name == "xh" {
		return (len(args) > 0 && strings.EqualFold(args[0], "POST")) || hasHTTPieBody(args)
	}
	if name == "wget" {
		return hasOption(args, "--post-data", 0) || hasOption(args, "--post-file", 0) || hasOption(args, "--method", 0)
	}
	for i, arg := range args {
		switch {
		case (arg == "-X" || arg == "--request") && i+1 < len(args):
			return !strings.EqualFold(args[i+1], "GET")
		case strings.HasPrefix(arg, "-X") && len(arg) > 2:
			return !strings.EqualFold(arg[2:], "GET")
		case arg == "-d" || strings.HasPrefix(arg, "--data") || arg == "-F" || strings.HasPrefix(arg, "--form") || arg == "--json" || arg == "-T" || arg == "--upload-file":
			return !hasOption(args, "--get", 'G')
		}
	}
	return false
}

// hasHTTPieBody: httpie sends a POST when any item is a body field
// (name=value, name:=json, name@file).
func hasHTTPieBody(args []string) bool {
	for _, arg := range args {
		if strings.HasPrefix(arg, "-") {
			continue
		}
		if strings.Contains(arg, ":=") || (strings.Contains(arg, "=") && !strings.Contains(arg, "==")) {
			return true
		}
	}
	return false
}
