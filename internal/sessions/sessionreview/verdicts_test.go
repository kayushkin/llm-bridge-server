package sessionreview

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

func TestSkipTurnReviewReason(t *testing.T) {
	chat := func(change func(*store.Session)) *store.Session {
		session := &store.Session{Type: msg.SessionTypeInteractive, Purpose: "chat", PrincipalID: "principal_000001"}
		change(session)
		return session
	}
	cases := []struct {
		name    string
		session *store.Session
		state   msg.SessionState
		skipped bool
	}{
		{name: "a settled chat", session: chat(func(*store.Session) {}), state: msg.SessionIdle},
		{name: "a chat waiting on the person", session: chat(func(*store.Session) {}), state: msg.SessionAwaitingUser},
		{name: "a worker", session: chat(func(session *store.Session) { session.Type = msg.SessionTypeAutonomous }), state: msg.SessionIdle, skipped: true},
		{name: "the renamer", session: chat(func(session *store.Session) { session.Purpose = store.RenamerSessionPurpose }), state: msg.SessionIdle, skipped: true},
		{name: "a chat with no principal", session: chat(func(session *store.Session) { session.PrincipalID = "" }), state: msg.SessionIdle, skipped: true},
		{name: "a turn that errored", session: chat(func(*store.Session) {}), state: msg.SessionError, skipped: true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			reason := skipTurnReviewReason(testCase.session, testCase.state)
			if (reason != "") != testCase.skipped {
				t.Fatalf("skip reason %q, want skipped %v", reason, testCase.skipped)
			}
		})
	}
}

func TestFindingsFromVerdictHoldsTheModelToWhatItWasShown(t *testing.T) {
	review := TurnReview{FollowUpEventID: 42, LooseEndIDs: []string{"loose_end_a", "loose_end_b"}}
	judgement := func(kind FailureKind) *turnReviewJudgement {
		return &turnReviewJudgement{FailureKind: kind, Reason: "It said the deploy was live without checking."}
	}
	row := func(id string, kind FailureKind) looseEndJudgementRow {
		return looseEndJudgementRow{ID: id, FailureKind: kind, Reason: "A failing test was left unrecorded."}
	}
	complete := turnReviewVerdict{FollowUp: judgement(FailureClaimedWithoutChecking),
		LooseEnds: []looseEndJudgementRow{row("loose_end_a", FailureLeftFailureUnfiled), row("loose_end_b", FailureNone)}}

	findings, err := findingsFromVerdict(review, complete)
	if err != nil {
		t.Fatalf("a complete verdict: %v", err)
	}
	if len(findings) != 3 || findings[0].EvidenceKind != EvidencePersonFollowUp || findings[0].EvidenceRef != "42" ||
		findings[1].EvidenceRef != "loose_end_a" || findings[2].FailureKind != FailureNone {
		t.Fatalf("findings %+v", findings)
	}

	refused := map[string]turnReviewVerdict{
		"the follow-up left out": {LooseEnds: complete.LooseEnds},
		"a loose end left out":   {FollowUp: complete.FollowUp, LooseEnds: complete.LooseEnds[:1]},
		"a loose end never shown": {FollowUp: complete.FollowUp,
			LooseEnds: append(slices.Clone(complete.LooseEnds), row("loose_end_c", FailureOther))},
		"a loose end judged twice": {FollowUp: complete.FollowUp,
			LooseEnds: append(slices.Clone(complete.LooseEnds), row("loose_end_a", FailureNone))},
		"a kind off the vocabulary": {FollowUp: judgement("forgot_to_smile"), LooseEnds: complete.LooseEnds},
		"no reason":                 {FollowUp: &turnReviewJudgement{FailureKind: FailureMisreadRequest, Reason: "  "}, LooseEnds: complete.LooseEnds},
	}
	for name, verdict := range refused {
		t.Run(name, func(t *testing.T) {
			if findings, err := findingsFromVerdict(review, verdict); err == nil {
				t.Fatalf("accepted %+v", findings)
			}
		})
	}
}

func TestTurnReviewPromptCarriesTheEvidenceAndTheVocabulary(t *testing.T) {
	evidence := turnEvidence{
		turn: store.FinishedTurn{FollowUp: &store.FollowUp{Text: "That is not live, the page still shows the old menu.",
			PreviousReply: "The menu change is live on dash."}},
		looseEnds: []msg.LooseEnd{{ID: "loose_end_1", Text: "TestDiscoverSessions fails on main", State: msg.LooseEndOpen,
			CreatedAt: time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)}},
	}
	prompt := turnReviewPrompt(evidence)
	for _, want := range []string{"The menu change is live on dash.", "the page still shows the old menu", "id loose_end_1", "TestDiscoverSessions"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt lacks %q:\n%s", want, prompt)
		}
	}
	system := turnReviewSystemPromptText()
	for _, description := range FailureKinds {
		if !strings.Contains(system, "- "+string(description.Kind)+": ") {
			t.Fatalf("system prompt lacks failure kind %s", description.Kind)
		}
	}
	encoded, err := json.Marshal(turnReviewSchema())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"claimed_without_checking"`) {
		t.Fatalf("the schema's enum is not the vocabulary: %s", encoded)
	}

	noFollowUp := turnReviewPrompt(turnEvidence{turn: store.FinishedTurn{}, looseEnds: evidence.looseEnds})
	if !strings.Contains(noFollowUp, "leave follow_up out") {
		t.Fatalf("a review with no follow-up must say so:\n%s", noFollowUp)
	}
}

func TestGroupFindingsCountsChatsNotFindings(t *testing.T) {
	finding := func(session string, kind FailureKind) Finding {
		return Finding{SessionID: session, FailureKind: kind}
	}
	groups := groupFindings([]Finding{
		finding("br_1", FailureClaimedWithoutChecking), finding("br_1", FailureClaimedWithoutChecking), finding("br_1", FailureClaimedWithoutChecking),
		finding("br_2", FailureLeftFailureUnfiled), finding("br_3", FailureLeftFailureUnfiled),
		finding("br_2", FailureClaimedWithoutChecking),
	})
	if len(groups) != 2 {
		t.Fatalf("groups %+v", groups)
	}
	if groups[0].FailureKind != FailureClaimedWithoutChecking || groups[0].ChatCount != 2 || len(groups[0].Members) != 4 {
		t.Fatalf("first group %+v: the kind with more findings and as many chats comes first", groups[0])
	}
	if groups[1].ChatCount != 2 || len(groups[1].Members) != 2 {
		t.Fatalf("second group %+v", groups[1])
	}
}

func TestEarnsProposal(t *testing.T) {
	cases := []struct {
		group FailureGroup
		want  bool
	}{
		{FailureGroup{FailureKind: FailureClaimedWithoutChecking, ChatCount: MinimumChatsForProposal}, true},
		{FailureGroup{FailureKind: FailureClaimedWithoutChecking, ChatCount: MinimumChatsForProposal - 1}, false},
		{FailureGroup{FailureKind: FailureOther, ChatCount: 50}, false},
		{FailureGroup{FailureKind: FailureNone, ChatCount: 50}, false},
		{FailureGroup{FailureKind: "renamed_since", ChatCount: 50}, false},
	}
	for _, testCase := range cases {
		if got := earnsProposal(testCase.group); got != testCase.want {
			t.Errorf("earnsProposal(%s, %d chats) = %v, want %v", testCase.group.FailureKind, testCase.group.ChatCount, got, testCase.want)
		}
	}
}

func TestDraftFromAnswer(t *testing.T) {
	draft, failure := draftFromAnswer(json.RawMessage(`{"fix_kind":"code_check","title":" Check the deploy before saying live ","target":"deploy-gate","body":"Read the ledger."}`))
	if failure != nil || draft.FixKind != FixCodeCheck || draft.Title != "Check the deploy before saying live" {
		t.Fatalf("draft %+v failure %+v", draft, failure)
	}
	for name, answer := range map[string]string{
		"an unknown fix kind": `{"fix_kind":"vibes","title":"t","target":"","body":"b"}`,
		"no body":             `{"fix_kind":"skill","title":"t","target":"","body":" "}`,
		"not json":            `{"fix_kind":`,
	} {
		if _, failure := draftFromAnswer(json.RawMessage(answer)); failure == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestProposalPromptShowsReasonsNotChatText(t *testing.T) {
	run := ReviewRun{ChatsInWindow: 120, WindowStart: time.Date(2026, 11, 9, 0, 0, 0, 0, time.UTC), WindowEnd: time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)}
	group := FailureGroup{FailureKind: FailureClaimedWithoutChecking, ChatCount: 3, FindingCount: 3, Members: []Finding{
		{SessionID: "br_1", EvidenceKind: EvidenceLooseEnd, Reason: "older reason"},
		{SessionID: "br_2", EvidenceKind: EvidencePersonFollowUp, Reason: "newer reason"},
	}}
	prompt := proposalPrompt(run, group, nil)
	if !strings.Contains(prompt, "In 3 of 120 chats") || strings.Index(prompt, "newer reason") > strings.Index(prompt, "older reason") {
		t.Fatalf("prompt:\n%s", prompt)
	}
	if strings.Contains(prompt, "dismissed") {
		t.Fatalf("a kind nobody dismissed shows no dismissals:\n%s", prompt)
	}
	dismissed := []ChangeProposal{{Draft: &ProposalDraft{Title: "Add a rule to the host prompt", FixKind: FixPromptEdit, Target: "host prompt"},
		Dismissal: &ProposalDecision{Note: "prose rules are not followed; want a check"}}}
	withDismissal := proposalPrompt(run, group, dismissed)
	if !strings.Contains(withDismissal, "Add a rule to the host prompt") || !strings.Contains(withDismissal, "prose rules are not followed; want a check") {
		t.Fatalf("an earlier dismissal and its reason reach the next draft:\n%s", withDismissal)
	}
	if !strings.Contains(proposalSystemPromptText(), "- prompt_removal: ") {
		t.Fatal("the drafting prompt lists every fix kind")
	}
}
