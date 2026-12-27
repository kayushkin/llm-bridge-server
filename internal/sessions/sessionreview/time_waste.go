package sessionreview

import (
	"cmp"
	"math"
	"slices"
	"sort"
	"time"
)

// The kinds of wasted time, measured from the stored profiles of one window:
// for each kind and key, how many seconds each session lost and the time
// that loss is a share of. A review run groups them; the later check of a
// time proposal compares them before and after its change.

const (
	// timeWasteEvidenceEntries caps each list of a group's evidence.
	timeWasteEvidenceEntries = 10
	// MaximumNewTimeProposalsPerRun bounds the time proposals one run
	// drafts, the most seconds first.
	MaximumNewTimeProposalsPerRun = 3
)

// wasteWindow is every stored row of one window that the measures read.
type wasteWindow struct {
	slices   []WindowSlice
	steps    []WindowStep
	silences []WindowSilence
}

// sessionWaste is one session's lost seconds for one key, and the seconds
// that loss is a share of.
type sessionWaste struct {
	seconds   float64
	ofSeconds float64
}

// keyedWaste is every session's loss for one key, with the steps or silences
// behind it.
type keyedWaste struct {
	key      TimeWasteKey
	sessions map[string]*sessionWaste
	// groupSeconds is the key's total: the sessions' seconds added up, or
	// for machine contention, the time two or more sessions overlapped.
	groupSeconds float64
	steps        []WindowStep
	silences     []WindowSilence
}

type wasteMeasures map[TimeWasteKey]*keyedWaste

func (measures wasteMeasures) of(key TimeWasteKey) *keyedWaste {
	measured, found := measures[key]
	if !found {
		measured = &keyedWaste{key: key, sessions: map[string]*sessionWaste{}}
		measures[key] = measured
	}
	return measured
}

func (measured *keyedWaste) session(sessionID string) *sessionWaste {
	waste, found := measured.sessions[sessionID]
	if !found {
		waste = &sessionWaste{}
		measured.sessions[sessionID] = waste
	}
	return waste
}

// addLoss adds lost seconds for a session, counted in the group's total.
func (measured *keyedWaste) addLoss(sessionID string, seconds float64) {
	measured.session(sessionID).seconds += seconds
	measured.groupSeconds += seconds
}

// measureWaste measures every kind of waste in a window.
func measureWaste(window wasteWindow) wasteMeasures {
	measures := wasteMeasures{}
	for _, slice := range window.slices {
		repository := slice.TimeSlice.RepositoryID
		switch slice.Measure {
		case SliceForegroundStep:
			waiting := measures.of(TimeWasteKey{WasteKind: WasteWaitingLoop, RepositoryID: repository})
			waiting.session(slice.SessionID).ofSeconds += slice.Seconds
			if StepKind(slice.Category) == StepWaiting {
				waiting.addLoss(slice.SessionID, slice.Seconds)
			}
			measures.of(TimeWasteKey{WasteKind: WasteCutOffAtTimeLimit, RepositoryID: repository}).session(slice.SessionID).ofSeconds += slice.Seconds
			measureStepTime(measures, slice)
		case SliceBackgroundStep:
			measureStepTime(measures, slice)
		case SliceState:
			if slices.Contains(silentStates, slice.Category) && slice.Harness != "" {
				measures.of(TimeWasteKey{WasteKind: WasteSilentTurn, Harness: slice.Harness}).session(slice.SessionID).ofSeconds += slice.Seconds
			}
		}
	}
	for _, step := range window.steps {
		repository := step.TimeStep.RepositoryID
		if step.RepeatsToolID != "" {
			measured := measures.of(TimeWasteKey{WasteKind: WasteRerunWithoutChange, RepositoryID: repository})
			measured.addLoss(step.SessionID, step.Seconds())
			measured.steps = append(measured.steps, step)
		}
		if step.EndedAs == StepTimeLimit {
			measured := measures.of(TimeWasteKey{WasteKind: WasteCutOffAtTimeLimit, RepositoryID: repository})
			measured.addLoss(step.SessionID, step.Seconds())
			measured.steps = append(measured.steps, step)
		}
		if step.Kind == StepWaiting && !step.InBackground {
			measured := measures.of(TimeWasteKey{WasteKind: WasteWaitingLoop, RepositoryID: repository})
			measured.steps = append(measured.steps, step)
		}
		if heavyStepKind(step.Kind) {
			measured := measures.of(TimeWasteKey{WasteKind: WasteSlowStep, RepositoryID: repository, StepKind: step.Kind})
			measured.steps = append(measured.steps, step)
		}
	}
	measureMachineContention(measures, window.steps)
	for _, silence := range window.silences {
		if silence.Harness == "" {
			continue
		}
		measured := measures.of(TimeWasteKey{WasteKind: WasteSilentTurn, Harness: silence.Harness})
		measured.addLoss(silence.SessionID, silence.EndedAt.Sub(silence.StartedAt).Seconds())
		measured.silences = append(measured.silences, silence)
	}
	return measures
}

// measureStepTime counts one slice of step time toward the slow steps of its
// kind, and toward the time a repository's reruns are a share of.
func measureStepTime(measures wasteMeasures, slice WindowSlice) {
	kind, repository := StepKind(slice.Category), slice.TimeSlice.RepositoryID
	if heavyStepKind(kind) {
		measures.of(TimeWasteKey{WasteKind: WasteSlowStep, RepositoryID: repository, StepKind: kind}).addLoss(slice.SessionID, slice.Seconds)
		measures.of(TimeWasteKey{WasteKind: WasteRerunWithoutChange, RepositoryID: repository}).session(slice.SessionID).ofSeconds += slice.Seconds
	}
}

// measureMachineContention finds, on each machine, the time during which
// heavy steps of two or more sessions ran at once. Each session in such a
// stretch loses it once, whatever number of its steps ran, and the group's
// total counts the stretch once. Each session's loss is a share of its heavy
// step time on the machine.
func measureMachineContention(measures wasteMeasures, steps []WindowStep) {
	byMachine := map[string][]WindowStep{}
	for _, step := range steps {
		if heavyStepKind(step.Kind) && step.MachineID != "" {
			byMachine[step.MachineID] = append(byMachine[step.MachineID], step)
		}
	}
	for machineID, machineSteps := range byMachine {
		measureContentionOnMachine(measures.of(TimeWasteKey{WasteKind: WasteMachineContention, MachineID: machineID}), machineSteps)
	}
}

// measureContentionOnMachine sweeps one machine's heavy steps in time order,
// one stretch between two consecutive starts or ends at a time.
func measureContentionOnMachine(measured *keyedWaste, machineSteps []WindowStep) {
	sort.Slice(machineSteps, func(i, j int) bool { return machineSteps[i].StartedAt.Before(machineSteps[j].StartedAt) })
	moments := make([]time.Time, 0, 2*len(machineSteps))
	for _, step := range machineSteps {
		measured.session(step.SessionID).ofSeconds += step.Seconds()
		moments = append(moments, step.StartedAt, step.EndedAt)
	}
	sort.Slice(moments, func(i, j int) bool { return moments[i].Before(moments[j]) })
	overlapping := map[int]bool{}
	running := []int{}
	next := 0
	for index := 0; index+1 < len(moments); index++ {
		from, to := moments[index], moments[index+1]
		if !to.After(from) {
			continue
		}
		for next < len(machineSteps) && !machineSteps[next].StartedAt.After(from) {
			running = append(running, next)
			next++
		}
		running = slices.DeleteFunc(running, func(stepIndex int) bool { return !machineSteps[stepIndex].EndedAt.After(from) })
		sessions := map[string]bool{}
		for _, stepIndex := range running {
			sessions[machineSteps[stepIndex].SessionID] = true
		}
		if len(sessions) < 2 {
			continue
		}
		seconds := to.Sub(from).Seconds()
		measured.groupSeconds += seconds
		for sessionID := range sessions {
			measured.session(sessionID).seconds += seconds
		}
		for _, stepIndex := range running {
			overlapping[stepIndex] = true
		}
	}
	for stepIndex := range machineSteps {
		if overlapping[stepIndex] {
			measured.steps = append(measured.steps, machineSteps[stepIndex])
		}
	}
}

// timeWasteGroups turns the measures into the groups a run records: each key
// in which at least one session lost the kind's per-session minimum, the most
// seconds first.
func timeWasteGroups(measures wasteMeasures) []NewTimeWasteGroup {
	groups := []NewTimeWasteGroup{}
	for key, measured := range measures {
		description, known := describeWasteKind(key.WasteKind)
		if !known {
			continue
		}
		sessionCount := 0
		for _, waste := range measured.sessions {
			if waste.seconds >= description.SessionMinimumMinutes*60 {
				sessionCount++
			}
		}
		if sessionCount == 0 {
			continue
		}
		groups = append(groups, NewTimeWasteGroup{TimeWasteKey: key, Seconds: measured.groupSeconds, SessionCount: sessionCount,
			EarnsProposal: measured.groupSeconds >= description.MinimumHours*3600 && sessionCount >= description.MinimumSessions,
			Evidence:      wasteEvidence(measured)})
	}
	slices.SortFunc(groups, func(a, b NewTimeWasteGroup) int {
		if a.Seconds != b.Seconds {
			return cmp.Compare(b.Seconds, a.Seconds)
		}
		return compareTimeWasteKeys(a.TimeWasteKey, b.TimeWasteKey)
	})
	return groups
}

func compareTimeWasteKeys(a, b TimeWasteKey) int {
	return cmp.Or(cmp.Compare(a.WasteKind, b.WasteKind), cmp.Compare(a.RepositoryID, b.RepositoryID), cmp.Compare(a.StepKind, b.StepKind),
		cmp.Compare(a.MachineID, b.MachineID), cmp.Compare(a.Harness, b.Harness))
}

// wasteEvidence is the sessions that lost the most and the longest steps and
// silences of one key.
func wasteEvidence(measured *keyedWaste) TimeWasteEvidence {
	evidence := TimeWasteEvidence{Sessions: []TimeWasteSession{}, Steps: []TimeWasteStep{}, Silences: []TimeWasteSilence{}}
	for sessionID, waste := range measured.sessions {
		if waste.seconds > 0 {
			evidence.Sessions = append(evidence.Sessions, TimeWasteSession{SessionID: sessionID, Seconds: waste.seconds})
		}
	}
	slices.SortFunc(evidence.Sessions, func(a, b TimeWasteSession) int {
		return cmp.Or(cmp.Compare(b.Seconds, a.Seconds), cmp.Compare(a.SessionID, b.SessionID))
	})
	evidence.Sessions = evidence.Sessions[:min(len(evidence.Sessions), timeWasteEvidenceEntries)]
	steps := slices.Clone(measured.steps)
	slices.SortFunc(steps, func(a, b WindowStep) int {
		return cmp.Or(cmp.Compare(b.Seconds(), a.Seconds()), cmp.Compare(a.SessionID, b.SessionID), cmp.Compare(a.ToolID, b.ToolID))
	})
	for _, step := range steps[:min(len(steps), timeWasteEvidenceEntries)] {
		evidence.Steps = append(evidence.Steps, TimeWasteStep{SessionID: step.SessionID, ToolID: step.ToolID, ToolName: step.ToolName, Kind: step.Kind,
			Label: step.Label, StartedAt: step.StartedAt, Seconds: step.Seconds(), EndedAs: step.EndedAs, RepeatsToolID: step.RepeatsToolID})
	}
	silences := slices.Clone(measured.silences)
	slices.SortFunc(silences, func(a, b WindowSilence) int {
		return cmp.Or(cmp.Compare(b.EndedAt.Sub(b.StartedAt), a.EndedAt.Sub(a.StartedAt)), cmp.Compare(a.SessionID, b.SessionID))
	})
	for _, silence := range silences[:min(len(silences), timeWasteEvidenceEntries)] {
		evidence.Silences = append(evidence.Silences, TimeWasteSilence{SessionID: silence.SessionID, StartedAt: silence.StartedAt,
			Seconds: silence.EndedAt.Sub(silence.StartedAt).Seconds(), State: silence.State})
	}
	return evidence
}

// The later check of a time proposal compares the key's waste in the whole
// UTC days before the day the change was applied with the same number of
// days after it, leaving that day out. A slow step is compared by the length
// of each such step; every other kind by each session's share of the time its
// loss is a share of.

// LaterCheckTooFewSamples is a window that held too few steps or sessions to
// tell.
const LaterCheckTooFewSamples LaterCheckVerdict = "too_few_samples"

// laterCheckMinimumSamplesPerWindow is the fewest samples either window must
// hold before a difference means anything.
const laterCheckMinimumSamplesPerWindow = 10

// TimeLaterCheck is the later check of one applied time proposal.
type TimeLaterCheck struct {
	WindowDays int `json:"window_days"`
	// Measure says what one sample is, and SampleUnit what each sample and
	// median is in.
	Measure    string               `json:"measure"`
	SampleUnit SampleUnit           `json:"sample_unit"`
	Before     TimeLaterCheckWindow `json:"before"`
	After      TimeLaterCheckWindow `json:"after"`
	// PValueCut and PValueWorse are the one-sided Mann-Whitney p-values
	// that the after samples are lower, and higher, than the before ones;
	// absent when the windows were not compared.
	PValueCut   *float64          `json:"p_value_cut,omitempty"`
	PValueWorse *float64          `json:"p_value_worse,omitempty"`
	Verdict     LaterCheckVerdict `json:"verdict"`
	// Succeeded is true when the change did what it was for: a cut, or for
	// a removal of prompt text, no rise.
	Succeeded   bool   `json:"succeeded"`
	Explanation string `json:"explanation"`
}

// TimeLaterCheckWindow is one window of a time later check.
type TimeLaterCheckWindow struct {
	Start   time.Time `json:"start"`
	End     time.Time `json:"end"`
	Samples int       `json:"samples"`
	// Median is the middle sample, absent with none.
	Median *float64 `json:"median,omitempty"`
	// LostSeconds is the key's lost seconds in the window, all sessions
	// added up.
	LostSeconds float64 `json:"lost_seconds"`
}

// timeLaterCheckWindows are the before and after windows of a change applied
// at appliedAt.
func timeLaterCheckWindows(appliedAt time.Time) (beforeStart, beforeEnd, afterStart, afterEnd time.Time) {
	appliedDay := appliedAt.UTC().Truncate(day)
	return appliedDay.Add(-LaterCheckWindow), appliedDay, appliedDay.Add(day), appliedDay.Add(day + LaterCheckWindow)
}

// timeLaterCheckMeasure says what one sample of a waste kind's later check is.
func timeLaterCheckMeasure(kind WasteKind) string {
	switch kind {
	case WasteSlowStep:
		return "the length in seconds of each step of the key's kind in its repository"
	case WasteWaitingLoop:
		return "each session's share of its foreground step time in the repository spent waiting"
	case WasteRerunWithoutChange:
		return "each session's share of its test, build, deploy and render time in the repository spent on reruns with no change seen"
	case WasteCutOffAtTimeLimit:
		return "each session's share of its foreground step time in the repository spent on commands cut off at their time limit"
	case WasteMachineContention:
		return "each session's share of its heavy step time on the machine spent beside another session's"
	case WasteSilentTurn:
		return "each session's share of its generating time spent silent for ten minutes or more"
	}
	return ""
}

// timeLaterCheckSamples is one window's samples for a key, and its lost
// seconds.
func timeLaterCheckSamples(key TimeWasteKey, window wasteWindow) ([]float64, float64) {
	measured, found := measureWaste(window)[key]
	if !found {
		return []float64{}, 0
	}
	samples := []float64{}
	if timeLaterCheckSampleUnit(key.WasteKind) == SampleUnitSeconds {
		for _, step := range measured.steps {
			samples = append(samples, step.Seconds())
		}
		return samples, measured.groupSeconds
	}
	for _, waste := range measured.sessions {
		if waste.ofSeconds > 0 {
			samples = append(samples, math.Min(waste.seconds/waste.ofSeconds, 1))
		}
	}
	return samples, measured.groupSeconds
}

// timeLaterCheckInputs is everything the verdict reads.
type timeLaterCheckInputs struct {
	key           TimeWasteKey
	fixKind       FixKind
	now           time.Time
	earliestCover time.Time
	coverFound    bool
	before, after TimeLaterCheckWindow
	beforeSamples []float64
	afterSamples  []float64
}

// decideTimeLaterCheck turns the samples into a verdict.
func decideTimeLaterCheck(inputs timeLaterCheckInputs) TimeLaterCheck {
	inputs.before.Samples, inputs.after.Samples = len(inputs.beforeSamples), len(inputs.afterSamples)
	inputs.before.Median, inputs.after.Median = median(inputs.beforeSamples), median(inputs.afterSamples)
	check := TimeLaterCheck{WindowDays: int(LaterCheckWindow / day), Measure: timeLaterCheckMeasure(inputs.key.WasteKind),
		SampleUnit: timeLaterCheckSampleUnit(inputs.key.WasteKind), Before: inputs.before, After: inputs.after}
	switch {
	case inputs.now.Before(inputs.after.End):
		check.Verdict = LaterCheckTooEarly
		check.Explanation = "The window after the change ends " + inputs.after.End.Format(time.RFC3339) + "; the samples so far are partial."
		return check
	case !inputs.coverFound || inputs.earliestCover.After(inputs.before.Start):
		check.Verdict = LaterCheckNoBaseline
		check.Explanation = "Time profiles did not cover the whole window before the change, so there is no fair measure to compare with."
		return check
	case len(inputs.beforeSamples) < laterCheckMinimumSamplesPerWindow || len(inputs.afterSamples) < laterCheckMinimumSamplesPerWindow:
		check.Verdict = LaterCheckTooFewSamples
		check.Explanation = "Each window needs at least " + itoa(laterCheckMinimumSamplesPerWindow) + " samples; these held " +
			itoa(len(inputs.beforeSamples)) + " and " + itoa(len(inputs.afterSamples)) + "."
		return check
	}
	pCut, pWorse := mannWhitneyOneSided(inputs.beforeSamples, inputs.afterSamples)
	check.PValueCut, check.PValueWorse = &pCut, &pWorse
	switch {
	case pCut < laterCheckSignificance:
		check.Verdict = LaterCheckCut
	case pWorse < laterCheckSignificance:
		check.Verdict = LaterCheckWorse
	default:
		check.Verdict = LaterCheckNoClearChange
	}
	if inputs.fixKind == FixPromptRemoval {
		check.Succeeded = check.Verdict != LaterCheckWorse
	} else {
		check.Succeeded = check.Verdict == LaterCheckCut
	}
	check.Explanation = "Median " + formatSample(check.SampleUnit, *inputs.before.Median) + " before the change over " + itoa(len(inputs.beforeSamples)) +
		" samples, and " + formatSample(check.SampleUnit, *inputs.after.Median) + " after over " + itoa(len(inputs.afterSamples)) + "."
	return check
}

// SampleUnit is what each sample of a time later check measures.
type SampleUnit string

const (
	// SampleUnitSeconds is a step's length in seconds.
	SampleUnitSeconds SampleUnit = "seconds"
	// SampleUnitShare is a session's share of its measured time, from 0 to
	// 1.
	SampleUnitShare SampleUnit = "share"
)

// timeLaterCheckSampleUnit says what a waste kind's later check samples: a
// slow step's lengths, every other kind's shares.
func timeLaterCheckSampleUnit(kind WasteKind) SampleUnit {
	if kind == WasteSlowStep {
		return SampleUnitSeconds
	}
	return SampleUnitShare
}

func formatSample(unit SampleUnit, value float64) string {
	if unit == SampleUnitSeconds {
		return formatSeconds(value)
	}
	return itoa(int(math.Round(value*100))) + "%"
}

func median(values []float64) *float64 {
	if len(values) == 0 {
		return nil
	}
	sorted := slices.Clone(values)
	slices.Sort(sorted)
	middle := len(sorted) / 2
	value := sorted[middle]
	if len(sorted)%2 == 0 {
		value = (sorted[middle-1] + sorted[middle]) / 2
	}
	return &value
}

// mannWhitneyOneSided answers the one-sided Mann-Whitney p-values that the
// after samples tend to be lower (cut) and higher (worse) than the before
// ones, by the normal approximation with a correction for ties and for
// continuity. Both are 1 when every sample is equal.
func mannWhitneyOneSided(before, after []float64) (float64, float64) {
	type sample struct {
		value  float64
		before bool
	}
	combined := make([]sample, 0, len(before)+len(after))
	for _, value := range before {
		combined = append(combined, sample{value, true})
	}
	for _, value := range after {
		combined = append(combined, sample{value, false})
	}
	sort.Slice(combined, func(i, j int) bool { return combined[i].value < combined[j].value })
	total := float64(len(combined))
	rankSumBefore, tieTerm := 0.0, 0.0
	for start := 0; start < len(combined); {
		end := start
		for end < len(combined) && combined[end].value == combined[start].value {
			end++
		}
		averageRank := float64(start+end+1) / 2
		for index := start; index < end; index++ {
			if combined[index].before {
				rankSumBefore += averageRank
			}
		}
		ties := float64(end - start)
		tieTerm += ties*ties*ties - ties
		start = end
	}
	beforeCount, afterCount := float64(len(before)), float64(len(after))
	uBefore := rankSumBefore - beforeCount*(beforeCount+1)/2
	mean := beforeCount * afterCount / 2
	variance := beforeCount * afterCount / 12 * ((total + 1) - tieTerm/(total*(total-1)))
	if variance <= 0 {
		return 1, 1
	}
	deviation := math.Sqrt(variance)
	pCut := 1 - standardNormal((uBefore-mean-0.5)/deviation)
	pWorse := standardNormal((uBefore - mean + 0.5) / deviation)
	return math.Min(math.Max(pCut, 0), 1), math.Min(math.Max(pWorse, 0), 1)
}

func standardNormal(z float64) float64 {
	return 0.5 * math.Erfc(-z/math.Sqrt2)
}
