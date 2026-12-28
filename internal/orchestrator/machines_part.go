package orchestrator

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/agents/usage"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/persona"
	"github.com/kayushkin/llm-bridge/msg"
)

// machineLoadWindow is how far back the machine readings count here. A build
// can fill a machine for five minutes and be over before a session could be
// moved, so it is twice the window a new session is placed by.
const machineLoadWindow = 10 * time.Minute

// sessionsShownPerBusyMachine is how many of a busy machine's sessions the
// machines part and the watch's message name, heaviest first.
const sessionsShownPerBusyMachine = 5

// machinesPart is the machines part: every machine's load, the heaviest
// sessions of the busy ones, and how much of each subscription is used, held
// to budget bytes.
func (s *Service) machinesPart(ctx context.Context, budget int, readAt time.Time) (string, error) {
	loads, err := s.readMachineLoads(ctx, readAt)
	if err != nil {
		return "", err
	}
	limits, limitsErr := s.bridge.UsageLimits(ctx)
	s.recordInput(ctx, inputUsageLimits, limitsErr, "", readAt)
	return renderMachines(loads, renderSubscriptions(limits, limitsErr), budget, s.machineLoadCall()), nil
}

// readMachineLoads reads every machine's load over machineLoadWindow, without
// the orchestrator's own sessions: they are never moved.
func (s *Service) readMachineLoads(ctx context.Context, readAt time.Time) ([]msg.MachineLoad, error) {
	loads, err := s.bridge.MachineLoads(ctx, machineLoadWindow)
	s.recordInput(ctx, inputMachineLoad, err, "", readAt)
	if err != nil {
		return nil, err
	}
	isOwn, err := s.ownSessions(ctx)
	if err != nil {
		return nil, err
	}
	for i := range loads {
		loads[i].Sessions = slices.DeleteFunc(loads[i].Sessions, func(session msg.MachineLoadSession) bool { return isOwn(session.SessionID) })
	}
	return loads, nil
}

// machineLoadCall is the call that lists every machine's sessions.
func (s *Service) machineLoadCall() string {
	return fmt.Sprintf(`curl -s %s"%s/machines/load?minutes=%d"`, persona.SessionPrincipalAuthorization, s.bridgeURLForSessions, int(machineLoadWindow.Minutes()))
}

// renderMachines writes one line a machine, then the subscriptions, and under
// each busy machine as many of its heaviest sessions as the budget has room
// for. What does not fit is counted.
func renderMachines(loads []msg.MachineLoad, subscriptions string, budget int, listCall string) string {
	heading := fmt.Sprintf("## MACHINES, averaged over the last %d minutes\n", int(machineLoadWindow.Minutes()))
	lines := make([]string, len(loads))
	room := budget - len(heading) - len(subscriptions) - len(listCall) - 80
	for i, load := range loads {
		lines[i] = machineLine(load)
		room -= len(lines[i])
	}
	notShown := 0
	for i, load := range loads {
		if load.Busy == nil {
			continue
		}
		for position, session := range load.Sessions {
			line := machineSessionLine(session)
			if position == sessionsShownPerBusyMachine || len(line) > room {
				notShown += len(load.Sessions) - position
				break
			}
			lines[i] += line
			room -= len(line)
		}
	}
	text := heading + strings.Join(lines, "")
	if notShown > 0 {
		text += fmt.Sprintf("+%d session(s) on busy machines not shown. List them: %s\n", notShown, listCall)
	}
	return text + subscriptions
}

// machineLine is one machine: how loaded it is, how much of that its sessions
// are, and what it ran short of.
func machineLine(load msg.MachineLoad) string {
	name := load.MachineName
	if load.IsServerMachine {
		name += ", this server"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "- %s [%s]: ", name, load.MachineID)
	if !load.Connected {
		b.WriteString("not connected\n")
		return b.String()
	}
	if load.ReadingCount == 0 {
		fmt.Fprintf(&b, "connected, but it sent no reading; %d session(s)\n", len(load.Sessions))
		return b.String()
	}
	if load.CPUUsagePercent != nil {
		fmt.Fprintf(&b, "CPU %.0f%% of %d cores, ", *load.CPUUsagePercent, load.CPULogicalCores)
	}
	if load.AvailableMemoryBytes != nil {
		fmt.Fprintf(&b, "%.1f of %.1f GiB free, ", gibibytes(float64(*load.AvailableMemoryBytes)), gibibytes(float64(load.MemoryTotalBytes)))
	}
	cores, memory := sessionsUse(load)
	if load.SessionsMeasured {
		fmt.Fprintf(&b, "%d session(s) using %.1f cores and %.1f GiB", len(load.Sessions), cores, gibibytes(memory))
	} else {
		fmt.Fprintf(&b, "%d session(s), what they use not measured", len(load.Sessions))
	}
	if load.Busy != nil {
		fmt.Fprintf(&b, ". BUSY: short of %s", load.Busy.Resource)
	}
	b.WriteString("\n")
	return b.String()
}

// machineSessionLine is one session on a busy machine.
func machineSessionLine(session msg.MachineLoadSession) string {
	used := ""
	if session.CPUCoresUsed != nil && session.MemoryBytes != nil {
		used = fmt.Sprintf(" %.1f cores, %.1f GiB:", *session.CPUCoresUsed, gibibytes(float64(*session.MemoryBytes)))
	}
	name := session.DisplayName
	if characters := []rune(name); len(characters) > 60 {
		name = string(characters[:59]) + "…"
	}
	return fmt.Sprintf("    - [%s]%s %s (%s) [session:%s]\n", session.State, used, name, session.Harness, session.SessionID)
}

// sessionsUse is what the machine's sessions used together, on average; zero
// when they were not measured.
func sessionsUse(load msg.MachineLoad) (cores, memoryBytes float64) {
	for _, session := range load.Sessions {
		if session.CPUCoresUsed != nil {
			cores += *session.CPUCoresUsed
		}
		if session.MemoryBytes != nil {
			memoryBytes += float64(*session.MemoryBytes)
		}
	}
	return cores, memoryBytes
}

func gibibytes(bytes float64) float64 { return bytes / (1 << 30) }

// renderSubscriptions writes one line a subscription: each window's share
// used and when it starts over. A subscription's limit is shared by every
// machine, so moving a session to another machine frees none of it.
func renderSubscriptions(limits map[string]*usage.ProviderLimits, err error) string {
	if err != nil {
		return fmt.Sprintf("## SUBSCRIPTIONS: WARNING, how much of each is used could not be read: %v\n", err)
	}
	var b strings.Builder
	b.WriteString("## SUBSCRIPTIONS, the share of each window used and when it starts over\n")
	providers := make([]string, 0, len(limits))
	for provider, limit := range limits {
		if limit != nil && len(limit.Windows) > 0 {
			providers = append(providers, provider)
		}
	}
	sort.Strings(providers)
	for _, provider := range providers {
		windows := limits[provider].Windows
		names := make([]string, 0, len(windows))
		for name, window := range windows {
			if window != nil {
				names = append(names, name)
			}
		}
		sort.Strings(names)
		shares := make([]string, 0, len(names))
		for _, name := range names {
			window := windows[name]
			share := fmt.Sprintf("%s %.0f%%", name, window.UsedPercent)
			if window.Scope != nil && window.Scope.ModelLabel != "" {
				share += " of " + window.Scope.ModelLabel + "'s"
			}
			if window.ResetsAt != nil {
				share += " until " + time.Unix(*window.ResetsAt, 0).UTC().Format("01-02 15:04Z")
			}
			shares = append(shares, share)
		}
		fmt.Fprintf(&b, "- %s: %s\n", provider, strings.Join(shares, ", "))
	}
	if len(providers) == 0 {
		b.WriteString("None read.\n")
	}
	return b.String()
}
