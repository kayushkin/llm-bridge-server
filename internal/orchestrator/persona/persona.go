// Package persona renders the instruction file the orchestrator hands its home
// session: persona.md, a text/template written into the session's directory
// as AGENTS.md or CLAUDE.md. Every address in it comes from Addresses: the server's own
// address as a session reaches it, with the routes behind it, and the session's
// own token on every call. (The sweep's persona went on 2026-12-07, when the
// sweep moved into code.)
package persona

import (
	"bytes"
	_ "embed"
	"fmt"
	"strings"
	"text/template"

	"github.com/kayushkin/llm-bridge-server/internal/config"
)

//go:embed persona.md
var personaTemplate string

// SessionPrincipalAuthorization is the curl argument that sends the session's
// own principal token, with a trailing space so a template can put it straight
// before the URL.
const SessionPrincipalAuthorization = `-H "Authorization: Bearer $LLM_BRIDGE_PRINCIPAL_TOKEN" `

// Addresses are what the persona names that differ from one server to
// another. Every URL is written out (http://localhost:8160/…, never
// $LLM_BRIDGE_GATEWAY_URL/…), because permission rules match a command as
// written, before the shell expands a variable.
type Addresses struct {
	// BridgeURL is this server's address as a session on it reaches it, with
	// no trailing slash.
	BridgeURL string
	// HomeSessionPrincipalID is the principal the home session runs as.
	HomeSessionPrincipalID string
	// HomeSessionDirectory is the home session's working directory.
	HomeSessionDirectory string
	// ChangelogPath is the file the orchestrator keeps its changelog in.
	ChangelogPath string
}

// OrchestratorURL is where the orchestrator's own routes are rooted.
func (addresses Addresses) OrchestratorURL() string { return addresses.BridgeURL + "/orchestrator" }

func (Addresses) DefaultSessionHarness() string { return string(config.DefaultSessionHarness) }

// Authorization is the curl argument every call in the persona carries.
func (Addresses) Authorization() string { return SessionPrincipalAuthorization }

// Render executes the persona as a template over addresses. An address that
// is empty, a field the template names that Addresses does not have, or a
// template that does not parse is an error: a session must not be handed a
// half rendered persona.
func Render(addresses Addresses) ([]byte, error) {
	for name, value := range map[string]string{
		"BridgeURL": addresses.BridgeURL, "HomeSessionPrincipalID": addresses.HomeSessionPrincipalID,
		"HomeSessionDirectory": addresses.HomeSessionDirectory, "ChangelogPath": addresses.ChangelogPath,
	} {
		if strings.TrimSpace(value) == "" {
			return nil, fmt.Errorf("render the persona: %s is empty", name)
		}
	}
	if strings.HasSuffix(addresses.BridgeURL, "/") {
		return nil, fmt.Errorf("render the persona: BridgeURL %q ends in a slash", addresses.BridgeURL)
	}
	parsed, err := template.New("persona.md").Option("missingkey=error").Parse(personaTemplate)
	if err != nil {
		return nil, fmt.Errorf("parse persona.md as a template: %w", err)
	}
	var rendered bytes.Buffer
	if err := parsed.Execute(&rendered, addresses); err != nil {
		return nil, fmt.Errorf("render persona.md: %w", err)
	}
	return rendered.Bytes(), nil
}
