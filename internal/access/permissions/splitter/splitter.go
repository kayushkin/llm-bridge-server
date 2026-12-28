// Package splitter parses a Bash command line into a flat list of atoms — one
// per discrete command invocation or write redirection — so a permission rule
// engine can evaluate each piece independently.
//
// The splitter is a security boundary. Anything it fails to extract becomes
// invisible to the rule engine, so the design errs toward over-reporting:
//
//   - Every CallExpr in the AST emits one Call atom (including those nested
//     inside command substitutions, process substitutions, control flow,
//     subshells, and function bodies).
//   - Every write-side redirection emits one Redirect atom with the target
//     path (best-effort flattened).
//   - bash/sh/zsh/ksh/dash/ash with -c "<string>" recursively splits the
//     string. eval <args> joins and recursively splits.
//   - Parse failures collapse to a single Unparseable atom, which the rule
//     engine treats as ask (never silently allow).
//
// Word flattening replaces non-literal expansions (variables, command
// substitutions, arithmetic, process substitutions) with placeholders so a
// rule like ^rm\b can't be evaded by quoting the literal command — but the
// real rm inside a $() will still appear as its own Call atom regardless.
package splitter

import (
	"path"
	"strconv"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// AtomKind identifies the shape of an atom emitted by Split.
type AtomKind string

const (
	// AtomCall is a single command invocation: argv[0] is the command,
	// argv[1:] are arguments. Embedded expansions are flattened to
	// placeholder text ("$VAR", "$(...)", etc.).
	AtomCall AtomKind = "call"

	// AtomRedirect is a write-side redirection target: > >> >| &> &>>.
	// Read redirections (<, <<, <<<) are not emitted — they don't mutate.
	AtomRedirect AtomKind = "redirect"

	// AtomUnparseable is the catch-all for parser failures. Rule engines
	// should treat this as "ask" — never silently allow.
	AtomUnparseable AtomKind = "unparseable"

	// AtomReadRedirect is a read-side redirection source: <. Only SplitWith
	// with Reads emits it; Split leaves reads out, since they change nothing
	// on disk.
	AtomReadRedirect AtomKind = "read_redirect"

	// AtomAssignment is NAME=value on a statement that runs no command, as
	// in `dir=$(mktemp -d)`. Only SplitWith with Assignments emits it.
	AtomAssignment AtomKind = "assignment"
)

// Atom is one discrete piece of a Bash command line. Multiple atoms can
// originate from a single Split call when the input chains, pipes, redirects,
// or substitutes commands.
type Atom struct {
	Kind AtomKind `json:"kind"`

	// Argv and Line populate AtomCall.
	Argv []string `json:"argv,omitempty"`
	Line string   `json:"line,omitempty"`

	// Op and Target populate AtomRedirect.
	Op     string `json:"op,omitempty"`
	Target string `json:"target,omitempty"`

	// Original and Reason populate AtomUnparseable.
	Original string `json:"original,omitempty"`
	Reason   string `json:"reason,omitempty"`

	// Name, Value and SubstitutedArgv populate AtomAssignment. Value is the
	// flattened word. SubstitutedArgv is the argv of the one command a value
	// of exactly $(command) runs, so a caller can tell $(mktemp) apart.
	Name            string   `json:"name,omitempty"`
	Value           string   `json:"value,omitempty"`
	SubstitutedArgv []string `json:"substituted_argv,omitempty"`

	// InCommandSubstitution is set when the atom runs inside $(...) or
	// backticks, so its output is captured into a word rather than printed.
	InCommandSubstitution bool `json:"in_command_substitution,omitempty"`

	// Subshell names the subshell the atom runs in, so a caller that follows
	// cd knows where its effect ends: "" for the shell of the line itself,
	// "2" for the second subshell in it, "2/3" for one inside that. Only
	// SplitWith with Subshells sets it.
	Subshell string `json:"subshell,omitempty"`
}

// Options name the atoms a caller wants beside the calls and write
// redirects Split reports.
type Options struct {
	// Reads adds an AtomReadRedirect for each `<` source, for a caller that
	// cares what a command reads (a secret file fed to jq on stdin, say).
	Reads bool
	// Assignments adds an AtomAssignment for each NAME=value statement that
	// runs no command, for a caller that follows a path through a variable.
	Assignments bool
	// Subshells sets Subshell on each atom inside ( ... ), $( ... ),
	// <( ... ) or a script given to a shell with -c.
	Subshells bool
}

// Split parses a Bash command and returns its atoms. Order in the returned
// slice mirrors AST traversal order (roughly source order, with nested
// commands appearing after their containing call). Callers must allow only if
// every atom is allowed under the rule set.
func Split(command string) []Atom {
	return split(command, Options{}, &subshellNames{})
}

// SplitWith is Split with the extra atoms options ask for.
func SplitWith(command string, options Options) []Atom {
	return split(command, options, &subshellNames{})
}

// subshellNames gives each subshell of a command line its name. One is shared
// by a line and the scripts nested in it, so no two subshells share a name.
type subshellNames struct {
	// current is the subshell being read; "" is the line's own shell.
	current string
	opened  int
}

// open enters a new subshell and returns the function that leaves it.
func (names *subshellNames) open() func() {
	outer := names.current
	names.opened++
	names.current = strconv.Itoa(names.opened)
	if outer != "" {
		names.current = outer + "/" + names.current
	}
	return func() { names.current = outer }
}

func startsSubshell(node syntax.Node) bool {
	switch node.(type) {
	case *syntax.Subshell, *syntax.CmdSubst, *syntax.ProcSubst:
		return true
	}
	return false
}

func split(command string, options Options, names *subshellNames) []Atom {
	parser := syntax.NewParser()
	file, err := parser.Parse(strings.NewReader(command), "")
	if err != nil {
		return []Atom{{
			Kind:     AtomUnparseable,
			Original: command,
			Reason:   err.Error(),
		}}
	}
	substituted := statementsInCommandSubstitutions(file)
	var atoms []Atom
	// Walk calls back with nil when it leaves a node, so leaving holds what
	// to do then for each node it is inside.
	var leaving []func()
	syntax.Walk(file, func(n syntax.Node) bool {
		if n == nil {
			leaving[len(leaving)-1]()
			leaving = leaving[:len(leaving)-1]
			return true
		}
		leave := func() {}
		if startsSubshell(n) {
			leave = names.open()
		}
		leaving = append(leaving, leave)
		stmt, ok := n.(*syntax.Stmt)
		if !ok {
			return true
		}
		first := len(atoms)
		if call, ok := stmt.Cmd.(*syntax.CallExpr); ok {
			extractCall(call, &atoms, options, names)
		}
		for _, r := range stmt.Redirs {
			extractRedirect(r, &atoms, options)
		}
		if options.Subshells {
			for i := first; i < len(atoms); i++ {
				// A script given to bash -c named its own atoms already.
				if atoms[i].Subshell == "" {
					atoms[i].Subshell = names.current
				}
			}
		}
		if substituted[stmt] {
			for i := first; i < len(atoms); i++ {
				atoms[i].InCommandSubstitution = true
			}
		}
		// Returning true lets Walk descend into the statement's children
		// — that's how nested commands inside CmdSubst, ProcSubst,
		// BinaryCmd, control flow, subshells, etc. surface as their own
		// Stmt visits and emit their own atoms.
		return true
	})
	return atoms
}

// statementsInCommandSubstitutions returns every statement nested inside a
// $(...) or backtick substitution anywhere in the file.
func statementsInCommandSubstitutions(file *syntax.File) map[*syntax.Stmt]bool {
	nested := map[*syntax.Stmt]bool{}
	syntax.Walk(file, func(n syntax.Node) bool {
		substitution, ok := n.(*syntax.CmdSubst)
		if !ok {
			return true
		}
		for _, stmt := range substitution.Stmts {
			syntax.Walk(stmt, func(inner syntax.Node) bool {
				if innerStmt, ok := inner.(*syntax.Stmt); ok {
					nested[innerStmt] = true
				}
				return true
			})
		}
		return true
	})
	return nested
}

func extractCall(c *syntax.CallExpr, atoms *[]Atom, options Options, names *subshellNames) {
	if len(c.Args) == 0 {
		// Bare assignments without a command (FOO=bar on a line by itself)
		// run nothing; report them only to a caller that asked.
		if options.Assignments {
			extractAssignments(c.Assigns, atoms)
		}
		return
	}
	argv := make([]string, 0, len(c.Args))
	for _, w := range c.Args {
		argv = append(argv, flattenWord(w))
	}
	*atoms = append(*atoms, Atom{
		Kind: AtomCall,
		Argv: argv,
		Line: strings.Join(argv, " "),
	})

	// Nested invocations: bash -c, sh -c, etc. carry a string argument that
	// is itself a script. Re-parse it so anything inside is a first-class
	// atom too.
	if isShell(argv[0]) {
		if inner := dashCArg(argv); inner != "" {
			leave := names.open()
			*atoms = append(*atoms, split(inner, options, names)...)
			leave()
		}
	}
	// eval joins its args and runs them; same treatment.
	if argv[0] == "eval" && len(argv) > 1 {
		*atoms = append(*atoms, split(strings.Join(argv[1:], " "), options, names)...)
	}
}

func extractAssignments(assigns []*syntax.Assign, atoms *[]Atom) {
	for _, assign := range assigns {
		if assign.Name == nil || assign.Array != nil || assign.Index != nil {
			continue
		}
		*atoms = append(*atoms, Atom{
			Kind:            AtomAssignment,
			Name:            assign.Name.Value,
			Value:           flattenWord(assign.Value),
			SubstitutedArgv: substitutedArgv(assign.Value),
		})
	}
}

// substitutedArgv returns the argv of the one command a word of exactly
// $(command) or "$(command)" runs, or nil for any other word.
func substitutedArgv(word *syntax.Word) []string {
	if word == nil || len(word.Parts) != 1 {
		return nil
	}
	part := word.Parts[0]
	if quoted, ok := part.(*syntax.DblQuoted); ok && len(quoted.Parts) == 1 {
		part = quoted.Parts[0]
	}
	substitution, ok := part.(*syntax.CmdSubst)
	if !ok || len(substitution.Stmts) != 1 {
		return nil
	}
	call, ok := substitution.Stmts[0].Cmd.(*syntax.CallExpr)
	if !ok || len(call.Args) == 0 {
		return nil
	}
	argv := make([]string, 0, len(call.Args))
	for _, argument := range call.Args {
		argv = append(argv, flattenWord(argument))
	}
	return argv
}

func extractRedirect(r *syntax.Redirect, atoms *[]Atom, options Options) {
	op := r.Op.String()
	kind := AtomRedirect
	switch {
	case isWriteOp(r.Op):
	case options.Reads && r.Op == syntax.RdrIn:
		kind = AtomReadRedirect
	default:
		return
	}
	target := flattenWord(r.Word)
	if target == "" {
		return
	}
	*atoms = append(*atoms, Atom{
		Kind:   kind,
		Op:     op,
		Target: target,
	})
}

// flattenWord renders a Word as a single string with literal text preserved
// and expansions replaced by placeholders. This is intentionally lossy: the
// real expanded value is not knowable at parse time, but the placeholder
// preserves enough shape for regex matching.
func flattenWord(w *syntax.Word) string {
	if w == nil {
		return ""
	}
	var b strings.Builder
	for _, p := range w.Parts {
		b.WriteString(flattenPart(p, false))
	}
	return b.String()
}

func flattenPart(p syntax.WordPart, inDoubleQuotes bool) string {
	switch x := p.(type) {
	case *syntax.Lit:
		return unescapeLiteral(x.Value, inDoubleQuotes)
	case *syntax.SglQuoted:
		return x.Value
	case *syntax.DblQuoted:
		var b strings.Builder
		for _, inner := range x.Parts {
			b.WriteString(flattenPart(inner, true))
		}
		return b.String()
	case *syntax.ParamExp:
		return "$" + paramName(x)
	case *syntax.CmdSubst:
		return "$(...)"
	case *syntax.ArithmExp:
		return "$((...))"
	case *syntax.ProcSubst:
		if x.Op == syntax.CmdIn {
			return "<(...)"
		}
		return ">(...)"
	case *syntax.ExtGlob:
		return ""
	}
	return ""
}

// unescapeLiteral removes the backslashes the shell removes: before any
// character outside quotes, and before $ ` " \ inside double quotes; a
// backslash before a newline joins the lines. The parser keeps them in a
// literal's value, and until 2026-12-07 they reached the atoms, so a script
// Codex quoted as "...\"..." re-parsed with a stray quote and was unparseable.
func unescapeLiteral(value string, inDoubleQuotes bool) string {
	if !strings.Contains(value, `\`) {
		return value
	}
	var b strings.Builder
	for i := 0; i < len(value); i++ {
		if value[i] != '\\' || i+1 == len(value) {
			b.WriteByte(value[i])
			continue
		}
		next := value[i+1]
		switch {
		case next == '\n':
			i++
		case !inDoubleQuotes || strings.IndexByte("$`\"\\", next) >= 0:
			b.WriteByte(next)
			i++
		default:
			b.WriteByte('\\')
		}
	}
	return b.String()
}

func paramName(p *syntax.ParamExp) string {
	if p == nil || p.Param == nil {
		return "?"
	}
	return p.Param.Value
}

func isWriteOp(op syntax.RedirOperator) bool {
	switch op {
	case syntax.RdrOut, syntax.AppOut, syntax.ClbOut, syntax.RdrAll, syntax.AppAll:
		return true
	}
	return false
}

var shellNames = map[string]bool{
	"bash": true, "sh": true, "zsh": true, "ksh": true, "dash": true, "ash": true,
}

func isShell(name string) bool {
	return shellNames[path.Base(name)]
}

// dashCArg returns the script a shell runs with -c, if any: the argument
// after "-c" or after a cluster of short options that holds c ("-lc", "-ec",
// "-euc"). Codex runs every command as `/bin/bash -lc "<script>"`, and until
// 2026-12-07 only a bare "-c" was read here, so the script inside a "-lc"
// reached no rule at all.
func dashCArg(argv []string) string {
	for i, a := range argv {
		if i == 0 || i+1 >= len(argv) {
			continue
		}
		if a == "-c" || isShortOptionClusterHoldingC(a) {
			return argv[i+1]
		}
	}
	return ""
}

func isShortOptionClusterHoldingC(word string) bool {
	if len(word) < 3 || word[0] != '-' || word[1] == '-' {
		return false
	}
	for _, r := range word[1:] {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') {
			return false
		}
	}
	return strings.ContainsRune(word[1:], 'c')
}
