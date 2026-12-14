package sessions

import (
	"context"
	"log"
	"slices"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/harness"
	"github.com/kayushkin/llm-bridge-server/internal/harnesscatalog"
	"github.com/kayushkin/llm-bridge/msg"
)

// The external activity watcher brings into the dash what a person does with
// claude or codex in a terminal while this server is up: a turn in a
// conversation the bridge already has (`claude --resume <id>`, `codex resume
// <id>`), and a conversation started there. AutoDiscover covers the files once,
// at startup; until 2026-10-20 nothing covered them after that, so a terminal
// turn reached the dash only at the next restart, and then only for a session
// the bridge had never seen.
//
// Each pass asks every local harness wrapper which session files changed since
// the previous pass (`-changed-since`; a stat walk that parses only the changed
// files, where -discover parses all of them). For each:
//
//   - a session the bridge has no row for is recorded as discovery records one,
//     and its history imported into log-store;
//   - a session the bridge has a process for, or a process still exiting, is
//     skipped: what the harness writes is the bridge's own and already
//     reported. So is a harness subagent whose parent has one;
//   - otherwise its transcript is read and every event written after the
//     session's mark goes through BroadcastEvent, as a pty sidecar's events
//     do, so the chat, log-store and the session's state all see the turn. The
//     mark then moves to the newest event read.
//
// A session's mark is where the dash already has it: set when the bridge's own
// process for it finishes exiting, and moved by each import. A session with no
// mark starts from its last stored event (rounded up to the second the events
// table keeps), or from when the watcher started if it has none.

// externalActivityPassOverlap re-asks for a little before the previous pass,
// so a file written while the previous pass ran is not missed. Re-reading it is
// harmless: the mark keeps an event from being imported twice.
const externalActivityPassOverlap = 2 * time.Second

// WatchExternalHarnessActivity runs the watcher until ctx ends. The interval
// is read from external_activity.poll_interval before each pass, so a change
// takes effect without a restart; 0s or less pauses it. A harness whose
// session file switch is off (ReadsSessionFilesOf) is skipped, and each
// harness asks for the files changed since its own last pass, so one switched
// back on catches up on what changed while it was off.
func (s *Service) WatchExternalHarnessActivity(ctx context.Context) {
	started := time.Now()
	sinceByHarness := map[msg.Harness]time.Time{}
	lastErrors := map[msg.Harness]string{}
	for {
		interval := s.Settings.Duration(config.SettingExternalActivityPollInterval)
		wait := interval
		if wait <= 0 {
			wait = time.Minute
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		if interval <= 0 {
			continue
		}
		passStart := time.Now()
		for _, h := range harnesscatalog.HarnessesWithCapability(harnesscatalog.CapabilityReportChangedSessions) {
			if !s.ReadsSessionFilesOf(h) {
				continue
			}
			// A harness whose wrapper is not installed here has no sessions
			// on this disk to report; asking it would only log an error.
			if _, installed := harness.Available(h); !installed {
				continue
			}
			since, passedBefore := sinceByHarness[h]
			if !passedBefore {
				since = started
			}
			err := s.importExternalActivity(ctx, h, since.Add(-externalActivityPassOverlap), started)
			if ctx.Err() != nil {
				return // stopped mid-pass; the killed wrapper is not an error
			}
			// Said once per change of error, not every pass.
			message := ""
			if err != nil {
				message = err.Error()
			}
			if message != lastErrors[h] {
				if err != nil {
					log.Printf("[external-activity] ERROR %s: %v", h, err)
				} else {
					log.Printf("[external-activity] %s: working again", h)
				}
				lastErrors[h] = message
			}
			sinceByHarness[h] = passStart
		}
	}
}

// ReadsSessionFilesOf says whether the server reads a harness's session files
// on its own: the watcher's passes, startup discovery and the sync of a
// discovered Codex session's history. A harness with a switch
// (config.HarnessesWithSessionFileSwitches) is read while its
// external_activity.<harness>.enabled is on, read at each use; any other is
// always read.
func (s *Service) ReadsSessionFilesOf(h msg.Harness) bool {
	if !slices.Contains(config.HarnessesWithSessionFileSwitches, h) {
		return true
	}
	return s.Settings.Boolean(config.SettingExternalActivityEnabled(h))
}

// syncCodexHistoryWhileReadingCodexFiles brings a discovered Codex session's
// transcript up to date from its rollout file. With Codex's session file
// switch off it reads nothing, and the history already stored is served as
// it is.
func (s *Service) syncCodexHistoryWhileReadingCodexFiles(ctx context.Context, sessionID string) error {
	if !s.ReadsSessionFilesOf(msg.HarnessCodex) {
		return nil
	}
	_, err := s.Harness.SyncCodexHistory(ctx, sessionID)
	return err
}

// importExternalActivity is one pass for one harness.
func (s *Service) importExternalActivity(ctx context.Context, h msg.Harness, since, watcherStarted time.Time) error {
	changed, err := s.Harness.ChangedSessions(ctx, h, since)
	if err != nil {
		return err
	}
	if len(changed) == 0 {
		return nil
	}
	localInstances := s.localInstancesByHarness([]msg.Harness{h})
	for _, ds := range changed {
		if ds.HarnessSessionID == "" {
			continue
		}
		row, err := s.Store.GetSessionByHarnessSessionID(ds.HarnessSessionID)
		if err != nil || row == nil {
			s.RecordExternalSession(ctx, ds, localInstances[h])
			continue
		}
		if s.Harness.HasProcessOrCleanup(row.SessionID) {
			continue
		}
		s.FillOrRepairDiscoveredSessionMetadata("[external-activity]", row.SessionID, ds)
		// A harness subagent runs inside its parent's process, and while that
		// process runs its state is the parent's to report: running from the
		// task's start, and ended by the task's status. Its transcript is
		// still read, because the harness's own stream leaves much of a
		// background subagent's work out, but as a record that moves no
		// state. Read as news, each assistant message in it ended a turn: one
		// subagent's row changed state 2,875 times while it worked, and read
		// idle between any two of them.
		//
		// Until 2026-12-14 this was meant to skip such a subagent, and asked
		// about row.ParentID, the fork parent's harness id, which a subagent
		// does not have. So it never skipped one.
		parentProcessReportsItsState := row.ControlledBy == msg.ControlledByHarness &&
			row.ManagerSessionID != "" && s.Harness.HasProcessOrCleanup(row.ManagerSessionID)
		if h == msg.HarnessCodex && row.Origin == msg.OriginDiscovery {
			if _, err := s.Harness.SyncCodexHistory(ctx, row.SessionID); err != nil {
				log.Printf("[external-activity] ERROR Codex history %s: %v", row.SessionID, err)
			}
			continue
		}
		if err := s.importExternalTurns(ctx, h, row.SessionID, ds.HarnessSessionID, watcherStarted, parentProcessReportsItsState); err != nil {
			log.Printf("[external-activity] ERROR session %s (%s %s): %v", row.SessionID, h, ds.HarnessSessionID, err)
		}
	}
	return nil
}

// RecordExternalSession records a conversation started outside the bridge,
// exactly as AutoDiscover records one it finds at startup.
func (s *Service) RecordExternalSession(ctx context.Context, ds msg.StoredSession, instanceID string) {
	if err := s.validateDiscoveryPrincipal(ctx); err != nil {
		log.Printf("[external-activity] ERROR discovery owner: %v", err)
		return
	}
	source, folder := ds.Source, s.FolderForPurpose(ds.Source)
	if source == "" {
		source, folder = s.DiscoverySourceFolder(ds.Prompt)
	}
	bridgeID, inserted, err := s.Store.UpsertDiscoveredSessionOwnedBy(ds.HarnessSessionID, ds.BridgeSessionID, DisplayNameForDiscoveredSession(ds.Prompt, ds.Project), string(ds.Harness), instanceID, source, folder, ds.CreatedAt, ds.UpdatedAt, s.discoveryOwnerPrincipalID())
	if err != nil {
		log.Printf("[external-activity] ERROR record %s session %s: %v", ds.Harness, ds.HarnessSessionID, err)
		return
	}
	s.FillOrRepairDiscoveredSessionMetadata("[external-activity]", bridgeID, ds)
	if !inserted {
		return
	}
	if ds.ParentHarnessSessionID != "" {
		if _, err := s.Store.LinkDiscoveredSessionParent(bridgeID, ds.ParentHarnessSessionID); err != nil {
			log.Printf("[external-activity] ERROR link %s to parent %s: %v", bridgeID, ds.ParentHarnessSessionID, err)
		}
	}
	n, err := s.Harness.ImportHistory(ctx, bridgeID, ds.Harness, ds.HarnessSessionID)
	if err != nil {
		log.Printf("[external-activity] ERROR import history of new session %s (%s): %v", bridgeID, ds.HarnessSessionID, err)
		return
	}
	// The whole transcript is in log-store now; later turns import from here.
	if err := s.Store.AdvanceExternalActivityMark(bridgeID, ds.UpdatedAt); err != nil {
		log.Printf("[external-activity] ERROR mark new session %s: %v", bridgeID, err)
	}
	log.Printf("[external-activity] recorded %s session %s started outside the bridge as %s (%d events)", ds.Harness, ds.HarnessSessionID, bridgeID, n)
}

// importExternalTurns stores the events of a known session written after its
// mark, read from its transcript on disk.
func (s *Service) importExternalTurns(ctx context.Context, h msg.Harness, bridgeID, harnessSessionID string, watcherStarted time.Time, parentProcessReportsItsState bool) error {
	mark, err := s.ExternalActivityStartingMark(bridgeID, watcherStarted)
	if err != nil {
		return err
	}
	events, err := s.Harness.HistoryEvents(ctx, h, harnessSessionID)
	if err != nil {
		return err
	}
	imported, err := s.StoreTranscriptEventsAfterMark(bridgeID, events, mark, parentProcessReportsItsState)
	if err != nil {
		return err
	}
	switch {
	case imported == 0:
	case parentProcessReportsItsState:
		log.Printf("[external-activity] session %s: %d events from the transcript of a %s subagent whose parent's process is running", bridgeID, imported, h)
	default:
		log.Printf("[external-activity] session %s: %d events from a %s run outside the bridge", bridgeID, imported, h)
	}
	return nil
}

// StoreTranscriptEventsAfterMark stores the events of a transcript that are
// newer than mark, moves the session's mark to the newest of them, and
// answers how many it stored.
//
// Each event moves the session's state as a live one would, since for a run
// outside the bridge the transcript is the only news of it. With
// parentProcessReportsItsState the events are stored and move nothing.
func (s *Service) StoreTranscriptEventsAfterMark(bridgeID string, events []msg.Event, mark time.Time, parentProcessReportsItsState bool) (int, error) {
	newest := mark
	imported := 0
	for i := range events {
		ev := events[i]
		if !ev.Timestamp.After(mark) {
			continue
		}
		ev.BridgeSessionID = bridgeID
		var err error
		if parentProcessReportsItsState {
			_, err = s.Harness.StoreEventWithoutMovingState(&ev)
		} else {
			_, err = s.Harness.BroadcastEvent(&ev)
		}
		if err != nil {
			return imported, err
		}
		imported++
		if ev.Timestamp.After(newest) {
			newest = ev.Timestamp
		}
	}
	if imported == 0 {
		return 0, nil
	}
	if err := s.Store.AdvanceExternalActivityMark(bridgeID, newest); err != nil {
		return imported, err
	}
	return imported, nil
}

// ExternalActivityStartingMark is the session's mark, or for a session with
// none, where the bridge last stored an event for it.
func (s *Service) ExternalActivityStartingMark(bridgeID string, watcherStarted time.Time) (time.Time, error) {
	mark, ok, err := s.Store.ExternalActivityMark(bridgeID)
	if err != nil || ok {
		return mark, err
	}
	last, err := s.Harness.SessionEvents().LastActivityAt(bridgeID)
	if err != nil {
		return time.Time{}, err
	}
	if last.IsZero() {
		return watcherStarted, nil
	}
	// The events table keeps whole seconds, so the last event was at most
	// one second after what it says.
	return last.Add(time.Second), nil
}
