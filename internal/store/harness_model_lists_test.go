package store

import (
	"reflect"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

func TestHarnessModelListsKeepsEachHarnessNewestList(t *testing.T) {
	st := newTestStore(t)
	if lists, err := st.HarnessModelLists(); err != nil || len(lists) != 0 {
		t.Fatalf("with nothing read, HarnessModelLists = %v, %v", lists, err)
	}
	first := time.Date(2026, 12, 28, 4, 20, 0, 0, time.UTC)
	second := first.Add(6 * time.Hour)
	older := msg.HarnessModelList{Harness: "codex", ProgramVersion: "1.0", ReadAt: &first, Models: []msg.HarnessModel{{ID: "old", Name: "Old", Efforts: []msg.HarnessModelEffort{}}}}
	newer := msg.HarnessModelList{Harness: "codex", ProgramVersion: "1.1", ReadAt: &second, Models: []msg.HarnessModel{
		{ID: "new", Name: "New", Efforts: []msg.HarnessModelEffort{{Value: "low", Description: "Fast"}}, DefaultEffort: "low", SupportsPersistent: true, ContextWindow: 272000},
		{ID: "old", Name: "Old", Efforts: []msg.HarnessModelEffort{}}}}
	other := msg.HarnessModelList{Harness: "claude_code", ProgramVersion: "2.0", ReadAt: &first, Models: older.Models}
	for _, list := range []msg.HarnessModelList{older, other, newer} {
		if err := st.RecordHarnessModelList(list); err != nil {
			t.Fatal(err)
		}
	}
	lists, err := st.HarnessModelLists()
	if err != nil {
		t.Fatal(err)
	}
	if want := map[msg.Harness]msg.HarnessModelList{"codex": newer, "claude_code": other}; !reflect.DeepEqual(lists, want) {
		t.Errorf("HarnessModelLists = %+v, want %+v", lists, want)
	}
	if err := st.RecordHarnessModelList(msg.HarnessModelList{Harness: "codex", ProgramVersion: "1.2", ReadAt: &second}); err == nil {
		t.Error("a list with no models replaced one with some")
	}
}
