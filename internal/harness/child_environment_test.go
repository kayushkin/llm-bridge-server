package harness

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// writeEnvironmentRecordingHarness returns an executable that writes its
// environment to recordTo and then blocks, so the test can read what a real
// spawned harness child was handed.
func writeEnvironmentRecordingHarness(t *testing.T, recordTo string) string {
	t.Helper()
	binPath := filepath.Join(t.TempDir(), "environment-recording-harness")
	script := "#!/bin/sh\nenv > " + recordTo + ".partial && mv " + recordTo + ".partial " + recordTo + "\nexec sleep 30\n"
	if err := os.WriteFile(binPath, []byte(script), 0o700); err != nil {
		t.Fatalf("write harness: %v", err)
	}
	return binPath
}

func waitForRecordedEnvironment(t *testing.T, recordTo string) []string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(recordTo); err == nil {
			return strings.Split(strings.TrimSpace(string(data)), "\n")
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("harness never recorded its environment at %s", recordTo)
	return nil
}

func setEverySecretInServerEnvironment(t *testing.T) {
	t.Helper()
	for _, name := range config.SecretEnvironmentVariableNames() {
		t.Setenv(name, "must-not-reach-a-child-"+name)
	}
}

func assertNoSecretInEnvironment(t *testing.T, environment []string) {
	t.Helper()
	for _, entry := range environment {
		name, _, _ := strings.Cut(entry, "=")
		for _, secretName := range config.SecretEnvironmentVariableNames() {
			if name == secretName {
				t.Errorf("spawned child received %s", secretName)
			}
		}
	}
}

func TestAnEventsModeHarnessChildDoesNotReceiveServerSecrets(t *testing.T) {
	setEverySecretInServerEnvironment(t)
	recordTo := filepath.Join(t.TempDir(), "environment.txt")
	proc, err := StartProcess(t.Context(), writeEnvironmentRecordingHarness(t, recordTo), &store.Session{SessionID: "sess-environment"}, "cred-1", []string{"SESSION_VARIABLE=1"}, "", nil)
	if err != nil {
		t.Fatalf("StartProcess: %v", err)
	}
	defer proc.Kill()
	environment := waitForRecordedEnvironment(t, recordTo)
	assertNoSecretInEnvironment(t, environment)
	if !containsEntry(environment, "LLMBRIDGE_CREDENTIAL_ID=cred-1") {
		t.Errorf("the credential id the spawn adds is missing; the scrubbed environment replaced too much")
	}
	if !containsEntry(environment, BridgeSessionIDEnvironmentVariable+"=sess-environment") {
		t.Errorf("the child was not told its bridge session id, so a deploy it starts cannot report back to it: %v", environment)
	}
}

func TestAPTYModeHarnessChildDoesNotReceiveServerSecrets(t *testing.T) {
	setEverySecretInServerEnvironment(t)
	recordTo := filepath.Join(t.TempDir(), "environment.txt")
	proc, err := StartProcessPTY(t.Context(), writeEnvironmentRecordingHarness(t, recordTo), &store.Session{SessionID: "sess-environment-pty"}, "", []string{"EXTRA_FROM_CALLER=1"}, "", nil)
	if err != nil {
		t.Fatalf("StartProcessPTY: %v", err)
	}
	defer proc.Kill()
	environment := waitForRecordedEnvironment(t, recordTo)
	assertNoSecretInEnvironment(t, environment)
	if !containsEntry(environment, "LLMBRIDGE_PTY_MODE=1") || !containsEntry(environment, "EXTRA_FROM_CALLER=1") ||
		!containsEntry(environment, BridgeSessionIDEnvironmentVariable+"=sess-environment-pty") {
		t.Errorf("pty child lost the variables the spawn adds: %v", environment)
	}
}

func containsEntry(environment []string, entry string) bool {
	for _, candidate := range environment {
		if candidate == entry {
			return true
		}
	}
	return false
}

func TestSessionEnvironmentIsRefusedOverSSHOnly(t *testing.T) {
	manager := newManagerOnLogStoreURL(nil, "", "", "", 0, nil)
	_, err := manager.StartOnInstance(t.Context(), &store.Session{SessionID: "sess-remote", Harness: msg.HarnessMock},
		&msg.Instance{ID: "inst-remote", Machine: &msg.Machine{ID: "m-remote", Transport: msg.TransportSSH}}, "", []string{"LLM_BRIDGE_PRINCIPAL_TOKEN=token"})
	if err == nil || !strings.Contains(err.Error(), "cannot deliver") {
		t.Errorf("ssh transport with a session environment: err = %v, want a refusal", err)
	}
	// A runner delivers it through RunnerSpawn.Env, so it is not refused for
	// that; with no runner registry it fails for the want of a runner instead.
	_, err = manager.StartOnInstance(t.Context(), &store.Session{SessionID: "sess-runner", Harness: msg.HarnessMock},
		&msg.Instance{ID: "inst-runner", Machine: &msg.Machine{ID: "m-runner", Transport: msg.TransportRunner}}, "", []string{"LLM_BRIDGE_PRINCIPAL_TOKEN=token"})
	if err == nil || strings.Contains(err.Error(), "cannot deliver") {
		t.Errorf("runner transport with a session environment: err = %v, want no environment refusal", err)
	}
}
