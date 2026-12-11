// Package persona renders the instruction file orchestratord hands its home
// session: the persona, agent/CLAUDE.md. It is a text/template whose store addresses come from
// StoreAddresses, which internal/config fills from the same settings that
// decide where orchestratord itself calls the stores. So the one setting that
// moves orchestratord's store calls behind llm-bridge-server,
// ORCHESTRATOR_BRIDGE_STORES_TOKEN_FILE, moves the addresses its agents are
// told to curl at the same moment. (The sweep's persona, agent/SWEEP.md, went
// on 2026-12-07, when the sweep moved into orchestratord's code.)
package persona

import (
	"bytes"
	"fmt"
	"text/template"
)

// SessionGatewayKanbanAPIURL is where a session reaches kanban-store's /api/
// routes while each store answers at its own address: the bridge gateway's
// kanban proxy, as the session's principal. The variable is the session's
// own, which llm-bridge-server gives every session it starts as a principal.
const SessionGatewayKanbanAPIURL = "$LLM_BRIDGE_GATEWAY_URL/kanban"

// SessionPrincipalAuthorization is the curl argument that sends the session's
// own principal token, with a trailing space so a template can put it
// straight before the URL.
const SessionPrincipalAuthorization = `-H "Authorization: Bearer $LLM_BRIDGE_PRINCIPAL_TOKEN" `

// StoreAddresses are the store addresses an instruction file names. Every
// URL is written out literally (http://localhost:8160/…, never
// $LLM_BRIDGE_GATEWAY_URL/…) wherever it can be, because permission rules
// match a command as written, before the shell expands a variable.
type StoreAddresses struct {
	// StoresThroughBridge is true when the stores are called through
	// llm-bridge-server, as the session's principal.
	StoresThroughBridge bool
	// TodoItemsURL lists todos (GET ?type=todo) and makes one (POST):
	// noteboard's /api/items, or the bridge's /issues/items.
	TodoItemsURL string
	// KanbanAPIURL is where kanban-store's /api/ routes are rooted for a
	// session: the gateway's kanban proxy, or the bridge's /issues.
	KanbanAPIURL string
	// ProjectStoreURL is project-store's root (/digest, /projects/…), or the
	// bridge's /projects.
	ProjectStoreURL string
	// WorkGraphURL is work-graph-store's root (/activity, /repos/{id}/graph,
	// /ref-updates), or the bridge's /git-activity.
	WorkGraphURL string
	// RepoStoreURL is repo-store's root (/repos, /repos/by-name/{name}), or
	// the bridge's /repos.
	RepoStoreURL string
	// StoreAuthorization is the curl argument a store call carries: empty
	// while each store answers at its own address with no credential, and
	// SessionPrincipalAuthorization through the bridge.
	StoreAuthorization string
}

// Render executes the instruction file text as a template over addresses. A
// file that names an address StoreAddresses does not have, or a template
// that does not parse, is an error: a session must not be handed a half
// rendered persona.
func Render(name string, text []byte, addresses StoreAddresses) ([]byte, error) {
	parsed, err := template.New(name).Option("missingkey=error").Parse(string(text))
	if err != nil {
		return nil, fmt.Errorf("parse %s as a template: %w", name, err)
	}
	var rendered bytes.Buffer
	if err := parsed.Execute(&rendered, addresses); err != nil {
		return nil, fmt.Errorf("render %s: %w", name, err)
	}
	return rendered.Bytes(), nil
}
