// Package landing holds the tests of scripts/land-consolidation.sh, the
// script that lands the consolidation on a host. It has no code of its own.
package landing

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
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
	// The way back in: a stand-in make-link that asks the bridge when its
	// settings file says so, as sign-in-store's does, and logs each link.
	writeFile(t, filepath.Join(root, "bin", "sign-in-store"), `#!/bin/sh
[ "$1" = make-link ] && [ "$2" = principal_000001 ] || exit 2
settings="`+filepath.Join(root, "callers", "sign-in-store", "make-link.env")+`"
if [ -f "$settings" ] && grep -q '^SIGN_IN_STORE_MAKE_LINK_BRIDGE_URL=.' "$settings"; then path=bridge; note="made through llm-bridge-server at http://127.0.0.1:1, as principal_000001"
else path=standalone; note="made in this service's database"; fi
echo "$path" >> "`+filepath.Join(root, "sign-in-links-made")+`"
echo "sign_in_link_000007 for principal_000001, works once until 2026-12-07T00:00:00Z:"
echo "https://sign-in.example.test/signin#made-up-secret-$path"
echo "make-link: $note" >&2
`, 0o755)
	// The operator's terminal: the answer they type, then whatever the
	// script shows them.
	writeFile(t, filepath.Join(root, "terminal"), "signed-in\n", 0o600)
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
	// A rewrite of one agent job's prompt, written against the text it holds.
	writeFile(t, filepath.Join(root, "scheduler-jobs", "scheduler_job_000031.prompt.before"), madeUpPromptBefore, 0o600)
	writeFile(t, filepath.Join(root, "scheduler-jobs", "scheduler_job_000031.prompt.after"), madeUpPromptAfter, 0o600)
	writeFile(t, filepath.Join(root, "prompt-sections", "prompt_section_7.body.before"), madeUpSectionBefore, 0o600)
	writeFile(t, filepath.Join(root, "prompt-sections", "prompt_section_7.body.after"), madeUpSectionAfter, 0o600)
	writeFile(t, filepath.Join(root, "nginx", "site"), "location /api/principals/ { proxy_pass http://127.0.0.1:18314/; }\n", 0o644)
	// A repository that renders its own nginx site from the settings file
	// switch-callers writes: the stand-in installer records what it read.
	writeFile(t, filepath.Join(root, "repos", "site", "deploy", "install-site.sh"),
		"#!/bin/sh\n[ \"$1\" = install ] || exit 2\n{ pwd; cat "+filepath.Join(root, "callers", "site", "nginx-site.env")+"; } >> "+filepath.Join(root, "nginx", "site-installs")+"\n", 0o755)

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
  if [ "$1" = -c ]; then
    case "$2" in "SET ROLE "*|"SET possessions."*|"BEGIN READ ONLY"|COMMIT) ;; *) query="$2" ;; esac
    shift
  fi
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
	command.Env = append(environment, "PATH="+filepath.Join(root, "stubs")+":"+os.Getenv("PATH"),
		"LAND_CONSOLIDATION_OPERATOR_TERMINAL="+filepath.Join(root, "terminal"))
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
		"WARN   Postgres shared_buffers is 128MB; the settings file wants 2GB (configure-postgres writes it)",
		"ok     Postgres max_connections = 300",
		"WARN   the login lacks CREATEDB, BYPASSRLS, pg_signal_autovacuum_worker or pg_read_all_settings, which postgres-dump and postgres-restore-check need; configure-postgres grants them",
		"WARN   notes: 1 rows hold a NUL character; import-noteboard writes U+FFFD in its place",
		"WARN   drop-in principal-gating.conf sets LLMBRIDGE_PRINCIPAL_STORE_URL, which this build refuses; configure takes it out",
		"ok     secret LLMBRIDGE_MESSAGING_MATRIX_TOKEN comes from MATRIX_TOKEN in " + filepath.Join(root, "secrets", "multichat.env"),
		"unit file: " + filepath.Join(root, "units", "dash-test.service"),
		"nginx: " + filepath.Join(root, "nginx", "site"),
		"ok     nginx site installer " + filepath.Join(root, "repos", "site", "deploy", "install-site.sh"),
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

// configure-postgres plans the Postgres settings and the dump rights, and
// configure, which runs after the imports, no longer touches Postgres.
func TestConfigurePostgresPlansThePostgresSettingsAndConfigureDoesNot(t *testing.T) {
	requirePrograms(t, "bash", "sqlite3")
	root, settings := madeUpHost(t)
	output, err := runLanding(t, root, "configure-postgres", settings)
	if err != nil {
		t.Fatalf("configure-postgres without --yes failed: %v\n%s", err, output)
	}
	for _, want := range []string{
		"would: write 2 Postgres settings into " + filepath.Join(root, "postgres-conf", "bridge.conf") + " and restart postgresql@18-main.service",
		"would: let the Postgres login create databases and read past row-level security",
	} {
		if !strings.Contains(output, want) {
			t.Errorf("configure-postgres's plan lacks %q:\n%s", want, output)
		}
	}
	output, err = runLanding(t, root, "configure", settings)
	if err != nil {
		t.Fatalf("configure without --yes failed: %v\n%s", err, output)
	}
	if strings.Contains(output, "Postgres settings into") || strings.Contains(output, "row-level security") {
		t.Errorf("configure still plans Postgres work, which must come before the imports:\n%s", output)
	}
}

// configure-postgres restarts the cluster, so it refuses to run while the
// bridge may still hold connections.
func TestConfigurePostgresRefusesBeforeStopStandalone(t *testing.T) {
	requirePrograms(t, "bash")
	root, settings := madeUpHost(t)
	output, err := runLanding(t, root, "configure-postgres", settings, "--yes")
	if err == nil || !strings.Contains(output, "run stop-standalone first") {
		t.Fatalf("configure-postgres --yes ran before stop-standalone: %v\n%s", err, output)
	}
	if _, err := os.Stat(filepath.Join(root, "postgres-conf", "bridge.conf")); !os.IsNotExist(err) {
		t.Errorf("configure-postgres wrote the Postgres settings though it refused (stat: %v)", err)
	}
}

// The imports must run on the settings the bridge will run on, so import
// refuses until configure-postgres is done.
func TestImportRefusesBeforeConfigurePostgres(t *testing.T) {
	requirePrograms(t, "bash")
	root, settings := madeUpHost(t)
	output, err := runLanding(t, root, "import", settings, "--yes")
	if err == nil || !strings.Contains(output, "run configure-postgres first") {
		t.Fatalf("import --yes ran before configure-postgres: %v\n%s", err, output)
	}
}

// After configure-postgres, a setting the cluster does not run with means
// it lost one, and check blocks rather than warns.
func TestCheckBlocksOnAPostgresSettingLostAfterConfigurePostgres(t *testing.T) {
	requirePrograms(t, "bash", "sqlite3", "awk", "df")
	root, settings := madeUpHost(t)
	writeFile(t, filepath.Join(root, "state", "done", "configure-postgres"), "2026-12-01T00:00:00Z\n", 0o600)
	output, _ := runLanding(t, root, "check", settings)
	if !strings.Contains(output, "BLOCK  Postgres shared_buffers is 128MB, though configure-postgres wrote 2GB at 2026-12-01T00:00:00Z") {
		t.Errorf("check did not block on a lost Postgres setting:\n%s", output)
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

// onlyRecords keeps the fixture's single settings and, of its records, only
// the keys named, so a phase runs just those steps.
func onlyRecords(t *testing.T, settings string, keep ...string) {
	t.Helper()
	content, err := os.ReadFile(settings)
	if err != nil {
		t.Fatal(err)
	}
	repeatable := []string{"STORE=", "UNIT_TO_STOP=", "PAUSE_UNIT=", "BRIDGE_SETTING=", "SECRET=", "BACKGROUND_SETTING=", "SERVICE_PRINCIPAL=",
		"NARROW_SERVICE_PRINCIPAL=", "SCHEDULER_JOB_SESSION_PRINCIPAL=", "PROMPT_SECTION_REWRITE=",
		"SCHEDULER_JOB_DISABLE=", "SCHEDULER_JOB_REPLACE=", "SCHEDULER_JOB_REWRITE=", "TOOL_ROW_UPDATE=", "NGINX_REPLACE=", "DROP_IN_WRITE=", "CALLER_FILE_WRITE=", "NGINX_SITE_INSTALL=", "SIGN_IN_SWITCH=", "VERIFY_ROUTE=", "POSTGRES_SETTING=", "SCHEDULER_JOB_CREATE="}
	var lines []string
	for _, line := range strings.Split(string(content), "\n") {
		dropped := false
		for _, prefix := range repeatable {
			if strings.HasPrefix(line, prefix) && !slicesContains(keep, strings.TrimSuffix(prefix, "=")) {
				dropped = true
			}
		}
		if !dropped {
			lines = append(lines, line)
		}
	}
	writeFile(t, settings, strings.Join(lines, "\n"), 0o600)
}

func slicesContains(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}

// markStartedAndSignedInThroughBridge records that start ran and that the
// operator then signed in through the bridge, so switch-callers goes straight
// to its other steps.
func markStartedAndSignedInThroughBridge(t *testing.T, root string) {
	t.Helper()
	started := filepath.Join(root, "state", "done", "start")
	signedIn := filepath.Join(root, "state", "done", "sign-in-through-bridge")
	writeFile(t, started, "2026-11-30T00:00:00Z\n", 0o644)
	writeFile(t, signedIn, "2026-11-30T00:05:00Z\n", 0o644)
	later := time.Now()
	if err := os.Chtimes(started, later.Add(-time.Minute), later.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(signedIn, later, later); err != nil {
		t.Fatal(err)
	}
}

// permissiveStubs replaces the read-only stand-ins with ones that let the
// script change units and files, all of them under the test's own folder:
// systemctl says yes to everything, and sudo runs what it is given, except
// chown to root, which a test cannot do.
func permissiveStubs(t *testing.T, root string) {
	t.Helper()
	stubs := filepath.Join(root, "stubs")
	writeFile(t, filepath.Join(stubs, "systemctl"), "#!/bin/sh\nexit 0\n", 0o755)
	writeFile(t, filepath.Join(stubs, "sudo"), `#!/bin/sh
[ "$1" = -n ] && shift
[ "$1" = chown ] && exit 0
exec "$@"
`, 0o755)
}

func TestSwitchCallersPlansTheStoreSwitchesForDashAndHealthcheck(t *testing.T) {
	requirePrograms(t, "bash")
	root, settings := madeUpHost(t)
	output, err := runLanding(t, root, "switch-callers", settings)
	if err != nil {
		t.Fatalf("switch-callers without --yes failed: %v\n%s", err, output)
	}
	settingsFile := filepath.Join(root, "callers", "healthcheck", "settings.env")
	for _, want := range []string{
		"would: write drop-in 60-consolidation-stores.conf for dash-test.service (user) and restart it",
		"would: write " + settingsFile + " (mode 600), read by its program at its next start or run",
		"would: sign-in first: in " + filepath.Join(root, "repos", "site") + ", run deploy/install-site.sh install, which renders its nginx site from the files written above and reloads nginx",
	} {
		if !strings.Contains(output, want) {
			t.Errorf("switch-callers' plan lacks %q:\n%s", want, output)
		}
	}
	if _, err := os.Stat(settingsFile); !os.IsNotExist(err) {
		t.Errorf("switch-callers without --yes wrote %s (stat: %v)", settingsFile, err)
	}
}

// TestSwitchCallersWritesASettingsFileAndRollbackPutsBackWhatStood: the file
// is written with its mode and lines; rollback puts back the one that stood
// before, and removes one that did not exist.
func TestSwitchCallersWritesASettingsFileAndRollbackPutsBackWhatStood(t *testing.T) {
	requirePrograms(t, "bash")
	for _, existedBefore := range []bool{true, false} {
		root, settings := madeUpHost(t)
		onlyRecords(t, settings, "CALLER_FILE_WRITE")
		permissiveStubs(t, root)
		settingsFile := filepath.Join(root, "callers", "healthcheck", "settings.env")
		if existedBefore {
			writeFile(t, settingsFile, "HEALTHCHECK_STORES_BRIDGE_URL=\n", 0o644)
		}
		markStartedAndSignedInThroughBridge(t, root)
		if err := os.MkdirAll(filepath.Join(root, "state", "configuration-before", "bridge-drop-ins"), 0o700); err != nil {
			t.Fatal(err)
		}

		for run := 1; run <= 2; run++ {
			output, err := runLanding(t, root, "switch-callers", settings, "--yes")
			if err != nil {
				t.Fatalf("switch-callers --yes (run %d) failed: %v\n%s", run, err, output)
			}
		}
		written, err := os.ReadFile(settingsFile)
		if err != nil {
			t.Fatal(err)
		}
		want := "HEALTHCHECK_STORES_BRIDGE_URL=http://127.0.0.1:1\nHEALTHCHECK_STORES_BRIDGE_TOKEN_FILE=" + filepath.Join(root, "secrets", "tokens.env") + "\nHEALTHCHECK_POSTGRES_CHECKS_ENABLED=true\n"
		if string(written) != want {
			t.Errorf("existed before %v: the file holds %q, want %q", existedBefore, written, want)
		}
		if info, err := os.Stat(settingsFile); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("existed before %v: mode %v (%v), want 0600", existedBefore, info.Mode().Perm(), err)
		}

		output, err := runLanding(t, root, "rollback", settings, "--yes")
		if err != nil {
			t.Fatalf("rollback --yes failed: %v\n%s", err, output)
		}
		restored, err := os.ReadFile(settingsFile)
		if existedBefore {
			if err != nil || string(restored) != "HEALTHCHECK_STORES_BRIDGE_URL=\n" {
				t.Errorf("rollback did not put back the file that stood before: %q (%v)", restored, err)
			}
		} else if !os.IsNotExist(err) {
			t.Errorf("rollback left a file that did not exist before: %q (%v)", restored, err)
		}
	}
}

// TestSwitchCallersRendersANginxSiteAfterItsSettingsFile: the site's own
// installer runs in its repository after the settings file it reads is
// written, so the site follows the flip and a later deploy renders the same
// site; rollback runs it again after putting the file back.
func TestSwitchCallersRendersANginxSiteAfterItsSettingsFile(t *testing.T) {
	requirePrograms(t, "bash")
	root, settings := madeUpHost(t)
	onlyRecords(t, settings, "CALLER_FILE_WRITE", "NGINX_SITE_INSTALL")
	permissiveStubs(t, root)
	settingsFile := filepath.Join(root, "callers", "site", "nginx-site.env")
	writeFile(t, settingsFile, "SITE_SIGN_IN_UPSTREAM=http://127.0.0.1:18328\n", 0o600)
	markStartedAndSignedInThroughBridge(t, root)
	if err := os.MkdirAll(filepath.Join(root, "state", "configuration-before", "bridge-drop-ins"), 0o700); err != nil {
		t.Fatal(err)
	}
	installs := filepath.Join(root, "nginx", "site-installs")
	repository := filepath.Join(root, "repos", "site")

	output, err := runLanding(t, root, "switch-callers", settings, "--yes")
	if err != nil {
		t.Fatalf("switch-callers --yes failed: %v\n%s", err, output)
	}
	got, err := os.ReadFile(installs)
	if err != nil {
		t.Fatalf("the site installer did not run: %v\n%s", err, output)
	}
	if want := repository + "\nSITE_SIGN_IN_UPSTREAM=http://127.0.0.1:1/sign-in\n"; string(got) != want {
		t.Errorf("the installer read %q, want %q: it must run in its repository after the file is written", got, want)
	}

	output, err = runLanding(t, root, "rollback", settings, "--yes")
	if err != nil {
		t.Fatalf("rollback --yes failed: %v\n%s", err, output)
	}
	got, err = os.ReadFile(installs)
	if err != nil {
		t.Fatal(err)
	}
	if want := repository + "\nSITE_SIGN_IN_UPSTREAM=http://127.0.0.1:1/sign-in\n" + repository + "\nSITE_SIGN_IN_UPSTREAM=http://127.0.0.1:18328\n"; string(got) != want {
		t.Errorf("after rollback the installer has read %q, want %q", got, want)
	}
}

// The made-up job's prompt before and after its rewrite. Each ends in a
// newline, which the rewrite must keep: a job's text is compared and written
// byte for byte.
const (
	madeUpPromptBefore = "Read the todos at http://localhost:18191/api/items?tag=reading.\n"
	madeUpPromptAfter  = "Read the todos at http://127.0.0.1:1/issues/items?tag=reading with -H \"Authorization: Bearer $LLM_BRIDGE_PRINCIPAL_TOKEN\".\n"
)

// madeUpScheduler is a stand-in for the bridge's scheduler routes holding one
// job, 31, whose prompt is the text given. It records every PATCH body and
// answers 401 to a call without the made-up host's service token.
type madeUpScheduler struct {
	prompt  string
	patches []map[string]string
}

func (s *madeUpScheduler) start(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-LLM-Bridge-Service-Token") != "made-up-service-token-that-is-long-enough" {
			http.Error(w, "no service token", http.StatusUnauthorized)
			return
		}
		if r.URL.Path != "/scheduler/api/jobs/31" {
			http.NotFound(w, r)
			return
		}
		switch r.Method {
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 31, "type": "agent", "prompt": s.prompt})
		case http.MethodPatch:
			body, _ := io.ReadAll(r.Body)
			var patch map[string]string
			if err := json.Unmarshal(body, &patch); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			s.patches = append(s.patches, patch)
			s.prompt = patch["prompt"]
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 31, "prompt": s.prompt})
		default:
			http.Error(w, "method", http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

// pointAtBridge rewrites the settings file's BRIDGE_URL.
func pointAtBridge(t *testing.T, settings, url string) {
	t.Helper()
	content, err := os.ReadFile(settings)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, settings, strings.Replace(string(content), "BRIDGE_URL=http://127.0.0.1:1\n", "BRIDGE_URL="+url+"\n", 1), 0o600)
}

func TestSwitchCallersPlansAJobRewriteAndChangesNothing(t *testing.T) {
	requirePrograms(t, "bash", "jq", "curl")
	root, settings := madeUpHost(t)
	onlyRecords(t, settings, "SCHEDULER_JOB_REWRITE")
	scheduler := &madeUpScheduler{prompt: madeUpPromptBefore}
	pointAtBridge(t, settings, scheduler.start(t).URL)
	output, err := runLanding(t, root, "switch-callers", settings)
	if err != nil {
		t.Fatalf("switch-callers without --yes failed: %v\n%s", err, output)
	}
	want := "would: rewrite scheduler_job_000031's prompt (1 lines out, 1 in; diff -u " + filepath.Join(root, "scheduler-jobs", "scheduler_job_000031.prompt.before")
	if !strings.Contains(output, want) {
		t.Errorf("the plan lacks %q:\n%s", want, output)
	}
	if len(scheduler.patches) != 0 {
		t.Errorf("switch-callers without --yes patched the job: %v", scheduler.patches)
	}
}

// TestSwitchCallersRewritesAJobOnceAndKeepsItsTrailingNewline: the first run
// writes the .after text whole; the second finds it there and writes nothing.
func TestSwitchCallersRewritesAJobOnceAndKeepsItsTrailingNewline(t *testing.T) {
	requirePrograms(t, "bash", "jq", "curl")
	root, settings := madeUpHost(t)
	onlyRecords(t, settings, "SCHEDULER_JOB_REWRITE")
	permissiveStubs(t, root)
	markStartedAndSignedInThroughBridge(t, root)
	scheduler := &madeUpScheduler{prompt: madeUpPromptBefore}
	pointAtBridge(t, settings, scheduler.start(t).URL)
	for run := 1; run <= 2; run++ {
		output, err := runLanding(t, root, "switch-callers", settings, "--yes")
		if err != nil {
			t.Fatalf("switch-callers --yes (run %d) failed: %v\n%s", run, err, output)
		}
		if run == 2 && !strings.Contains(output, "holds the new prompt already") {
			t.Errorf("the second run did not see the rewrite done:\n%s", output)
		}
	}
	if len(scheduler.patches) != 1 || scheduler.patches[0]["prompt"] != madeUpPromptAfter || len(scheduler.patches[0]) != 1 {
		t.Errorf("patches %q, want one with only the prompt %q", scheduler.patches, madeUpPromptAfter)
	}
}

// TestSwitchCallersRefusesToRewriteAJobEditedSince: a job holding neither text
// was edited after its rewrite was written, so the phase stops and the job
// keeps what it holds.
func TestSwitchCallersRefusesToRewriteAJobEditedSince(t *testing.T) {
	requirePrograms(t, "bash", "jq", "curl")
	root, settings := madeUpHost(t)
	onlyRecords(t, settings, "SCHEDULER_JOB_REWRITE")
	permissiveStubs(t, root)
	markStartedAndSignedInThroughBridge(t, root)
	edited := strings.TrimSuffix(madeUpPromptBefore, "\n")
	scheduler := &madeUpScheduler{prompt: edited}
	pointAtBridge(t, settings, scheduler.start(t).URL)
	output, err := runLanding(t, root, "switch-callers", settings, "--yes")
	if err == nil {
		t.Fatalf("switch-callers --yes rewrote a job edited since:\n%s", output)
	}
	if !strings.Contains(output, "someone edited it, so it is left alone") {
		t.Errorf("the refusal does not say why:\n%s", output)
	}
	if len(scheduler.patches) != 0 || scheduler.prompt != edited {
		t.Errorf("the edited job was changed: patches %q, prompt %q", scheduler.patches, scheduler.prompt)
	}
}

// TestCheckSaysWhetherAJobStillHoldsTheTextItsRewriteWasWrittenAgainst reads
// the standalone scheduler (SCHEDULER_JOBS_URL): the same text is ok, any
// other blocks.
func TestCheckSaysWhetherAJobStillHoldsTheTextItsRewriteWasWrittenAgainst(t *testing.T) {
	requirePrograms(t, "bash", "jq", "curl")
	for _, test := range []struct {
		live, want string
	}{
		{madeUpPromptBefore, "ok     scheduler_job_000031 prompt still matches the text its rewrite was written against"},
		{madeUpPromptBefore + "one more line\n", "BLOCK  scheduler_job_000031 prompt changed since"},
	} {
		root, settings := madeUpHost(t)
		live := test.live
		standalone := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/jobs/31" {
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 31, "prompt": live})
		}))
		t.Cleanup(standalone.Close)
		content, err := os.ReadFile(settings)
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, settings, strings.Replace(string(content), "SCHEDULER_JOBS_URL=\n", "SCHEDULER_JOBS_URL="+standalone.URL+"/api/jobs\n", 1), 0o600)
		output, _ := runLanding(t, root, "check", settings)
		if !strings.Contains(output, test.want) {
			t.Errorf("live prompt %q: check lacks %q:\n%s", test.live, test.want, output)
		}
	}
}

// importOneMadeUpStore sets the made-up host up to import one store, skills,
// whose copy holds 5 seed_file_versions and 2 skills, with an importer that
// prints importerReport and a Postgres that then holds 2 of each. It runs
// `import --yes` and answers the output and the store's done record.
func importOneMadeUpStore(t *testing.T, importerReport string) (string, string) {
	t.Helper()
	requirePrograms(t, "bash", "sqlite3", "jq")
	root, settings := madeUpHost(t)
	onlyRecords(t, settings)
	content, err := os.ReadFile(settings)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, settings, string(content)+"\nSTORE=skills :: skill-store.service :: before :: import-skills :: "+
		filepath.Join(root, "data", "skill-store.db")+" ::  :: skills :: 18301 :: \n", 0o600)
	makeSQLite(t, filepath.Join(root, "backups", "skills", "skill-store.db"), "CREATE TABLE skills (id INTEGER); CREATE TABLE seed_file_versions (id INTEGER);"+
		" INSERT INTO skills VALUES (1), (2); INSERT INTO seed_file_versions VALUES (1), (2), (3), (4), (5);")
	writeFile(t, filepath.Join(root, "state", "done", "configure-postgres"), "2026-12-01T00:00:00Z\n", 0o600)
	writeFile(t, filepath.Join(root, "bin", "llm-bridge-server"), "#!/bin/sh\necho 'a line on stderr' >&2\ncat <<'REPORT'\n"+importerReport+"\nREPORT\n", 0o755)
	writeFile(t, filepath.Join(root, "stubs", "psql"), `#!/bin/sh
# Stand-in psql for a Postgres that holds the skills schema, 2 rows a table,
# behind row-level security by owner as budget's and possessions' tables are:
# a count sees them only in a read-only transaction that turned on the
# read-every-owner switches.
query="" every_owner="" read_only=""
while [ $# -gt 0 ]; do
  if [ "$1" = -c ]; then
    case "$2" in
      *"possessions.every_owner = 'on'"*"budget_store.reads_every_owner = 'on'"*) every_owner=1 ;;
      "BEGIN READ ONLY") read_only=1 ;;
      "SET ROLE "*|COMMIT) ;;
      *) query="$2" ;;
    esac
    shift
  fi
  shift
done
case "$query" in
  *to_regclass*) echo t ;;
  *nspowner*) echo skills ;;
  *"count(*)"*) if [ -n "$every_owner" ] && [ -n "$read_only" ]; then echo 2; else echo 0; fi ;;
  *) echo "stand-in psql got a query it does not know: $query" >&2; exit 1 ;;
esac
`, 0o755)
	output, err := runLanding(t, root, "import", settings, "--yes")
	if err != nil {
		t.Fatalf("import: %v\n%s", err, output)
	}
	done, err := os.ReadFile(filepath.Join(root, "state", "done", "import-skills"))
	if err != nil {
		t.Fatalf("no done record: %v\n%s", err, output)
	}
	return output, string(done)
}

// import-skills drops repeated seed file versions and says how many in its
// JSON; the count check takes those as meant, and only those.
func TestImportCountsRowsTheImporterReportsDroppingOnPurpose(t *testing.T) {
	output, done := importOneMadeUpStore(t, "{\n  \"seed_file_versions\": 2,\n  \"rows_dropped_on_purpose\": {\n    \"seed_file_versions\": 3\n  }\n}")
	if !strings.Contains(output, "= 2 + 3 the import dropped on purpose") || !strings.Contains(done, "counts equal") {
		t.Fatalf("the declared drop was not accepted (done: %s)\n%s", done, output)
	}
}

func TestImportStillFlagsRowsTheImporterDidNotReportDropping(t *testing.T) {
	for name, report := range map[string]string{
		"too few declared": "{\n  \"rows_dropped_on_purpose\": {\n    \"seed_file_versions\": 2\n  }\n}",
		"none declared":    "{\n  \"seed_file_versions\": 2\n}",
		"no JSON at all":   "imported",
	} {
		t.Run(name, func(t *testing.T) {
			output, done := importOneMadeUpStore(t, report)
			if !strings.Contains(output, "DIFFERS: 2 in Postgres") || !strings.Contains(done, "counts DIFFER") {
				t.Fatalf("a drop the importer did not account for passed (done: %s)\n%s", done, output)
			}
		})
	}
}

// configure-postgres writes the settings, restarts the cluster and reads each
// back; it is done only when Postgres runs with every one, on a first run and
// on a run after it was done before.
func TestConfigurePostgresWritesTheSettingsAndReadsThemBack(t *testing.T) {
	requirePrograms(t, "bash")
	root, settings := madeUpHost(t)
	content, err := os.ReadFile(settings)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Replace(string(content), "POSTGRES_UNIT_SCOPE=system", "POSTGRES_UNIT_SCOPE=user", 1)
	text = strings.Replace(text, "POSTGRES_GRANT_DUMP_RIGHTS=yes", "POSTGRES_GRANT_DUMP_RIGHTS=no", 1)
	writeFile(t, settings, text, 0o600)
	permissiveStubs(t, root)
	configuration := filepath.Join(root, "postgres-conf", "bridge.conf")
	// A cluster that runs with shared_buffers 2GB once the conf.d file says so.
	writeFile(t, filepath.Join(root, "stubs", "psql"), `#!/bin/sh
query=""
while [ $# -gt 0 ]; do
  if [ "$1" = -c ]; then query="$2"; shift; fi
  shift
done
case "$query" in
  "SELECT 1") echo 1 ;;
  *"current_setting('shared_buffers')"*) if grep -q "shared_buffers = '2GB'" `+configuration+` 2>/dev/null; then echo 2GB; else echo 128MB; fi ;;
  *"current_setting('max_connections')"*) echo 300 ;;
  *) echo "stand-in psql got a query it does not know: $query" >&2; exit 1 ;;
esac
`, 0o755)
	writeFile(t, filepath.Join(root, "state", "done", "stop-before"), "2026-12-01T00:00:00Z\n", 0o600)

	output, err := runLanding(t, root, "configure-postgres", settings, "--yes")
	if err != nil {
		t.Fatalf("configure-postgres --yes: %v\n%s", err, output)
	}
	written, err := os.ReadFile(configuration)
	if err != nil || !strings.Contains(string(written), "shared_buffers = '2GB'") || !strings.Contains(string(written), "max_connections = '300'") {
		t.Fatalf("the conf.d file holds %q (%v)", written, err)
	}
	if _, err := os.Stat(filepath.Join(root, "state", "done", "configure-postgres")); err != nil {
		t.Fatalf("configure-postgres is not recorded as done: %v\n%s", err, output)
	}

	// The cluster loses the setting; a second run must not pass on it.
	writeFile(t, filepath.Join(root, "stubs", "psql"), `#!/bin/sh
query=""
while [ $# -gt 0 ]; do
  if [ "$1" = -c ]; then query="$2"; shift; fi
  shift
done
case "$query" in
  "SELECT 1") echo 1 ;;
  *"current_setting('shared_buffers')"*) echo 128MB ;;
  *"current_setting('max_connections')"*) echo 300 ;;
  *) exit 1 ;;
esac
`, 0o755)
	output, err = runLanding(t, root, "configure-postgres", settings, "--yes")
	if err == nil || !strings.Contains(output, "Postgres did not take every setting") {
		t.Errorf("a second run passed though the cluster runs without a setting (err %v):\n%s", err, output)
	}
}

// A backup folder the landing has yet to create sits on the disk of its
// nearest existing parent. When that is Postgres's disk too, check must weigh
// the copies and Postgres together, not each against the same free space.
func TestCheckWeighsCopiesAndPostgresTogetherWhenTheBackupFolderIsNotMadeYet(t *testing.T) {
	requirePrograms(t, "bash", "sqlite3", "awk", "df", "stat")
	root, settings := madeUpHost(t)
	if err := os.Remove(filepath.Join(root, "backups")); err != nil {
		t.Fatal(err)
	}
	output, _ := runLanding(t, root, "check", settings)
	if !strings.Contains(output, "copies and Postgres share a disk") {
		t.Fatalf("check weighed the copies and Postgres apart though both sit on one disk:\n%s", output)
	}
}
