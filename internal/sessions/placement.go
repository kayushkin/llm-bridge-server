package sessions

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/access/grantcheck"
	"github.com/kayushkin/llm-bridge-server/internal/machines/harnesslogins"
	"github.com/kayushkin/llm-bridge-server/internal/machines/runnerprotocol"
	"github.com/kayushkin/llm-bridge-server/internal/machines/toolchains"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/sessionanswer"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// Placement: where a session starts when its creator names no instance.
//
// The rules, in order:
//   - A session that names needs goes to the runner machine with the most free
//     memory among those that meet them all, one that is not busy before one
//     that is, and to this server's own machine only when no runner machine
//     does. Rust builds and GPU work are what the other machines are for.
//   - A session that names none starts on its manager session's machine, so a
//     delegate works beside the session that drives it.
//   - Otherwise it starts on this server's own machine.
//   - A session created with place_by_first_message holds that place until
//     its first message, which a model reads for its needs
//     (placement_by_first_message.go). Work that needs this server's machine
//     runs here; any other need goes to a runner as above; a message that
//     needs nothing in particular goes to the runner machine with the most
//     free memory, one that is not busy before one that is, keeping this
//     server's machine for the work only it can do.
//
// A machine is busy when its readings over the last placementLoadWindow
// average more than busyCPUUsagePercent of its CPU, or less free memory than
// busyAvailableMemoryBytes. Busy never refuses a session: it only sends it to
// a machine that is not, when one can take it.
//
// Every decision is recorded (session_placements) with each machine weighed
// and why it was or was not taken.

// placementReadingFreshness is how old a machine's newest reading may be and
// still count: a runner sends one a minute.
const placementReadingFreshness = 3 * time.Minute

// placementLoadWindow is how far back a machine's readings count towards
// whether it is busy. One reading says little: a compile fills every core for
// a few seconds and a build for half an hour.
const placementLoadWindow = 5 * time.Minute

// busyCPUUsagePercent and busyAvailableMemoryBytes are the averages past
// which a machine is busy. An agent's harness holds about 250 MB, and what it
// builds or tests holds gigabytes.
const (
	busyCPUUsagePercent            = 80.0
	busyAvailableMemoryBytes int64 = 2 << 30
)

// localToolchainsLifetime is how long this machine's own toolchain list is
// reused before a login shell is asked again.
const localToolchainsLifetime = 10 * time.Minute

// placementOption is one machine placement weighs, with the facts its rules
// read.
type placementOption struct {
	instance    msg.Instance
	machineName string
	local       bool
	// cannotPlace says why the machine can never take a placed session (an
	// SSH machine), or is empty.
	cannotPlace string
	connected   bool
	// harnessLogin is what the machine's runner, or for this server's own
	// machine this server, last found about the harness's login, or nil when
	// nothing has been found yet. This server's machine has been checked
	// since 2026-12-12: its harness CLI is the same authority a runner asks,
	// and a session started there while it is signed out fails at its first
	// turn anyway, with less said about why.
	harnessLogin *runnerprotocol.HarnessLogin
	// toolchains is nil when the machine did not report them.
	toolchains []runnerprotocol.Toolchain
	// reading is the newest machine reading when it is fresh, else nil.
	reading *msg.MachineStats
	// availableMemoryBytes is negative when not known.
	availableMemoryBytes int64
	// load is the machine's average over placementLoadWindow, or nil when it
	// sent no reading in that time.
	load     *placementLoad
	sessions int
	// refusedByGrants says why the principal's grants refuse the machine, or
	// is empty.
	refusedByGrants string
}

// placementLoad is a machine's average load over placementLoadWindow.
type placementLoad struct {
	// cpuUsagePercent is negative when no reading carried it.
	cpuUsagePercent      float64
	availableMemoryBytes int64
}

// loadOfReadings averages a machine's recent readings, or is nil for none.
func loadOfReadings(readings []msg.MachineStats) *placementLoad {
	if len(readings) == 0 {
		return nil
	}
	var memorySum int64
	var cpuSum float64
	cpuReadings := 0
	for _, reading := range readings {
		memorySum += readingAvailableMemoryBytes(reading)
		if reading.CPUUsagePercent != nil {
			cpuSum += *reading.CPUUsagePercent
			cpuReadings++
		}
	}
	load := placementLoad{cpuUsagePercent: -1, availableMemoryBytes: memorySum / int64(len(readings))}
	if cpuReadings > 0 {
		load.cpuUsagePercent = cpuSum / float64(cpuReadings)
	}
	return &load
}

// whyBusy says what makes the machine busy, or is empty when it is not, or
// when it sent no reading that could say.
func (option placementOption) whyBusy() string {
	if option.load == nil {
		return ""
	}
	minutes := int(placementLoadWindow.Minutes())
	if option.load.cpuUsagePercent > busyCPUUsagePercent {
		return fmt.Sprintf("it averaged %.0f%% CPU over the last %d minutes", option.load.cpuUsagePercent, minutes)
	}
	if option.load.availableMemoryBytes < busyAvailableMemoryBytes {
		return fmt.Sprintf("it averaged %.1f GiB of free memory over the last %d minutes", float64(option.load.availableMemoryBytes)/(1<<30), minutes)
	}
	return ""
}

// whyNot says why the option cannot take a session with these needs, or is
// empty when it can.
func (option placementOption) whyNot(needs []msg.PlacementNeed) string {
	switch {
	case option.cannotPlace != "":
		return option.cannotPlace
	case option.refusedByGrants != "":
		return option.refusedByGrants
	case !option.connected:
		return "its runner is not connected"
	case option.harnessLogin != nil && option.harnessLogin.State == runnerprotocol.HarnessLoggedOut:
		return fmt.Sprintf("its %s is not signed in: %s", option.harnessLogin.Harness, option.harnessLogin.Detail)
	}
	for _, need := range needs {
		if why := option.whyNotFor(need); why != "" {
			return why
		}
	}
	return ""
}

func (option placementOption) whyNotFor(need msg.PlacementNeed) string {
	switch need {
	case msg.PlacementNeedRust:
		if option.toolchains == nil {
			return "it reported no toolchains: its detection failed, or its runner predates toolchain reports"
		}
		if !toolchains.Has(option.toolchains, toolchains.Cargo) {
			return "a login shell there finds no cargo"
		}
	case msg.PlacementNeedGPU:
		if option.reading == nil {
			return fmt.Sprintf("it sent no machine reading in the last %s", placementReadingFreshness)
		}
		if !readingHasNVIDIAGPU(*option.reading) {
			return "its newest reading shows no NVIDIA GPU"
		}
	case msg.PlacementNeedServerMachine:
		if !option.local {
			return "only this server's machine has its repositories, files and the services beside it"
		}
	case msg.PlacementNeedLargeMemory:
		if option.availableMemoryBytes < 0 {
			return "its free memory is not known"
		}
		if option.availableMemoryBytes < msg.PlacementLargeMemoryBytes {
			return fmt.Sprintf("%.1f GiB free, under the %d GiB a large-memory session needs",
				float64(option.availableMemoryBytes)/(1<<30), msg.PlacementLargeMemoryBytes>>30)
		}
	default:
		return fmt.Sprintf("this server does not know the need %q", need)
	}
	return ""
}

// readingHasNVIDIAGPU: the need is CUDA, which only NVIDIA's cards run, and
// nvidia-smi names its cards with the vendor first.
func readingHasNVIDIAGPU(reading msg.MachineStats) bool {
	for _, gpu := range reading.GPUs {
		if strings.HasPrefix(gpu.Name, "NVIDIA") {
			return true
		}
	}
	return false
}

func (option placementOption) candidate(whyNot string) msg.PlacementCandidate {
	reason := whyNot
	if reason == "" {
		reason = "could take it"
		if whyBusy := option.whyBusy(); whyBusy != "" {
			reason = "could take it, but is busy: " + whyBusy
		}
	}
	return msg.PlacementCandidate{
		MachineID:            option.instance.MachineID,
		MachineName:          option.machineName,
		InstanceID:           option.instance.ID,
		Eligible:             whyNot == "",
		Reason:               reason,
		AvailableMemoryBytes: max(option.availableMemoryBytes, 0),
		Sessions:             option.sessions,
	}
}

// placementDecision is what decidePlacement chose. chosen is negative when no
// machine could take the session.
type placementDecision struct {
	chosen     int
	reason     string
	candidates []msg.PlacementCandidate
}

// weighPlacementOptions says of each option whether it can take a session
// with these needs, and lists the ones that can.
func weighPlacementOptions(needs []msg.PlacementNeed, options []placementOption) (placementDecision, []int) {
	decision := placementDecision{chosen: -1, candidates: make([]msg.PlacementCandidate, 0, len(options))}
	var eligible []int
	for index, option := range options {
		whyNot := option.whyNot(needs)
		decision.candidates = append(decision.candidates, option.candidate(whyNot))
		if whyNot == "" {
			eligible = append(eligible, index)
		}
	}
	return decision, eligible
}

// leastLoadedRunner is the eligible runner machine with the most free memory
// among those that are not busy, or among all of them when every one is, and
// why it was taken over the others. It is -1 when none is eligible.
func leastLoadedRunner(eligible []int, options []placementOption) (int, string) {
	best, bestIsBusy := -1, false
	var passedOver []string
	for _, index := range eligible {
		option := options[index]
		if option.local {
			continue
		}
		whyBusy := option.whyBusy()
		if whyBusy != "" {
			passedOver = append(passedOver, fmt.Sprintf("%s is busy (%s)", option.machineName, whyBusy))
		}
		isBusy := whyBusy != ""
		calmer := bestIsBusy && !isBusy
		if best < 0 || calmer || (bestIsBusy == isBusy && option.availableMemoryBytes > options[best].availableMemoryBytes) {
			best, bestIsBusy = index, isBusy
		}
	}
	switch {
	case len(passedOver) == 0:
		return best, "this one has the most free memory"
	case bestIsBusy:
		return best, "each is busy and this one has the most free memory"
	default:
		return best, fmt.Sprintf("this one has the most free memory of those that are not busy; %s", strings.Join(passedOver, ", "))
	}
}

// decidePlacement applies the rules above to the options, in their order.
func decidePlacement(needs []msg.PlacementNeed, managerMachineID string, options []placementOption) placementDecision {
	decision, eligible := weighPlacementOptions(needs, options)
	choose := func(index int, reason string) placementDecision {
		decision.chosen, decision.reason = index, reason
		return decision
	}
	if len(needs) == 0 {
		for _, index := range eligible {
			if managerMachineID != "" && options[index].instance.MachineID == managerMachineID {
				return choose(index, "it names no needs, so it runs beside its manager session")
			}
		}
		for _, index := range eligible {
			if options[index].local {
				return choose(index, "it names no needs, and a session without needs runs on this server's machine, where its repos and tools are")
			}
		}
		return decision
	}
	named := describeNeeds(needs)
	if best, why := leastLoadedRunner(eligible, options); best >= 0 {
		return choose(best, fmt.Sprintf("it needs %s, and of the other machines that have it %s", named, why))
	}
	for _, index := range eligible {
		if options[index].local {
			return choose(index, fmt.Sprintf("it needs %s, no other machine that has it could take it, and this server's machine has it", named))
		}
	}
	return decision
}

func describeNeeds(needs []msg.PlacementNeed) string {
	names := make([]string, len(needs))
	for index, need := range needs {
		names[index] = string(need)
	}
	return strings.Join(names, " and ")
}

// checkPlacementNeeds refuses a need not on the vocabulary, a repeated one,
// needs beside a named instance, and place_by_first_message beside either.
func checkPlacementNeeds(req CreateSessionRequest) (sessionanswer.Answer, bool) {
	if req.PlaceByFirstMessage && (req.InstanceID != "" || len(req.PlacementNeeds) > 0) {
		return sessionanswer.JSONError(http.StatusBadRequest, "place_by_first_message_with_placement",
			"place_by_first_message applies only when instance_id and placement_needs are both empty: it asks the server to choose from the first message, which a named instance or named needs would contradict"), false
	}
	if req.PlaceByFirstMessage && req.AutoStart {
		return sessionanswer.JSONError(http.StatusBadRequest, "place_by_first_message_with_auto_start",
			"place_by_first_message waits for the first message to choose a machine, and auto_start would start the harness before any message"), false
	}
	if len(req.PlacementNeeds) > 0 && req.InstanceID != "" {
		return sessionanswer.JSONError(http.StatusBadRequest, "placement_needs_with_instance",
			"placement_needs applies only when instance_id is empty: the server picks a machine that meets them, so naming an instance as well would contradict them"), false
	}
	seen := map[msg.PlacementNeed]bool{}
	for _, need := range req.PlacementNeeds {
		if !msg.ValidPlacementNeed(need) {
			return sessionanswer.JSONError(http.StatusBadRequest, "unknown_placement_need", fmt.Sprintf(
				"placement need %q is not one this server knows; GET /placement-needs lists them", need)), false
		}
		if seen[need] {
			return sessionanswer.JSONError(http.StatusBadRequest, "repeated_placement_need", fmt.Sprintf(
				"placement need %q is named twice", need)), false
		}
		seen[need] = true
	}
	return sessionanswer.Answer{}, true
}

// callerPlacement records an instance the creator named.
func callerPlacement(inst *msg.Instance) msg.SessionPlacement {
	placement := msg.SessionPlacement{InstanceID: inst.ID, MachineID: inst.MachineID, Needs: []msg.PlacementNeed{},
		DecidedBy: msg.PlacementDecidedByCaller, Reason: "its creator named the instance", Candidates: []msg.PlacementCandidate{}, DecidedAt: time.Now().UTC()}
	if inst.Machine != nil {
		placement.MachineName = inst.Machine.Name
	}
	return placement
}

// placeNewSession picks the instance for a session whose creator named none.
func (s *Service) placeNewSession(ctx context.Context, harness msg.Harness, needs []msg.PlacementNeed, managerSession *store.Session, subject grantcheck.Subject) (*msg.Instance, msg.SessionPlacement, sessionanswer.Answer, bool) {
	managerMachineID := ""
	if managerSession != nil && managerSession.InstanceID != "" {
		managerInstance, err := s.HarnessStore().GetInstance(managerSession.InstanceID)
		if err != nil {
			return nil, msg.SessionPlacement{}, sessionanswer.JSONError(http.StatusInternalServerError, "placement_failed", fmt.Sprintf(
				"read the instance of manager session %s: %v", managerSession.SessionID, err)), false
		}
		managerMachineID = managerInstance.MachineID
	}
	options, err := s.placementOptions(ctx, harness, needs, subject)
	if err != nil {
		return nil, msg.SessionPlacement{}, sessionanswer.JSONError(http.StatusBadGateway, "placement_failed", err.Error()), false
	}
	decision := decidePlacement(needs, managerMachineID, options)
	if decision.chosen < 0 {
		return nil, msg.SessionPlacement{}, noPlacementAnswer(harness, needs, decision.candidates), false
	}
	chosen := options[decision.chosen]
	inst, err := s.HarnessStore().GetInstance(chosen.instance.ID)
	if err != nil {
		return nil, msg.SessionPlacement{}, sessionanswer.JSONError(http.StatusInternalServerError, "placement_failed", fmt.Sprintf(
			"read the chosen instance %s: %v", chosen.instance.ID, err)), false
	}
	if needs == nil {
		needs = []msg.PlacementNeed{}
	}
	return inst, msg.SessionPlacement{InstanceID: inst.ID, MachineID: inst.MachineID, MachineName: chosen.machineName, Needs: needs,
		DecidedBy: msg.PlacementDecidedByServer, Reason: decision.reason, Candidates: decision.candidates, DecidedAt: time.Now().UTC()}, sessionanswer.Answer{}, true
}

func noPlacementAnswer(harness msg.Harness, needs []msg.PlacementNeed, candidates []msg.PlacementCandidate) sessionanswer.Answer {
	reasons := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		reasons = append(reasons, fmt.Sprintf("%s: %s", candidate.MachineName, candidate.Reason))
	}
	if len(candidates) == 0 {
		reasons = append(reasons, "there is no enabled instance of it at all")
	}
	if len(needs) > 0 {
		return sessionanswer.JSONError(http.StatusConflict, "no_machine_meets_needs", fmt.Sprintf(
			"no machine with an enabled %s instance can take a session that needs %s; %s", harness, describeNeeds(needs), strings.Join(reasons, "; ")))
	}
	return sessionanswer.PlainText(http.StatusServiceUnavailable, fmt.Sprintf("no enabled instance for harness: %s (%s)", harness, strings.Join(reasons, "; ")))
}

// placementOptions gathers one option per machine with an enabled instance of
// the harness: the first such instance by name, as the instance list orders
// them.
func (s *Service) placementOptions(ctx context.Context, harness msg.Harness, needs []msg.PlacementNeed, subject grantcheck.Subject) ([]placementOption, error) {
	instances, err := s.HarnessStore().ListInstancesByHarness(harness)
	if err != nil {
		return nil, fmt.Errorf("list the instances of %s: %w", harness, err)
	}
	readings, err := s.Store.LatestMachineStats()
	if err != nil {
		return nil, err
	}
	// The grant gate reads the same grants again at create and at spawn
	// (grant_gate.go); placement reads them only to skip machines the gate
	// would refuse. A session started as nobody is not gated.
	var dispatch *grantcheck.DispatchGrants
	if subject.PrincipalID != "" {
		grantsContext, cancel := context.WithTimeout(ctx, 10*time.Second)
		grants, err := s.GrantChecker.DispatchGrantsOf(grantsContext, subject)
		cancel()
		if err != nil {
			return nil, fmt.Errorf("read where %s may start sessions: %w", subject, err)
		}
		dispatch = &grants
	}
	needsToolchains := false
	for _, need := range needs {
		needsToolchains = needsToolchains || need == msg.PlacementNeedRust
	}
	seenMachines := map[string]bool{}
	var options []placementOption
	for _, inst := range instances {
		if seenMachines[inst.MachineID] {
			continue
		}
		seenMachines[inst.MachineID] = true
		option, err := s.placementOptionFor(ctx, inst, readings, needsToolchains)
		if err != nil {
			return nil, err
		}
		if dispatch != nil && !dispatch.Permits(inst.ID, inst.MachineID) {
			option.refusedByGrants = "the principal's grants do not allow it: " + dispatch.Describe()
		}
		options = append(options, option)
	}
	return options, nil
}

func (s *Service) placementOptionFor(ctx context.Context, inst msg.Instance, readings map[string]msg.MachineStats, needsToolchains bool) (placementOption, error) {
	machine, err := s.HarnessStore().GetMachine(inst.MachineID)
	if err != nil {
		return placementOption{}, fmt.Errorf("read machine %s of instance %s: %w", inst.MachineID, inst.ID, err)
	}
	option := placementOption{instance: inst, machineName: machine.Name, availableMemoryBytes: -1}
	if reading, ok := readings[machine.ID]; ok && time.Since(reading.CollectedAt) <= placementReadingFreshness {
		option.reading = &reading
		option.availableMemoryBytes = readingAvailableMemoryBytes(reading)
	}
	now := time.Now()
	recentReadings, err := s.Store.MachineStatsSamplesBetween(machine.ID, now.Add(-placementLoadWindow), now)
	if err != nil {
		return placementOption{}, fmt.Errorf("read the recent load of machine %s: %w", machine.ID, err)
	}
	option.load = loadOfReadings(recentReadings)
	if logins, _ := s.Harness.MachineHarnessLogins(machine); logins != nil {
		if login, reported := harnesslogins.Of(logins, inst.HarnessType); reported {
			option.harnessLogin = &login
		}
	}
	switch machine.Transport {
	case msg.TransportLocal:
		option.local, option.connected = true, true
		option.sessions = s.Harness.LocalProcessCount()
		free, err := s.Harness.LocalFreeMemoryForSessions()
		if err != nil {
			return placementOption{}, err
		}
		option.availableMemoryBytes = free
		if needsToolchains {
			option.toolchains, err = s.LocalToolchains.read(ctx)
			if err != nil {
				return placementOption{}, err
			}
		}
	case msg.TransportRunner:
		connection := s.Harness.Runners().Get(machine.Name)
		option.connected = connection != nil
		if connection != nil {
			option.sessions = connection.SessionCount()
			if connection.Hello != nil {
				option.toolchains = connection.Hello.Toolchains
			}
		}
	case msg.TransportSSH:
		option.cannotPlace = "it is reached over SSH; placement uses only this server's machine and runner machines"
	default:
		return placementOption{}, fmt.Errorf("machine %s has transport %q, which placement does not know", machine.ID, machine.Transport)
	}
	return option, nil
}

// readingAvailableMemoryBytes is what a session there could use: in WSL the
// lower of what the Linux VM and Windows itself have free, since the VM's
// memory comes out of Windows'.
func readingAvailableMemoryBytes(reading msg.MachineStats) int64 {
	available := int64(reading.MemoryAvailableBytes)
	if reading.WSL != nil {
		available = min(available, int64(reading.WSL.MemoryAvailableBytes))
	}
	return available
}

// localToolchains keeps this machine's own toolchain list for a while, since
// finding it runs a login shell.
type localToolchains struct {
	mu     sync.Mutex
	found  []runnerprotocol.Toolchain
	readAt time.Time
}

func (cache *localToolchains) read(ctx context.Context) ([]runnerprotocol.Toolchain, error) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.found != nil && time.Since(cache.readAt) < localToolchainsLifetime {
		return cache.found, nil
	}
	found, err := toolchains.Detect(ctx)
	if err != nil {
		return nil, err
	}
	cache.found, cache.readAt = found, time.Now()
	return found, nil
}
