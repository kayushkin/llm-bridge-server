package sessions

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/harness"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge-server/internal/store/storetest"
	"github.com/kayushkin/llm-bridge/msg"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

type memoryStoredSettings map[string]string

func (stored memoryStoredSettings) Load() (map[string]string, error) { return stored, nil }
func (stored memoryStoredSettings) Save(key, value string) error {
	stored[key] = value
	return nil
}

func settingsForSessionFileSwitches(t *testing.T) *servicesettings.Registry {
	t.Helper()
	settings, err := config.NewSettingsRegistry(servicesettings.MapEnvironment(nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.AttachStoredValues(memoryStoredSettings{}, nil); err != nil {
		t.Fatal(err)
	}
	return settings
}

// Each harness with a switch is read while it is on, from the moment it
// changes; a harness with none is always read.
func TestReadsSessionFilesOfFollowsEachHarnesssSwitch(t *testing.T) {
	settings := settingsForSessionFileSwitches(t)
	service := &Service{Dependencies: Dependencies{Settings: settings}}
	for _, h := range config.HarnessesWithSessionFileSwitches {
		if !service.ReadsSessionFilesOf(h) {
			t.Errorf("%s is not read by default", h)
		}
	}
	if err := settings.Set(config.SettingExternalActivityEnabled(msg.HarnessDevin), "false"); err != nil {
		t.Fatal(err)
	}
	if service.ReadsSessionFilesOf(msg.HarnessDevin) {
		t.Error("Devin is read with its switch off")
	}
	if !service.ReadsSessionFilesOf(msg.HarnessClaudeCode) {
		t.Error("switching Devin off stopped Claude Code")
	}
	if !service.ReadsSessionFilesOf(msg.HarnessHermes) {
		t.Error("Hermes, which has no switch, is not read")
	}
}

// With Codex's switch off, a discovered Codex session's history is served as
// stored and its rollout is not read: here the wrapper that would read it
// fails, and only the switched-on read reports that.
func TestCodexHistorySyncFollowsCodexsSwitch(t *testing.T) {
	bridgeStore := storetest.New(t)
	if err := bridgeStore.CreateSession(&store.Session{SessionID: "br_codex_switch", Harness: msg.HarnessCodex, HarnessSessionID: "native", Origin: msg.OriginDiscovery}); err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	wrapper := "#!/bin/sh\necho 'the rollout cannot be read' >&2\nexit 1\n"
	if err := os.WriteFile(filepath.Join(directory, msg.HarnessBinaryName(msg.HarnessCodex)), []byte(wrapper), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", directory+":"+os.Getenv("PATH"))
	settings := settingsForSessionFileSwitches(t)
	service := &Service{Dependencies: Dependencies{Settings: settings, Harness: harness.NewManager(bridgeStore, "", "", 0, nil)}}

	if err := service.syncCodexHistoryWhileReadingCodexFiles(context.Background(), "br_codex_switch"); err == nil || !strings.Contains(err.Error(), "the rollout cannot be read") {
		t.Errorf("sync with the switch on = %v, want the wrapper's failure", err)
	}
	if err := settings.Set(config.SettingExternalActivityEnabled(msg.HarnessCodex), "false"); err != nil {
		t.Fatal(err)
	}
	if err := service.syncCodexHistoryWhileReadingCodexFiles(context.Background(), "br_codex_switch"); err != nil {
		t.Errorf("sync with the switch off = %v, want nothing read", err)
	}
}
