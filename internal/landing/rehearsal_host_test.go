package landing

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// rehearsalHost is the made-up host as a rehearsal sees it: no standalone
// service runs on it, the bridge unit is not installed yet, and a stand-in
// systemctl records every call it gets.
func rehearsalHost(t *testing.T) (root, settings, calls string) {
	t.Helper()
	root, settings = madeUpHost(t)
	content, err := os.ReadFile(settings)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Replace(string(content), "STANDALONE_SERVICES_ON_THIS_HOST=yes", "STANDALONE_SERVICES_ON_THIS_HOST=no", 1)
	text = strings.Replace(text, "HEALTHCHECK_CONFIG="+root+"/healthcheck/config.yaml", "HEALTHCHECK_CONFIG=", 1)
	// A rehearsal host serves no site, so it names no nginx folder.
	text = strings.Replace(text, "NGINX_SITES_DIRECTORY="+root+"/nginx", "NGINX_SITES_DIRECTORY=", 1)
	writeFile(t, settings, text, 0o600)
	onlyRecords(t, settings, "STORE")
	calls = filepath.Join(root, "systemctl-calls")
	writeFile(t, filepath.Join(root, "stubs", "systemctl"), `#!/bin/sh
echo "$*" >> `+calls+`
[ "$1" = --user ] && shift
case "$1" in
  cat) exit 1 ;;
  is-active) echo inactive; exit 3 ;;
  *) exit 0 ;;
esac
`, 0o755)
	writeFile(t, filepath.Join(root, "stubs", "sudo"), "#!/bin/sh\necho \"stand-in sudo refuses $*\" >&2\nexit 1\n", 0o755)
	return root, settings, calls
}

func TestStopStandaloneOnAHostWithoutStandaloneServicesStopsNothing(t *testing.T) {
	requirePrograms(t, "bash")
	root, settings, calls := rehearsalHost(t)
	output, err := runLanding(t, root, "stop-standalone", settings, "--yes")
	if err != nil {
		t.Fatalf("stop-standalone --yes failed: %v\n%s", err, output)
	}
	for _, want := range []string{
		"no unit llm-bridge-test.service on this host yet, so no bridge to stop",
		"this host runs no standalone service (STANDALONE_SERVICES_ON_THIS_HOST=no)",
	} {
		if !strings.Contains(output, want) {
			t.Errorf("stop-standalone's output lacks %q:\n%s", want, output)
		}
	}
	recorded, _ := os.ReadFile(calls)
	for _, line := range strings.Split(strings.TrimSpace(string(recorded)), "\n") {
		if line != "" && !strings.HasPrefix(line, "--user cat ") {
			t.Errorf("stop-standalone called systemctl %q on a host with nothing to stop", line)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "state", "done", "stop-before")); err != nil {
		t.Errorf("stop-standalone did not record that it ran: %v", err)
	}
}

func TestBackupOnAHostWithoutStandaloneServicesCopiesWithoutSudo(t *testing.T) {
	requirePrograms(t, "bash", "sqlite3")
	root, settings, _ := rehearsalHost(t)
	output, err := runLanding(t, root, "backup", settings, "--yes")
	if err != nil {
		t.Fatalf("backup --yes failed: %v\n%s", err, output)
	}
	if strings.Contains(output, "stand-in sudo refuses") {
		t.Errorf("backup asked for sudo with a user-scope bridge:\n%s", output)
	}
	for _, copy := range []string{"principals/principal-store.db", "notes/noteboard.db"} {
		if _, err := os.Stat(filepath.Join(root, "backups", copy)); err != nil {
			t.Errorf("backup made no %s: %v", copy, err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "state", "configuration-before", "bridge-drop-ins", "principal-gating.conf")); err != nil {
		t.Errorf("backup kept no copy of the bridge's drop-ins: %v", err)
	}
}

// After a rollback the standalone stores write again and backup copies them
// again; an import kept from the first try is older than that copy, and the
// import phase refuses to call it done.
func TestImportRefusesAnImportOlderThanItsCopy(t *testing.T) {
	requirePrograms(t, "bash")
	root, settings, _ := rehearsalHost(t)
	onlyRecords(t, settings, "STORE")
	done := filepath.Join(root, "state", "done")
	writeFile(t, filepath.Join(done, "import-principals"), "2026-12-01T00:00:00Z took 1 s; counts equal\n", 0o600)
	writeFile(t, filepath.Join(done, "configure-postgres"), "2026-12-01T00:00:00Z\n", 0o600)
	writeFile(t, filepath.Join(done, "backup-principals-principal-store.db"), "2026-12-01T01:00:00Z 4096 bytes\n", 0o600)
	older := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(done, "import-principals"), older, older); err != nil {
		t.Fatal(err)
	}
	output, err := runLanding(t, root, "import", settings, "--yes")
	if err == nil {
		t.Fatalf("import took an import older than its copy as done:\n%s", output)
	}
	if !strings.Contains(output, "principals was imported from an earlier copy than backup holds now") {
		t.Errorf("import's refusal does not say why:\n%s", output)
	}
}

// rollback --yes forgets every backup, since the standalone stores write
// again from then on.
func TestRollbackForgetsTheCopiesBackupMade(t *testing.T) {
	requirePrograms(t, "bash")
	root, settings, _ := rehearsalHost(t)
	onlyRecords(t, settings, "STORE")
	writeFile(t, filepath.Join(root, "state", "done", "backup-principals-principal-store.db"), "2026-12-01T01:00:00Z 4096 bytes\n", 0o600)
	if err := os.MkdirAll(filepath.Join(root, "state", "configuration-before", "bridge-drop-ins"), 0o700); err != nil {
		t.Fatal(err)
	}
	output, err := runLanding(t, root, "rollback", settings, "--yes")
	if err != nil {
		t.Fatalf("rollback --yes: %v\n%s", err, output)
	}
	if _, err := os.Stat(filepath.Join(root, "state", "done", "backup-principals-principal-store.db")); !os.IsNotExist(err) {
		t.Errorf("rollback kept the backup's done record (stat: %v):\n%s", err, output)
	}
}
