//go:build ruleguard

// Rules golangci-lint's ruleguard checks (.golangci.yml, gocritic). The
// "ruleguard" build tag keeps this file out of builds; go.mod requires the
// dsl package because ruleguard resolves its import through this module.
// Each message says what to write instead.
package rules

import "github.com/quasilyte/go-ruleguard/dsl"

func mapStringAnyLiteral(m dsl.Matcher) {
	m.Match(`map[string]any{$*_}`, `map[string]interface{}{$*_}`).
		Report(`map[string]any literal: declare a named struct with json tags, so the shape is typed and a misspelled key fails to compile`)
}

func handRolledMethodCheck(m dsl.Matcher) {
	m.Match(`$r.Method != $_`, `$r.Method == $_`, `switch $r.Method { $*_ }`).
		Where(m["r"].Type.Is(`*http.Request`)).
		Report(`checking r.Method by hand: register one handler per method with a pattern such as "POST /cards/{id}/notes", and the mux answers 405 itself`)
}
