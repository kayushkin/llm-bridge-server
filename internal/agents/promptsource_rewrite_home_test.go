package agents

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The landing rewrites host prompt sections through PUT /prompt-sections/{id}.
// On a host whose rendered files are inside the server's home, the rewrite
// changes the section and both files.
func TestASectionRewriteRendersEveryFileWhenTheyAreInsideTheHome(t *testing.T) {
	f := newPromptFixture(t)
	id := f.importHost()
	f.render(id)
	view, err := f.store.GetPromptCollectionView(id)
	if err != nil {
		t.Fatal(err)
	}
	section := view.Sections[0]
	section.Body = section.Body + "\nCall the stores through the bridge.\n"
	result, err := f.store.UpdatePromptSection(section.ID, &section, "landing")
	if err != nil {
		t.Fatalf("rewrite of a section whose files are inside the home failed: %v", err)
	}
	if result.RefusedReason != "" || len(result.WrittenFiles) != 2 {
		t.Fatalf("rewrite wrote %d files (refused: %q), want 2", len(result.WrittenFiles), result.RefusedReason)
	}
	for _, file := range []string{"AGENTS.md", "CLAUDE.md"} {
		if !strings.Contains(f.read(file), "Call the stores through the bridge.") {
			t.Errorf("%s lacks the rewritten text", file)
		}
	}
}

// A database imported from another machine names rendered files under that
// machine's home. A rewrite there is refused before anything is written, so
// the section keeps its text and the refusal names the file and the home; it
// never leaves the section changed and its files not.
func TestASectionRewriteWhoseFilesAreOutsideTheHomeChangesNothing(t *testing.T) {
	f := newPromptFixture(t)
	id := f.importHost()
	f.render(id)
	view, err := f.store.GetPromptCollectionView(id)
	if err != nil {
		t.Fatal(err)
	}
	original := view.Sections[0]
	otherHome := t.TempDir()
	otherMachine, err := New(f.store.DB(), otherHome)
	if err != nil {
		t.Fatal(err)
	}

	changed := original
	changed.Body = original.Body + "\nCall the stores through the bridge.\n"
	_, err = otherMachine.UpdatePromptSection(original.ID, &changed, "landing")
	if !errors.Is(err, ErrWriteOutsideHome) {
		t.Fatalf("rewrite with files outside the home = %v, want ErrWriteOutsideHome", err)
	}
	if !strings.Contains(err.Error(), "nothing changed") || !strings.Contains(err.Error(), filepath.Join(f.home, "AGENTS.md")) || !strings.Contains(err.Error(), otherHome) {
		t.Errorf("the refusal does not say nothing changed, or name the file and the home: %v", err)
	}
	after, err := f.store.GetPromptSection(original.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Body != original.Body {
		t.Errorf("the section changed though its files could not be written")
	}
	if _, err := otherMachine.CreatePromptSection(id, &PromptSection{Level: 2, Title: "Added", Body: "text\n"}, 0, "landing"); !errors.Is(err, ErrWriteOutsideHome) {
		t.Errorf("adding a section with files outside the home = %v, want ErrWriteOutsideHome", err)
	}
	if _, err := otherMachine.DeletePromptSection(original.ID, "landing"); !errors.Is(err, ErrWriteOutsideHome) {
		t.Errorf("deleting a section with files outside the home = %v, want ErrWriteOutsideHome", err)
	}
	if _, err := os.Stat(filepath.Join(otherHome, "AGENTS.md")); !os.IsNotExist(err) {
		t.Errorf("a file was written into the other home (stat: %v)", err)
	}
}
