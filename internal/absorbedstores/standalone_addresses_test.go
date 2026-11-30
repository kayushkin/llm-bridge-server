package absorbedstores

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// loopbackAddressPattern finds a loopback address with a port, as a program
// or script names a service on this host.
var loopbackAddressPattern = regexp.MustCompile(`(?:127\.0\.0\.1|localhost):([0-9]{4,5})\b`)

// filesAllowedToNameAStandalonePort are the files that may still name an
// absorbed store's standalone port, each with the ports it may name and why.
// Keep it short: a default that nothing alive reads is removed, not listed.
var filesAllowedToNameAStandalonePort = map[string]struct {
	ports  []string
	reason string
}{
	"internal/agents/tools/scripts/harness-tool-review.sh": {[]string{"8191", "8302"},
		"scheduler_job_000089 runs tool-store's own copy of this script against the standalone stores with no credential; moving it to the bridge is a landing blocker of its own (programs outside the branch), and until then its usage text names the addresses it really calls"},
	"internal/tasktracking/predictions/scripts/prediction-resolve-sweep.sh": {[]string{"8191", "8313"},
		"scheduler_job_000076 runs ~/bin/prediction-resolve-sweep against the standalone stores with no credential; moving it to the bridge is a landing blocker of its own (programs outside the branch)"},
	"internal/repositories/repos/scripts/registry-drift.sh": {[]string{"8306"},
		"comments showing how the script reads REPO_STORE_ADDR from the standalone repo-store unit when REPO_STORE_URL is unset; with that unit gone the script stops with an error naming REPO_STORE_URL"},
	"internal/repositories/repos/scripts/propose-provenance.sh": {[]string{"8306"},
		"the same comment as registry-drift.sh, on the same fallback to the standalone repo-store unit"},
	"internal/automation/scheduler/config/settings.go": {[]string{"8191"},
		"DefaultNoteboardURL belongs to the standalone scheduler daemon's settings (SettingDefinitions, Load), which only the scheduler's own tests read now; the in-process scheduler reads scheduler.notes_url. It goes when that config is removed"},
	"internal/automation/scheduler/config/model_roles.go": {[]string{"8155"},
		"DefaultModelStoreURL belongs to the same standalone scheduler daemon settings as DefaultNoteboardURL, read only by tests"},
}

// repositoryRoot is the folder holding go.mod.
func repositoryRoot(t *testing.T) string {
	directory, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(directory, "go.mod")); err == nil {
			return directory
		}
		parent := filepath.Dir(directory)
		if parent == directory {
			t.Fatal("no go.mod above the test's folder")
		}
		directory = parent
	}
}

// TestNoCallerNamesAnAbsorbedStoresStandaloneAddress holds every Go file and
// shell script in the repo, tests aside, to the stores this server absorbed:
// each answers under the bridge's address now, with a credential, so a
// program that still names 127.0.0.1:PORT or localhost:PORT for one of them
// calls a port that answers nothing after the landing. Comments count too: a
// comment naming the old address is how the next caller learns it.
func TestNoCallerNamesAnAbsorbedStoresStandaloneAddress(t *testing.T) {
	storeByPort := map[string]string{}
	for store, port := range StandalonePortsByStore {
		if other, taken := storeByPort[port]; taken {
			t.Fatalf("port %s is listed for both %s and %s", port, other, store)
		}
		storeByPort[port] = store
	}
	root := repositoryRoot(t)
	allowedPortsSeen := map[string]map[string]bool{}
	filesRead := 0
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			switch entry.Name() {
			case ".git", "node_modules", "ui", "docs":
				return filepath.SkipDir
			}
			return nil
		}
		isGo := strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go")
		if !isGo && !strings.HasSuffix(path, ".sh") {
			return nil
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		filesRead++
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		relative = filepath.ToSlash(relative)
		if relative == "internal/absorbedstores/absorbedstores.go" {
			return nil
		}
		allowed := map[string]bool{}
		if entry, listed := filesAllowedToNameAStandalonePort[relative]; listed {
			for _, port := range entry.ports {
				allowed[port] = true
			}
		}
		for lineNumber, line := range strings.Split(string(content), "\n") {
			for _, match := range loopbackAddressPattern.FindAllStringSubmatch(line, -1) {
				store, absorbed := storeByPort[match[1]]
				if !absorbed {
					continue
				}
				if allowed[match[1]] {
					if allowedPortsSeen[relative] == nil {
						allowedPortsSeen[relative] = map[string]bool{}
					}
					allowedPortsSeen[relative][match[1]] = true
					continue
				}
				t.Errorf("%s:%d names %s, where the standalone %s answered; it answers under llm-bridge-server's address now (README route table), with a credential (internal/connectedrecords/recordsaccess for a program)",
					relative, lineNumber+1, match[0], store)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if filesRead < 1000 {
		t.Fatalf("the scan read %d files; it is not looking at the repo", filesRead)
	}
	var stale []string
	for file, entry := range filesAllowedToNameAStandalonePort {
		for _, port := range entry.ports {
			if !allowedPortsSeen[file][port] {
				stale = append(stale, file+" "+port)
			}
		}
	}
	sort.Strings(stale)
	for _, entry := range stale {
		t.Errorf("the allow-list names %s, which no longer appears there; take it off the list", entry)
	}
}
