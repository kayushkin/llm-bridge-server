package model

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// A suggestion is what a model proposes for one card and a person accepts or
// dismisses. The model never changes the card: an accepted suggestion is a
// write the accepting person makes, under their own name and their own
// access, and a model's output on its own is never a review or a note.

// SuggestionKind names what a suggestion proposes.
type SuggestionKind string

const (
	// SuggestionSummary is a short account of the card for the people working
	// it. Accepted, it becomes an internal note of kind "summary".
	SuggestionSummary SuggestionKind = "summary"
	// SuggestionChecklist is a list of steps to take. Accepted, it becomes an
	// internal note of kind "checklist".
	SuggestionChecklist SuggestionKind = "checklist"
	// SuggestionReplyDraft is a reply to the requester. Accepted, it becomes
	// an internal note of kind "reply_draft": the reviewed text, kept on the
	// card. Accepting it sends nothing.
	SuggestionReplyDraft SuggestionKind = "reply_draft"
	// SuggestionLabels is the board classifier's decision for the card.
	// Accepted, it becomes a classification review by the accepting person,
	// which sets the card's labels.
	SuggestionLabels SuggestionKind = "labels"
)

// SuggestionKinds lists every kind, in the order GET /suggestion-kinds serves.
var SuggestionKinds = []SuggestionKind{SuggestionSummary, SuggestionChecklist, SuggestionReplyDraft, SuggestionLabels}

// ValidSuggestionKind reports whether kind is one of SuggestionKinds.
func ValidSuggestionKind(kind SuggestionKind) bool {
	for _, known := range SuggestionKinds {
		if kind == known {
			return true
		}
	}
	return false
}

// SuggestionState is where a suggestion is in its life.
type SuggestionState string

const (
	// SuggestionGenerating: the operation that writes the proposal has been
	// asked for and has not ended.
	SuggestionGenerating SuggestionState = "generating"
	// SuggestionProposed: the proposal is written and waits for a person.
	SuggestionProposed SuggestionState = "proposed"
	// SuggestionAccepted: a person accepted it and its effect was made.
	SuggestionAccepted SuggestionState = "accepted"
	// SuggestionDismissed: a person turned it down.
	SuggestionDismissed SuggestionState = "dismissed"
	// SuggestionSuperseded: a newer proposal of the same kind replaced it.
	SuggestionSuperseded SuggestionState = "superseded"
	// SuggestionFailed: no proposal was written. Asking again makes a new
	// suggestion; a failed one is never run again.
	SuggestionFailed SuggestionState = "failed"
)

// SuggestionStates lists every state.
var SuggestionStates = []SuggestionState{SuggestionGenerating, SuggestionProposed, SuggestionAccepted,
	SuggestionDismissed, SuggestionSuperseded, SuggestionFailed}

// ValidSuggestionState reports whether state is one of SuggestionStates.
func ValidSuggestionState(state SuggestionState) bool {
	for _, known := range SuggestionStates {
		if state == known {
			return true
		}
	}
	return false
}

// Suggestion is one proposal for one card.
type Suggestion struct {
	// ID is suggestion_000001.
	ID      string          `json:"id"`
	CardID  string          `json:"card_id"`
	BoardID string          `json:"board_id"`
	Kind    SuggestionKind  `json:"kind"`
	State   SuggestionState `json:"state"`
	// RequestedBy is the principal that asked for it; empty when the internal
	// service did.
	RequestedBy string `json:"requested_by,omitempty"`
	// OrganizationID is the board's organization, whose operations budget the
	// model run was charged to.
	OrganizationID string `json:"organization_id,omitempty"`
	// OperationID is the llm-bridge-server operation that wrote the proposal.
	// The model, its cost and its trace are that operation's.
	OperationID string `json:"operation_id,omitempty"`
	// SourceItemUpdatedAt is the version of the card's content the model
	// read. An acceptance is refused once the content has moved on from it.
	SourceItemUpdatedAt time.Time `json:"source_item_updated_at"`
	// SourceLabelsRevision and SourceTaxonomyRevision are set for labels: the
	// card's labels revision and the board's taxonomy revision the decision
	// was made against.
	SourceLabelsRevision   *int64 `json:"source_labels_revision,omitempty"`
	SourceTaxonomyRevision *int64 `json:"source_taxonomy_revision,omitempty"`
	// Proposal is what the model wrote, in its kind's shape. Never changed
	// once stored.
	Proposal json.RawMessage `json:"proposal,omitempty"`
	// FailureCode and FailureMessage say why a failed suggestion has no
	// proposal.
	FailureCode    string `json:"failure_code,omitempty"`
	FailureMessage string `json:"failure_message,omitempty"`
	// DecidedBy is the person who accepted or dismissed it.
	DecidedBy    string     `json:"decided_by,omitempty"`
	DecidedAt    *time.Time `json:"decided_at,omitempty"`
	DecisionNote string     `json:"decision_note,omitempty"`
	// AcceptedProposal is what the person accepted when they changed the
	// proposal first; absent when they accepted it as written.
	AcceptedProposal json.RawMessage `json:"accepted_proposal,omitempty"`
	// Effect is the write the acceptance made, as its owner answered it: the
	// note, or the classification review with the card's labels.
	Effect json.RawMessage `json:"effect,omitempty"`
	// SupersededBy is the newer suggestion that replaced this one.
	SupersededBy string    `json:"superseded_by,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// SuggestionKindDescription is one row of GET /suggestion-kinds.
type SuggestionKindDescription struct {
	Kind SuggestionKind `json:"kind"`
	// Proposal describes the JSON a proposal of this kind holds.
	Proposal string `json:"proposal"`
	// Effect says what accepting one does.
	Effect string `json:"effect"`
	// Editable is whether an acceptance may carry a changed proposal.
	Editable bool `json:"editable"`
}

// SuggestionVocabulary is GET /suggestion-kinds: the kinds and the states.
type SuggestionVocabulary struct {
	Kinds  []SuggestionKindDescription `json:"kinds"`
	States []SuggestionState           `json:"states"`
}

// DescribeSuggestionKinds is the vocabulary as served.
func DescribeSuggestionKinds() SuggestionVocabulary {
	return SuggestionVocabulary{
		Kinds: []SuggestionKindDescription{
			{Kind: SuggestionSummary, Proposal: `{"text": string}`, Editable: true,
				Effect: `an internal note of kind "summary" on the card, written by the person who accepted it`},
			{Kind: SuggestionChecklist, Proposal: `{"items": [string]}`, Editable: true,
				Effect: `an internal note of kind "checklist" on the card, written by the person who accepted it`},
			{Kind: SuggestionReplyDraft, Proposal: `{"body": string}`, Editable: true,
				Effect: `an internal note of kind "reply_draft" on the card holding the reviewed text; nothing is sent`},
			{Kind: SuggestionLabels, Proposal: `{"decision_id": string, "selections": {axis id: [value id]}, "rationale": string}`, Editable: false,
				Effect: `a classification review of the decision by the person who accepted it, which sets the card's labels; to change the labels, review the decision with action "correct" instead`},
		},
		States: SuggestionStates,
	}
}

// CreateSuggestionRequest is POST /cards/{id}/suggestions.
type CreateSuggestionRequest struct {
	Kind SuggestionKind `json:"kind"`
	// BoardID names which of the card's boards the suggestion is for: the
	// board whose organization pays for the model run and, for labels, whose
	// taxonomy classifies the card. It may be left out for a card on one
	// board.
	BoardID string `json:"board_id,omitempty"`
}

// CreateSuggestionResponse is the answer to POST /cards/{id}/suggestions.
type CreateSuggestionResponse struct {
	Suggestion  Suggestion `json:"suggestion"`
	OperationID string     `json:"operation_id"`
}

// AcceptSuggestionRequest is POST /suggestions/{id}/accept.
type AcceptSuggestionRequest struct {
	// ExpectedItemUpdatedAt is the version of the card's content the person
	// was looking at, when the client sends it. The acceptance is refused
	// when the content is at any other version.
	ExpectedItemUpdatedAt *time.Time `json:"expected_item_updated_at,omitempty"`
	// Proposal replaces the model's proposal with the person's own edit, in
	// the same shape. Kinds that are not editable refuse it.
	Proposal json.RawMessage `json:"proposal,omitempty"`
	Note     string          `json:"note,omitempty"`
}

// DismissSuggestionRequest is POST /suggestions/{id}/dismiss.
type DismissSuggestionRequest struct {
	Note string `json:"note,omitempty"`
}

// SuggestionStaleResponse is the 412 an acceptance gets when the card's
// content is no longer the version the model read: the suggestion, still
// proposed, and the content as it is now.
type SuggestionStaleResponse struct {
	Error      string         `json:"error"`
	Code       string         `json:"code"`
	Suggestion Suggestion     `json:"suggestion"`
	Current    map[string]any `json:"current"`
}

// SuggestionDecidedEventDetail is the detail of a suggestion_accepted or
// suggestion_dismissed event.
type SuggestionDecidedEventDetail struct {
	SuggestionID string         `json:"suggestion_id"`
	Kind         SuggestionKind `json:"kind"`
}

const (
	// EventSuggestionAccepted and EventSuggestionDismissed put a person's
	// decision on a suggestion on the card's timeline. Only the store writes
	// them: the generic event route refuses both.
	EventSuggestionAccepted  EventKind = "suggestion_accepted"
	EventSuggestionDismissed EventKind = "suggestion_dismissed"
)

// Bounds on a proposal's text. A model that writes more than this did not
// write a summary, a checklist or a reply.
const (
	MaximumSuggestionTextCharacters          = 20000
	MaximumSuggestionChecklistItems          = 50
	MaximumSuggestionChecklistItemCharacters = 1000
	MaximumSuggestionDecisionNoteCharacters  = 2000
)

// SummaryProposal, ChecklistProposal, ReplyDraftProposal and LabelsProposal
// are the shapes a proposal holds, one per kind.
type SummaryProposal struct {
	Text string `json:"text"`
}

type ChecklistProposal struct {
	Items []string `json:"items"`
}

type ReplyDraftProposal struct {
	Body string `json:"body"`
}

type LabelsProposal struct {
	// DecisionID is the classification decision the board's classifier
	// published for the card.
	DecisionID string `json:"decision_id"`
	// Selections maps axis id to value ids, as the classifier chose them.
	Selections map[string][]string `json:"selections"`
	Rationale  string              `json:"rationale,omitempty"`
}

// SuggestionProposalSchema is the JSON Schema a model's answer for a text
// kind must follow. Labels has none: its proposal is the classifier's
// decision, not a completion.
func SuggestionProposalSchema(kind SuggestionKind) (json.RawMessage, bool) {
	switch kind {
	case SuggestionSummary:
		return json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}},"required":["text"],"additionalProperties":false}`), true
	case SuggestionChecklist:
		return json.RawMessage(`{"type":"object","properties":{"items":{"type":"array","items":{"type":"string"}}},"required":["items"],"additionalProperties":false}`), true
	case SuggestionReplyDraft:
		return json.RawMessage(`{"type":"object","properties":{"body":{"type":"string"}},"required":["body"],"additionalProperties":false}`), true
	}
	return nil, false
}

// NormalizeSuggestionProposal checks raw against kind's shape and answers it
// re-encoded, so what is stored holds exactly the fields the kind has. It
// never repairs a proposal: one that does not fit is refused.
func NormalizeSuggestionProposal(kind SuggestionKind, raw json.RawMessage) (json.RawMessage, error) {
	strict := func(target any) error {
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(target); err != nil {
			return fmt.Errorf("a %s proposal must be %s: %w", kind, proposalShape(kind), err)
		}
		if decoder.More() {
			return fmt.Errorf("a %s proposal must be one JSON object", kind)
		}
		return nil
	}
	boundedText := func(field, text string) error {
		if strings.TrimSpace(text) == "" {
			return fmt.Errorf("a %s proposal needs %s", kind, field)
		}
		if utf8.RuneCountInString(text) > MaximumSuggestionTextCharacters {
			return fmt.Errorf("%s is %d characters; a %s proposal holds at most %d", field, utf8.RuneCountInString(text), kind, MaximumSuggestionTextCharacters)
		}
		return nil
	}
	switch kind {
	case SuggestionSummary:
		var proposal SummaryProposal
		if err := strict(&proposal); err != nil {
			return nil, err
		}
		if err := boundedText("text", proposal.Text); err != nil {
			return nil, err
		}
		return json.Marshal(proposal)
	case SuggestionChecklist:
		var proposal ChecklistProposal
		if err := strict(&proposal); err != nil {
			return nil, err
		}
		if len(proposal.Items) == 0 {
			return nil, fmt.Errorf("a checklist proposal needs at least one item")
		}
		if len(proposal.Items) > MaximumSuggestionChecklistItems {
			return nil, fmt.Errorf("a checklist proposal holds at most %d items, not %d", MaximumSuggestionChecklistItems, len(proposal.Items))
		}
		for index, item := range proposal.Items {
			if strings.TrimSpace(item) == "" {
				return nil, fmt.Errorf("checklist item %d is empty", index+1)
			}
			if strings.ContainsAny(item, "\r\n") {
				return nil, fmt.Errorf("checklist item %d holds a line break; an item is one line", index+1)
			}
			if utf8.RuneCountInString(item) > MaximumSuggestionChecklistItemCharacters {
				return nil, fmt.Errorf("checklist item %d is %d characters; an item holds at most %d", index+1, utf8.RuneCountInString(item), MaximumSuggestionChecklistItemCharacters)
			}
		}
		return json.Marshal(proposal)
	case SuggestionReplyDraft:
		var proposal ReplyDraftProposal
		if err := strict(&proposal); err != nil {
			return nil, err
		}
		if err := boundedText("body", proposal.Body); err != nil {
			return nil, err
		}
		return json.Marshal(proposal)
	case SuggestionLabels:
		var proposal LabelsProposal
		if err := strict(&proposal); err != nil {
			return nil, err
		}
		if proposal.DecisionID == "" {
			return nil, fmt.Errorf("a labels proposal needs decision_id")
		}
		return json.Marshal(proposal)
	}
	return nil, fmt.Errorf("kind %q is not one of %v (GET /suggestion-kinds)", kind, SuggestionKinds)
}

func proposalShape(kind SuggestionKind) string {
	for _, description := range DescribeSuggestionKinds().Kinds {
		if description.Kind == kind {
			return description.Proposal
		}
	}
	return "a JSON object"
}

// SuggestionNoteBody is the text of the note an accepted suggestion of a text
// kind becomes. proposal must already be normalized.
func SuggestionNoteBody(kind SuggestionKind, proposal json.RawMessage) (string, error) {
	switch kind {
	case SuggestionSummary:
		var summary SummaryProposal
		if err := json.Unmarshal(proposal, &summary); err != nil {
			return "", err
		}
		return summary.Text, nil
	case SuggestionChecklist:
		var checklist ChecklistProposal
		if err := json.Unmarshal(proposal, &checklist); err != nil {
			return "", err
		}
		lines := make([]string, len(checklist.Items))
		for index, item := range checklist.Items {
			lines[index] = "- [ ] " + item
		}
		return strings.Join(lines, "\n"), nil
	case SuggestionReplyDraft:
		var reply ReplyDraftProposal
		if err := json.Unmarshal(proposal, &reply); err != nil {
			return "", err
		}
		return reply.Body, nil
	}
	return "", fmt.Errorf("an accepted %s suggestion does not become a note", kind)
}
