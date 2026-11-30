package projects

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

// The decision capture reads what people decided in chats out of
// this server and writes each to the log, so the log holds a person's
// decisions beside an orchestrator's. It reads two things, and asks no model:
//
//   - a question signal that was answered: the session asked, and an answer
//     reached it;
//   - a loose end a person answered: a remark the chat had moved past.
//
// An orchestrator records its own decision, citing the signal, before it
// answers the signal. So an answered signal no decision cites was answered
// by a person, and the capture records it as one. The bridge keeps no record
// of who answered, so decided_by stays empty.

// DecisionCaptureRecordedBy is recorded_by on a decision the capture wrote.
const DecisionCaptureRecordedBy = "project-store decision capture"

// DefaultDecisionCaptureWindow is how far back a pass looks when the caller
// names no window; MaximumDecisionCaptureDays bounds since_days.
const (
	DefaultDecisionCaptureWindow = 48 * time.Hour
	MaximumDecisionCaptureDays   = 365
)

// decisionCaptureSignalsRead is how many answered question signals a pass
// asks the bridge for, newest first. The bridge's list takes a limit and no
// time filter, so a pass whose window holds more than this stops with an
// error rather than skip the older ones.
const decisionCaptureSignalsRead = 2000

// DecisionCapture runs the capture passes.
type DecisionCapture struct {
	Store  *Store
	Owners *Owners

	running sync.Mutex
}

// DecisionCaptureRunRequest is the body of POST /decisions/capture/run.
type DecisionCaptureRunRequest struct {
	// SinceDays is how many days back the pass looks; 0 means
	// DefaultDecisionCaptureWindow.
	SinceDays int
}

// DecisionCaptureReport says what one pass read and wrote.
type DecisionCaptureReport struct {
	// Since is unix seconds: the start of the window.
	Since int64 `json:"since"`
	// AnsweredSignals and AnsweredLooseEnds count what the bridge held in the
	// window.
	AnsweredSignals   int `json:"answered_signals"`
	AnsweredLooseEnds int `json:"answered_loose_ends"`
	// AlreadyRecorded counts those a decision cited before this pass.
	AlreadyRecorded int `json:"already_recorded"`
	// Recorded are the decisions this pass wrote.
	Recorded []Decision `json:"recorded"`
}

// answeredQuestionSignalsSince reads the question signals answered since
// then. It fails when the bridge holds more answered questions in the window
// than one read returns: the list has no time filter, and skipping the older
// ones would leave decisions off the log with nothing to say so.
func (owners *Owners) answeredQuestionSignalsSince(ctx context.Context, since time.Time) ([]msg.Signal, error) {
	bridge, err := owners.bridge("the answered question signals")
	if err != nil {
		return nil, err
	}
	signals, err := bridge.AnsweredQuestionSignals(ctx, decisionCaptureSignalsRead)
	if err := askOwner("llm-bridge-server, the answered question signals", err); err != nil {
		return nil, err
	}
	// The list is newest first by when each was raised.
	if len(signals) >= decisionCaptureSignalsRead && !signals[len(signals)-1].CreatedAt.Before(since) {
		return nil, fmt.Errorf("%w: llm-bridge-server holds more than %d answered question signals since %s, more than one pass reads; run the pass over a shorter window",
			ErrOwnerUnavailable, decisionCaptureSignalsRead, since.UTC().Format(time.RFC3339))
	}
	answered := []msg.Signal{}
	for _, signal := range signals {
		if signal.ResolvedAt != nil && !signal.ResolvedAt.Before(since) {
			answered = append(answered, signal)
		}
	}
	return answered, nil
}

// answeredLooseEndsSince reads the loose ends a person answered since then.
// An answer updates the brief, so every such loose end sits in a brief
// updated since then.
func (owners *Owners) answeredLooseEndsSince(ctx context.Context, since time.Time) ([]msg.LooseEnd, error) {
	bridge, err := owners.bridge("the answered loose ends")
	if err != nil {
		return nil, err
	}
	views, err := bridge.SessionBriefsUpdatedSince(ctx, since)
	if err := askOwner("llm-bridge-server, the session briefs", err); err != nil {
		return nil, err
	}
	var answered []msg.LooseEnd
	for _, view := range views {
		for _, looseEnd := range view.LooseEnds {
			if looseEnd.State == msg.LooseEndAnswered && looseEnd.ResolvedAt != nil && !looseEnd.ResolvedAt.Before(since) {
				answered = append(answered, looseEnd)
			}
		}
	}
	return answered, nil
}

// Run does one capture pass. Each decision is written by itself, so a pass
// that stops part way leaves what it wrote, and the next pass skips those.
func (capture *DecisionCapture) Run(ctx context.Context, request DecisionCaptureRunRequest) (DecisionCaptureReport, error) {
	if request.SinceDays > MaximumDecisionCaptureDays {
		return DecisionCaptureReport{}, fmt.Errorf("%w: since_days is at most %d", ErrInvalid, MaximumDecisionCaptureDays)
	}
	if !capture.running.TryLock() {
		return DecisionCaptureReport{}, fmt.Errorf("%w: a decision capture pass is already running", ErrConflict)
	}
	defer capture.running.Unlock()

	window := DefaultDecisionCaptureWindow
	if request.SinceDays > 0 {
		window = time.Duration(request.SinceDays) * 24 * time.Hour
	}
	since := capture.Store.now().Add(-window)
	report := DecisionCaptureReport{Since: since.Unix(), Recorded: []Decision{}}

	signals, err := capture.Owners.answeredQuestionSignalsSince(ctx, since)
	if err != nil {
		return report, err
	}
	looseEnds, err := capture.Owners.answeredLooseEndsSince(ctx, since)
	if err != nil {
		return report, err
	}
	report.AnsweredSignals, report.AnsweredLooseEnds = len(signals), len(looseEnds)

	record := func(decision Decision) error {
		if _, cited, err := capture.Store.DecisionBySource(decision.SourceType, decision.SourceRef); err != nil {
			return err
		} else if cited {
			report.AlreadyRecorded++
			return nil
		}
		decision.DeciderKind = DeciderPerson
		decision.RecordedBy = DecisionCaptureRecordedBy
		recorded, err := capture.Store.RecordDecision(decision)
		if errors.Is(err, ErrDecisionAlreadyRecorded) {
			// An orchestrator recorded it between the check and the write.
			report.AlreadyRecorded++
			return nil
		}
		if err != nil {
			return fmt.Errorf("record the decision of %s %s: %w", decision.SourceType, decision.SourceRef, err)
		}
		report.Recorded = append(report.Recorded, recorded)
		return nil
	}
	for _, signal := range signals {
		if signal.Answer == nil {
			return report, fmt.Errorf("%w: llm-bridge-server lists signal %s as answered with no answer", ErrOwnerUnavailable, signal.ID)
		}
		// A question answers with one of its options, a typed text, or both.
		answer := strings.TrimSpace(signal.Answer.Option)
		if text := strings.TrimSpace(signal.Answer.Text); text != "" && text != answer {
			if answer != "" {
				answer += "\n"
			}
			answer += text
		}
		if strings.TrimSpace(signal.Title) == "" || answer == "" {
			return report, fmt.Errorf("%w: llm-bridge-server's answered signal %s has an empty question or answer", ErrOwnerUnavailable, signal.ID)
		}
		if err := record(Decision{Question: signal.Title, Answer: answer, SessionID: signal.SessionID,
			SourceType: DecisionSourceSignal, SourceRef: signal.ID, DecidedAt: signal.ResolvedAt.Unix()}); err != nil {
			return report, err
		}
	}
	for _, looseEnd := range looseEnds {
		question := strings.TrimSpace(looseEnd.Text)
		if context := strings.TrimSpace(looseEnd.Context); context != "" {
			question += "\n" + context
		}
		if question == "" || strings.TrimSpace(looseEnd.Resolution) == "" {
			return report, fmt.Errorf("%w: llm-bridge-server's answered loose end %s has an empty remark or answer", ErrOwnerUnavailable, looseEnd.ID)
		}
		if err := record(Decision{Question: question, Answer: looseEnd.Resolution, SessionID: looseEnd.SessionID,
			SourceType: DecisionSourceLooseEnd, SourceRef: looseEnd.ID, DecidedAt: looseEnd.ResolvedAt.Unix()}); err != nil {
			return report, err
		}
	}
	return report, nil
}
