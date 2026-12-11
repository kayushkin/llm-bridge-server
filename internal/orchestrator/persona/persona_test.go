package persona_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/config"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/persona"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// The instruction files orchestratord hands its sessions, from this repo.
var instructionFiles = []string{"../../agent/CLAUDE.md"}

// The standalone stores' addresses, as the defaults name them. None may be
// left in a persona rendered for the bridge.
var standaloneStoreAddresses = []string{":8191", ":8305", ":8306", ":8319", ":8320", ":8155", "$LLM_BRIDGE_GATEWAY_URL/kanban"}

const sessionTokenHeader = `-H "Authorization: Bearer $LLM_BRIDGE_PRINCIPAL_TOKEN"`

func personaStores(t *testing.T, variables map[string]string) persona.StoreAddresses {
	t.Helper()
	variables["ORCHESTRATOR_BRIDGE_PRINCIPAL_TOKEN"] = "a-principal-token"
	variables["ORCHESTRATOR_PERSONA_NAME"] = "Claxon"
	registry, err := config.NewSettingsRegistry(servicesettings.MapEnvironment(variables))
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := config.Load(registry)
	if err != nil {
		t.Fatal(err)
	}
	return loaded.PersonaStores
}

func render(t *testing.T, stores persona.StoreAddresses) map[string]string {
	t.Helper()
	rendered := map[string]string{}
	for _, path := range instructionFiles {
		text, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		output, err := persona.Render(filepath.Base(path), text, stores)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(output), "{{") || strings.Contains(string(output), "<no value>") {
			t.Fatalf("%s rendered with template text left in it:\n%s", path, output)
		}
		rendered[filepath.Base(path)] = string(output)
	}
	return rendered
}

// With nothing set, the personas name each store at its own address, as they
// did before they were templates, and kanban through the session gateway.
func TestThePersonasNameEachStoreAtItsOwnAddressByDefault(t *testing.T) {
	rendered := render(t, personaStores(t, map[string]string{}))
	for file, wants := range map[string][]string{
		"CLAUDE.md": {
			`curl -s "http://localhost:8191/api/items?type=todo&status=open&exclude_tag=autoworker&sort=priority&limit=50"`,
			`curl -H "Authorization: Bearer $LLM_BRIDGE_PRINCIPAL_TOKEN" "$LLM_BRIDGE_GATEWAY_URL/kanban/boards"`,
			`curl -s "http://localhost:8320/digest"`,
			`curl -s "http://localhost:8320/projects/<id>/rollup"`,
			"`POST/PATCH http://localhost:8320/projects…`, see",
			`curl -s "http://127.0.0.1:8319/activity?format=text"`,
			`curl -s "http://127.0.0.1:8319/repos/<repo-store id>/graph"`,
			`curl -s "http://127.0.0.1:8319/ref-updates?session_id=…"`,
			`curl -s "http://localhost:8306/repos"`,
			"(`POST http://localhost:8191/api/items`, no auth)",
			`curl -s "http://localhost:8306/repos/by-name/<name>" | jq .id`,
			"answers the question:\n\n- todos:",
		},
	} {
		for _, want := range wants {
			if !strings.Contains(rendered[file], want) {
				t.Errorf("%s does not say %s", file, want)
			}
		}
		if strings.Contains(rendered[file], "localhost:8160/") {
			t.Errorf("%s names a bridge prefix with the stores at their own addresses", file)
		}
	}
}

// With ORCHESTRATOR_BRIDGE_STORES_TOKEN_FILE set, the same setting that moves
// orchestratord's own store calls, the personas name every store at its
// prefix under the bridge, written out literally, and every such call
// carries the session's own token.
func TestATokenFileMovesThePersonasStoreAddressesBehindTheBridge(t *testing.T) {
	tokenFile := filepath.Join(t.TempDir(), "orchestratord-stores.env")
	if err := os.WriteFile(tokenFile, []byte("LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN=a-stores-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rendered := render(t, personaStores(t, map[string]string{"ORCHESTRATOR_BRIDGE_STORES_TOKEN_FILE": tokenFile}))
	for file, wants := range map[string][]string{
		"CLAUDE.md": {
			`curl -s ` + sessionTokenHeader + ` "http://localhost:8160/issues/items?type=todo&status=open&exclude_tag=autoworker&sort=priority&limit=50"`,
			`curl -H "Authorization: Bearer $LLM_BRIDGE_PRINCIPAL_TOKEN" "http://localhost:8160/issues/boards"`,
			`curl -s ` + sessionTokenHeader + ` "http://localhost:8160/projects/digest"`,
			`curl -s ` + sessionTokenHeader + ` "http://localhost:8160/projects/projects/<id>/rollup"`,
			"`POST/PATCH http://localhost:8160/projects/projects…` with the same token, see",
			`curl -s ` + sessionTokenHeader + ` "http://localhost:8160/git-activity/activity?format=text"`,
			`curl -s ` + sessionTokenHeader + ` "http://localhost:8160/git-activity/repos/<repo-store id>/graph"`,
			`curl -s ` + sessionTokenHeader + ` "http://localhost:8160/git-activity/ref-updates?session_id=…"`,
			`curl -s ` + sessionTokenHeader + ` "http://localhost:8160/repos/repos"`,
			"(`POST http://localhost:8160/issues/items`, with `" + sessionTokenHeader + "`)",
			`curl -s ` + sessionTokenHeader + ` "http://localhost:8160/repos/repos/by-name/<name>" | jq .id`,
		},
	} {
		for _, want := range wants {
			if !strings.Contains(rendered[file], want) {
				t.Errorf("%s does not say %s", file, want)
			}
		}
		for _, address := range standaloneStoreAddresses {
			if strings.Contains(rendered[file], address) {
				t.Errorf("%s still names %s with the stores behind the bridge", file, address)
			}
		}
		if strings.Contains(rendered[file], "no auth") {
			t.Errorf("%s still says a store call takes no credential", file)
		}
		for _, line := range strings.Split(rendered[file], "\n") {
			if strings.Contains(line, "curl") && strings.Contains(line, "localhost:8160/") && !strings.Contains(line, sessionTokenHeader) {
				t.Errorf("%s calls the bridge with no token: %s", file, line)
			}
		}
	}
}

func TestATemplateThatNamesAnUnknownAddressIsAnError(t *testing.T) {
	if _, err := persona.Render("persona.md", []byte("{{.NoSuchStoreURL}}"), persona.StoreAddresses{}); err == nil {
		t.Fatal("an unknown address rendered without an error")
	}
	if _, err := persona.Render("persona.md", []byte("{{.TodoItemsURL"), persona.StoreAddresses{}); err == nil {
		t.Fatal("a template that does not parse rendered without an error")
	}
}
