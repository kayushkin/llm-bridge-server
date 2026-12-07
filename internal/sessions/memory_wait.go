package sessions

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// memoryWaitPollInterval is how often a waiting start reads free memory again.
const memoryWaitPollInterval = 5 * time.Second

// waitForMemoryToStartHere holds a session's start on this machine until
// session_memory.start_minimum_free_megabytes is free, for at most
// session_memory.start_wait or until ctx ends. While it waits the session reads
// starting, reason waiting_for_memory, with how much is free.
//
// Starting regardless was how 2026-12-03 and 2026-12-04 went: new processes
// joined a machine already out of memory, and earlyoom killed whole sessions
// to make room. Waiting a few minutes for a heavy job to finish is better, and
// a start that still cannot get memory fails saying so, not silently.
//
// Only a start on this server's own machine waits; a start on a runner's
// machine is not checked.
func (s *Service) waitForMemoryToStartHere(ctx context.Context, sess *store.Session, inst *msg.Instance) error {
	if inst.Machine == nil || inst.Machine.Transport != msg.TransportLocal {
		return nil
	}
	minimum := int64(s.Settings.Integer(config.SettingSessionMemoryStartMinimumFree)) << 20
	if minimum <= 0 {
		return nil
	}
	return waitForFreeMemory(ctx, minimum, s.Settings.Duration(config.SettingSessionMemoryStartWait), memoryWaitPollInterval,
		s.Harness.LocalFreeMemoryForSessions,
		func(free int64) {
			s.StartsWaitingForMemory.Store(sess.SessionID, struct{}{})
			detail := fmt.Sprintf("%d MiB free on this machine; the session starts once %d MiB is", free>>20, minimum>>20)
			log.Printf("[memory-wait] %s: %s", sess.SessionID, detail)
			if _, err := s.Harness.ForceSessionStateWithDetail(sess.SessionID, msg.SessionStarting, msg.ReasonWaitingForMemory, detail); err != nil {
				log.Printf("[memory-wait] ERROR %s: record waiting_for_memory: %v", sess.SessionID, err)
			}
		},
		func() { s.StartsWaitingForMemory.Delete(sess.SessionID) },
		sess.SessionID)
}

// waitForFreeMemory returns once readFree reports at least minimum, after
// calling startedWaiting with the first short reading. It fails when the wait
// runs past maximumWait or ctx ends, and calls finished whenever it had
// started waiting.
func waitForFreeMemory(ctx context.Context, minimum int64, maximumWait, pollInterval time.Duration,
	readFree func() (int64, error), startedWaiting func(free int64), finished func(), sessionID string) error {
	began := time.Now()
	waiting := false
	defer func() {
		if waiting {
			finished()
		}
	}()
	for {
		free, err := readFree()
		if err != nil {
			return fmt.Errorf("read this machine's free memory before starting session %s: %w", sessionID, err)
		}
		if free >= minimum {
			if waiting {
				log.Printf("[memory-wait] %s: %d MiB free after %s; starting", sessionID, free>>20, time.Since(began).Round(time.Second))
			}
			return nil
		}
		if !waiting {
			waiting = true
			startedWaiting(free)
		}
		if time.Since(began) >= maximumWait {
			return fmt.Errorf("session %s did not start: this machine had %d MiB free after waiting %s, and a session starts at %d MiB (session_memory.start_minimum_free_megabytes)",
				sessionID, free>>20, maximumWait.Round(time.Second), minimum>>20)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("session %s did not start: the request that started it ended while it waited for memory (%d MiB free, starts at %d MiB): %w",
				sessionID, free>>20, minimum>>20, ctx.Err())
		case <-time.After(pollInterval):
		}
	}
}
