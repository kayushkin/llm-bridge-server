package sessionreview

import (
	"cmp"
	"slices"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

// The time table: where the profiled sessions' time went in a window of
// whole UTC days, by repository and by machine. It is read from the stored
// profiles at each request, so it needs no run.

const (
	// DefaultTimeTableDays and MaximumTimeTableDays bound the table's
	// window.
	DefaultTimeTableDays = 7
	MaximumTimeTableDays = 90
	// timeTableLongestSteps is how many of the window's longest steps the
	// table lists.
	timeTableLongestSteps = 20
)

// TimeTable is GET /session-review/time.
type TimeTable struct {
	// WindowStart and WindowEnd are the window's whole UTC days: from
	// WindowStart up to WindowEnd, which is the end of today.
	WindowStart time.Time    `json:"window_start"`
	WindowEnd   time.Time    `json:"window_end"`
	Coverage    TimeCoverage `json:"coverage"`
	// States is every profiled session's time in each active state, the
	// most first.
	States []StateSeconds `json:"states"`
	// Foreground is the time sessions waited on each kind of step, each
	// moment once; Background the time steps ran beside other work. Both
	// list the kinds in the vocabulary's order, leaving out a kind with no
	// time.
	Foreground   []KindSeconds    `json:"foreground"`
	Background   []KindSeconds    `json:"background"`
	Repositories []RepositoryTime `json:"repositories"`
	Machines     []MachineTime    `json:"machines"`
	// LongestSteps is the window's longest steps, longest first.
	LongestSteps []TimeTableStep `json:"longest_steps"`
}

// TimeCoverage says how much of the window's time the table could sort.
type TimeCoverage struct {
	// SessionsWithTime is the sessions with any time in the window.
	SessionsWithTime int `json:"sessions_with_time"`
	// SessionsLeftOut is the sessions active in the window whose profile
	// holds no time, by why.
	SessionsLeftOut []LeftOutSessions `json:"sessions_left_out"`
	// ToolRunningSeconds is the time sessions spent in the tool_running
	// state, and ForegroundStepSeconds the foreground time timed steps
	// account for. The gap between them is tool time no step was timed for.
	ToolRunningSeconds    float64 `json:"tool_running_seconds"`
	ForegroundStepSeconds float64 `json:"foreground_step_seconds"`
	// UnsortedSeconds is the foreground time of shell commands no rule
	// sorts.
	UnsortedSeconds float64 `json:"unsorted_seconds"`
}

// LeftOutSessions is how many sessions were left out for one reason.
type LeftOutSessions struct {
	Reason   ProfileExclusion `json:"reason"`
	Sessions int              `json:"sessions"`
}

// StateSeconds is the time spent in one active state.
type StateSeconds struct {
	State   string  `json:"state"`
	Seconds float64 `json:"seconds"`
}

// KindSeconds is the time spent on one kind of step.
type KindSeconds struct {
	Kind    StepKind `json:"kind"`
	Seconds float64  `json:"seconds"`
}

// RepositoryTime is the window's step time in one repository.
type RepositoryTime struct {
	// RepositoryID is repo-store's id, 0 for steps in no repository.
	RepositoryID   int64  `json:"repository_id"`
	RepositoryName string `json:"repository_name,omitempty"`
	Sessions       int    `json:"sessions"`
	// ForegroundSeconds and BackgroundSeconds add up Foreground and
	// Background.
	ForegroundSeconds float64       `json:"foreground_seconds"`
	BackgroundSeconds float64       `json:"background_seconds"`
	Foreground        []KindSeconds `json:"foreground"`
	Background        []KindSeconds `json:"background"`
	// RerunSeconds is the time of reruns with no change seen, and
	// CutOffSeconds of foreground commands cut off at their time limit.
	RerunSeconds  float64 `json:"rerun_seconds"`
	CutOffSeconds float64 `json:"cut_off_seconds"`
}

// MachineTime is the window's time on one machine.
type MachineTime struct {
	// MachineID is harness-store's id, empty for sessions whose instance
	// names no machine it knows.
	MachineID   string         `json:"machine_id"`
	MachineName string         `json:"machine_name,omitempty"`
	Sessions    int            `json:"sessions"`
	States      []StateSeconds `json:"states"`
	Foreground  []KindSeconds  `json:"foreground"`
	// ContentionSeconds is the time heavy steps of two or more sessions ran
	// on the machine at once.
	ContentionSeconds float64 `json:"contention_seconds"`
}

// TimeTableStep is one of the window's longest steps.
type TimeTableStep struct {
	SessionID      string     `json:"session_id"`
	ToolID         string     `json:"tool_id"`
	ToolName       string     `json:"tool_name"`
	Kind           StepKind   `json:"kind"`
	InBackground   bool       `json:"in_background"`
	RepositoryID   int64      `json:"repository_id"`
	RepositoryName string     `json:"repository_name,omitempty"`
	MachineID      string     `json:"machine_id"`
	MachineName    string     `json:"machine_name,omitempty"`
	Label          string     `json:"label"`
	StartedAt      time.Time  `json:"started_at"`
	Seconds        float64    `json:"seconds"`
	EndedAs        StepEnding `json:"ended_as"`
	RepeatsToolID  string     `json:"repeats_tool_id,omitempty"`
}

// TimeTable reads the table of the last windowDays whole UTC days, today
// included.
func (s *Service) TimeTable(windowDays int) (TimeTable, error) {
	windowEnd := s.now().Truncate(day).Add(day)
	windowStart := windowEnd.Add(-time.Duration(windowDays) * day)
	window, err := s.readWasteWindow(windowStart, windowEnd)
	if err != nil {
		return TimeTable{}, err
	}
	counts, err := s.Store.CountProfilesActiveBetween(windowStart, windowEnd)
	if err != nil {
		return TimeTable{}, err
	}
	names, err := s.readDisplayNames()
	if err != nil {
		return TimeTable{}, err
	}
	return buildTimeTable(windowStart, windowEnd, window, counts, names), nil
}

// buildTimeTable adds up a window's stored rows.
func buildTimeTable(windowStart, windowEnd time.Time, window wasteWindow, counts ProfileCounts, names displayNames) TimeTable {
	table := TimeTable{WindowStart: windowStart, WindowEnd: windowEnd, Coverage: TimeCoverage{SessionsLeftOut: []LeftOutSessions{}}}
	states, foreground, background := map[string]float64{}, map[StepKind]float64{}, map[StepKind]float64{}
	type repositoryTotals struct {
		sessions               map[string]bool
		foreground, background map[StepKind]float64
		reruns, cutOffs        float64
	}
	type machineTotals struct {
		sessions   map[string]bool
		states     map[string]float64
		foreground map[StepKind]float64
	}
	repositories, machines := map[int64]*repositoryTotals{}, map[string]*machineTotals{}
	repositoryOf := func(id int64) *repositoryTotals {
		if repositories[id] == nil {
			repositories[id] = &repositoryTotals{sessions: map[string]bool{}, foreground: map[StepKind]float64{}, background: map[StepKind]float64{}}
		}
		return repositories[id]
	}
	machineOf := func(id string) *machineTotals {
		if machines[id] == nil {
			machines[id] = &machineTotals{sessions: map[string]bool{}, states: map[string]float64{}, foreground: map[StepKind]float64{}}
		}
		return machines[id]
	}
	sessionsWithTime := map[string]bool{}
	for _, slice := range window.slices {
		sessionsWithTime[slice.SessionID] = true
		machine := machineOf(slice.MachineID)
		machine.sessions[slice.SessionID] = true
		switch slice.Measure {
		case SliceState:
			states[slice.Category] += slice.Seconds
			machine.states[slice.Category] += slice.Seconds
		case SliceForegroundStep:
			kind := StepKind(slice.Category)
			foreground[kind] += slice.Seconds
			machine.foreground[kind] += slice.Seconds
			repository := repositoryOf(slice.TimeSlice.RepositoryID)
			repository.sessions[slice.SessionID] = true
			repository.foreground[kind] += slice.Seconds
		case SliceBackgroundStep:
			kind := StepKind(slice.Category)
			background[kind] += slice.Seconds
			repository := repositoryOf(slice.TimeSlice.RepositoryID)
			repository.sessions[slice.SessionID] = true
			repository.background[kind] += slice.Seconds
		}
	}
	for _, step := range window.steps {
		if step.RepeatsToolID != "" {
			repositoryOf(step.TimeStep.RepositoryID).reruns += step.Seconds()
		}
		if step.EndedAs == StepTimeLimit {
			repositoryOf(step.TimeStep.RepositoryID).cutOffs += step.Seconds()
		}
	}
	contention := measureWaste(wasteWindow{steps: window.steps})

	table.States = stateList(states)
	table.Foreground, table.Background = kindList(foreground), kindList(background)
	table.Coverage.SessionsWithTime = len(sessionsWithTime)
	table.Coverage.ToolRunningSeconds = states[string(msg.SessionToolRunning)]
	table.Coverage.UnsortedSeconds = foreground[StepUnsorted]
	for _, seconds := range foreground {
		table.Coverage.ForegroundStepSeconds += seconds
	}
	table.Coverage.SessionsLeftOut = leftOutList(counts)
	table.Repositories = []RepositoryTime{}
	for id, totals := range repositories {
		row := RepositoryTime{RepositoryID: id, RepositoryName: names.repositories[id], Sessions: len(totals.sessions),
			Foreground: kindList(totals.foreground), Background: kindList(totals.background), RerunSeconds: totals.reruns, CutOffSeconds: totals.cutOffs}
		for _, kind := range row.Foreground {
			row.ForegroundSeconds += kind.Seconds
		}
		for _, kind := range row.Background {
			row.BackgroundSeconds += kind.Seconds
		}
		table.Repositories = append(table.Repositories, row)
	}
	slices.SortFunc(table.Repositories, func(a, b RepositoryTime) int {
		return cmp.Or(cmp.Compare(b.ForegroundSeconds+b.BackgroundSeconds, a.ForegroundSeconds+a.BackgroundSeconds), cmp.Compare(a.RepositoryID, b.RepositoryID))
	})
	table.Machines = []MachineTime{}
	for id, totals := range machines {
		row := MachineTime{MachineID: id, MachineName: names.machines[id], Sessions: len(totals.sessions), States: stateList(totals.states),
			Foreground: kindList(totals.foreground)}
		if measured, found := contention[TimeWasteKey{WasteKind: WasteMachineContention, MachineID: id}]; found {
			row.ContentionSeconds = measured.groupSeconds
		}
		table.Machines = append(table.Machines, row)
	}
	slices.SortFunc(table.Machines, func(a, b MachineTime) int {
		return cmp.Or(cmp.Compare(b.Sessions, a.Sessions), cmp.Compare(a.MachineID, b.MachineID))
	})
	longest := slices.Clone(window.steps)
	slices.SortFunc(longest, func(a, b WindowStep) int {
		return cmp.Or(cmp.Compare(b.Seconds(), a.Seconds()), cmp.Compare(a.SessionID, b.SessionID), cmp.Compare(a.ToolID, b.ToolID))
	})
	table.LongestSteps = []TimeTableStep{}
	for _, step := range longest[:min(len(longest), timeTableLongestSteps)] {
		table.LongestSteps = append(table.LongestSteps, TimeTableStep{SessionID: step.SessionID, ToolID: step.ToolID, ToolName: step.ToolName,
			Kind: step.Kind, InBackground: step.InBackground, RepositoryID: step.TimeStep.RepositoryID,
			RepositoryName: names.repositories[step.TimeStep.RepositoryID], MachineID: step.MachineID, MachineName: names.machines[step.MachineID],
			Label: step.Label, StartedAt: step.StartedAt, Seconds: step.Seconds(), EndedAs: step.EndedAs, RepeatsToolID: step.RepeatsToolID})
	}
	return table
}

// kindList lists the kinds with time in the vocabulary's order.
func kindList(seconds map[StepKind]float64) []KindSeconds {
	listed := []KindSeconds{}
	known := map[StepKind]bool{}
	for _, description := range StepKinds {
		known[description.Kind] = true
		if value := seconds[description.Kind]; value > 0 {
			listed = append(listed, KindSeconds{Kind: description.Kind, Seconds: value})
		}
	}
	// A kind stored before the vocabulary dropped it comes after the rest,
	// by name, so the rows always add up to the totals.
	unlisted := []KindSeconds{}
	for kind, value := range seconds {
		if !known[kind] && value > 0 {
			unlisted = append(unlisted, KindSeconds{Kind: kind, Seconds: value})
		}
	}
	slices.SortFunc(unlisted, func(a, b KindSeconds) int { return cmp.Compare(a.Kind, b.Kind) })
	return append(listed, unlisted...)
}

// leftOutList lists the sessions left out by reason, in the vocabulary's
// order, then any reason it lacks, by name.
func leftOutList(counts ProfileCounts) []LeftOutSessions {
	listed := []LeftOutSessions{}
	known := map[ProfileExclusion]bool{ProfileIncluded: true}
	for _, exclusion := range ProfileExclusions {
		known[exclusion.Reason] = true
		if count := counts[exclusion.Reason]; count > 0 {
			listed = append(listed, LeftOutSessions{Reason: exclusion.Reason, Sessions: count})
		}
	}
	unlisted := []LeftOutSessions{}
	for reason, count := range counts {
		if !known[reason] && count > 0 {
			unlisted = append(unlisted, LeftOutSessions{Reason: reason, Sessions: count})
		}
	}
	slices.SortFunc(unlisted, func(a, b LeftOutSessions) int { return cmp.Compare(a.Reason, b.Reason) })
	return append(listed, unlisted...)
}

// stateList lists the states with time, the most first.
func stateList(seconds map[string]float64) []StateSeconds {
	listed := []StateSeconds{}
	for state, value := range seconds {
		if value > 0 {
			listed = append(listed, StateSeconds{State: state, Seconds: value})
		}
	}
	slices.SortFunc(listed, func(a, b StateSeconds) int {
		return cmp.Or(cmp.Compare(b.Seconds, a.Seconds), cmp.Compare(a.State, b.State))
	})
	return listed
}
