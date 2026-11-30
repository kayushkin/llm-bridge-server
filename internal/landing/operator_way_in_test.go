package landing

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The operator must never be locked out: each step that cuts a way in first
// shows a sign-in link on the operator's terminal and waits for signed-in.

const (
	standaloneLinkSecret = "made-up-secret-standalone"
	bridgeLinkSecret     = "made-up-secret-bridge"
)

// answerOnTerminal sets what the operator types at the next question.
func answerOnTerminal(t *testing.T, root, answer string) {
	t.Helper()
	writeFile(t, filepath.Join(root, "terminal"), answer+"\n", 0o600)
}

func readText(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(content)
}

// recordingSystemctl stands in for systemctl, logging every call.
func recordingSystemctl(t *testing.T, root string) string {
	t.Helper()
	log := filepath.Join(root, "systemctl-calls")
	writeFile(t, filepath.Join(root, "stubs", "systemctl"), "#!/bin/sh\necho \"$*\" >> "+log+"\nexit 0\n", 0o755)
	return log
}

func expectNoLinkIn(t *testing.T, output string) {
	t.Helper()
	for _, secret := range []string{standaloneLinkSecret, bridgeLinkSecret, "sign-in.example.test/signin#"} {
		if strings.Contains(output, secret) {
			t.Fatalf("the link reached standard output, which may be logged:\n%s", output)
		}
	}
}

func TestStopStandaloneHasTheOperatorSignInThroughTodaysPathBeforeStoppingAnything(t *testing.T) {
	requirePrograms(t, "bash")
	for _, answer := range []string{"yes", "signed-in"} {
		root, settings := madeUpHost(t)
		permissiveStubs(t, root)
		calls := recordingSystemctl(t, root)
		writeFile(t, filepath.Join(root, "healthcheck", "config.yaml"), "checks: []\n", 0o644)
		answerOnTerminal(t, root, answer)

		output, err := runLanding(t, root, "stop-standalone", settings, "--yes")
		expectNoLinkIn(t, output)
		if made := readText(t, filepath.Join(root, "sign-in-links-made")); made != "standalone\n" {
			t.Fatalf("answer %q: links made %q, want one through the standalone path\n%s", answer, made, output)
		}
		if !strings.Contains(readText(t, filepath.Join(root, "terminal")), standaloneLinkSecret) {
			t.Fatalf("answer %q: the link was not shown on the operator's terminal", answer)
		}
		if answer != "signed-in" {
			if err == nil {
				t.Fatalf("stop-standalone went on after the operator typed %q:\n%s", answer, output)
			}
			if stopped := readText(t, calls); stopped != "" {
				t.Fatalf("stop-standalone stopped units before the operator signed in: %q", stopped)
			}
			continue
		}
		if err != nil {
			t.Fatalf("stop-standalone --yes failed: %v\n%s", err, output)
		}
		if !strings.Contains(readText(t, calls), "stop llm-bridge-test.service") {
			t.Fatalf("stop-standalone did not go on to stop the bridge: %q\n%s", readText(t, calls), output)
		}
		for _, done := range []string{"sign-in-through-standalone", "stop-before"} {
			if _, err := os.Stat(filepath.Join(root, "state", "done", done)); err != nil {
				t.Errorf("no done/%s: %v", done, err)
			}
		}
	}
}

func TestStopStandaloneWithoutYesOnlyPlansTheSignIn(t *testing.T) {
	requirePrograms(t, "bash")
	root, settings := madeUpHost(t)
	writeFile(t, filepath.Join(root, "healthcheck", "config.yaml"), "checks: []\n", 0o644)
	output, err := runLanding(t, root, "stop-standalone", settings)
	if err != nil {
		t.Fatalf("stop-standalone without --yes failed: %v\n%s", err, output)
	}
	if !strings.Contains(output, "would: make a sign-in link through today's path and wait for the operator to sign in with it and type signed-in") {
		t.Fatalf("the plan lacks the sign-in step:\n%s", output)
	}
	if made := readText(t, filepath.Join(root, "sign-in-links-made")); made != "" {
		t.Fatalf("a plan made a link: %q", made)
	}
}

// switch-callers switches sign-in first, then waits for the operator to sign
// in through the bridge, and changes nothing else until they do; rollback
// puts the standalone path back and ends with a sign-in through it.
func TestSwitchCallersSwitchesSignInFirstAndWaitsForTheOperator(t *testing.T) {
	requirePrograms(t, "bash")
	root, settings := madeUpHost(t)
	onlyRecords(t, settings, "SIGN_IN_SWITCH", "CALLER_FILE_WRITE", "NGINX_SITE_INSTALL", "DROP_IN_WRITE")
	permissiveStubs(t, root)
	writeFile(t, filepath.Join(root, "state", "done", "start"), "2026-11-30T00:00:00Z\n", 0o644)
	if err := os.MkdirAll(filepath.Join(root, "state", "configuration-before", "bridge-drop-ins"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(root, "callers", "site", "nginx-site.env"), "SITE_SIGN_IN_UPSTREAM=http://127.0.0.1:18328\n", 0o600)
	makeLinkSettings := filepath.Join(root, "callers", "sign-in-store", "make-link.env")
	healthcheckSettings := filepath.Join(root, "callers", "healthcheck", "settings.env")
	dashSignIn := filepath.Join(root, "units", "dash-test.service.d", "50-consolidation.conf")
	dashStores := filepath.Join(root, "units", "dash-test.service.d", "60-consolidation-stores.conf")
	installs := filepath.Join(root, "nginx", "site-installs")

	answerOnTerminal(t, root, "it does not work")
	output, err := runLanding(t, root, "switch-callers", settings, "--yes")
	expectNoLinkIn(t, output)
	if err == nil {
		t.Fatalf("switch-callers went on without the operator signing in:\n%s", output)
	}
	if !strings.Contains(readText(t, makeLinkSettings), "SIGN_IN_STORE_MAKE_LINK_BRIDGE_URL=http://127.0.0.1:1") ||
		!strings.Contains(readText(t, dashSignIn), "SIGN_IN_STORE_URL=http://127.0.0.1:1/sign-in") ||
		!strings.Contains(readText(t, installs), "SITE_SIGN_IN_UPSTREAM=http://127.0.0.1:1/sign-in") {
		t.Fatalf("the sign-in callers were not switched first:\n%s", output)
	}
	if readText(t, healthcheckSettings) != "" || readText(t, dashStores) != "" {
		t.Fatalf("switch-callers changed other callers before the operator signed in:\n%s", output)
	}
	if made := readText(t, filepath.Join(root, "sign-in-links-made")); made != "bridge\n" {
		t.Fatalf("links made %q, want one through the bridge", made)
	}
	if !strings.Contains(readText(t, filepath.Join(root, "terminal")), bridgeLinkSecret) {
		t.Fatal("the bridge's link was not shown on the operator's terminal")
	}

	answerOnTerminal(t, root, "signed-in")
	output, err = runLanding(t, root, "switch-callers", settings, "--yes")
	expectNoLinkIn(t, output)
	if err != nil {
		t.Fatalf("switch-callers --yes failed after the operator signed in: %v\n%s", err, output)
	}
	if readText(t, healthcheckSettings) == "" || readText(t, dashStores) == "" {
		t.Fatalf("switch-callers did not go on to the other callers:\n%s", output)
	}
	if count := strings.Count(readText(t, installs), "SITE_SIGN_IN_UPSTREAM=http://127.0.0.1:1/sign-in"); count != 2 {
		t.Fatalf("the site was rendered %d times over two runs, want once each: sign-in's switch is not run twice in one run", count)
	}

	answerOnTerminal(t, root, "signed-in")
	output, err = runLanding(t, root, "rollback", settings, "--yes")
	expectNoLinkIn(t, output)
	if err != nil {
		t.Fatalf("rollback --yes failed: %v\n%s", err, output)
	}
	if _, err := os.Stat(makeLinkSettings); !os.IsNotExist(err) {
		t.Fatalf("rollback left the sign-in link command pointed at the bridge (%v)", err)
	}
	if !strings.HasSuffix(readText(t, installs), "SITE_SIGN_IN_UPSTREAM=http://127.0.0.1:18328\n") {
		t.Fatalf("rollback did not render the site from the standalone upstream again: %q", readText(t, installs))
	}
	if made := readText(t, filepath.Join(root, "sign-in-links-made")); made != "bridge\nbridge\nstandalone\n" {
		t.Fatalf("links made %q, want rollback to end with one through the standalone path", made)
	}
	for _, gone := range []string{"sign-in-callers-switched", "sign-in-through-bridge", "switch-callers"} {
		if _, err := os.Stat(filepath.Join(root, "state", "done", gone)); !os.IsNotExist(err) {
			t.Errorf("rollback left done/%s (%v)", gone, err)
		}
	}
}

// A link the old path made is no test of the new one: if the sign-in link
// command was not switched, switch-callers stops.
func TestSwitchCallersRefusesALinkTheOldPathMade(t *testing.T) {
	requirePrograms(t, "bash")
	root, settings := madeUpHost(t)
	onlyRecords(t, settings, "CALLER_FILE_WRITE")
	permissiveStubs(t, root)
	writeFile(t, filepath.Join(root, "state", "done", "start"), "2026-11-30T00:00:00Z\n", 0o644)
	output, err := runLanding(t, root, "switch-callers", settings, "--yes")
	expectNoLinkIn(t, output)
	if err == nil || !strings.Contains(output, "was not made through llm-bridge-server") {
		t.Fatalf("switch-callers = %v, want a refusal of a link the old path made:\n%s", err, output)
	}
	if strings.Contains(readText(t, filepath.Join(root, "terminal")), "made-up-secret") {
		t.Fatal("the old path's link was shown to the operator as if it tested the new one")
	}
	if readText(t, filepath.Join(root, "callers", "healthcheck", "settings.env")) != "" {
		t.Fatal("switch-callers went on after the refusal")
	}
}

func TestCheckBlocksWhenNoLinkCouldBeMadeThroughTheBridge(t *testing.T) {
	requirePrograms(t, "bash", "sqlite3", "awk", "df")
	root, settings := madeUpHost(t)
	output, _ := runLanding(t, root, "check", settings)
	for _, want := range []string{
		"ok     SIGN_IN_LINK_COMMAND runs " + filepath.Join(root, "bin", "sign-in-store"),
		"ok     sign-in switches first: drop-in :: user :: dash-test.service :: 50-consolidation.conf",
		"ok     a sign-in caller file points the sign-in link command at the bridge",
	} {
		if !strings.Contains(output, want) {
			t.Errorf("check lacks %q:\n%s", want, output)
		}
	}

	root, settings = madeUpHost(t)
	content := strings.ReplaceAll(readText(t, settings), "SIGN_IN_SWITCH=caller-file :: "+filepath.Join(root, "callers", "sign-in-store", "make-link.env")+"\n", "")
	content = strings.ReplaceAll(content, "SIGN_IN_SWITCH=nginx-site :: "+filepath.Join(root, "repos", "site"), "SIGN_IN_SWITCH=nginx-site :: "+filepath.Join(root, "repos", "elsewhere"))
	writeFile(t, settings, content, 0o600)
	output, _ = runLanding(t, root, "check", settings)
	for _, want := range []string{
		"BLOCK  no SIGN_IN_SWITCH caller file sets SIGN_IN_STORE_MAKE_LINK_BRIDGE_URL",
		"BLOCK  SIGN_IN_SWITCH 'nginx-site :: " + filepath.Join(root, "repos", "elsewhere") + "' names no",
	} {
		if !strings.Contains(output, want) {
			t.Errorf("check lacks %q:\n%s", want, output)
		}
	}
}

func TestASettingsFileWithoutASignInLinkCommandIsRefused(t *testing.T) {
	requirePrograms(t, "bash")
	root, settings := madeUpHost(t)
	var kept []string
	for _, line := range strings.Split(readText(t, settings), "\n") {
		if !strings.HasPrefix(line, "SIGN_IN_LINK_COMMAND=") {
			kept = append(kept, line)
		}
	}
	writeFile(t, settings, strings.Join(kept, "\n"), 0o600)
	output, err := runLanding(t, root, "check", settings)
	if err == nil || !strings.Contains(output, "does not set SIGN_IN_LINK_COMMAND") {
		t.Fatalf("check = %v, want a refusal naming SIGN_IN_LINK_COMMAND:\n%s", err, output)
	}
}

func TestConfirmSignInAsksAgainThroughThePathNamed(t *testing.T) {
	requirePrograms(t, "bash")
	root, settings := madeUpHost(t)
	if output, err := runLanding(t, root, "confirm-sign-in", settings, "--yes"); err == nil || !strings.Contains(output, "--through standalone or --through bridge") {
		t.Fatalf("confirm-sign-in with no path = %v:\n%s", err, output)
	}
	output, err := runLanding(t, root, "confirm-sign-in", settings, "--through", "standalone", "--yes")
	expectNoLinkIn(t, output)
	if err != nil {
		t.Fatalf("confirm-sign-in --through standalone --yes failed: %v\n%s", err, output)
	}
	if _, err := os.Stat(filepath.Join(root, "state", "done", "sign-in-through-standalone")); err != nil {
		t.Fatal(err)
	}
	// The standalone path, while the command still asks the bridge, is refused.
	writeFile(t, filepath.Join(root, "callers", "sign-in-store", "make-link.env"), "SIGN_IN_STORE_MAKE_LINK_BRIDGE_URL=http://127.0.0.1:1\n", 0o600)
	answerOnTerminal(t, root, "signed-in")
	output, err = runLanding(t, root, "confirm-sign-in", settings, "--through", "standalone", "--yes")
	if err == nil || !strings.Contains(output, "still points at the bridge") {
		t.Fatalf("confirm-sign-in through standalone with the bridge settings in place = %v:\n%s", err, output)
	}
}
