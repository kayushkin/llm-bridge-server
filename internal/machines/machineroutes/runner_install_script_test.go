package machineroutes

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	runnerscripts "github.com/kayushkin/llm-bridge-server/runner/scripts"
)

func getRunnerInstallScript(t *testing.T) *httptest.ResponseRecorder {
	t.Helper()
	recorder := httptest.NewRecorder()
	(&Service{}).HandleRunnerInstallScript(recorder, httptest.NewRequest(http.MethodGet, "/api/runner/install.sh", nil))
	return recorder
}

func TestRunnerInstallScriptIsTheBuiltInCopyWhenNoFileOverridesIt(t *testing.T) {
	t.Setenv("LLMBRIDGE_RUNNER_INSTALL_SCRIPT", "")
	t.Setenv("LLMBRIDGE_RUNNER_ASSETS_DIR", t.TempDir())
	recorder := getRunnerInstallScript(t)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status %d, want 200", recorder.Code)
	}
	if len(runnerscripts.InstallScript) == 0 || !bytes.Equal(recorder.Body.Bytes(), runnerscripts.InstallScript) {
		t.Fatalf("served %d bytes, want the %d built-in bytes of runner/scripts/install.sh", recorder.Body.Len(), len(runnerscripts.InstallScript))
	}
}

func TestRunnerInstallScriptInTheAssetsFolderWins(t *testing.T) {
	assets := t.TempDir()
	if err := os.WriteFile(filepath.Join(assets, "install.sh"), []byte("#!/bin/sh\necho override\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LLMBRIDGE_RUNNER_INSTALL_SCRIPT", "")
	t.Setenv("LLMBRIDGE_RUNNER_ASSETS_DIR", assets)
	recorder := getRunnerInstallScript(t)
	if got := recorder.Body.String(); got != "#!/bin/sh\necho override\n" {
		t.Fatalf("served %q, want the assets folder's install.sh", got)
	}
}
