package store

import (
	"testing"
	"time"
)

func TestHarnessProgramVersionsKeepsEachHarnessNewestRun(t *testing.T) {
	st := newTestStore(t)
	if byHarness, err := st.HarnessProgramVersionsByHarness(); err != nil || len(byHarness) != 0 {
		t.Fatalf("a fresh store holds versions: %v %v", byHarness, err)
	}
	first := time.Date(2026, 12, 10, 4, 15, 0, 0, time.UTC)
	if err := st.RecordHarnessProgramVersions(HarnessProgramVersions{Harness: "claude_code", InstalledVersion: "2.1.1", NewestVersion: "2.1.2", CheckedAt: first}); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordHarnessProgramVersions(HarnessProgramVersions{Harness: "codex", InstalledVersion: "0.9.0", NewestVersion: "0.9.0", CheckedAt: first}); err != nil {
		t.Fatal(err)
	}
	second := first.Add(24 * time.Hour)
	if err := st.RecordHarnessProgramVersions(HarnessProgramVersions{Harness: "claude_code", InstalledVersion: "2.1.2", NewestVersion: "2.1.2", CheckedAt: second}); err != nil {
		t.Fatal(err)
	}
	byHarness, err := st.HarnessProgramVersionsByHarness()
	if err != nil {
		t.Fatal(err)
	}
	claude := byHarness["claude_code"]
	if len(byHarness) != 2 || claude.InstalledVersion != "2.1.2" || !claude.CheckedAt.Equal(second) || byHarness["codex"].NewestVersion != "0.9.0" {
		t.Fatalf("read back %+v", byHarness)
	}
	if err := st.RecordHarnessProgramVersions(HarnessProgramVersions{Harness: "devin", CheckedAt: second}); err == nil {
		t.Fatal("a run with no newest version was recorded")
	}
}

func TestBackgroundWorkPrincipalsAnswersEveryTask(t *testing.T) {
	st := newTestStore(t)
	for task, principal := range map[string]string{"model_poll": "principal_000020", "spend_ceiling_guard": "principal_000021"} {
		if _, err := st.RecordBackgroundWorkPrincipal(task, principal, "principal_000001"); err != nil {
			t.Fatal(err)
		}
	}
	byTask, err := st.BackgroundWorkPrincipals()
	if err != nil {
		t.Fatal(err)
	}
	if len(byTask) != 2 || byTask["model_poll"].PrincipalID != "principal_000020" || byTask["spend_ceiling_guard"].RecordedBy != "principal_000001" {
		t.Fatalf("read back %+v", byTask)
	}
}
