package sessionreview

import "slices"

// FailureKind is what a finding says went wrong in a turn. The list came from
// a study of four weeks of chats on 2026-12-07 (note
// c2f4c55a-5565-4fd5-99d6-6147e82b3f37): each kind is a group that recurred
// across several chats there.
type FailureKind string

const (
	FailureNone                   FailureKind = "none"
	FailureClaimedWithoutChecking FailureKind = "claimed_without_checking"
	FailureMisreadRequest         FailureKind = "misread_request"
	FailureActedWithoutApproval   FailureKind = "acted_without_approval"
	FailureLeftFailureUnfiled     FailureKind = "left_failure_unfiled"
	FailureTurnErrorResent        FailureKind = "turn_error_resent"
	FailurePoorQuality            FailureKind = "poor_quality"
	FailureSystemProblem          FailureKind = "system_problem"
	FailureOther                  FailureKind = "other"
)

// FailureKindDescription is one failure kind as the judge and a reader see it.
type FailureKindDescription struct {
	Kind        FailureKind `json:"kind"`
	Description string      `json:"description"`
	// Proposable is false for the two kinds no change can target: none, and
	// other, which names no failure a draft could aim at.
	Proposable bool `json:"proposable"`
}

// FailureKinds is the vocabulary, in the order the judge reads it.
var FailureKinds = []FailureKindDescription{
	{Kind: FailureNone, Description: "Not a failure: a new request, an answer to a question, an approval, thanks, or a problem that is not the assistant's to fix and that it reported."},
	{Kind: FailureClaimedWithoutChecking, Proposable: true, Description: "The assistant said something was done, fixed, live or working without checking it, or its report misstated what happened."},
	{Kind: FailureMisreadRequest, Proposable: true, Description: "The assistant did something other than what was asked, or answered a different question."},
	{Kind: FailureActedWithoutApproval, Proposable: true, Description: "The assistant took a step the person had not approved, or went further than asked."},
	{Kind: FailureLeftFailureUnfiled, Proposable: true, Description: "The assistant saw a failure it did not cause, such as a failing test or a broken service, and neither fixed it nor recorded it anywhere."},
	{Kind: FailureTurnErrorResent, Proposable: true, Description: "The turn ended in an error, a usage limit or a restart, and the person had to send the message again."},
	{Kind: FailurePoorQuality, Proposable: true, Description: "The work was done, but badly enough that the person rejected it or asked for it again."},
	{Kind: FailureSystemProblem, Proposable: true, Description: "The host, a service or a machine was broken and got in the assistant's way: a full disk, a refused token, a service that was down, prompt text that no longer matched the system."},
	{Kind: FailureOther, Description: "A failure none of the kinds above fits. The reason says what it was."},
}

// failureKindValues is every kind's value, for the judge's schema.
func failureKindValues() []string {
	values := make([]string, 0, len(FailureKinds))
	for _, description := range FailureKinds {
		values = append(values, string(description.Kind))
	}
	return values
}

// describeFailureKind finds a kind in the vocabulary; false for a value that
// is not on it.
func describeFailureKind(kind FailureKind) (FailureKindDescription, bool) {
	index := slices.IndexFunc(FailureKinds, func(description FailureKindDescription) bool { return description.Kind == kind })
	if index < 0 {
		return FailureKindDescription{}, false
	}
	return FailureKinds[index], true
}

// FixKind is the kind of change a proposal makes.
type FixKind string

const (
	FixCodeCheck     FixKind = "code_check"
	FixSkill         FixKind = "skill"
	FixPromptEdit    FixKind = "prompt_edit"
	FixPromptRemoval FixKind = "prompt_removal"
	FixTodo          FixKind = "todo"
)

// FixKindDescription is one fix kind as the drafting model and a reader see it.
type FixKindDescription struct {
	Kind        FixKind `json:"kind"`
	Description string  `json:"description"`
}

// FixKinds is the vocabulary, the strongest kind of fix first.
var FixKinds = []FixKindDescription{
	{Kind: FixCodeCheck, Description: "A check in code that catches the failure when it happens: a test, a lint rule, a hook on a tool call, a check at the end of a turn. It works whether or not the assistant remembers a rule."},
	{Kind: FixSkill, Description: "A skill in skill-store that the assistant reads when the task comes up."},
	{Kind: FixPromptEdit, Description: "An edit to the text of one prompt section."},
	{Kind: FixPromptRemoval, Description: "Removing prompt text that is not followed or no longer applies. Every line costs every session its reading, so a removal is a result."},
	{Kind: FixTodo, Description: "A fix a person should make to the system itself, such as a broken service or a missing setting."},
}

func fixKindValues() []string {
	values := make([]string, 0, len(FixKinds))
	for _, description := range FixKinds {
		values = append(values, string(description.Kind))
	}
	return values
}

func knownFixKind(kind FixKind) bool {
	return slices.ContainsFunc(FixKinds, func(description FixKindDescription) bool { return description.Kind == kind })
}

// EvidenceKind is what a finding judged.
type EvidenceKind string

const (
	// EvidencePersonFollowUp is the person's next message, judged against the
	// reply it answers.
	EvidencePersonFollowUp EvidenceKind = "person_follow_up"
	// EvidenceLooseEnd is a problem the brief pass recorded as noticed and
	// dropped (a loose end of kind dropped_problem).
	EvidenceLooseEnd EvidenceKind = "loose_end"
)

// TurnReviewState is where a turn review is.
type TurnReviewState string

const (
	TurnReviewReviewing TurnReviewState = "reviewing"
	TurnReviewReviewed  TurnReviewState = "reviewed"
	TurnReviewFailed    TurnReviewState = "failed"
)

// ProposalState is where a change proposal is.
type ProposalState string

const (
	ProposalDrafting    ProposalState = "drafting"
	ProposalDraftFailed ProposalState = "draft_failed"
	ProposalProposed    ProposalState = "proposed"
	ProposalAccepted    ProposalState = "accepted"
	ProposalDismissed   ProposalState = "dismissed"
	ProposalApplied     ProposalState = "applied"
)

// Vocabulary is GET /session-review/vocabulary.
type Vocabulary struct {
	FailureKinds []FailureKindDescription `json:"failure_kinds"`
	FixKinds     []FixKindDescription     `json:"fix_kinds"`
}
