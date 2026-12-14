package agents

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
)

// A drift is mapped onto the sections by diffing the file against the content
// the sections last accounted for (computePromptDriftOperations). That fails
// when the base is not in the file's history, or when a section the edit
// touches has changed in the sections too, and then the drift is held with no
// operations: apply can do nothing, and dismiss lets the next render write the
// sections over the file. This file gives such a drift two more things:
//
//   - a comparison of the file with the collection's sections as they are now,
//     piece by piece, saying for each which side changed last, so a person can
//     tell a file that is ahead of its sections from one that only lags them;
//   - adoption: the file mapped onto the sections as they are now, so that
//     applying it makes the sections render the file. Text the file changed
//     last applies at once, added sections wait for their tags, and anything
//     that removes or renames a section, or writes over text that may be newer
//     in the sections, waits for a person, as any other drift does.

const (
	// PromptDriftChangedLastFile: the file took its text after the sections
	// took theirs, so adopting the file loses nothing newer.
	PromptDriftChangedLastFile = "file"
	// PromptDriftChangedLastSections: the sections changed after the file held
	// its text, so the file lags, and adopting it would undo that change.
	PromptDriftChangedLastSections = "sections"
	// PromptDriftChangedLastUnknown: the records do not reach back far enough
	// to say.
	PromptDriftChangedLastUnknown = "unknown"

	// PromptDriftHeldReasonAdoptionWaitsForAPerson holds an adopted file whose
	// mapping removes or renames a section, or replaces text that changed in
	// the sections after the file had it, or where nobody can tell which side
	// changed last.
	PromptDriftHeldReasonAdoptionWaitsForAPerson = "adopting the file removes or renames sections, or replaces section text that may be newer than the file's; approve it to apply"
)

// PromptDriftComparison sets a drifted file beside its collection's enabled
// sections as they are now. Pieces lists only what differs, in file order,
// with sections the file lacks where they sit among the sections.
type PromptDriftComparison struct {
	DriftID      int64                        `json:"drift_id"`
	CollectionID int64                        `json:"collection_id"`
	Path         string                       `json:"path"`
	Pieces       []PromptDriftComparedSection `json:"pieces"`
}

// PromptDriftComparedSection is one difference between the file and the
// sections. Kind is what adopting the file would do to the sections: update a
// section's text or heading, insert a section the file has and the sections
// lack, or delete a section the file lacks.
type PromptDriftComparedSection struct {
	Kind      string `json:"kind"`
	SectionID int64  `json:"section_id,omitempty"` // update, delete
	// Heading is the file's heading for an update or an insert and the
	// section's for a delete. PreviousHeading is the section's heading on an
	// update that changes it: a rename.
	Heading         string `json:"heading"`
	PreviousHeading string `json:"previous_heading,omitempty"`
	FileBody        string `json:"file_body,omitempty"`    // update, insert
	SectionBody     string `json:"section_body,omitempty"` // update, delete
	// SectionsChangedAt is when the sections' side took the form it has now:
	// for an update or a delete, when the section's heading and body became
	// what they are, from its revisions; for an insert, when a section under
	// this heading was last removed, or 0 when none ever was.
	SectionsChangedAt int64 `json:"sections_changed_at,omitempty"`
	// FileVersionID and FileVersionAt name the version of the file the
	// judgement read: the newest the scans recorded at or before
	// SectionsChangedAt.
	FileVersionID     int64  `json:"file_version_id,omitempty"`
	FileVersionAt     int64  `json:"file_version_at,omitempty"`
	ChangedLast       string `json:"changed_last"`
	ChangedLastReason string `json:"changed_last_reason"`
}

// ComparePromptDriftWithSections compares an open or held drift's file
// content with the collection's sections as they are now.
func (s *Store) ComparePromptDriftWithSections(id int64) (*PromptDriftComparison, error) {
	drift, err := s.GetPromptDrift(id)
	if err != nil {
		return nil, err
	}
	comparison, _, err := s.comparePromptDriftWithSections(drift)
	return comparison, err
}

// comparePromptDriftWithSections returns the comparison and, index for index
// with its pieces, the operations that make the sections render the file.
func (s *Store) comparePromptDriftWithSections(drift *PromptDrift) (*PromptDriftComparison, []PromptDriftOperation, error) {
	if drift.Status != PromptDriftStatusOpen && drift.Status != PromptDriftStatusHeld {
		return nil, nil, fmt.Errorf("drift %d is %s; only an open or held drift is compared with the sections", drift.ID, drift.Status)
	}
	disk, err := s.GetPromptDriftDiskContent(drift.ID)
	if err != nil {
		return nil, nil, err
	}
	allSections, err := s.ListPromptSections(drift.CollectionID)
	if err != nil {
		return nil, nil, err
	}
	var sections []PromptSection
	var base []PromptMarkdownSection
	for _, section := range allSections {
		if section.Enabled {
			sections = append(sections, section)
			base = append(base, PromptMarkdownSection{Heading: section.Heading, Body: section.Body})
		}
	}
	changed := SplitPromptMarkdown(string(disk))
	edits := DiffPromptMarkdownSections(base, changed)

	history, err := s.newPromptFileHistory(drift.Path)
	if err != nil {
		return nil, nil, err
	}
	comparison := &PromptDriftComparison{DriftID: drift.ID, CollectionID: drift.CollectionID, Path: drift.Path, Pieces: []PromptDriftComparedSection{}}
	operations := []PromptDriftOperation{}
	for _, edit := range edits {
		var piece PromptDriftComparedSection
		var operation PromptDriftOperation
		switch edit.Kind {
		case PromptMarkdownEditUpdate:
			section := sections[edit.BaseIndex]
			piece = PromptDriftComparedSection{Kind: edit.Kind, SectionID: section.ID, Heading: changed[edit.ChangedIndex].Heading,
				FileBody: changed[edit.ChangedIndex].Body, SectionBody: section.Body}
			operation = PromptDriftOperation{Kind: edit.Kind, SectionID: section.ID, Heading: piece.Heading, Body: piece.FileBody}
			if piece.Heading != section.Heading {
				piece.PreviousHeading = section.Heading
				operation.PreviousHeading = section.Heading
			}
			if err := s.judgeUpdateOrDelete(&piece, section, history); err != nil {
				return nil, nil, err
			}
		case PromptMarkdownEditDelete:
			section := sections[edit.BaseIndex]
			piece = PromptDriftComparedSection{Kind: edit.Kind, SectionID: section.ID, Heading: section.Heading, SectionBody: section.Body}
			operation = PromptDriftOperation{Kind: edit.Kind, SectionID: section.ID, Heading: section.Heading}
			if err := s.judgeUpdateOrDelete(&piece, section, history); err != nil {
				return nil, nil, err
			}
		case PromptMarkdownEditInsert:
			piece = PromptDriftComparedSection{Kind: edit.Kind, Heading: changed[edit.ChangedIndex].Heading, FileBody: changed[edit.ChangedIndex].Body}
			operation = PromptDriftOperation{Kind: edit.Kind, Heading: piece.Heading, Body: piece.FileBody, Tags: []string{}}
			switch {
			case edit.AfterBaseIndex >= 0:
				operation.AfterSectionID = sections[edit.AfterBaseIndex].ID
			case len(sections) > 0:
				operation.BeforeSectionID = sections[0].ID
			}
			if err := s.judgeInsert(&piece, drift.CollectionID, history); err != nil {
				return nil, nil, err
			}
		default:
			return nil, nil, fmt.Errorf("unknown edit kind %q", edit.Kind)
		}
		comparison.Pieces = append(comparison.Pieces, piece)
		operations = append(operations, operation)
	}
	return comparison, operations, nil
}

// judgeUpdateOrDelete says which side changed last for a section the file
// holds different text for, or lacks.
func (s *Store) judgeUpdateOrDelete(piece *PromptDriftComparedSection, section PromptSection, history *promptFileHistory) error {
	since, err := s.promptSectionTextSince(section)
	if err != nil {
		return err
	}
	if since == 0 {
		piece.ChangedLast = PromptDriftChangedLastUnknown
		piece.ChangedLastReason = "no revision of the section holds its text as it is now"
		return nil
	}
	piece.SectionsChangedAt = since
	version, found, err := history.atOrBefore(since)
	if err != nil {
		return err
	}
	if !found {
		piece.ChangedLast = PromptDriftChangedLastUnknown
		piece.ChangedLastReason = history.whyNoVersion()
		return nil
	}
	piece.FileVersionID, piece.FileVersionAt = version.id, version.createdAt
	if piece.Kind == PromptMarkdownEditUpdate {
		if version.holds(PromptMarkdownSection{Heading: piece.Heading, Body: piece.FileBody}) {
			piece.ChangedLast = PromptDriftChangedLastSections
			piece.ChangedLastReason = "the file already read this way when the section took its present text, so adopting the file would undo that later change"
		} else {
			piece.ChangedLast = PromptDriftChangedLastFile
			piece.ChangedLastReason = "the file took this text after the section took its present text"
		}
		return nil
	}
	if version.holdsHeading(section.Heading) {
		piece.ChangedLast = PromptDriftChangedLastFile
		piece.ChangedLastReason = "the file still had this heading when the section took its present text, and dropped it later"
	} else {
		piece.ChangedLast = PromptDriftChangedLastSections
		piece.ChangedLastReason = "the file did not have this heading when the section took its present text, so the file lags the sections"
	}
	return nil
}

// judgeInsert says which side changed last for a section the file has and the
// sections lack.
func (s *Store) judgeInsert(piece *PromptDriftComparedSection, collectionID int64, history *promptFileHistory) error {
	var removedAt int64
	err := s.db.QueryRow(`SELECT created_at FROM prompt_section_revisions WHERE collection_id=$1 AND operation='delete' AND heading=$2 ORDER BY id DESC LIMIT 1`,
		collectionID, piece.Heading).Scan(&removedAt)
	if errors.Is(err, sql.ErrNoRows) {
		piece.ChangedLast = PromptDriftChangedLastFile
		piece.ChangedLastReason = "the sections never had a section under this heading"
		return nil
	}
	if err != nil {
		return err
	}
	piece.SectionsChangedAt = removedAt
	version, found, err := history.atOrBefore(removedAt)
	if err != nil {
		return err
	}
	if !found {
		piece.ChangedLast = PromptDriftChangedLastUnknown
		piece.ChangedLastReason = "a section under this heading was removed from the sections; " + history.whyNoVersion()
		return nil
	}
	piece.FileVersionID, piece.FileVersionAt = version.id, version.createdAt
	if version.holdsHeading(piece.Heading) {
		piece.ChangedLast = PromptDriftChangedLastSections
		piece.ChangedLastReason = "the file already had this heading when a section under it was removed from the sections, so adopting the file would bring back a removed section"
	} else {
		piece.ChangedLast = PromptDriftChangedLastFile
		piece.ChangedLastReason = "a section under this heading was removed from the sections, and the file added it again later"
	}
	return nil
}

// promptSectionTextSince is when the section's heading and body became what
// they are now: the oldest revision in the newest unbroken run that holds
// them. 0 means no revision holds them.
func (s *Store) promptSectionTextSince(section PromptSection) (int64, error) {
	rows, err := s.db.Query(`SELECT heading, body, created_at FROM prompt_section_revisions WHERE section_id=$1 ORDER BY id DESC`, section.ID)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var since int64
	for rows.Next() {
		var heading, body string
		var createdAt int64
		if err := rows.Scan(&heading, &body, &createdAt); err != nil {
			return 0, err
		}
		if heading != section.Heading || body != section.Body {
			break
		}
		since = createdAt
	}
	return since, rows.Err()
}

// promptFileHistory reads a prompt file's recorded versions as the scans and
// renders saw them, splitting each one at most once.
type promptFileHistory struct {
	store         *Store
	path          string
	trackedFileID int64 // 0 when the file is not tracked
	split         map[int64]*promptFileVersionSections
}

type promptFileVersionSections struct {
	id, createdAt int64
	sections      []PromptMarkdownSection
}

func (v *promptFileVersionSections) holds(wanted PromptMarkdownSection) bool {
	for _, section := range v.sections {
		if section == wanted {
			return true
		}
	}
	return false
}

func (v *promptFileVersionSections) holdsHeading(heading string) bool {
	for _, section := range v.sections {
		if section.Heading == heading {
			return true
		}
	}
	return false
}

func (s *Store) newPromptFileHistory(path string) (*promptFileHistory, error) {
	history := &promptFileHistory{store: s, path: path, split: map[int64]*promptFileVersionSections{}}
	file, err := s.findTrackedFileByPath(path)
	if errors.Is(err, sql.ErrNoRows) {
		return history, nil
	}
	if err != nil {
		return nil, err
	}
	history.trackedFileID = file.ID
	return history, nil
}

func (h *promptFileHistory) whyNoVersion() string {
	if h.trackedFileID == 0 {
		return fmt.Sprintf("%s is not a tracked file, so it has no history to judge by", h.path)
	}
	return "the file's recorded history starts after that, so there is no telling"
}

// atOrBefore returns the newest version recorded at or before the time, and
// false when there is none.
func (h *promptFileHistory) atOrBefore(at int64) (*promptFileVersionSections, bool, error) {
	if h.trackedFileID == 0 {
		return nil, false, nil
	}
	var id, createdAt int64
	err := h.store.db.QueryRow(`SELECT id, created_at FROM tracked_file_versions WHERE tracked_file_id=$1 AND created_at<=$2 ORDER BY created_at DESC, id DESC LIMIT 1`,
		h.trackedFileID, at).Scan(&id, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if version, ok := h.split[id]; ok {
		return version, true, nil
	}
	content, err := h.store.ReadVersionContent(id)
	if err != nil {
		return nil, false, fmt.Errorf("read version %d of %s: %w", id, h.path, err)
	}
	version := &promptFileVersionSections{id: id, createdAt: createdAt, sections: SplitPromptMarkdown(string(content))}
	h.split[id] = version
	return version, true, nil
}

// adoptionHoldReason says why an adopted file waits, or "" when it applies at
// once. It is promptDriftHoldReason's rule plus one: text that may be newer
// in the sections than in the file waits for a person.
func adoptionHoldReason(comparison *PromptDriftComparison, operations []PromptDriftOperation) string {
	for _, piece := range comparison.Pieces {
		if piece.Kind == PromptMarkdownEditDelete || piece.PreviousHeading != "" || piece.ChangedLast != PromptDriftChangedLastFile {
			return PromptDriftHeldReasonAdoptionWaitsForAPerson
		}
	}
	return promptDriftHoldReason(operations)
}

// AdoptPromptDriftFile maps a drifted file onto the collection's sections as
// they are now, so that applying the drift makes the sections render the
// file, and applies it at once when nothing in it needs anyone: text the file
// changed last applies, added sections wait for their tags, and the rest waits
// for a person (adoptionHoldReason). It is for a drift held with no
// operations, and for one an earlier adoption left waiting for a person, whose
// mapping it works out again against the sections as they are now. Its twins
// get the same operations. It does not render; the caller does when applied
// is true.
func (s *Store) AdoptPromptDriftFile(id int64) (drift *PromptDrift, applied bool, err error) {
	drift, err = s.GetPromptDrift(id)
	if err != nil {
		return nil, false, err
	}
	if drift.Status != PromptDriftStatusOpen && drift.Status != PromptDriftStatusHeld {
		return nil, false, fmt.Errorf("drift %d is %s; only an open or held drift can be adopted", id, drift.Status)
	}
	if len(drift.Operations) > 0 && drift.HeldReason != PromptDriftHeldReasonAdoptionWaitsForAPerson {
		return nil, false, fmt.Errorf("drift %d already maps onto its sections with %d operations; approve or dismiss it instead", id, len(drift.Operations))
	}
	current, err := os.ReadFile(drift.Path)
	if err != nil {
		return nil, false, err
	}
	if sha256Hex(current) != drift.DiskSHA256 {
		return nil, false, fmt.Errorf("%s changed again since drift %d was recorded; reconcile to pick up the new content", drift.Path, id)
	}
	comparison, operations, err := s.comparePromptDriftWithSections(drift)
	if err != nil {
		return nil, false, err
	}
	reason := adoptionHoldReason(comparison, operations)
	encoded, err := json.Marshal(operations)
	if err != nil {
		return nil, false, err
	}
	status := PromptDriftStatusHeld
	if reason == "" {
		status = PromptDriftStatusOpen
	}
	err = s.inPromptTransaction(func(tx *sql.Tx) error {
		for _, adoptedID := range append([]int64{id}, promptDriftTwinIDs(drift.Twins)...) {
			if _, err := tx.Exec(`UPDATE prompt_drifts SET status=$1, held_reason=$2, operations=$3, annotation=NULL WHERE id=$4`,
				status, nullIfEmpty(reason), string(encoded), adoptedID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	if reason == "" {
		if err := s.ApplyPromptDrift(id, &PromptDriftAnnotation{Note: "adopted from " + drift.Path}); err != nil {
			if holdErr := s.holdPromptDrift(id, "could not be applied: "+err.Error()); holdErr != nil {
				return nil, false, holdErr
			}
		} else {
			applied = true
		}
	}
	drift, err = s.GetPromptDrift(id)
	return drift, applied, err
}
