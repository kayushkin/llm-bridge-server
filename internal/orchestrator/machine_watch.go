package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/orchestratorstore"
	"github.com/kayushkin/llm-bridge/msg"
)

// The machine watch, in code.
//
// A new session is placed by how loaded each machine is (internal/sessions,
// placement.go). What no rule can place is a session that is already running
// when its machine fills up: whether to move it depends on what it is doing,
// what it has not pushed and what else runs there, which is the home
// session's to weigh. The watch only decides when that is worth a turn. It
// keeps one spell per stretch of a machine being busy, and sends the home
// session one message a spell, when the machine's sessions are a fair share
// of its load and another machine is not busy. In a week measured on
// 2026-12-27 a server's machine and a workstation were busy for ten minutes
// or more 12 times, and in the spell looked into, the sessions used under 3%
// of what the machine was working on: moving one would have freed nothing.

// busySpellEndsAfterCalm is how long a machine is calm before its spell is
// over. A build and its tests load a machine in bursts with minutes between.
const busySpellEndsAfterCalm = 30 * time.Minute

// shareOfLoadWorthMoving is how much of what a busy machine is using its
// sessions must use before moving one could help.
const shareOfLoadWorthMoving = 0.3

// triggerMachineWatch is the watch's own trigger: autonomous, so it is held
// to autonomous mode as well as the weekly limit.
const triggerMachineWatch = "machine_watch"

// WatchMachines looks once at how loaded the machines are, records the busy
// ones, tells the home session of a spell worth its attention, and answers
// the spells of the machines busy now.
func (s *Service) WatchMachines(ctx context.Context) ([]orchestratorstore.MachineBusySpell, error) {
	now := time.Now()
	loads, err := s.readMachineLoads(ctx, now)
	if err != nil {
		return nil, fmt.Errorf("read the machines' load: %w", err)
	}
	var busy []orchestratorstore.BusyMachine
	loadOfMachine := map[string]msg.MachineLoad{}
	for _, load := range loads {
		if load.Busy != nil {
			busy = append(busy, orchestratorstore.BusyMachine{MachineID: load.MachineID, MachineName: load.MachineName, Busy: *load.Busy})
			loadOfMachine[load.MachineID] = load
		}
	}
	spells, err := s.store.RecordBusyMachines(ctx, busy, busySpellEndsAfterCalm, now)
	if err != nil {
		return nil, err
	}
	var worthRaising []msg.MachineLoad
	var raised []*orchestratorstore.MachineBusySpell
	for i := range spells {
		spell := &spells[i]
		if !spell.RaisedAt.IsZero() {
			continue
		}
		load := loadOfMachine[spell.MachineID]
		if spell.NotRaisedBecause = whyNotWorthMoving(load, loads); spell.NotRaisedBecause == "" {
			worthRaising = append(worthRaising, load)
			raised = append(raised, spell)
			continue
		}
		if err := s.store.NoteMachineBusySpellNotRaised(ctx, spell.ID, spell.NotRaisedBecause); err != nil {
			return spells, err
		}
	}
	if len(raised) == 0 {
		return spells, nil
	}
	return spells, s.raiseBusyMachines(ctx, raised, machineWatchMessage(worthRaising, loads, now), now)
}

// raiseBusyMachines sends the home session the message about these spells and
// records that it was sent, or why it could not be: the next look tries
// again.
func (s *Service) raiseBusyMachines(ctx context.Context, spells []*orchestratorstore.MachineBusySpell, message string, now time.Time) error {
	_, messageID, err := s.sendHeldToTheLimits(ctx, message, triggerMachineWatch)
	if errors.Is(err, errHomeSessionUnavailable) {
		s.recordInput(ctx, inputHomeSession, err, "", now)
	}
	for _, spell := range spells {
		if err != nil {
			spell.NotRaisedBecause = err.Error()
			if errors.Is(err, errAutonomousModeOff) {
				spell.NotRaisedBecause = "autonomous mode is off"
			}
			if noteErr := s.store.NoteMachineBusySpellNotRaised(ctx, spell.ID, spell.NotRaisedBecause); noteErr != nil {
				return noteErr
			}
			continue
		}
		spell.RaisedAt, spell.RaisedMessageID = now, messageID
		if markErr := s.store.MarkMachineBusySpellRaised(ctx, spell.ID, messageID, now); markErr != nil {
			return fmt.Errorf("%s was sent in %s but could not be marked sent, so the next look sends it again: %w", spell.ID, messageID, markErr)
		}
		log.Printf("[orchestrator] machine watch: %s is busy (%s); told the home session in %s", spell.MachineName, spell.Because, messageID)
	}
	return nil
}

// whyNotWorthMoving says why moving a session off this busy machine would not
// help, or is empty when it might.
func whyNotWorthMoving(load msg.MachineLoad, loads []msg.MachineLoad) string {
	if len(load.Sessions) == 0 {
		return "no session runs there"
	}
	if load.SessionsMeasured {
		if used, inUse, unit := sessionsShareOfLoad(load); inUse > 0 && used < shareOfLoadWorthMoving*inUse {
			return fmt.Sprintf("its sessions use %.1f of the %.1f %s in use, so moving one would change little", used, inUse, unit)
		}
	}
	if len(calmMachines(loads)) == 0 {
		return "every other connected machine is busy too"
	}
	return ""
}

// sessionsShareOfLoad is how much of the resource the machine is short of its
// sessions use, and how much is in use at all.
func sessionsShareOfLoad(load msg.MachineLoad) (used, inUse float64, unit string) {
	cores, memory := sessionsUse(load)
	if load.Busy.Resource == msg.MachineResourceMemory {
		if load.AvailableMemoryBytes != nil {
			inUse = gibibytes(float64(load.MemoryTotalBytes) - float64(*load.AvailableMemoryBytes))
		}
		return gibibytes(memory), inUse, "GiB of memory"
	}
	if load.CPUUsagePercent != nil {
		inUse = *load.CPUUsagePercent / 100 * float64(load.CPULogicalCores)
	}
	return cores, inUse, "cores"
}

// calmMachines are the connected machines whose readings say they are not
// busy.
func calmMachines(loads []msg.MachineLoad) []msg.MachineLoad {
	var calm []msg.MachineLoad
	for _, load := range loads {
		if load.Connected && load.ReadingCount > 0 && load.Busy == nil {
			calm = append(calm, load)
		}
	}
	return calm
}

// machineWatchMessage is what the home session is sent about busy machines,
// as a bridge brief so the chat draws it as a card.
func machineWatchMessage(busy, loads []msg.MachineLoad, now time.Time) string {
	names := make([]string, 0, len(busy))
	var b strings.Builder
	fmt.Fprintf(&b, "The orchestrator's machine watch at %s found sessions keeping a machine busy while another is not:\n\n", now.UTC().Format("01-02 15:04Z"))
	for _, load := range busy {
		names = append(names, load.MachineName)
		b.WriteString(machineLine(load))
		for position, session := range load.Sessions {
			if position == sessionsShownPerBusyMachine {
				fmt.Fprintf(&b, "    - and %d more\n", len(load.Sessions)-position)
				break
			}
			b.WriteString(machineSessionLine(session))
		}
	}
	b.WriteString("\nNot busy:\n")
	for _, load := range calmMachines(loads) {
		b.WriteString(machineLine(load))
	}
	b.WriteString("\nDecide by *Where sessions run* in your persona whether one of them should run elsewhere. Leaving them all where they are is a good answer when none is worth moving. ")
	b.WriteString("Reply with one short line per machine: what you moved, offered or left, and why.")
	return msg.BridgeBrief{
		Kind:  msg.BridgeBriefKindMachineWatch,
		From:  "llm-bridge-server",
		Title: strings.Join(names, ", ") + ": busy with sessions",
		Body:  b.String(),
	}.Text()
}

// machineWatchAnswer is POST /orchestrator/machine-watch's answer.
type machineWatchAnswer struct {
	Busy    []orchestratorstore.MachineBusySpell `json:"busy"`
	Summary string                               `json:"summary"`
}

// HandleWatchMachines serves POST /orchestrator/machine-watch: one look at
// the machines, answered with the spells of those busy now. The
// orchestrator_machine_watch background work task calls it every five
// minutes. It answers 502 when the look could not be finished.
func (s *Service) HandleWatchMachines(w http.ResponseWriter, r *http.Request) {
	spells, err := s.WatchMachines(r.Context())
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusBadGateway, "machine_watch_failed", err.Error())
		return
	}
	httpjson.WriteJSON(w, machineWatchAnswer{Busy: spells, Summary: summarizeBusySpells(spells)})
}

func summarizeBusySpells(spells []orchestratorstore.MachineBusySpell) string {
	if len(spells) == 0 {
		return "No machine is busy."
	}
	lines := make([]string, 0, len(spells))
	for _, spell := range spells {
		told := "the home session was told in " + spell.RaisedMessageID
		if spell.RaisedAt.IsZero() {
			told = "the home session was not told: " + spell.NotRaisedBecause
		}
		lines = append(lines, fmt.Sprintf("%s is busy: %s; %s.", spell.MachineName, spell.Because, told))
	}
	return strings.Join(lines, " ")
}

// HandleListMachineBusySpells serves GET /orchestrator/machine-busy-spells:
// the newest spells of a machine being busy, newest first (limit, 100).
func (s *Service) HandleListMachineBusySpells(w http.ResponseWriter, r *http.Request) {
	limit, ok := nonNegativeIntegerOr(w, r, "limit", 100)
	if !ok {
		return
	}
	spells, err := s.store.MachineBusySpells(r.Context(), limit)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	httpjson.WriteJSON(w, spells)
}
