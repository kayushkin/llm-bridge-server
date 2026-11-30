// Package landing holds the tests of scripts/land-consolidation.sh, the
// script that lands the consolidation on a host. It has no code of its own.
package landing

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func repositoryRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot find this test's own file")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func landingScript(t *testing.T) string {
	return filepath.Join(repositoryRoot(t), "scripts", "land-consolidation.sh")
}

func requirePrograms(t *testing.T, names ...string) {
	t.Helper()
	for _, name := range names {
		if _, err := exec.LookPath(name); err != nil {
			t.Skipf("%s is not installed; this test runs the script, which needs it", name)
		}
	}
}

func writeFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func makeSQLite(t *testing.T, path, statements string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	command := exec.Command("sqlite3", path)
	command.Stdin = strings.NewReader(statements)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("sqlite3 %s: %v\n%s", path, err, output)
	}
}

// madeUpHost lays out the made-up host the fixture describes under a
// temporary folder, with stand-ins for systemctl, sudo and psql first on
// PATH, and answers the folder and the settings file.
func madeUpHost(t *testing.T) (root, settings string) {
	t.Helper()
	root = t.TempDir()
	fixture, err := os.ReadFile(filepath.Join(repositoryRoot(t), "internal", "landing", "testdata", "made-up-host.env"))
	if err != nil {
		t.Fatal(err)
	}
	settings = filepath.Join(root, "made-up-host.env")
	writeFile(t, settings, strings.ReplaceAll(string(fixture), "@ROOT@", root), 0o600)

	makeSQLite(t, filepath.Join(root, "data", "principal-store.db"), "CREATE TABLE principals (id TEXT); INSERT INTO principals VALUES ('principal_000001');")
	makeSQLite(t, filepath.Join(root, "data", "kanban-store.db"), "CREATE TABLE boards (id TEXT); INSERT INTO boards VALUES ('b');")
	// One note holds a NUL character, which import-noteboard replaces.
	makeSQLite(t, filepath.Join(root, "data", "noteboard.db"), "CREATE TABLE items (id TEXT, title TEXT, body TEXT); CREATE TABLE item_revisions (id INTEGER, title TEXT, body TEXT);"+
		" INSERT INTO items VALUES ('n1', 'a note', 'before' || char(0) || 'after'); INSERT INTO items VALUES ('n2', 'another', 'plain');")
	makeSQLite(t, filepath.Join(root, "data", "people-store.db"), "CREATE TABLE persons (id TEXT);")
	makeSQLite(t, filepath.Join(root, "data", "repo-store.db"), "CREATE TABLE repos (id INTEGER);")

	writeFile(t, filepath.Join(root, "bin", "llm-bridge-server"), "#!/bin/sh\nexit 0\n", 0o755)
	writeFile(t, filepath.Join(root, "secrets", "postgres-url"), "postgres:///bridge?host=/nowhere\n", 0o600)
	writeFile(t, filepath.Join(root, "secrets", "tokens.env"), "LLMBRIDGE_SERVICE_TOKEN=made-up-service-token-that-is-long-enough\n", 0o600)
	writeFile(t, filepath.Join(root, "secrets", "multichat.env"), "MATRIX_TOKEN=made-up-matrix-token\n", 0o600)
	if err := os.MkdirAll(filepath.Join(root, "postgres"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "backups"), 0o700); err != nil {
		t.Fatal(err)
	}
	// healthcheck still restarts noteboard, so stopping it would be undone.
	writeFile(t, filepath.Join(root, "healthcheck", "config.yaml"), "checks:\n  - name: noteboard\n    type: systemd\n    unit: noteboard\n    auto_restart: true\n", 0o644)
	// A bridge drop-in sets a variable this build no longer declares.
	writeFile(t, filepath.Join(root, "units", "llm-bridge-test.service.d", "principal-gating.conf"),
		"[Service]\nEnvironment=LLMBRIDGE_PRINCIPAL_STORE_URL=http://127.0.0.1:18314\nEnvironment=LLMBRIDGE_DISCOVERY_PRINCIPAL_ID=principal_000001\n", 0o644)
	// A caller's unit still names an absorbed port.
	writeFile(t, filepath.Join(root, "units", "dash-test.service"), "[Service]\nEnvironment=NOTEBOARD_URL=http://localhost:18191\n", 0o644)
	writeFile(t, filepath.Join(root, "nginx", "site"), "location /api/principals/ { proxy_pass http://127.0.0.1:18314/; }\n", 0o644)

	stubs := filepath.Join(root, "stubs")
	writeFile(t, filepath.Join(stubs, "systemctl"), `#!/bin/sh
# Stand-in systemctl: the made-up units exist and none runs.
[ "$1" = --user ] && shift
case "$1" in
  cat) case "$2" in principal-store.service|kanban-store.service|noteboard.service|people-store.service|repo-store.service) exit 0 ;; *) exit 1 ;; esac ;;
  is-active) echo inactive; exit 3 ;;
  *) echo "stand-in systemctl refuses $*" >&2; exit 1 ;;
esac
`, 0o755)
	writeFile(t, filepath.Join(stubs, "sudo"), `#!/bin/sh
# Stand-in sudo: read-only commands only.
[ "$1" = -n ] && shift
case "$1" in
  true|cat|test|grep) exec "$@" ;;
  *) echo "stand-in sudo refuses $*" >&2; exit 1 ;;
esac
`, 0o755)
	writeFile(t, filepath.Join(stubs, "psql"), `#!/bin/sh
# Stand-in psql for a Postgres 18 that holds nothing yet.
query=""
while [ $# -gt 0 ]; do
  if [ "$1" = -c ]; then query="$2"; shift; fi
  shift
done
case "$query" in
  *server_version_num*) echo 180007 ;;
  *rolsuper*) echo "false true" ;;
  *"current_setting('shared_buffers')"*) echo 128MB ;;
  *"current_setting('max_connections')"*) echo 300 ;;
  *rolcreatedb*) echo false ;;
  "SELECT 1") echo 1 ;;
  *information_schema.tables*) echo 0 ;;
  *) echo "stand-in psql got a query it does not know: $query" >&2; exit 1 ;;
esac
`, 0o755)
	return root, settings
}

func runLanding(t *testing.T, root string, arguments ...string) (string, error) {
	t.Helper()
	command := exec.Command("bash", append([]string{landingScript(t)}, arguments...)...)
	environment := []string{}
	for _, variable := range os.Environ() {
		if strings.HasPrefix(variable, "PATH=") || strings.HasPrefix(variable, "LLM_BRIDGE_SESSION_ID=") {
			continue
		}
		environment = append(environment, variable)
	}
	command.Env = append(environment, "PATH="+filepath.Join(root, "stubs")+":"+os.Getenv("PATH"))
	var output bytes.Buffer
	command.Stdout = &output
	command.Stderr = &output
	err := command.Run()
	return output.String(), err
}

func TestCheckReportsWhatBlocksAMadeUpHostAndChangesNothing(t *testing.T) {
	requirePrograms(t, "bash", "sqlite3", "awk", "df")
	root, settings := madeUpHost(t)
	before, err := os.ReadFile(filepath.Join(root, "units", "llm-bridge-test.service.d", "principal-gating.conf"))
	if err != nil {
		t.Fatal(err)
	}

	output, err := runLanding(t, root, "check", settings)
	if err == nil {
		t.Fatalf("check answered success on a host with blocking findings:\n%s", output)
	}
	for _, want := range []string{
		"Landing check for made-up-host, read-only",
		"ok     Postgres 180007 answers",
		"ok     the login is not a superuser and may create roles",
		"ok     principals: " + filepath.Join(root, "data", "principal-store.db"),
		"ok     people: unit people-store.service is inactive",
		"BLOCK  healthcheck still checks noteboard",
		"WARN   Postgres shared_buffers is 128MB; the settings file wants 2GB (configure writes it)",
		"ok     Postgres max_connections = 300",
		"WARN   the login may not create databases, which postgres-restore-check needs; configure grants it",
		"WARN   notes: 1 rows hold a NUL character; import-noteboard writes U+FFFD in its place",
		"WARN   drop-in principal-gating.conf sets LLMBRIDGE_PRINCIPAL_STORE_URL, which this build refuses; configure takes it out",
		"ok     secret LLMBRIDGE_MESSAGING_MATRIX_TOKEN comes from MATRIX_TOKEN in " + filepath.Join(root, "secrets", "multichat.env"),
		"unit file: " + filepath.Join(root, "units", "dash-test.service"),
		"nginx: " + filepath.Join(root, "nginx", "site"),
		"1 blocking,",
	} {
		if !strings.Contains(output, want) {
			t.Errorf("check output lacks %q:\n%s", want, output)
		}
	}
	if strings.Contains(output, "made-up-service-token") || strings.Contains(output, "made-up-matrix-token") {
		t.Errorf("check printed a secret:\n%s", output)
	}
	if _, err := os.Stat(filepath.Join(root, "state")); !os.IsNotExist(err) {
		t.Errorf("check made the state folder, and it must change nothing (stat: %v)", err)
	}
	after, err := os.ReadFile(filepath.Join(root, "units", "llm-bridge-test.service.d", "principal-gating.conf"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Error("check changed a bridge drop-in")
	}
	entries, err := os.ReadDir(filepath.Join(root, "backups"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("check wrote %d entries into the backup folder", len(entries))
	}
}

func TestCheckRefusesYes(t *testing.T) {
	requirePrograms(t, "bash")
	root, settings := madeUpHost(t)
	output, err := runLanding(t, root, "check", settings, "--yes")
	if err == nil || !strings.Contains(output, "check changes nothing and takes no --yes") {
		t.Fatalf("check --yes was not refused: %v\n%s", err, output)
	}
}

func TestAChangingPhaseWithoutYesOnlyPrintsItsPlan(t *testing.T) {
	requirePrograms(t, "bash", "sqlite3")
	root, settings := madeUpHost(t)
	output, err := runLanding(t, root, "backup", settings)
	if err != nil {
		t.Fatalf("backup without --yes failed: %v\n%s", err, output)
	}
	for _, want := range []string{
		"would: copy " + filepath.Join(root, "data", "principal-store.db"),
		"would: copy the programs deploy.sh will replace in " + filepath.Join(root, "callers"),
		"Nothing was changed. Run again with --yes",
	} {
		if !strings.Contains(output, want) {
			t.Errorf("backup's plan lacks %q:\n%s", want, output)
		}
	}
	if strings.Contains(output, filepath.Join(root, "data", "repo-store.db")) {
		t.Errorf("backup of the before group planned the after group's repo-store:\n%s", output)
	}
	entries, err := os.ReadDir(filepath.Join(root, "backups"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("backup without --yes wrote %d entries into the backup folder", len(entries))
	}
}

// configure plans the Postgres settings and the CREATEDB grant beside the
// bridge's own drop-ins.
func TestConfigurePlansThePostgresSettings(t *testing.T) {
	requirePrograms(t, "bash", "sqlite3")
	root, settings := madeUpHost(t)
	output, err := runLanding(t, root, "configure", settings)
	if err != nil {
		t.Fatalf("configure without --yes failed: %v\n%s", err, output)
	}
	for _, want := range []string{
		"would: write 2 Postgres settings into " + filepath.Join(root, "postgres-conf", "bridge.conf") + " and restart postgresql@18-main.service",
		"would: let the Postgres login create databases",
	} {
		if !strings.Contains(output, want) {
			t.Errorf("configure's plan lacks %q:\n%s", want, output)
		}
	}
}

// deploy.sh installs the job programs now; a settings file that still names
// them for switch-callers is refused by name rather than half followed.
func TestASettingsFileThatStillInstallsProgramsIsRefused(t *testing.T) {
	requirePrograms(t, "bash")
	root, settings := madeUpHost(t)
	content, err := os.ReadFile(settings)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, settings, string(content)+"\nPROGRAM_INSTALL=internal/automation/workers/autoworker/cmd/autoworker :: "+filepath.Join(root, "callers", "autoworker")+"\n", 0o600)
	output, err := runLanding(t, root, "check", settings)
	if err == nil || !strings.Contains(output, "sets PROGRAM_INSTALL, which this script no longer reads: deploy.sh builds and installs the job programs") {
		t.Fatalf("a settings file with PROGRAM_INSTALL was not refused: %v\n%s", err, output)
	}
}

func TestImportRefusesAnOwnerImportBeforePrincipals(t *testing.T) {
	requirePrograms(t, "bash")
	root, settings := madeUpHost(t)
	content, err := os.ReadFile(settings)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(content), "\n")
	var reordered []string
	var principals string
	for _, line := range lines {
		if strings.HasPrefix(line, "STORE=principals ") {
			principals = line
			continue
		}
		reordered = append(reordered, line)
		if strings.HasPrefix(line, "STORE=people ") {
			reordered = append(reordered, principals)
		}
	}
	writeFile(t, settings, strings.Join(reordered, "\n"), 0o600)
	output, err := runLanding(t, root, "import", settings)
	if err == nil || !strings.Contains(output, "import-principals must come before import-people") {
		t.Fatalf("import did not refuse the order: %v\n%s", err, output)
	}
}

// TestTheScriptIsShellcheckClean runs shellcheck when it is installed.
func TestTheScriptIsShellcheckClean(t *testing.T) {
	if _, err := exec.LookPath("shellcheck"); err != nil {
		t.Skip("shellcheck is not installed")
	}
	output, err := exec.Command("shellcheck", "-x", landingScript(t)).CombinedOutput()
	if err != nil {
		t.Fatalf("shellcheck found problems:\n%s", output)
	}
}
