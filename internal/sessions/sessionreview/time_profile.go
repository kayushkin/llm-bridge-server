package sessionreview

import (
	"crypto/sha256"
	"encoding/hex"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	sessionlogstore "github.com/kayushkin/llm-bridge-server/internal/sessionlog/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// The time profile of one session: where its time went, read from its events
// alone. A step is one tool call, timed from its call to the status that no
// longer lists it in flight, or for a call run in the background, to the
// harness task's end. Nothing here reads a tool's output.

const (
	// The longest a step may last. A call the server saw no end of until a
	// restart put the session right would otherwise count the hours the
	// server was down.
	maximumForegroundStep = 3 * time.Hour
	maximumBackgroundStep = 12 * time.Hour
	// minimumStoredStep is the shortest step kept as a row; shorter ones
	// count only in the session's slices.
	minimumStoredStep   = 5 * time.Second
	stepLabelCharacters = 200
	day                 = 24 * time.Hour
)

// ProfileFacts is what the profiler knows of a session besides its events.
type ProfileFacts struct {
	SessionID        string
	MachineID        string
	Harness          string
	WorkingDirectory string
}

// SliceMeasure says what a slice of a session's time counts.
type SliceMeasure string

const (
	// SliceState is time in one active state.
	SliceState SliceMeasure = "state"
	// SliceForegroundStep is time the session waited on one kind of step,
	// each moment counted once, for the call in flight then that started
	// first.
	SliceForegroundStep SliceMeasure = "foreground_step"
	// SliceBackgroundStep is time a step ran in the background, beside
	// whatever else the session did.
	SliceBackgroundStep SliceMeasure = "background_step"
)

// TimeSlice is the seconds one session spent on one category on one UTC day.
type TimeSlice struct {
	Day          time.Time
	Measure      SliceMeasure
	Category     string
	RepositoryID int64
	Seconds      float64
}

// StepEnding says how a step ended, where its events say.
type StepEnding string

const (
	// StepReturned is a foreground call that returned.
	StepReturned StepEnding = "returned"
	// StepCompleted, StepFailed and StepKilled are a background task's
	// end as its notification gave it.
	StepCompleted StepEnding = "completed"
	StepFailed    StepEnding = "failed"
	StepKilled    StepEnding = "killed"
	// StepTimeLimit is a foreground call that ended at its tool's time
	// limit, inferred from its length.
	StepTimeLimit StepEnding = "time_limit"
	// StepEndUnreported is a background task whose notification named no
	// status the profile knows.
	StepEndUnreported StepEnding = "unreported"
)

// TimeStep is one timed tool call.
type TimeStep struct {
	ToolID        string    `json:"tool_id"`
	ToolName      string    `json:"tool_name"`
	Kind          StepKind  `json:"kind"`
	InBackground  bool      `json:"in_background"`
	StartedAt     time.Time `json:"started_at"`
	EndedAt       time.Time `json:"ended_at"`
	RepositoryID  int64     `json:"repository_id,omitempty"`
	Label         string    `json:"label,omitempty"`
	CommandDigest string    `json:"-"`
	// CommandName is the test, build, deploy or render the step ran, empty
	// when it has no name.
	CommandName string     `json:"command_name,omitempty"`
	EndedAs     StepEnding `json:"ended_as"`
	// RepeatsToolID is the earlier run of the same command in the same
	// session that this step repeats with no file edit seen between.
	RepeatsToolID string `json:"repeats_tool_id,omitempty"`
}

// Seconds is the step's length.
func (step TimeStep) Seconds() float64 { return step.EndedAt.Sub(step.StartedAt).Seconds() }

// Silence is a stretch in which a session that was generating sent no event.
type Silence struct {
	StartedAt time.Time `json:"started_at"`
	EndedAt   time.Time `json:"ended_at"`
	State     string    `json:"state"`
}

// SessionTimeProfile is where one session's time went.
type SessionTimeProfile struct {
	SessionID string
	MachineID string
	Harness   string
	// RepositoryID is the repository of the session's working directory.
	RepositoryID           int64
	ProfiledThroughEventID int64
	FirstEventAt           time.Time
	LastEventAt            time.Time
	StatusEventCount       int
	Slices                 []TimeSlice
	// Steps holds every step of minimumStoredStep or longer.
	Steps    []TimeStep
	Silences []Silence
}

// taskNotification is one harness task's end as a user message told it.
type taskNotification struct {
	taskID string
	status string
	at     time.Time
}

var (
	taskNotificationBlock  = regexp.MustCompile(`(?s)<task-notification>(.*?)</task-notification>`)
	taskNotificationTaskID = regexp.MustCompile(`<task-id>([^<]*)</task-id>`)
	taskNotificationToolID = regexp.MustCompile(`<tool-use-id>([^<]*)</tool-use-id>`)
	taskNotificationStatus = regexp.MustCompile(`<status>([^<]*)</status>`)
)

// profileSession times one session's steps and states from its events, in
// id order.
func profileSession(facts ProfileFacts, events []sessionlogstore.TimingEvent, folders repositoryFolderIndex) SessionTimeProfile {
	profile := SessionTimeProfile{SessionID: facts.SessionID, MachineID: facts.MachineID, Harness: facts.Harness,
		RepositoryID: folders.repositoryOfPath(facts.MachineID, facts.WorkingDirectory)}
	if len(events) == 0 {
		return profile
	}
	profile.FirstEventAt, profile.LastEventAt = events[0].CreatedAt, events[len(events)-1].CreatedAt
	profile.ProfiledThroughEventID = events[len(events)-1].ID

	totals := sliceTotals{}
	reading := readSessionEvents(&profile, events, totals)
	steps := reading.timeSteps(facts.MachineID, profile.RepositoryID, folders)
	sweepForeground(steps, totals)
	for _, step := range steps {
		if step.InBackground {
			totals.addSplitByDay(SliceBackgroundStep, string(step.Kind), step.RepositoryID, step.StartedAt, step.EndedAt)
		}
		if step.EndedAt.Sub(step.StartedAt) >= minimumStoredStep {
			profile.Steps = append(profile.Steps, step)
		}
	}
	profile.Slices = totals.list()
	return profile
}

// sessionEventReading is what one pass over a session's events gathers to
// time its calls: each call by tool id in the order it was made, when each
// tool id entered and left the in-flight lists, and each background task's
// notification.
type sessionEventReading struct {
	calls         map[string]sessionlogstore.TimingEvent
	callOrder     []string
	toolSeen      map[string]time.Time
	toolLeft      map[string]time.Time
	taskLeft      map[string]time.Time
	notifications map[string]taskNotification
}

// readSessionEvents reads the events in id order. It adds each active
// state's time to totals and each silence and status event to the profile,
// and answers what timing the calls needs.
func readSessionEvents(profile *SessionTimeProfile, events []sessionlogstore.TimingEvent, totals sliceTotals) sessionEventReading {
	reading := sessionEventReading{calls: map[string]sessionlogstore.TimingEvent{}, toolSeen: map[string]time.Time{}, toolLeft: map[string]time.Time{},
		taskLeft: map[string]time.Time{}, notifications: map[string]taskNotification{}}
	toolsInFlight, tasksInFlight := map[string]bool{}, map[string]bool{}
	state, stateSince := "", time.Time{}
	var previousEventAt time.Time
	for _, event := range events {
		if !previousEventAt.IsZero() && slices.Contains(silentStates, state) && event.CreatedAt.Sub(previousEventAt) >= silenceMinimum {
			profile.Silences = append(profile.Silences, Silence{StartedAt: previousEventAt, EndedAt: event.CreatedAt, State: state})
		}
		previousEventAt = event.CreatedAt
		switch event.Type {
		case string(msg.EventSessionStatus):
			profile.StatusEventCount++
			if state != "" && msg.SessionState(state).IsActive() {
				totals.addSplitByDay(SliceState, state, 0, stateSince, event.CreatedAt)
			}
			state, stateSince = event.State, event.CreatedAt
			toolsInFlight = noteLeaving(toolsInFlight, event.ToolIDsInFlight, reading.toolSeen, reading.toolLeft, event.CreatedAt)
			tasksInFlight = noteLeaving(tasksInFlight, event.TaskIDsInFlight, map[string]time.Time{}, reading.taskLeft, event.CreatedAt)
		case string(msg.EventToolCall):
			if _, seen := reading.calls[event.ToolID]; event.ToolID != "" && !seen {
				reading.calls[event.ToolID] = event
				reading.callOrder = append(reading.callOrder, event.ToolID)
			}
		case string(msg.EventUserMessage):
			for toolID, notification := range readTaskNotifications(event.TaskNotifications, event.CreatedAt) {
				if _, seen := reading.notifications[toolID]; !seen {
					reading.notifications[toolID] = notification
				}
			}
		}
	}
	return reading
}

// timeSteps times each call the session made, in the order it made them,
// and marks the reruns among them.
func (reading sessionEventReading) timeSteps(machineID string, workingFolderRepository int64, folders repositoryFolderIndex) []TimeStep {
	steps := []TimeStep{}
	editStarts := []time.Time{}
	lastNamedRepository := int64(0)
	for _, toolID := range reading.callOrder {
		call := reading.calls[toolID]
		if editsFiles(call.ToolName, call.Command) {
			editStarts = append(editStarts, call.CreatedAt)
		}
		namedRepository := folders.repositoryOfCommand(machineID, call.Command)
		if namedRepository != 0 {
			lastNamedRepository = namedRepository
		}
		step, timed := timeStep(call, reading.toolSeen, reading.toolLeft, reading.taskLeft, reading.notifications)
		if !timed {
			continue
		}
		describeStep(&step, call)
		step.RepositoryID = stepRepository(namedRepository, lastNamedRepository, workingFolderRepository)
		steps = append(steps, step)
	}
	markRerunsWithoutChange(steps, editStarts)
	return steps
}

// describeStep sorts a timed step, labels it, and marks it cut off when it
// ended at its tool's time limit.
func describeStep(step *TimeStep, call sessionlogstore.TimingEvent) {
	step.Kind = sortStep(call.ToolName, call.Command, call.Description)
	step.Label = stepLabel(call.Description, call.Command)
	if call.Command != "" {
		step.CommandDigest = commandDigest(call.Command)
		step.CommandName = commandName(call.Command, step.Kind)
	}
	if limit, limited := timeLimitOf(call.ToolName, call.TimeoutMilliseconds, step.InBackground); limited {
		length := step.EndedAt.Sub(step.StartedAt)
		if length >= limit-cutOffMarginBefore && length <= limit+cutOffMarginAfter {
			step.EndedAs = StepTimeLimit
		}
	}
}

// stepRepository is the repository a step counts for: the one its command
// names, else the one the session's last command named (an agent that moved
// into a repository's folder goes on working there), else the one of the
// session's working folder.
func stepRepository(named, lastNamed, workingFolder int64) int64 {
	switch {
	case named != 0:
		return named
	case lastNamed != 0:
		return lastNamed
	}
	return workingFolder
}

// noteLeaving records, for the ids of one in-flight list, when each was first
// seen and when each earlier one left, and answers the new list as a set.
func noteLeaving(previous map[string]bool, inFlight []string, seen, left map[string]time.Time, at time.Time) map[string]bool {
	current := make(map[string]bool, len(inFlight))
	for _, id := range inFlight {
		current[id] = true
		if _, known := seen[id]; !known {
			seen[id] = at
		}
	}
	for id := range previous {
		if _, ended := left[id]; !current[id] && !ended {
			left[id] = at
		}
	}
	return current
}

// readTaskNotifications reads every <task-notification> block of a user
// message, by the tool call that started each task.
func readTaskNotifications(text string, at time.Time) map[string]taskNotification {
	if text == "" {
		return nil
	}
	found := map[string]taskNotification{}
	for _, block := range taskNotificationBlock.FindAllStringSubmatch(text, -1) {
		toolID := firstSubmatch(taskNotificationToolID, block[1])
		if toolID == "" {
			continue
		}
		found[toolID] = taskNotification{taskID: firstSubmatch(taskNotificationTaskID, block[1]), status: firstSubmatch(taskNotificationStatus, block[1]), at: at}
	}
	return found
}

func firstSubmatch(pattern *regexp.Regexp, text string) string {
	if match := pattern.FindStringSubmatch(text); match != nil {
		return strings.TrimSpace(match[1])
	}
	return ""
}

// timeStep times one call, and answers false when its events never show it
// ending.
func timeStep(call sessionlogstore.TimingEvent, toolSeen, toolLeft, taskLeft map[string]time.Time, notifications map[string]taskNotification) (TimeStep, bool) {
	step := TimeStep{ToolID: call.ToolID, ToolName: call.ToolName, StartedAt: call.CreatedAt}
	if seen, known := toolSeen[call.ToolID]; known && seen.Before(step.StartedAt) {
		step.StartedAt = seen
	}
	maximum := maximumForegroundStep
	if notification, notified := notifications[call.ToolID]; call.RunInBackground && notified {
		step.InBackground = true
		step.EndedAt = notification.at
		if left, known := taskLeft[notification.taskID]; known && notification.taskID != "" {
			step.EndedAt = left
		}
		step.EndedAs = backgroundEnding(notification.status)
		maximum = maximumBackgroundStep
	} else if call.RunInBackground {
		return TimeStep{}, false
	} else if left, known := toolLeft[call.ToolID]; known {
		step.EndedAt, step.EndedAs = left, StepReturned
	} else if left, known := taskLeft[call.ToolID]; known {
		step.EndedAt, step.EndedAs = left, StepReturned
	} else {
		return TimeStep{}, false
	}
	if !step.EndedAt.After(step.StartedAt) {
		return TimeStep{}, false
	}
	if step.EndedAt.Sub(step.StartedAt) > maximum {
		step.EndedAt = step.StartedAt.Add(maximum)
	}
	return step, true
}

// backgroundEndings are the ends a background task's notification can
// report.
var backgroundEndings = []StepEnding{StepCompleted, StepFailed, StepKilled}

func backgroundEnding(status string) StepEnding {
	if ending := StepEnding(status); slices.Contains(backgroundEndings, ending) {
		return ending
	}
	return StepEndUnreported
}

// markRerunsWithoutChange marks each heavy step that repeats the command of
// an earlier one with no file edit seen since that earlier one started.
func markRerunsWithoutChange(steps []TimeStep, editStarts []time.Time) {
	lastRun := map[string]int{}
	for index := range steps {
		step := &steps[index]
		if step.CommandDigest == "" || !heavyStepKind(step.Kind) {
			continue
		}
		if earlier, ran := lastRun[step.CommandDigest]; ran && !editBetween(editStarts, steps[earlier].StartedAt, step.StartedAt) {
			step.RepeatsToolID = steps[earlier].ToolID
		}
		lastRun[step.CommandDigest] = index
	}
}

func editBetween(editStarts []time.Time, after, before time.Time) bool {
	for _, at := range editStarts {
		if at.After(after) && at.Before(before) {
			return true
		}
	}
	return false
}

// sweepForeground counts each moment the session waited on a foreground call
// once, for the call in flight then that started first, and the kind listed
// first when two started together. A harness lists every call of one message
// as in flight from the start and runs them in turn, so a quick read queued
// behind a long build is in flight for the whole build; the build is what
// the session waited on.
func sweepForeground(steps []TimeStep, totals sliceTotals) {
	foreground := []TimeStep{}
	moments := []time.Time{}
	for _, step := range steps {
		if !step.InBackground {
			foreground = append(foreground, step)
			moments = append(moments, step.StartedAt, step.EndedAt)
		}
	}
	if len(foreground) == 0 {
		return
	}
	sort.Slice(foreground, func(i, j int) bool { return foreground[i].StartedAt.Before(foreground[j].StartedAt) })
	sort.Slice(moments, func(i, j int) bool { return moments[i].Before(moments[j]) })
	running := []TimeStep{}
	next := 0
	for index := 0; index+1 < len(moments); index++ {
		from, to := moments[index], moments[index+1]
		if !to.After(from) {
			continue
		}
		for next < len(foreground) && !foreground[next].StartedAt.After(from) {
			running = append(running, foreground[next])
			next++
		}
		running = slices.DeleteFunc(running, func(step TimeStep) bool { return !step.EndedAt.After(from) })
		if len(running) == 0 {
			continue
		}
		winner := running[0]
		for _, step := range running[1:] {
			if step.StartedAt.Before(winner.StartedAt) || (step.StartedAt.Equal(winner.StartedAt) && stepKindRank(step.Kind) < stepKindRank(winner.Kind)) {
				winner = step
			}
		}
		totals.addSplitByDay(SliceForegroundStep, string(winner.Kind), winner.RepositoryID, from, to)
	}
}

// sliceKey names one slice.
type sliceKey struct {
	day          time.Time
	measure      SliceMeasure
	category     string
	repositoryID int64
}

type sliceTotals map[sliceKey]float64

// addSplitByDay adds the seconds from start to end, split at each UTC
// midnight.
func (totals sliceTotals) addSplitByDay(measure SliceMeasure, category string, repositoryID int64, start, end time.Time) {
	start, end = start.UTC(), end.UTC()
	for start.Before(end) {
		dayStart := start.Truncate(day)
		segmentEnd := dayStart.Add(day)
		if end.Before(segmentEnd) {
			segmentEnd = end
		}
		totals[sliceKey{day: dayStart, measure: measure, category: category, repositoryID: repositoryID}] += segmentEnd.Sub(start).Seconds()
		start = segmentEnd
	}
}

func (totals sliceTotals) list() []TimeSlice {
	listed := make([]TimeSlice, 0, len(totals))
	for key, seconds := range totals {
		listed = append(listed, TimeSlice{Day: key.day, Measure: key.measure, Category: key.category, RepositoryID: key.repositoryID, Seconds: seconds})
	}
	sort.Slice(listed, func(i, j int) bool {
		a, b := listed[i], listed[j]
		if !a.Day.Equal(b.Day) {
			return a.Day.Before(b.Day)
		}
		if a.Measure != b.Measure {
			return a.Measure < b.Measure
		}
		if a.Category != b.Category {
			return a.Category < b.Category
		}
		return a.RepositoryID < b.RepositoryID
	})
	return listed
}

var (
	temporaryPath = regexp.MustCompile(`/tmp/\S+`)
	digitRun      = regexp.MustCompile(`\d+`)
	opaqueRun     = regexp.MustCompile(`[A-Za-z0-9_+=-]{32,}`)
	namedSecret   = regexp.MustCompile(`(?i)\b(token|password|passwd|secret|api[_-]?key|authorization)(["']?\s*[:=]\s*|:\s*bearer\s+|\s+)\S+`)
	whitespaceRun = regexp.MustCompile(`\s+`)
)

// commandDigestBytes is how much of a command's SHA-256 names it.
const commandDigestBytes = 16

// commandDigest names a command for telling two runs of it apart: its text
// with temporary paths and numbers set aside, so a rerun that differs only in
// a port, a count or a scratch folder is the same command.
func commandDigest(command string) string {
	normalized := temporaryPath.ReplaceAllString(command, "TMP")
	normalized = digitRun.ReplaceAllString(normalized, "N")
	normalized = strings.TrimSpace(whitespaceRun.ReplaceAllString(normalized, " "))
	sum := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(sum[:commandDigestBytes])
}

// stepLabel is what a step is shown as: the agent's description of the call,
// or the start of its command's first line with anything that looks like a
// secret blanked.
func stepLabel(description, command string) string {
	if description = strings.TrimSpace(description); description != "" {
		return keepHead(description, stepLabelCharacters)
	}
	line, _, _ := strings.Cut(strings.TrimSpace(command), "\n")
	line = namedSecret.ReplaceAllString(line, "$1$2…")
	line = opaqueRun.ReplaceAllString(line, "…")
	return keepHead(strings.TrimSpace(whitespaceRun.ReplaceAllString(line, " ")), stepLabelCharacters)
}

// RepositoryFolder is a folder on a machine that held a copy of a
// repository: one of the machine's reported copies, kept after the copy is
// gone, since a worktree is often removed before its session is profiled.
type RepositoryFolder struct {
	MachineID string
	Path      string
	// RepositoryID is repo-store's id of the copy's repository as last
	// matched by its remote, 0 when none matched.
	RepositoryID int64
}

// repositoryFolderIndex finds which repository a path on a machine is in.
type repositoryFolderIndex struct {
	// foldersByMachine lists each machine's folders, longest path first.
	foldersByMachine map[string][]RepositoryFolder
	// homeByMachine is the folder a path written from the home folder (~/)
	// starts from: the one holding the machine's repositories folder.
	homeByMachine map[string]string
}

func newRepositoryFolderIndex(folders []RepositoryFolder, repositoriesFolderByMachine map[string]string) repositoryFolderIndex {
	index := repositoryFolderIndex{foldersByMachine: map[string][]RepositoryFolder{}, homeByMachine: map[string]string{}}
	for _, folder := range folders {
		if path.IsAbs(folder.Path) {
			folder.Path = path.Clean(folder.Path)
			index.foldersByMachine[folder.MachineID] = append(index.foldersByMachine[folder.MachineID], folder)
		}
	}
	for machineID, machineFolders := range index.foldersByMachine {
		sort.Slice(machineFolders, func(i, j int) bool { return len(machineFolders[i].Path) > len(machineFolders[j].Path) })
		index.foldersByMachine[machineID] = machineFolders
	}
	for machineID, repositoriesFolder := range repositoriesFolderByMachine {
		if path.IsAbs(repositoriesFolder) {
			index.homeByMachine[machineID] = path.Dir(path.Clean(repositoriesFolder))
		}
	}
	return index
}

// homeForms are the ways a command writes the home folder.
var homeForms = []string{"~/", "$HOME/", "${HOME}/"}

// repositoryOfPath is the repository whose folder holds the path on the
// machine, 0 when none does or the path is relative.
func (index repositoryFolderIndex) repositoryOfPath(machineID, written string) int64 {
	for _, form := range homeForms {
		if strings.HasPrefix(written, form) {
			home, known := index.homeByMachine[machineID]
			if !known {
				return 0
			}
			written = home + "/" + strings.TrimPrefix(written, form)
			break
		}
	}
	if !path.IsAbs(written) {
		return 0
	}
	cleaned := path.Clean(written)
	for _, folder := range index.foldersByMachine[machineID] {
		if cleaned == folder.Path || strings.HasPrefix(cleaned, folder.Path+"/") {
			return folder.RepositoryID
		}
	}
	return 0
}

// commandPath finds the paths a command names: absolute ones and ones
// written from the home folder.
var commandPath = regexp.MustCompile(`(?:^|[\s'"=:(])((?:~|\$HOME|\$\{HOME\})?/[^\s'"<>|&;()` + "`" + `]*)`)

// repositoryOfCommand is the repository of the first path in the command
// that is in one, 0 when none is.
func (index repositoryFolderIndex) repositoryOfCommand(machineID, command string) int64 {
	if command == "" || len(index.foldersByMachine[machineID]) == 0 {
		return 0
	}
	for _, match := range commandPath.FindAllStringSubmatch(command, -1) {
		if repositoryID := index.repositoryOfPath(machineID, match[1]); repositoryID != 0 {
			return repositoryID
		}
	}
	return 0
}
