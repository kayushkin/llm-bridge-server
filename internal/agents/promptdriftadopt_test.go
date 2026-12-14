package agents

import (
	"strings"
	"testing"
)

// conflictingEditsSetup gives CLAUDE.md a drift held with no operations, the
// way it happens on the host: AGENTS.md and CLAUDE.md carry different edits
// to "## Services", the AGENTS.md one is applied first, and CLAUDE.md's
// mapping then finds the section changed under it. CLAUDE.md also adds a
// section. Times are set by hand so the test can say which side changed
// last: the render at 1000, the section's change at sectionsChangedAt, and the
// version of CLAUDE.md the scan recorded with the edit at fileEditedAt.
func conflictingEditsSetup(t *testing.T, sectionsChangedAt, fileEditedAt int64) (f *promptFixture, collectionID int64, drift PromptDrift) {
	t.Helper()
	f = newPromptFixture(t)
	collectionID = f.importHost()
	f.render(collectionID)
	rendered := f.read("AGENTS.md")
	f.write("AGENTS.md", strings.Replace(rendered, "Use the stores.", "Use the stores, always.", 1))
	claude := strings.Replace(rendered, "Use the stores.", "Use the stores, never.", 1)
	claude = strings.Replace(claude, "# Overview", "## Reminders\n\nOne coordinator.\n\n# Overview", 1)
	f.write("CLAUDE.md", claude)
	if _, err := f.store.Scan(); err != nil {
		t.Fatal(err)
	}
	reconciliation, err := f.store.ReconcilePromptDrifts()
	if err != nil {
		t.Fatal(err)
	}
	for _, detected := range reconciliation.Detected {
		if strings.HasSuffix(detected.Path, "CLAUDE.md") {
			drift = detected
		}
	}
	if drift.ID == 0 || drift.Status != PromptDriftStatusHeld || len(drift.Operations) != 0 {
		t.Fatalf("setup: CLAUDE.md drift = %+v, want held with no operations", drift)
	}
	f.exec(`UPDATE prompt_section_revisions SET created_at=1000 WHERE collection_id=$1`, collectionID)
	f.exec(`UPDATE prompt_section_revisions SET created_at=$1 WHERE collection_id=$2 AND source=$3`, sectionsChangedAt, collectionID, PromptRevisionSourceDrift)
	f.exec(`UPDATE tracked_file_versions SET created_at=1000`)
	f.exec(`UPDATE tracked_file_versions SET created_at=$1 WHERE sha256=$2`, fileEditedAt, drift.DiskSHA256)
	return f, collectionID, drift
}

func (f *promptFixture) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.store.db.Exec(query, args...); err != nil {
		f.t.Fatal(err)
	}
}

func pieceByHeading(t *testing.T, comparison *PromptDriftComparison, heading string) PromptDriftComparedSection {
	t.Helper()
	for _, piece := range comparison.Pieces {
		if piece.Heading == heading {
			return piece
		}
	}
	t.Fatalf("no piece for %q in %+v", heading, comparison.Pieces)
	return PromptDriftComparedSection{}
}

// The kayushkin.com case: the file is ahead of its sections. Adopting it maps
// every piece onto the sections as they are now; the added section waits for
// its tags and then applies, and the sections render the file.
func TestAdoptingAFileAheadOfItsSectionsAppliesOnceTheNewSectionIsTagged(t *testing.T) {
	f, collectionID, drift := conflictingEditsSetup(t, 2000, 3000)
	edited := f.read("CLAUDE.md")

	comparison, err := f.store.ComparePromptDriftWithSections(drift.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(comparison.Pieces) != 2 {
		t.Fatalf("pieces = %+v, want the Services edit and the added section", comparison.Pieces)
	}
	services := pieceByHeading(t, comparison, "## Services")
	if services.Kind != PromptMarkdownEditUpdate || services.FileBody != "Use the stores, never." || services.SectionBody != "Use the stores, always." {
		t.Fatalf("services piece = %+v", services)
	}
	if services.ChangedLast != PromptDriftChangedLastFile || services.SectionsChangedAt != 2000 || services.FileVersionAt != 1000 {
		t.Fatalf("services piece judged %q (sections %d, file version %d), want file", services.ChangedLast, services.SectionsChangedAt, services.FileVersionAt)
	}
	reminders := pieceByHeading(t, comparison, "## Reminders")
	if reminders.Kind != PromptMarkdownEditInsert || reminders.ChangedLast != PromptDriftChangedLastFile {
		t.Fatalf("reminders piece = %+v, want an insert the file changed last", reminders)
	}

	adopted, applied, err := f.store.AdoptPromptDriftFile(drift.ID)
	if err != nil {
		t.Fatal(err)
	}
	if applied || adopted.Status != PromptDriftStatusHeld || adopted.HeldReason != PromptDriftHeldReasonAddsSections || !adopted.NeedsAnnotation() {
		t.Fatalf("adopted = applied %v, status %q, reason %q; want held for tags", applied, adopted.Status, adopted.HeldReason)
	}
	insertIndex := -1
	for index, operation := range adopted.Operations {
		if operation.Kind == PromptMarkdownEditInsert {
			insertIndex = index
		}
	}
	tagged, err := f.store.SetPromptDriftAnnotation(drift.ID, PromptDriftAnnotation{AnnotatedBy: "test", InsertedSections: []PromptDriftInsertedSectionLabel{{OperationIndex: insertIndex, Tags: []string{"scheduler"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if tagged.Status != PromptDriftStatusApplied {
		t.Fatalf("tagged drift = status %q reason %q, want applied", tagged.Status, tagged.HeldReason)
	}
	if result := f.render(collectionID); result.RefusedReason != "" {
		t.Fatalf("render refused: %s", result.RefusedReason)
	}
	if f.read("AGENTS.md") != edited || f.read("CLAUDE.md") != edited {
		t.Fatal("after adoption the sections do not render the adopted file")
	}
}

// The healthcheck and gameshow case: the file only lags. The sections changed
// after the file held its text, so adopting would undo that change, and it
// waits for a person rather than applying.
func TestAdoptingAFileThatLagsItsSectionsWaitsForAPerson(t *testing.T) {
	f, collectionID, drift := conflictingEditsSetup(t, 2000, 1500)
	// A section added to the sections later, which the file never had.
	if _, err := f.store.CreatePromptSection(collectionID, &PromptSection{Heading: "## Later", Body: "Added in the sections.", Enabled: true}, 0, "test"); err != nil {
		t.Fatal(err)
	}
	f.exec(`UPDATE prompt_section_revisions SET created_at=2500 WHERE heading='## Later'`)

	comparison, err := f.store.ComparePromptDriftWithSections(drift.ID)
	if err != nil {
		t.Fatal(err)
	}
	services := pieceByHeading(t, comparison, "## Services")
	if services.ChangedLast != PromptDriftChangedLastSections || services.FileVersionAt != 1500 {
		t.Fatalf("services piece judged %q from the version at %d, want sections from 1500", services.ChangedLast, services.FileVersionAt)
	}
	later := pieceByHeading(t, comparison, "## Later")
	if later.Kind != PromptMarkdownEditDelete || later.ChangedLast != PromptDriftChangedLastSections {
		t.Fatalf("later piece = %+v, want a delete the sections changed last", later)
	}

	adopted, applied, err := f.store.AdoptPromptDriftFile(drift.ID)
	if err != nil {
		t.Fatal(err)
	}
	if applied || adopted.Status != PromptDriftStatusHeld || adopted.HeldReason != PromptDriftHeldReasonAdoptionWaitsForAPerson {
		t.Fatalf("adopted = applied %v, status %q, reason %q; want held for a person", applied, adopted.Status, adopted.HeldReason)
	}
	view, _ := f.store.GetPromptCollectionView(collectionID)
	for _, section := range view.Sections {
		if section.Heading == "## Services" && section.Body != "Use the stores, always." {
			t.Fatalf("adopting changed a section before anyone approved it: %q", section.Body)
		}
	}
	// Annotating does not apply it: only a person's approval does.
	annotated, err := f.store.SetPromptDriftAnnotation(drift.ID, PromptDriftAnnotation{AnnotatedBy: "test", InsertedSections: []PromptDriftInsertedSectionLabel{{OperationIndex: insertOperationIndex(t, adopted), Tags: []string{"scheduler"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if annotated.Status != PromptDriftStatusHeld {
		t.Fatalf("labels applied a drift held for a person: status %q", annotated.Status)
	}
	// Adopting again works the mapping out once more.
	if _, _, err := f.store.AdoptPromptDriftFile(drift.ID); err != nil {
		t.Fatalf("adopting a drift an earlier adoption held: %v", err)
	}
	if err := f.store.ApplyPromptDrift(drift.ID, &PromptDriftAnnotation{InsertedSections: []PromptDriftInsertedSectionLabel{{OperationIndex: insertOperationIndex(t, adopted), Tags: []string{"scheduler"}}}}); err != nil {
		t.Fatal(err)
	}
	f.render(collectionID)
	if !strings.Contains(f.read("AGENTS.md"), "Use the stores, never.") || strings.Contains(f.read("AGENTS.md"), "## Later") {
		t.Fatal("the approved adoption did not make the sections render the file")
	}
}

func insertOperationIndex(t *testing.T, drift *PromptDrift) int {
	t.Helper()
	for index, operation := range drift.Operations {
		if operation.Kind == PromptMarkdownEditInsert {
			return index
		}
	}
	t.Fatalf("no insert in %+v", drift.Operations)
	return -1
}

// A section the sections removed while the file still had it is not new: the
// file would bring it back, so that waits for a person too.
func TestAFileHoldingASectionTheSectionsRemovedIsJudgedBehind(t *testing.T) {
	f, collectionID, drift := conflictingEditsSetup(t, 2000, 3000)
	view, _ := f.store.GetPromptCollectionView(collectionID)
	var schedulerID int64
	for _, section := range view.Sections {
		if section.Heading == "## Scheduler" {
			schedulerID = section.ID
		}
	}
	if _, err := f.store.DeletePromptSection(schedulerID, "test"); err != nil {
		t.Fatal(err)
	}
	f.exec(`UPDATE prompt_section_revisions SET created_at=4000 WHERE section_id=$1 AND operation='delete'`, schedulerID)

	comparison, err := f.store.ComparePromptDriftWithSections(drift.ID)
	if err != nil {
		t.Fatal(err)
	}
	scheduler := pieceByHeading(t, comparison, "## Scheduler")
	if scheduler.Kind != PromptMarkdownEditInsert || scheduler.ChangedLast != PromptDriftChangedLastSections || scheduler.SectionsChangedAt != 4000 {
		t.Fatalf("scheduler piece = %+v, want an insert the sections changed last at 4000", scheduler)
	}
	adopted, _, err := f.store.AdoptPromptDriftFile(drift.ID)
	if err != nil {
		t.Fatal(err)
	}
	if adopted.HeldReason != PromptDriftHeldReasonAdoptionWaitsForAPerson {
		t.Fatalf("held reason = %q, want it held for a person", adopted.HeldReason)
	}
}

// With no version of the file recorded before the section's change, nobody
// can say which side is newer, and adopting waits for a person.
func TestNoFileHistoryBeforeTheSectionChangedIsUnknown(t *testing.T) {
	f, _, drift := conflictingEditsSetup(t, 2000, 3000)
	f.exec(`UPDATE tracked_file_versions SET created_at=2500 WHERE sha256<>$1`, drift.DiskSHA256)

	comparison, err := f.store.ComparePromptDriftWithSections(drift.ID)
	if err != nil {
		t.Fatal(err)
	}
	if services := pieceByHeading(t, comparison, "## Services"); services.ChangedLast != PromptDriftChangedLastUnknown {
		t.Fatalf("services piece judged %q, want unknown", services.ChangedLast)
	}
	adopted, _, err := f.store.AdoptPromptDriftFile(drift.ID)
	if err != nil {
		t.Fatal(err)
	}
	if adopted.HeldReason != PromptDriftHeldReasonAdoptionWaitsForAPerson {
		t.Fatalf("held reason = %q, want it held for a person", adopted.HeldReason)
	}
}

// Only text the file changed last: adopting applies it at once.
func TestAdoptingOnlyNewerTextAppliesAtOnce(t *testing.T) {
	f, collectionID, drift := conflictingEditsSetup(t, 2000, 3000)
	// Take the added section out of the file again, as a later edit would,
	// and record that content as the drift's.
	edited := strings.Replace(f.read("CLAUDE.md"), "## Reminders\n\nOne coordinator.\n\n", "", 1)
	f.write("CLAUDE.md", edited)
	if _, err := f.store.Scan(); err != nil {
		t.Fatal(err)
	}
	reconciliation, err := f.store.ReconcilePromptDrifts()
	if err != nil {
		t.Fatal(err)
	}
	if len(reconciliation.Detected) != 1 || reconciliation.Detected[0].Status != PromptDriftStatusHeld || len(reconciliation.Detected[0].Operations) != 0 {
		t.Fatalf("detected = %+v, want one held drift with no operations", reconciliation.Detected)
	}
	drift = reconciliation.Detected[0]
	f.exec(`UPDATE tracked_file_versions SET created_at=3000 WHERE sha256=$1`, drift.DiskSHA256)

	adopted, applied, err := f.store.AdoptPromptDriftFile(drift.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !applied || adopted.Status != PromptDriftStatusApplied {
		t.Fatalf("adopted = applied %v, status %q, reason %q; want applied at once", applied, adopted.Status, adopted.HeldReason)
	}
	if adopted.Annotation == nil || !strings.HasPrefix(adopted.Annotation.Note, "adopted from ") {
		t.Fatalf("annotation = %+v, want a note saying it was adopted", adopted.Annotation)
	}
	f.render(collectionID)
	if f.read("AGENTS.md") != edited {
		t.Fatal("the sections do not render the adopted file")
	}
}

func TestAdoptionIsRefusedWhereItDoesNotBelong(t *testing.T) {
	f, _, drift := conflictingEditsSetup(t, 2000, 3000)

	// The file changed again since the drift was recorded.
	original := f.read("CLAUDE.md")
	f.write("CLAUDE.md", original+"\nMore.\n")
	if _, _, err := f.store.AdoptPromptDriftFile(drift.ID); err == nil || !strings.Contains(err.Error(), "changed again") {
		t.Fatalf("adopting a file that changed again: err = %v", err)
	}
	f.write("CLAUDE.md", original)

	// A drift whose own mapping worked is approved or dismissed, not adopted.
	f2 := newPromptFixture(t)
	id := f2.importHost()
	f2.render(id)
	f2.write("AGENTS.md", strings.Replace(f2.read("AGENTS.md"), "# Overview", "## Reminders\n\nOne coordinator.\n\n# Overview", 1))
	reconciliation, err := f2.store.ReconcilePromptDrifts()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f2.store.AdoptPromptDriftFile(reconciliation.Detected[0].ID); err == nil || !strings.Contains(err.Error(), "already maps onto its sections") {
		t.Fatalf("adopting a drift with its own operations: err = %v", err)
	}

	// A settled drift is neither compared nor adopted.
	if _, err := f.store.DismissPromptDrift(drift.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.ComparePromptDriftWithSections(drift.ID); err == nil {
		t.Fatal("a dismissed drift was compared")
	}
	if _, _, err := f.store.AdoptPromptDriftFile(drift.ID); err == nil {
		t.Fatal("a dismissed drift was adopted")
	}
}
