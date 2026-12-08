package goalruns

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/projects"
	"github.com/kayushkin/llm-bridge/msg"
)

// CheckGoalRunAtTurnEnd checks the session's active run, if it has one, after
// a turn ends. OnTurnEnd calls it on its own goroutine. A check that cannot be
// made stops the run as blocked and tells the person why: a run left active
// with nothing checking it would read as working.
func (s *Service) CheckGoalRunAtTurnEnd(sessionID string, state msg.SessionState) {
	run, found, err := s.Store.OpenGoalRunOfSession(sessionID)
	if err != nil {
		log.Printf("[goal-runs] %s: ERROR read the open run: %v", sessionID, err)
		return
	}
	if !found || run.State != msg.GoalRunActive {
		return
	}
	unlock := s.lockSession(sessionID)
	defer unlock()
	run, err = s.Store.GoalRun(run.ID)
	if err != nil {
		log.Printf("[goal-runs] %s: ERROR read %s: %v", sessionID, run.ID, err)
		return
	}
	if run.State != msg.GoalRunActive {
		return
	}
	if err := s.checkActiveRun(run, state); err != nil {
		log.Printf("[goal-runs] %s: ERROR check %s: %v", sessionID, run.ID, err)
		s.settleAndTell(run, msg.GoalRunBlocked, "The goal run could not check this turn: "+err.Error(), nil)
	}
}

// checkActiveRun reads how the turn ended, asks the checker, and acts.
func (s *Service) checkActiveRun(run msg.GoalRun, state msg.SessionState) error {
	switch state {
	case msg.SessionAborted:
		return s.settle(run, msg.GoalRunPaused, "The session was stopped, so the run paused. Resume it to carry on.", nil)
	case msg.SessionError:
		s.settleAndTell(run, msg.GoalRunBlocked, "The turn ended in an error.", nil)
		return nil
	case msg.SessionIdle, msg.SessionAwaitingUser, msg.SessionCompleted:
	case msg.SessionStarting, msg.SessionModelGenerating, msg.SessionToolRunning, msg.SessionCompacting,
		msg.SessionBackgroundTasksRunning, msg.SessionAwaitingPermission, msg.SessionRateLimited,
		msg.SessionPaused, msg.SessionDisconnected,
		msg.SessionRunning, msg.SessionWaitingApproval: //nolint:staticcheck // old names a harness may still send
		// Background work is still running, or the turn did not settle; the
		// turn end that follows is checked.
		log.Printf("[goal-runs] %s: %s waits: the turn ended %s", run.SessionID, run.ID, state)
		return nil
	}
	rules, err := rulesOf(run.Persistence)
	if err != nil {
		return err
	}
	modelRole := s.Settings.ModelRole(config.SettingGoalRunCheckerModelRole)
	if modelRole == "" {
		return fmt.Errorf("%s is empty, so nothing checks goal runs", config.SettingGoalRunCheckerModelRole)
	}
	spentUSD, err := s.spentByRun(run)
	if err != nil {
		return err
	}
	goal, err := s.projectGoalContextOf(run.ProjectGoalID)
	if err != nil {
		return err
	}
	verdict, model, err := s.verdictOfTurn(run, modelRole, goal)
	if err != nil {
		return err
	}
	return s.act(run, rules, goal, verdict, model, spentUSD)
}

// verdictOfTurn asks the checker about the turn's last message. A turn with
// no message from the agent is read as unfinished without a call.
func (s *Service) verdictOfTurn(run msg.GoalRun, modelRole string, goal projectGoalContext) (checkerVerdict, string, error) {
	_, assistantTexts, err := s.Harness.SessionEvents().CurrentTurnText(run.SessionID)
	if err != nil {
		return checkerVerdict{}, "", fmt.Errorf("read the turn: %w", err)
	}
	report := ""
	if len(assistantTexts) > 0 {
		report = assistantTexts[len(assistantTexts)-1]
	}
	if strings.TrimSpace(report) == "" {
		return checkerVerdict{WorkRemaining: true, Summary: "The turn ended with no message from the agent."}, "", nil
	}
	return s.askChecker(context.Background(), modelRole, run.Objective, goal, report)
}

// act records the check and does what it decided.
func (s *Service) act(run msg.GoalRun, rules persistenceRules, goal projectGoalContext, verdict checkerVerdict, model string, spentUSD float64) error {
	decided := decide(run, rules, verdict)
	run.SpentUSD, run.LastReport, run.NeedsPersonStreak = spentUSD, verdict.Summary, decided.needsPersonStreak
	check := msg.GoalRunCheck{AllDone: verdict.AllDone, WorkRemaining: verdict.WorkRemaining, NeedsPerson: verdict.NeedsPerson,
		AsksPerson: verdict.AsksPerson, Summary: verdict.Summary, Decision: decided.decision, SpentUSD: spentUSD, Model: model}
	switch decided.decision {
	case msg.GoalRunDecisionComplete:
		return s.complete(run, check, goal)
	case msg.GoalRunDecisionBlocked:
		s.settleAndTell(run, msg.GoalRunBlocked, "The agent needs you: "+verdict.Summary, &check)
		return nil
	case msg.GoalRunDecisionContinue, msg.GoalRunDecisionGoBeyond:
		if reason := limitReachedReason(run, spentUSD, time.Now()); reason != "" {
			check.Decision = msg.GoalRunDecisionLimitReached
			s.settleAndTell(run, msg.GoalRunLimitReached, reason+" Where it stands: "+verdict.Summary, &check)
			return nil
		}
		return s.sendBack(run, rules, check, decided)
	case msg.GoalRunDecisionLimitReached:
		return fmt.Errorf("decide never answers %s", decided.decision)
	}
	return fmt.Errorf("unknown decision %q", decided.decision)
}

// sendBack saves the check, then sends the agent back to work. It saves
// first, so a send that a restart cuts off is never sent twice.
func (s *Service) sendBack(run msg.GoalRun, rules persistenceRules, check msg.GoalRunCheck, decided outcome) error {
	session, err := s.Store.GetSession(run.SessionID)
	if err != nil {
		return fmt.Errorf("read the session: %w", err)
	}
	if msg.SessionState(session.State).IsActive() {
		// A message the person sent started another turn; its end is checked.
		log.Printf("[goal-runs] %s: %s not sent back: the session is %s", run.SessionID, run.ID, session.State)
		return nil
	}
	message := continuationMessage(run, rules, check.Summary, decided.decideAlone)
	if decided.decision == msg.GoalRunDecisionGoBeyond {
		message = beyondMessage(run, rules)
		run.WentBeyond = true
	}
	run.ContinuationsSent++
	warnAboutSpend := !run.SpendWarningSent && run.SpentUSD >= spendWarningFraction*run.MaximumCostUSD
	run.SpendWarningSent = run.SpendWarningSent || warnAboutSpend
	saved, err := s.Store.SaveGoalRun(run, &check)
	if err != nil {
		return err
	}
	if warnAboutSpend {
		s.tellPerson(saved, msg.SignalSeverityWarn, "Goal run near its spending limit",
			fmt.Sprintf("%s has spent $%.2f of its $%.2f limit. It stops when it reaches the limit; raise the limit to let it go on.",
				saved.ID, saved.SpentUSD, saved.MaximumCostUSD))
	}
	clientRequestID := fmt.Sprintf("goal-run:%s:%d", saved.ID, saved.ContinuationsSent)
	if err := s.send(saved, message, clientRequestID); err != nil {
		s.settleAndTell(saved, msg.GoalRunBlocked, "The run could not send the agent back: "+err.Error(), nil)
	}
	return nil
}

// complete finishes the run, marks the project goal it serves reached, and
// tells the person, who may mark it undone.
func (s *Service) complete(run msg.GoalRun, check msg.GoalRunCheck, goal projectGoalContext) error {
	now := time.Now().UTC()
	run.State, run.StateReason, run.FinishedAt = msg.GoalRunComplete, "The objective is met.", &now
	saved, err := s.Store.SaveGoalRun(run, &check)
	if err != nil {
		return err
	}
	body := []string{saved.LastReport}
	if goal.id != "" {
		if err := s.markProjectGoalReached(saved); err != nil {
			log.Printf("[goal-runs] %s: ERROR mark %s reached: %v", saved.SessionID, goal.id, err)
			body = append(body, fmt.Sprintf("Marking %s reached failed: %v", goal.id, err))
		} else {
			body = append(body, fmt.Sprintf("%s is marked reached.", goal.id))
		}
	}
	undone := fmt.Sprintf("If it is not done, mark %s undone and say what is missing: the agent goes back to work.", saved.ID)
	if goal.id != "" {
		undone = fmt.Sprintf("If it is not done, mark %s undone and say what is missing: the agent goes back to work and %s opens again.", saved.ID, goal.id)
	}
	body = append(body, undone)
	s.tellPerson(saved, msg.SignalSeverityInfo, "Goal reached: "+headline(saved.Objective), strings.Join(body, "\n\n"))
	return nil
}

func (s *Service) markProjectGoalReached(run msg.GoalRun) error {
	goals := s.ProjectGoals()
	if goals == nil {
		return errors.New("the projects module is not open")
	}
	reached := projects.GoalReached
	because := fmt.Sprintf("%s in session %s finished: %s", run.ID, run.SessionID, run.LastReport)
	_, err := goals.UpdateGoal(run.ProjectGoalID, projects.GoalFields{State: &reached, ClosedBecause: &because}, run.ID)
	return err
}

// spentByRun is what the session has spent since the run started.
func (s *Service) spentByRun(run msg.GoalRun) (float64, error) {
	totalUSD, _, err := s.Store.SessionSpend(run.SessionID)
	if err != nil {
		return 0, fmt.Errorf("read the session's spend: %w", err)
	}
	return totalUSD - run.SpendAtStartUSD, nil
}

// projectGoalContextOf reads the project goal a run serves.
func (s *Service) projectGoalContextOf(projectGoalID string) (projectGoalContext, error) {
	if projectGoalID == "" {
		return projectGoalContext{}, nil
	}
	goals := s.ProjectGoals()
	if goals == nil {
		return projectGoalContext{}, errors.New("the run serves a project goal and the projects module is not open")
	}
	goal, err := goals.Goal(projectGoalID)
	if err != nil {
		return projectGoalContext{}, fmt.Errorf("read %s: %w", projectGoalID, err)
	}
	return projectGoalContext{id: goal.ID, statement: goal.Statement, doneWhen: goal.DoneWhen}, nil
}

// headline is the first line of text, cut to fit a notice's title.
func headline(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	runes := []rune(line)
	if len(runes) > 120 {
		return string(runes[:119]) + "…"
	}
	return line
}
