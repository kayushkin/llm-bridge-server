package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/access/signin"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

const (
	testServiceToken  = "a-made-up-bridge-service-token"
	testAdministrator = "principal_000001"
	testGroup         = "principal_000002"
)

// fakeBridge stands in for llm-bridge-server's POST /sign-in/sign-in-links
// and records what it was sent.
type fakeBridge struct {
	server                     *httptest.Server
	tokens, actors, principals []string
}

func newFakeBridge(t *testing.T) *fakeBridge {
	t.Helper()
	bridge := &fakeBridge{}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /sign-in/sign-in-links", func(w http.ResponseWriter, r *http.Request) {
		var request signin.MakeSignInLinkRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		bridge.tokens = append(bridge.tokens, r.Header.Get("X-LLM-Bridge-Service-Token"))
		bridge.actors = append(bridge.actors, r.Header.Get("X-Principal-Id"))
		bridge.principals = append(bridge.principals, request.PrincipalID)
		if r.Header.Get("X-LLM-Bridge-Service-Token") != testServiceToken {
			http.Error(w, `{"error":{"code":"unauthorized"}}`, http.StatusUnauthorized)
			return
		}
		if request.PrincipalID == testGroup {
			http.Error(w, `{"error":{"code":"may_not_sign_in","message":"a group cannot sign in"}}`, http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(signin.MadeSignInLink{
			Link: signin.SignInLink{ID: "sign_in_link_000042", PrincipalID: request.PrincipalID, SentBy: "operator",
				MadeBy: r.Header.Get("X-Principal-Id"), CreatedAt: 1800000000, ExpiresAt: 1800604800},
			URL: "https://sign-in.example.test/signin#made-up-secret", DisplayName: "Operator",
		})
	})
	bridge.server = httptest.NewServer(mux)
	t.Cleanup(bridge.server.Close)
	return bridge
}

func writeOwnerOnlyFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func defaultSettingsFile(home string) string {
	return filepath.Join(home, ".config", "sign-in-store", "make-link.env")
}

func bridgeSettingsFile(bridgeURL, tokenFile string) string {
	return "# written by a landing\n" +
		"SIGN_IN_STORE_MAKE_LINK_BRIDGE_URL=" + bridgeURL + "\n" +
		"SIGN_IN_STORE_MAKE_LINK_BRIDGE_TOKEN_FILE=" + tokenFile + "\n" +
		"SIGN_IN_STORE_MAKE_LINK_BRIDGE_ADMINISTRATOR_PRINCIPAL_ID=" + testAdministrator + "\n"
}

// The settings file a landing writes is all make-link needs: it asks the
// bridge with the token from the token file, as the administrator the file
// names, and prints what the standalone command printed.
func TestMakeLinkAsksTheBridgeWithTheSettingsFile(t *testing.T) {
	bridge := newFakeBridge(t)
	home := t.TempDir()
	tokenFile := filepath.Join(home, "tokens.env")
	writeOwnerOnlyFile(t, tokenFile, "OTHER_TOKEN=x\nLLMBRIDGE_SERVICE_TOKEN="+testServiceToken+"\n")
	writeOwnerOnlyFile(t, defaultSettingsFile(home), bridgeSettingsFile(bridge.server.URL+"/", tokenFile))
	environment := servicesettings.MapEnvironment(map[string]string{"PATH": "/usr/bin"})

	link, address, madeBy, err := makeLinkFromCommandLine(context.Background(), environment, home, testAdministrator)
	if err != nil {
		t.Fatal(err)
	}
	if link.ID != "sign_in_link_000042" || link.MadeBy != testAdministrator || address != "https://sign-in.example.test/signin#made-up-secret" {
		t.Fatalf("link %+v address %q", link, address)
	}
	if want := madeThroughBridgeNote + " at " + bridge.server.URL + ", as " + testAdministrator; madeBy != want {
		t.Fatalf("made by %q, want %q", madeBy, want)
	}
	if len(bridge.tokens) != 1 || bridge.tokens[0] != testServiceToken || bridge.actors[0] != testAdministrator || bridge.principals[0] != testAdministrator {
		t.Fatalf("the bridge was sent tokens %d, actors %v, principals %v", len(bridge.tokens), bridge.actors, bridge.principals)
	}
	if message := signin.HostShellLinkMessage(link, address); !strings.HasPrefix(message, "sign_in_link_000042 for "+testAdministrator+", works once until ") {
		t.Fatalf("the message is %q", message)
	}

	// The bridge's refusal reaches the operator, and no link is printed.
	if _, _, _, err := makeLinkFromCommandLine(context.Background(), environment, home, testGroup); err == nil || !strings.Contains(err.Error(), "may_not_sign_in") {
		t.Fatalf("a group's link = %v, want the bridge's refusal", err)
	}
}

// With no settings file and nothing in the environment, make-link has no
// way to make a link, and says which file to write.
func TestMakeLinkWithNoSettingsRefusesAndNamesTheFile(t *testing.T) {
	home := t.TempDir()
	_, _, _, err := makeLinkFromCommandLine(context.Background(), servicesettings.MapEnvironment(nil), home, testAdministrator)
	if err == nil || !strings.Contains(err.Error(), "BRIDGE_URL is not set") || !strings.Contains(err.Error(), defaultSettingsFile(home)) {
		t.Fatalf("make-link with no settings = %v, want a refusal naming %s", err, defaultSettingsFile(home))
	}
}

func TestMakeLinkRefusesSettingsItCannotUse(t *testing.T) {
	bridge := newFakeBridge(t)
	cases := []struct {
		name        string
		file        func(home string) string
		fileMode    os.FileMode
		environment map[string]string
		want        string
	}{
		{"a file others can read", func(home string) string {
			return bridgeSettingsFile(bridge.server.URL, filepath.Join(home, "tokens.env"))
		}, 0o644, nil, "owner alone"},
		{"a token file with no token", func(home string) string {
			return bridgeSettingsFile(bridge.server.URL, filepath.Join(home, "empty.env"))
		}, 0o600, nil, "holds no LLMBRIDGE_SERVICE_TOKEN"},
		{"a variable that is not make-link's", func(string) string { return "SIGN_IN_STORE_DATA_DIR=/elsewhere\n" }, 0o600, nil, "only make-link's own"},
		{"a variable nobody declared", func(string) string { return "SIGN_IN_STORE_MAKE_LINK_BRIDGE_ADDRESS=x\n" }, 0o600, nil, "SIGN_IN_STORE_MAKE_LINK_BRIDGE_ADDRESS"},
		{"a token file without the address", func(home string) string {
			return "SIGN_IN_STORE_MAKE_LINK_BRIDGE_TOKEN_FILE=" + filepath.Join(home, "tokens.env") + "\n"
		}, 0o600, nil, "BRIDGE_URL is not set"},
		{"an address without the token file", func(string) string { return "SIGN_IN_STORE_MAKE_LINK_BRIDGE_URL=" + bridge.server.URL + "\n" }, 0o600, nil, "BRIDGE_TOKEN_FILE is not"},
		{"an administrator that is not a principal", func(home string) string {
			return strings.ReplaceAll(bridgeSettingsFile(bridge.server.URL, filepath.Join(home, "tokens.env")), testAdministrator, "operator")
		}, 0o600, nil, "not a principal id"},
		{"plain http to another host", func(home string) string {
			return bridgeSettingsFile("http://bridge.example.test", filepath.Join(home, "tokens.env"))
		}, 0o600, nil, "plain http"},
		{"a setting in both places", func(home string) string {
			return bridgeSettingsFile(bridge.server.URL, filepath.Join(home, "tokens.env"))
		}, 0o600,
			map[string]string{"SIGN_IN_STORE_MAKE_LINK_BRIDGE_URL": bridge.server.URL}, "environment sets too"},
		{"a misspelled setting in the environment", func(home string) string {
			return bridgeSettingsFile(bridge.server.URL, filepath.Join(home, "tokens.env"))
		}, 0o600,
			map[string]string{"SIGN_IN_STORE_MAKE_LINK_BRIDGE_ULR": bridge.server.URL}, "SIGN_IN_STORE_MAKE_LINK_BRIDGE_ULR"},
		{"a line that is not a setting", func(string) string { return "just words\n" }, 0o600, nil, "not KEY=value"},
		{"a setting set twice", func(string) string {
			return "SIGN_IN_STORE_MAKE_LINK_BRIDGE_URL=https://a.example.test\nSIGN_IN_STORE_MAKE_LINK_BRIDGE_URL=https://b.example.test\n"
		}, 0o600, nil, "twice"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			home := t.TempDir()
			writeOwnerOnlyFile(t, filepath.Join(home, "tokens.env"), "LLMBRIDGE_SERVICE_TOKEN="+testServiceToken+"\n")
			writeOwnerOnlyFile(t, filepath.Join(home, "empty.env"), "LLMBRIDGE_SERVICE_TOKEN=\n")
			writeOwnerOnlyFile(t, defaultSettingsFile(home), test.file(home))
			if err := os.Chmod(defaultSettingsFile(home), test.fileMode); err != nil {
				t.Fatal(err)
			}
			_, _, _, err := makeLinkFromCommandLine(context.Background(), servicesettings.MapEnvironment(test.environment), home, testAdministrator)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("make-link = %v, want an error containing %q", err, test.want)
			}
			if strings.Contains(fmt.Sprint(err), testServiceToken) {
				t.Fatal("the error carries the token")
			}
		})
	}
	if len(bridge.tokens) != 0 {
		t.Fatalf("the bridge was called %d times by settings that should have been refused", len(bridge.tokens))
	}
}

// The settings file can be named by its own variable.
func TestMakeLinkReadsTheSettingsFileItsVariableNames(t *testing.T) {
	bridge := newFakeBridge(t)
	directory := t.TempDir()
	settingsFile := filepath.Join(directory, "elsewhere.env")
	tokenFile := filepath.Join(directory, "tokens.env")
	writeOwnerOnlyFile(t, tokenFile, "LLMBRIDGE_SERVICE_TOKEN="+testServiceToken+"\n")
	writeOwnerOnlyFile(t, settingsFile, bridgeSettingsFile(bridge.server.URL, tokenFile))
	environment := servicesettings.MapEnvironment(map[string]string{makeLinkSettingsFileVariable: settingsFile})
	if _, _, madeBy, err := makeLinkFromCommandLine(context.Background(), environment, t.TempDir(), testAdministrator); err != nil || !strings.HasPrefix(madeBy, madeThroughBridgeNote) {
		t.Fatalf("make-link = %q %v, want it made through the bridge", madeBy, err)
	}
}

// A bridge that answers with a redirect gets no second call: the service
// token is a header of our own, which a followed redirect would carry along.
func TestMakeLinkFollowsNoRedirect(t *testing.T) {
	var redirectedTo []string
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirectedTo = append(redirectedTo, r.Header.Get("X-LLM-Bridge-Service-Token"))
		w.WriteHeader(http.StatusCreated)
	}))
	t.Cleanup(elsewhere.Close)
	redirecting := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(redirecting.Close)

	home := t.TempDir()
	tokenFile := filepath.Join(home, "tokens.env")
	writeOwnerOnlyFile(t, tokenFile, "LLMBRIDGE_SERVICE_TOKEN="+testServiceToken+"\n")
	writeOwnerOnlyFile(t, defaultSettingsFile(home), bridgeSettingsFile(redirecting.URL, tokenFile))
	_, _, _, err := makeLinkFromCommandLine(context.Background(), servicesettings.MapEnvironment(nil), home, testAdministrator)
	if err == nil || !strings.Contains(err.Error(), "answered 307") {
		t.Fatalf("make-link = %v, want the redirect reported as the answer", err)
	}
	if len(redirectedTo) != 0 {
		t.Fatalf("the redirect was followed %d times", len(redirectedTo))
	}
}
