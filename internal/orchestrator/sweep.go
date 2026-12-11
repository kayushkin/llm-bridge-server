package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/orchestratorstore"
	"github.com/kayushkin/llm-bridge/msg"
)

// The sweep, in code.
//
// Until 2026-12-07 each two-hourly sweep started a session of its own on the
// home session's model, which read what finished sessions left in git and
// offered buttons in its own chat. Measured that day: at least 110 of 213
// sweeps found nothing, and of the 83 buttons the sweeps offered, none was
// pressed (the operator pressed 15 of the 23 offered in the home session's
// own chat). The same problem was offered again by sweep after sweep.
//
// Now the orchestrator does the whole sweep itself, with no model: it reads
// what each finished chat left in git, keeps one leftover per problem until a
// later sweep finds it gone, and writes a receipt. A model is asked only when
// a leftover is new: the home session, where the person reads, is sent the
// new ones and offers a button for each or dismisses it.

// Sweep runs one sweep and answers its receipt. Every outcome is recorded as
// the sweep input's health.
func (s *Service) Sweep(ctx context.Context) (orchestratorstore.SweepReceipt, error) {
	now := time.Now()
	receipt, err := s.runSweep(ctx, now)
	result := ""
	if err == nil {
		result = receipt.Summary()
	}
	s.recordInput(ctx, inputSweep, err, result, now)
	return receipt, err
}

// runSweep reads which chats finished since the last sweep and what they and
// the sessions behind open leftovers left in git, updates the leftovers,
// advances the sweep cursor, reads every other input once so its health is
// fresh, and sends the home session the leftovers it has not yet been sent.
func (s *Service) runSweep(ctx context.Context, now time.Time) (orchestratorstore.SweepReceipt, error) {
	receipt := orchestratorstore.SweepReceipt{At: now}
	_, err := s.home.Ensure(ctx)
	s.recordInput(ctx, inputHomeSession, err, "", now)
	read, err := s.readSweep(ctx)
	if err != nil {
		return receipt, fmt.Errorf("read which chats finished: %w", err)
	}
	for _, completion := range read.brief.NewlyFinished {
		receipt.FinishedSessionIDs = append(receipt.FinishedSessionIDs, completion.SessionID)
	}
	recheck, err := s.store.LeftoverSessionsToCheck(ctx)
	if err != nil {
		return receipt, fmt.Errorf("read the sessions behind open leftovers: %w", err)
	}
	receipt.RecheckedSessions = len(recheck)
	toCheck := unique(append(append([]string{}, receipt.FinishedSessionIDs...), recheck...))

	var findings []orchestratorstore.LeftoverFinding
	checked := map[string]bool{}
	var firstUnreadable error
	for _, sessionID := range toCheck {
		left, err := s.aftermath.ForSession(ctx, sessionID)
		if err != nil {
			if receipt.UnreadableSessions == nil {
				receipt.UnreadableSessions = map[string]string{}
			}
			receipt.UnreadableSessions[sessionID] = err.Error()
			if firstUnreadable == nil {
				firstUnreadable = err
			}
			continue
		}
		checked[sessionID] = true
		sessionFindings, skipped := left.Findings()
		receipt.SkippedUnregisteredRepos += skipped
		for _, finding := range sessionFindings {
			findings = append(findings, orchestratorstore.LeftoverFinding{
				Key: finding.Key, Kind: finding.Kind, RepoPath: finding.RepoPath, RepoStoreID: finding.RepoStoreID,
				Branch: finding.Branch, Worktree: finding.Worktree, Text: finding.Text, SessionID: sessionID,
			})
		}
	}
	if firstUnreadable != nil {
		s.recordInput(ctx, inputGitLeftovers, fmt.Errorf("%d of %d sessions' git moves could not be read; the first: %w", len(receipt.UnreadableSessions), len(toCheck), firstUnreadable), "", now)
	} else {
		s.recordInput(ctx, inputGitLeftovers, nil, "", now)
	}

	changed, err := s.store.ApplyLeftoverFindings(ctx, findings, checked, now)
	if err != nil {
		return receipt, fmt.Errorf("record the leftovers: %w", err)
	}
	for _, leftover := range changed.Opened {
		receipt.OpenedLeftoverIDs = append(receipt.OpenedLeftoverIDs, leftover.ID)
	}
	for _, leftover := range changed.Cleared {
		receipt.ClearedLeftoverIDs = append(receipt.ClearedLeftoverIDs, leftover.ID)
	}
	// The leftovers are recorded before the cursor moves, so a sweep that
	// stops here is checked again whole by the next one, which finds the same
	// leftovers and opens nothing twice.
	if err := s.commitSweep(ctx, read); err != nil {
		return receipt, fmt.Errorf("advance the sweep cursor: %w", err)
	}
	// Every other input is read once a sweep, so its health is never older
	// than one sweep even when nobody talks to the home session.
	s.contextParts(ctx, "sweep", false)
	s.raiseLeftovers(ctx, &receipt, now)
	if err := s.store.RecordSweepReceipt(ctx, receipt); err != nil {
		return receipt, fmt.Errorf("record the sweep's receipt: %w", err)
	}
	log.Printf("[orchestrator] sweep: %s", receipt.Summary())
	return receipt, nil
}

// raiseLeftovers sends the home session the open leftovers it has not been
// sent, in one message, when autonomous mode is on and the week's limit is
// not spent. Leftovers that cannot be sent now are tried again by every later
// sweep, and the leftovers part shows them on the next turn either way.
func (s *Service) raiseLeftovers(ctx context.Context, receipt *orchestratorstore.SweepReceipt, now time.Time) {
	open, err := s.store.Leftovers(ctx, orchestratorstore.LeftoverOpen)
	if err != nil {
		receipt.NotRaisedBecause = "could not read the open leftovers: " + err.Error()
		return
	}
	var unraised []orchestratorstore.Leftover
	for _, leftover := range open {
		if leftover.RaisedAt.IsZero() {
			unraised = append(unraised, leftover)
		}
	}
	if len(unraised) == 0 {
		return
	}
	_, messageID, err := s.sendHeldToTheLimits(ctx, s.leftoversMessage(unraised, now), triggerSweep)
	switch {
	case errors.Is(err, errAutonomousModeOff):
		receipt.NotRaisedBecause = "autonomous mode is off"
		return
	case errors.Is(err, errHomeSessionUnavailable):
		s.recordInput(ctx, inputHomeSession, err, "", now)
		receipt.NotRaisedBecause = "the send failed: " + err.Error()
		return
	case err != nil:
		receipt.NotRaisedBecause = err.Error()
		return
	}
	s.recordInput(ctx, inputHomeSession, nil, "", now)
	ids := make([]string, 0, len(unraised))
	for _, leftover := range unraised {
		ids = append(ids, leftover.ID)
	}
	if err := s.store.MarkLeftoversRaised(ctx, ids, now); err != nil {
		log.Printf("[orchestrator] ERROR leftovers %v were sent in %s but could not be marked sent: %v", ids, messageID, err)
	}
	receipt.RaisedLeftoverIDs = ids
	receipt.RaisedMessageID = messageID
}

// triggerSweep is the sweep's own trigger: autonomous, so it is held to
// autonomous mode as well as the weekly limit.
const triggerSweep = "sweep"

// leftoversMessage is what the home session is sent about new leftovers, as
// a bridge brief so the chat draws it as a card.
func (s *Service) leftoversMessage(leftovers []orchestratorstore.Leftover, now time.Time) string {
	return leftoversMessage(leftovers, now, s.callForTheHomeSession("/leftovers/<id>/dismiss"))
}

func leftoversMessage(leftovers []orchestratorstore.Leftover, now time.Time, dismissCall string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "The orchestrator's sweep at %s found what finished sessions left unlanded, worked out in code from their git moves:\n\n", now.UTC().Format("01-02 15:04Z"))
	for _, leftover := range leftovers {
		b.WriteString(leftoverLine(leftover))
	}
	b.WriteString("\nFor each one, offer one button that would clear it (a --new-session that lands the branch or cleans the tree, naming the repo, branch, worktree and the session that left it; or a --deploy), or, when it is meant to stay, dismiss it with the reason:\n")
	b.WriteString(dismissCall + ` -X POST -H 'Content-Type: application/json' -d '{"because":"…"}'` + "\n")
	b.WriteString("Reply with one short line per leftover.")
	return msg.BridgeBrief{
		Kind:  msg.BridgeBriefKindSweep,
		From:  "llm-bridge-server",
		Title: fmt.Sprintf("Sweep: %d leftover(s) need a decision", len(leftovers)),
		Body:  b.String(),
	}.Text()
}

// leftoverLine is one leftover as the home session reads it.
func leftoverLine(leftover orchestratorstore.Leftover) string {
	sessions := make([]string, 0, len(leftover.LeftBySessionIDs))
	for _, sessionID := range leftover.LeftBySessionIDs {
		sessions = append(sessions, "[session:"+sessionID+"]")
	}
	return fmt.Sprintf("- [%s] %s; left by %s; since %s\n", leftover.ID, leftover.Text, strings.Join(sessions, ", "), leftover.FirstSeenAt.UTC().Format("01-02"))
}

// renderLeftovers is the leftovers part: the open leftovers, oldest first,
// held to budget bytes, with the call that lists the rest.
func renderLeftovers(open []orchestratorstore.Leftover, dismissed int, budget int, listCall string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## LEFTOVERS: what finished sessions left unlanded (%d open, %d dismissed and not shown)\n", len(open), dismissed)
	if len(open) == 0 {
		b.WriteString("Nothing open.\n")
		return b.String()
	}
	for i, leftover := range open {
		line := leftoverLine(leftover)
		if b.Len()+len(line) > budget-120-len(listCall) {
			fmt.Fprintf(&b, "+%d more not shown, to keep this part short. List them: %s\n", len(open)-i, listCall)
			break
		}
		b.WriteString(line)
	}
	return b.String()
}
