package sessionreview

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"time"

	sessionlogstore "github.com/kayushkin/llm-bridge-server/internal/sessionlog/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// The time profiler: a loop that profiles each session whose events changed
// since its profile, once the session has been quiet a while, and writes the
// profile in place of the old one. It reads only the session log and the
// bridge's own records, and calls no model.

const (
	// timeProfileLookBack is how far back a full sweep looks for sessions
	// with no profile or a stale one; between full sweeps a pass looks back
	// timeProfileRecentLookBack.
	timeProfileLookBack       = 90 * day
	timeProfileRecentLookBack = 6 * time.Hour
	timeProfileFullSweepEvery = day
	// timeProfileQuietFor is how long a session must have sent nothing
	// before its profile is read again; a session that keeps working is
	// read again at most every timeProfileRefreshEvery.
	timeProfileQuietFor     = 5 * time.Minute
	timeProfileRefreshEvery = time.Hour
	timeProfilePassEvery    = time.Minute
	// timeProfilePassBudget is how long one pass may keep profiling before
	// it leaves the rest for the next.
	timeProfilePassBudget = 15 * time.Second
	// repositoryFoldersRememberEvery is how often the machines' reported
	// copies are recorded; machines report every 10 minutes.
	repositoryFoldersRememberEvery = 10 * time.Minute
)

// SessionTimings is the session log as the time profiler reads it.
type SessionTimings interface {
	SessionsActiveSince(since time.Time) ([]sessionlogstore.ActiveSession, error)
	TimingEvents(sessionID string) ([]sessionlogstore.TimingEvent, error)
}

// ProfileSources is the rest of the server as the time profiler and the time
// table read it.
type ProfileSources interface {
	// MachineOfInstance is harness-store's machine of an instance, empty
	// when it has no such instance.
	MachineOfInstance(instanceID string) (string, error)
	// RepositoryCopies is every copy the machines report now, each matched
	// to repo-store by its remote, and each machine's repositories folder by
	// machine id.
	RepositoryCopies() ([]RepositoryFolder, map[string]string, error)
	// RepositoryNames and MachineNames name repo-store's repositories and
	// harness-store's machines by id, for display only.
	RepositoryNames() (map[int64]string, error)
	MachineNames() (map[string]string, error)
}

// TimeProfilePass is what one pass of the profiler did.
type TimeProfilePass struct {
	Candidates int
	Due        int
	Profiled   int
	Failed     int
	// Waiting is the due sessions left for the next pass when the time
	// budget ran out.
	Waiting int
}

// RunTimeProfiles runs a profiling pass every minute while the time profiles
// setting is on, until ctx ends. The first pass of each day looks back 90
// days, so a session the server was down for, or one a busy pass left, is
// read in the end.
func (s *Service) RunTimeProfiles(ctx context.Context) {
	var lastFullSweep, foldersRememberedAt time.Time
	sweepTotals := TimeProfilePass{}
	ticker := time.NewTicker(timeProfilePassEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if !s.Settings.TimeProfilesEnabled() {
			continue
		}
		started := s.now()
		fullSweep := lastFullSweep.IsZero() || started.Sub(lastFullSweep) >= timeProfileFullSweepEvery
		lookBack := timeProfileRecentLookBack
		if fullSweep {
			lookBack = timeProfileLookBack
		}
		rememberFolders := started.Sub(foldersRememberedAt) >= repositoryFoldersRememberEvery
		pass, err := s.ProfileTimes(ctx, started.Add(-lookBack), timeProfilePassBudget, rememberFolders)
		if err != nil {
			log.Printf("[session-review] ERROR time profiles: the pass stopped: %v", err)
			continue
		}
		if rememberFolders {
			foldersRememberedAt = started
		}
		if !fullSweep {
			continue
		}
		sweepTotals.Profiled += pass.Profiled
		sweepTotals.Failed += pass.Failed
		if pass.Waiting == 0 {
			lastFullSweep = started
			log.Printf("[session-review] time profiles: the sweep of the last %d days is done: %d sessions profiled, %d failed",
				int(timeProfileLookBack/day), sweepTotals.Profiled, sweepTotals.Failed)
			sweepTotals = TimeProfilePass{}
		}
	}
}

// ProfileTimes profiles the sessions active since since whose profile is
// missing or stale, newest first, until budget is spent. rememberFolders
// records the machines' reported copies first. A session that fails is
// logged and counted, and the pass goes on.
func (s *Service) ProfileTimes(ctx context.Context, since time.Time, budget time.Duration, rememberFolders bool) (TimeProfilePass, error) {
	timings := s.Timings()
	if timings == nil {
		return TimeProfilePass{}, errors.New("the session log is not enabled on this server")
	}
	folders, err := s.repositoryFolderIndex(rememberFolders)
	if err != nil {
		return TimeProfilePass{}, err
	}
	candidates, err := timings.SessionsActiveSince(since)
	if err != nil {
		return TimeProfilePass{}, fmt.Errorf("list the sessions active since %s: %w", since.Format(time.RFC3339), err)
	}
	sessionIDs := make([]string, len(candidates))
	for index, candidate := range candidates {
		sessionIDs[index] = candidate.SessionID
	}
	marks, err := s.Store.ProfileMarksOf(sessionIDs)
	if err != nil {
		return TimeProfilePass{}, err
	}
	pass := TimeProfilePass{Candidates: len(candidates)}
	deadline := time.Now().Add(budget)
	for _, candidate := range candidates {
		mark, found := marks[candidate.SessionID]
		if !profileDue(mark, found, candidate.LastActive, s.now()) {
			continue
		}
		pass.Due++
		if ctx.Err() != nil || time.Now().After(deadline) {
			pass.Waiting++
			continue
		}
		if err := s.profileOneSession(timings, folders, candidate); err != nil {
			pass.Failed++
			log.Printf("[session-review] ERROR time profiles: %s: %v", candidate.SessionID, err)
			continue
		}
		pass.Profiled++
	}
	return pass, nil
}

// profileDue says whether a session's profile must be read again: it has
// none, or events came after it and the session has been quiet a while or
// its profile is an hour old.
func profileDue(mark ProfileMark, found bool, lastActive, now time.Time) bool {
	switch {
	case !found:
		return true
	case !lastActive.After(mark.SessionLastActive):
		return false
	}
	return now.Sub(lastActive) >= timeProfileQuietFor || now.Sub(mark.ProfiledAt) >= timeProfileRefreshEvery
}

// profileOneSession reads one session's events and writes its profile.
func (s *Service) profileOneSession(timings SessionTimings, folders repositoryFolderIndex, candidate sessionlogstore.ActiveSession) error {
	stored := StoredTimeProfile{SessionTimeProfile: SessionTimeProfile{SessionID: candidate.SessionID}, SessionLastActive: candidate.LastActive}
	session, err := s.Chats.GetSession(candidate.SessionID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		stored.ExcludedReason = ProfileExcludedSessionUnknown
		return s.Store.ReplaceTimeProfile(stored)
	case err != nil:
		return fmt.Errorf("read the session: %w", err)
	}
	stored.InstanceID, stored.Harness = session.InstanceID, string(session.Harness)
	if session.ControlledBy == msg.ControlledByHarness {
		stored.ExcludedReason = ProfileExcludedHarnessSubagent
		return s.Store.ReplaceTimeProfile(stored)
	}
	machineID, err := s.Sources.MachineOfInstance(session.InstanceID)
	if err != nil {
		return fmt.Errorf("read the machine of instance %s: %w", session.InstanceID, err)
	}
	events, err := timings.TimingEvents(candidate.SessionID)
	if err != nil {
		return fmt.Errorf("read the events: %w", err)
	}
	stored.SessionTimeProfile = profileSession(ProfileFacts{SessionID: session.SessionID, MachineID: machineID, Harness: string(session.Harness),
		WorkingDirectory: session.WorkingDir}, events, folders)
	if stored.StatusEventCount == 0 {
		stored.ExcludedReason = ProfileExcludedNoStatusEvents
		stored.Slices, stored.Steps, stored.Silences = nil, nil, nil
	}
	return s.Store.ReplaceTimeProfile(stored)
}

// repositoryFolderIndex is every folder the machines report now and every
// one they reported before, a report now winning over an old one of the same
// folder.
func (s *Service) repositoryFolderIndex(remember bool) (repositoryFolderIndex, error) {
	current, repositoriesFolders, err := s.Sources.RepositoryCopies()
	if err != nil {
		return repositoryFolderIndex{}, fmt.Errorf("read the machines' repository copies: %w", err)
	}
	if remember {
		if err := s.Store.RememberRepositoryFolders(current, s.now()); err != nil {
			return repositoryFolderIndex{}, fmt.Errorf("record the machines' repository copies: %w", err)
		}
	}
	remembered, err := s.Store.RepositoryFoldersSeen()
	if err != nil {
		return repositoryFolderIndex{}, err
	}
	type folderKey struct{ machineID, path string }
	merged := map[folderKey]RepositoryFolder{}
	for _, folder := range remembered {
		merged[folderKey{folder.MachineID, folder.Path}] = folder
	}
	for _, folder := range current {
		merged[folderKey{folder.MachineID, folder.Path}] = folder
	}
	folders := make([]RepositoryFolder, 0, len(merged))
	for _, folder := range merged {
		folders = append(folders, folder)
	}
	return newRepositoryFolderIndex(folders, repositoriesFolders), nil
}
