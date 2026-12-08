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

	// AtomReadRedirect is a read-side redirection source: <. Only
	// SplitIncludingReads emits it; Split leaves reads out, since they change
	// nothing on disk.
	AtomReadRedirect AtomKind = "read_redirect"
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

	// InCommandSubstitution is set when the atom runs inside $(...) or
	// backticks, so its output is captured into a word rather than printed.
	InCommandSubstitution bool `json:"in_command_substitution,omitempty"`
}

// Split parses a Bash command and returns its atoms. Order in the returned
// slice mirrors AST traversal order (roughly source order, with nested
// commands appearing after their containing call). Callers must allow only if
// every atom is allowed under the rule set.
func Split(command string) []Atom {
	return split(command, false)
}

// SplitIncludingReads is Split with one more kind of atom: an
// AtomReadRedirect for each `<` source, so a caller that cares what a command
// reads (a secret file fed to jq on stdin, say) sees it.
func SplitIncludingReads(command string) []Atom {
	return split(command, true)
}

func split(command string, includeReads bool) []Atom {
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
	syntax.Walk(file, func(n syntax.Node) bool {
		stmt, ok := n.(*syntax.Stmt)
		if !ok {
			return true
		}
		first := len(atoms)
		if call, ok := stmt.Cmd.(*syntax.CallExpr); ok {
			extractCall(call, &atoms, includeReads)
		}
		for _, r := range stmt.Redirs {
			extractRedirect(r, &atoms, includeReads)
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

func extractCall(c *syntax.CallExpr, atoms *[]Atom, includeReads bool) {
	if len(c.Args) == 0 {
		// Bare assignments without a command (FOO=bar on a line by itself)
		// don't run anything — skip.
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
			*atoms = append(*atoms, split(inner, includeReads)...)
		}
	}
	// eval joins its args and runs them; same treatment.
	if argv[0] == "eval" && len(argv) > 1 {
		*atoms = append(*atoms, split(strings.Join(argv[1:], " "), includeReads)...)
	}
}

func extractRedirect(r *syntax.Redirect, atoms *[]Atom, includeReads bool) {
	op := r.Op.String()
	kind := AtomRedirect
	switch {
	case isWriteOp(r.Op):
	case includeReads && r.Op == syntax.RdrIn:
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
		b.WriteString(flattenPart(p))
	}
	return b.String()
}

func flattenPart(p syntax.WordPart) string {
	switch x := p.(type) {
	case *syntax.Lit:
		return x.Value
	case *syntax.SglQuoted:
		return x.Value
	case *syntax.DblQuoted:
		var b strings.Builder
		for _, inner := range x.Parts {
			b.WriteString(flattenPart(inner))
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
// 2026-12-08 only a bare "-c" was read here, so the script inside a "-lc"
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
