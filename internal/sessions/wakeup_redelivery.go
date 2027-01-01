package sessions

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/sessions/messagesender"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// claudeCodeLongestWakeupDelay is the furthest ahead a ScheduleWakeup call can
// fire: Claude Code clamps delaySeconds to 3600 and then rounds the due time
// up to the next minute (measured on 2.1.283: a 60-second wakeup set at
// 15:55:00.5 came due at 15:57:00).
const claudeCodeLongestWakeupDelay = time.Hour + time.Minute

// RedeliverWakeupsLostInRestart finds the ScheduleWakeup timers that died when
// this server last stopped, and fires each one at its due time by sending its
// prompt to the session, which starts the harness again. Claude Code keeps
// the timer inside the claude process. A host that kept that process
// also kept its timer, so only a lost process needs a replacement wakeup.
//
// Call it once at startup, after ReconcileAndResume. A wakeup counts as lost
// when its session had not ended (see sessionEndedBeforeRestart: stopped,
// finished, or killed by the idle reaper), and no user_message has been logged
// since it came due,
// since a wakeup that fires logs its prompt as one. A wakeup that came due
// longer ago than autoResumeWindow is logged and left, by the same rule that
// leaves older sessions for the user to resume.
func (s *Service) RedeliverWakeupsLostInRestart() {
	now := time.Now()
	oldestDueToRedeliver := now.Add(-autoResumeWindow)
	// A session's row changes when its turn ends, which is after its last
	// ScheduleWakeup call, and that call came at most
	// claudeCodeLongestWakeupDelay before the wakeup came due.
	oldestCallToRead := oldestDueToRedeliver.Add(-claudeCodeLongestWakeupDelay)

	sessionIDs, err := s.Store.ListSessionIDsUpdatedSince(oldestCallToRead)
	if err != nil {
		log.Printf("[wakeup-redelivery] ERROR listing recent sessions: %v", err)
		return
	}
	var armed int
	for _, sessionID := range sessionIDs {
		wakeup, err := s.LostWakeup(sessionID, oldestCallToRead)
		if err != nil {
			log.Printf("[wakeup-redelivery] ERROR %s: %v", sessionID, err)
			continue
		}
		if wakeup == nil {
			continue
		}
		if wakeup.DueAt.Before(oldestDueToRedeliver) {
			log.Printf("[wakeup-redelivery] %s: wakeup %s came due at %s, more than %s ago; leaving it", sessionID, wakeup.ToolID, wakeup.DueAt.Format(time.RFC3339), autoResumeWindow)
			continue
		}
		spawn, err := s.Store.RunnerSpawnOfSession(sessionID)
		if err != nil {
			log.Printf("[wakeup-redelivery] ERROR %s: %v", sessionID, err)
			continue
		}
		armed++
		armedWakeup := *wakeup
		time.AfterFunc(time.Until(wakeup.DueAt), func() {
			if spawn != nil && !spawn.Ended {
				if wait := s.Harness.Runners().StartupRunnerWait(spawn.MachineID); wait != nil {
					<-wait
				}
				if s.Harness.HasRunnerSpawn(armedWakeup.SessionID, spawn.SpawnID) || s.Harness.AwaitingRunner(armedWakeup.SessionID) {
					return
				}
			}
			s.deliverLostWakeup(armedWakeup, oldestCallToRead)
		})
	}
	if armed > 0 {
		log.Printf("[wakeup-redelivery] armed %d pending wakeup checks", armed)
	}
}

// LostWakeup returns the session's latest ScheduleWakeup when it is lost as
// RedeliverWakeupsLostInRestart defines it, and nil otherwise.
func (s *Service) LostWakeup(sessionID string, oldestCallToRead time.Time) (*store.ScheduledWakeup, error) {
	sess, err := s.Store.GetSession(sessionID)
	if err != nil {
		return nil, fmt.Errorf("read session: %w", err)
	}
	if sessionEndedBeforeRestart(sess) || sess.ControlledBy == msg.ControlledByHarness {
		return nil, nil
	}
	wakeup, err := s.Harness.SessionEvents().LatestScheduledWakeup(sessionID, oldestCallToRead)
	if err != nil {
		return nil, fmt.Errorf("read latest wakeup: %w", err)
	}
	if wakeup == nil {
		return nil, nil
	}
	fired, err := s.Harness.SessionEvents().UserMessageLoggedSince(sessionID, wakeup.DueAt)
	if err != nil {
		return nil, fmt.Errorf("read messages since the wakeup came due: %w", err)
	}
	if fired {
		return nil, nil
	}
	return wakeup, nil
}

// sessionEndedBeforeRestart reports whether a session was over before the
// restart, so a wakeup it left behind is not lost but finished with:
//
//   - aborted: someone stopped it.
//   - completed: it finished — marked done, or its turn ended and the idle
//     reaper took the quiet process.
//   - any state with reason idle_reaped: the reaper waits for a pending
//     wakeup to come due before it kills, so a reaped session's wakeup came
//     due, did not fire, and was given its full timeout. The reaper keeps an
//     unanswered question's state, which is why the state alone cannot say
//     this. Until 2026-10-19 every reap read aborted and the first rule
//     covered it.
func sessionEndedBeforeRestart(sess *store.Session) bool {
	switch msg.SessionState(sess.State) {
	case msg.SessionAborted, msg.SessionCompleted:
		return true
	}
	return sess.Status != nil && sess.Status.Reason == msg.ReasonIdleReaped
}

// deliverLostWakeup sends an armed wakeup's prompt, unless the session has
// moved on since it was armed: the agent scheduled or canceled another
// wakeup, a message already came, or someone stopped the session.
func (s *Service) deliverLostWakeup(armed store.ScheduledWakeup, oldestCallToRead time.Time) {
	current, err := s.LostWakeup(armed.SessionID, oldestCallToRead)
	if err != nil {
		log.Printf("[wakeup-redelivery] ERROR %s: %v", armed.SessionID, err)
		return
	}
	if current == nil || current.ToolID != armed.ToolID {
		log.Printf("[wakeup-redelivery] %s: wakeup %s no longer pending; not delivering it", armed.SessionID, armed.ToolID)
		return
	}
	message := fmt.Sprintf("[llm-bridge-server restarted while your ScheduleWakeup was pending, which canceled it. This is its prompt, sent by the server at the time it was due.]\n\n%s", armed.Prompt)
	answer := s.SendMessageFromThisServer(context.Background(), armed.SessionID, SendMessageRequest{Message: message}, messagesender.SenderIDs{})
	if answer.Status != http.StatusOK {
		log.Printf("[wakeup-redelivery] ERROR %s: sending wakeup %s answered %d: %s", armed.SessionID, armed.ToolID, answer.Status, answer.Body)
		return
	}
	log.Printf("[wakeup-redelivery] %s: delivered wakeup %s", armed.SessionID, armed.ToolID)
}
