package harnesstasks

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

// recordedModelLists keeps the lists in memory.
type recordedModelLists struct {
	mutex sync.Mutex
	lists map[msg.Harness]msg.HarnessModelList
}

func (records *recordedModelLists) RecordHarnessModelList(list msg.HarnessModelList) error {
	records.mutex.Lock()
	defer records.mutex.Unlock()
	if records.lists == nil {
		records.lists = map[msg.Harness]msg.HarnessModelList{}
	}
	records.lists[list.Harness] = list
	return nil
}

func (records *recordedModelLists) HarnessModelLists() (map[msg.Harness]msg.HarnessModelList, error) {
	records.mutex.Lock()
	defer records.mutex.Unlock()
	copied := map[msg.Harness]msg.HarnessModelList{}
	for h, list := range records.lists {
		copied[h] = list
	}
	return copied, nil
}

func modelForTest(id string, persistent bool, efforts ...string) msg.HarnessModel {
	model := msg.HarnessModel{ID: msg.ModelID(id), Name: id, Efforts: []msg.HarnessModelEffort{}, SupportsPersistent: persistent}
	for _, effort := range efforts {
		model.Efforts = append(model.Efforts, msg.HarnessModelEffort{Value: effort})
	}
	return model
}

func TestReadingAModelListKeepsItAndSaysWhatChanged(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	harnesses := newHarnesses(t, &scriptedShell{}, &recordedVersions{}, func() time.Time { return now })
	records := &recordedModelLists{}
	harnesses.dependencies.ModelLists = records
	harnesses.dependencies.RegisteredModelIDs = func() (map[string]bool, error) {
		return map[string]bool{"stays": true, "leaves": true, "arrives": true}, nil
	}
	offered := []msg.HarnessModel{modelForTest("stays", false, "low", "high"), modelForTest("leaves", false)}
	harnesses.dependencies.ReadModelList = func(_ context.Context, h msg.Harness) (msg.HarnessModelList, error) {
		return msg.HarnessModelList{Harness: h, ProgramVersion: "1.2.3", Models: offered}, nil
	}
	output, err := harnesses.refreshModelList(t.Context(), msg.HarnessCodex)
	if err != nil || output != "Codex 1.2.3 offers 2 models.\n" {
		t.Fatalf("the first read answered %q, %v", output, err)
	}

	stays := modelForTest("stays", true, "low", "high", "ultra")
	stays.ServiceTiers = []msg.HarnessModelServiceTier{{ID: "priority", Name: "Fast"}}
	offered = []msg.HarnessModel{modelForTest("arrives", false, "low"), stays}
	if output, err = harnesses.refreshModelList(t.Context(), msg.HarnessCodex); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"New: arrives, with efforts low.", "stays takes low, high, ultra, persistent mode, Fast speed now, and took low, high.", "Gone: leaves."} {
		if !strings.Contains(output, want) {
			t.Errorf("output lacks %q:\n%s", want, output)
		}
	}
	kept := records.lists[msg.HarnessCodex]
	if len(kept.Models) != 2 || kept.ReadAt == nil || !kept.ReadAt.Equal(now) {
		t.Errorf("kept %+v", kept)
	}

	offered = append(offered, modelForTest("unregistered", false))
	if _, err = harnesses.refreshModelList(t.Context(), msg.HarnessCodex); err == nil || !strings.Contains(err.Error(), "unregistered") {
		t.Fatalf("a model the registry lacks answered %v, want an error that names it", err)
	}
	if kept := records.lists[msg.HarnessCodex]; len(kept.Models) != 3 {
		t.Errorf("the list with the unregistered model was not kept: %+v", kept)
	}

	harnesses.dependencies.ReadModelList = func(context.Context, msg.Harness) (msg.HarnessModelList, error) {
		return msg.HarnessModelList{}, errors.New("signed out")
	}
	if _, err = harnesses.refreshModelList(t.Context(), msg.HarnessCodex); err == nil {
		t.Fatal("a list that could not be read was no error")
	}
	if kept := records.lists[msg.HarnessCodex]; len(kept.Models) != 3 {
		t.Errorf("a failed read replaced the list: %+v", kept)
	}
}

func TestAStartReadsOnlyTheListsThatAreMissing(t *testing.T) {
	harnesses := newHarnesses(t, &scriptedShell{}, &recordedVersions{}, time.Now)
	records := &recordedModelLists{lists: map[msg.Harness]msg.HarnessModelList{msg.HarnessCodex: {Harness: msg.HarnessCodex}}}
	harnesses.dependencies.ModelLists = records
	var asked []msg.Harness
	read := harnesses.dependencies.ReadModelList
	harnesses.dependencies.ReadModelList = func(ctx context.Context, h msg.Harness) (msg.HarnessModelList, error) {
		asked = append(asked, h)
		return read(ctx, h)
	}
	harnesses.ReadMissingModelLists(t.Context())
	if len(asked) != 1 || asked[0] != msg.HarnessClaudeCode {
		t.Fatalf("a start asked %v, want only Claude Code, whose list is missing", asked)
	}
	if len(records.lists[msg.HarnessClaudeCode].Models) != 1 {
		t.Error("the missing list was not kept")
	}

	// A list from before the wrappers named service tiers is read again.
	model := modelForTest("a", false)
	for _, test := range []struct {
		tiers []msg.HarnessModelServiceTier
		asked int
	}{{nil, 1}, {[]msg.HarnessModelServiceTier{}, 0}, {[]msg.HarnessModelServiceTier{{ID: "fast", Name: "Fast"}}, 0}} {
		asked, model.ServiceTiers = nil, test.tiers
		records.lists[msg.HarnessCodex] = msg.HarnessModelList{Harness: msg.HarnessCodex, Models: []msg.HarnessModel{model}}
		delete(records.lists, msg.HarnessClaudeCode)
		harnesses.ReadMissingModelLists(t.Context())
		if len(asked) != test.asked+1 {
			t.Errorf("tiers %v: a start asked %v", test.tiers, asked)
		}
	}
}

func TestTheWrapperIsAskedWithModels(t *testing.T) {
	folder := t.TempDir()
	wrapper := filepath.Join(folder, msg.HarnessBinaryName(msg.HarnessCodex))
	write := func(script string) {
		if err := os.WriteFile(wrapper, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", folder+":"+os.Getenv("PATH"))
	write(`[ "$1" = -models ] && echo '{"harness":"codex","program_version":"1.0","models":[{"id":"a","name":"A","efforts":[]}]}'`)
	list, err := askWrapperForModels(t.Context(), msg.HarnessCodex)
	if err != nil || len(list.Models) != 1 || list.ProgramVersion != "1.0" {
		t.Fatalf("askWrapperForModels = %+v, %v", list, err)
	}
	for script, want := range map[string]string{
		"echo the login expired >&2; exit 1":                 "the login expired",
		"echo hello":                                         "answered no model list",
		`echo '{"harness":"devin","models":[]}'`:             `the list of "devin"`,
		`echo '{"harness":"codex","models":[{"name":"A"}]}'`: "without an id",
	} {
		write(script)
		if _, err := askWrapperForModels(t.Context(), msg.HarnessCodex); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("a wrapper that runs %q answered %v, want an error with %q", script, err, want)
		}
	}
}
