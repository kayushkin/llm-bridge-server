package persona

import (
	"strings"
	"testing"
)

var testAddresses = Addresses{
	BridgeURL:              "http://localhost:8160",
	HomeSessionPrincipalID: "principal_000001",
	HomeSessionDirectory:   "/srv/orchestrator/home-session",
	ChangelogPath:          "/srv/orchestrator/changelog.md",
}

func TestThePersonaNamesEveryRouteThroughTheServerWithTheSessionsToken(t *testing.T) {
	rendered, err := Render(testAddresses)
	if err != nil {
		t.Fatal(err)
	}
	text := string(rendered)
	if strings.Contains(text, "{{") || strings.Contains(text, "<no value>") {
		t.Fatalf("the persona rendered with template text left in it:\n%s", text)
	}
	for _, want := range []string{
		`curl -s -X POST -H "Authorization: Bearer $LLM_BRIDGE_PRINCIPAL_TOKEN" "http://localhost:8160/orchestrator/leftovers/leftover_000001/dismiss"`,
		`curl -s -H "Authorization: Bearer $LLM_BRIDGE_PRINCIPAL_TOKEN" "http://localhost:8160/orchestrator/agent-summary?format=text&per_category=100"`,
		`curl -s -X POST -H "Authorization: Bearer $LLM_BRIDGE_PRINCIPAL_TOKEN" "http://localhost:8160/orchestrator/remarks"`,
		`curl -s -H "Authorization: Bearer $LLM_BRIDGE_PRINCIPAL_TOKEN" "http://localhost:8160/orchestrator/brief?format=text"`,
		`curl -s -H "Authorization: Bearer $LLM_BRIDGE_PRINCIPAL_TOKEN" "http://localhost:8160/orchestrator/config"`,
		`curl -s -H "Authorization: Bearer $LLM_BRIDGE_PRINCIPAL_TOKEN" "http://localhost:8160/issues/items?type=todo&status=open&exclude_tag=autoworker&sort=priority&limit=50"`,
		`curl -s -H "Authorization: Bearer $LLM_BRIDGE_PRINCIPAL_TOKEN" "http://localhost:8160/issues/boards"`,
		`curl -s -H "Authorization: Bearer $LLM_BRIDGE_PRINCIPAL_TOKEN" "http://localhost:8160/projects/digest"`,
		`curl -s -H "Authorization: Bearer $LLM_BRIDGE_PRINCIPAL_TOKEN" "http://localhost:8160/git-activity/activity?format=text"`,
		`curl -s -H "Authorization: Bearer $LLM_BRIDGE_PRINCIPAL_TOKEN" "http://localhost:8160/repos/repos/by-name/<name>"`,
		"(`principal_000001`)",
		"`/srv/orchestrator/home-session`",
		"`/srv/orchestrator/changelog.md`",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the persona does not say %s", want)
		}
	}
	// A curl that names no token would be refused: every route here needs one.
	for number, line := range strings.Split(text, "\n") {
		if strings.Contains(line, "curl ") && strings.Contains(line, "http://localhost:8160") && !strings.Contains(line, "Authorization: Bearer $LLM_BRIDGE_PRINCIPAL_TOKEN") {
			t.Errorf("line %d calls the server with no token: %s", number+1, line)
		}
	}
	for _, standalone := range []string{":8310", ":8191", ":8305", ":8306", ":8319", ":8320", "$LLM_BRIDGE_GATEWAY_URL"} {
		if strings.Contains(text, standalone) {
			t.Errorf("the persona names %s, an address outside the server", standalone)
		}
	}
}

func TestAnEmptyAddressIsRefused(t *testing.T) {
	addresses := testAddresses
	addresses.ChangelogPath = ""
	if _, err := Render(addresses); err == nil {
		t.Fatal("a persona with no changelog path was rendered")
	}
	addresses = testAddresses
	addresses.BridgeURL = "http://localhost:8160/"
	if _, err := Render(addresses); err == nil {
		t.Fatal("a bridge address ending in a slash was taken")
	}
}
