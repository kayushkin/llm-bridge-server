package sessions

import (
	"path/filepath"
	"reflect"
	"testing"
)

func TestSettingTheLastInstanceKeepsTheRecentOnes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bridge-prefs.json")
	prefs := NewBridgePrefsStore(path)

	prefs.set(BridgePrefs{LastInstanceID: "inst_a"})
	prefs.set(BridgePrefs{LastInstanceID: "inst_b"})
	prefs.set(BridgePrefs{LastInstanceID: "inst_c"})
	prefs.set(BridgePrefs{LastInstanceID: "inst_b"})
	if got, want := prefs.Get().RecentInstanceIDs, []string{"inst_b", "inst_c", "inst_a"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("recent instances = %v, want %v", got, want)
	}

	// A write that names no instance leaves the list alone, and a list the
	// caller sends is not taken.
	prefs.set(BridgePrefs{LastHarness: "codex", RecentInstanceIDs: []string{"inst_z"}})
	if got, want := prefs.Get().RecentInstanceIDs, []string{"inst_b", "inst_c", "inst_a"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("after a write with no instance: %v, want %v", got, want)
	}

	// The list is saved with the rest of the record.
	if got, want := NewBridgePrefsStore(path).Get().RecentInstanceIDs, []string{"inst_b", "inst_c", "inst_a"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("read back from the file: %v, want %v", got, want)
	}
}

func TestARecordFromBeforeTheRecentListStartsItFromItsLastInstance(t *testing.T) {
	prefs := NewBridgePrefsStore(filepath.Join(t.TempDir(), "bridge-prefs.json"))
	prefs.Data.LastInstanceID = "inst_old"

	prefs.set(BridgePrefs{LastInstanceID: "inst_new"})
	if got, want := prefs.Get().RecentInstanceIDs, []string{"inst_new", "inst_old"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("recent instances = %v, want %v", got, want)
	}
}
