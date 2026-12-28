package sessionusage

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

// processDirectory is where Linux shows its processes.
const processDirectory = "/proc"

// ticksPerSecond is the unit of the processor times in /proc: USER_HZ, which
// is 100 on every architecture Go runs on.
const ticksPerSecond = 100

// processReading is every session process seen at one time.
type processReading struct {
	at        time.Time
	processes map[processKey]sessionProcess
}

// processKey tells a process from a later one that got the same number.
type processKey struct {
	processID int
	startTick uint64
}

type sessionProcess struct {
	sessionID string
	parentID  int
	// ticks is its processor time and that of every child it has waited for,
	// so a compiler that ran and exited between two readings still counts, in
	// the build that started it.
	ticks       uint64
	memoryBytes uint64
}

func (c *Collector) collect() ([]msg.MachineSessionUsage, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	current, err := readSessionProcesses(processDirectory, time.Now())
	if err != nil {
		return nil, err
	}
	usage := usageBetween(c.previous, current)
	c.previous = current
	return usage, nil
}

// usageBetween sums the current processes by session, heaviest first, and
// counts the processor time each session took since the previous reading.
func usageBetween(previous, current *processReading) []msg.MachineSessionUsage {
	bySession := map[string]*msg.MachineSessionUsage{}
	ticks := map[string]uint64{}
	for _, process := range current.processes {
		usage := bySession[process.sessionID]
		if usage == nil {
			usage = &msg.MachineSessionUsage{SessionID: process.sessionID}
			bySession[process.sessionID] = usage
		}
		usage.ProcessCount++
		usage.MemoryBytes += process.memoryBytes
		ticks[process.sessionID] += process.ticks
	}
	if previous != nil {
		countedBefore := ticksStillCounted(previous, current)
		seconds := current.at.Sub(previous.at).Seconds()
		for sessionID, usage := range bySession {
			if !previous.has(sessionID) || seconds <= 0 {
				continue
			}
			cores := 0.0
			if now, before := ticks[sessionID], countedBefore[sessionID]; now > before {
				cores = float64(now-before) / ticksPerSecond / seconds
			}
			usage.CPUCoresUsed = &cores
		}
	}
	usages := make([]msg.MachineSessionUsage, 0, len(bySession))
	for _, usage := range bySession {
		usages = append(usages, *usage)
	}
	sort.Slice(usages, func(i, j int) bool {
		if first, second := coresOf(usages[i]), coresOf(usages[j]); first != second {
			return first > second
		}
		return usages[i].SessionID < usages[j].SessionID
	})
	return usages
}

func coresOf(usage msg.MachineSessionUsage) float64 {
	if usage.CPUCoresUsed == nil {
		return 0
	}
	return *usage.CPUCoresUsed
}

func (reading *processReading) has(sessionID string) bool {
	for _, process := range reading.processes {
		if process.sessionID == sessionID {
			return true
		}
	}
	return false
}

// ticksStillCounted is, for each session, the processor time of the previous
// reading that the current one still holds: that of every process still
// running, and of every ended one whose time went to a parent that is. The
// time of a process that ended with no such parent is in no count now, so it
// is left out here too; taking it off would hide as much new work.
func ticksStillCounted(previous, current *processReading) map[string]uint64 {
	running := map[int]bool{}
	for key := range current.processes {
		if _, ranBefore := previous.processes[key]; ranBefore {
			running[key.processID] = true
		}
	}
	parents := map[int]int{}
	for key, process := range previous.processes {
		parents[key.processID] = process.parentID
	}
	counted := map[string]uint64{}
	for key, process := range previous.processes {
		holder, known := key.processID, true
		for known && !running[holder] {
			holder, known = parents[holder]
		}
		if known {
			counted[process.sessionID] += process.ticks
		}
	}
	return counted
}

// readSessionProcesses reads every process under directory that names a
// session in its environment.
func readSessionProcesses(directory string, at time.Time) (*processReading, error) {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil, fmt.Errorf("list the processes: %w", err)
	}
	reading := &processReading{at: at, processes: map[processKey]sessionProcess{}}
	for _, entry := range entries {
		processID, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue // Not a process: /proc holds other things too.
		}
		key, process, found, err := readSessionProcess(filepath.Join(directory, entry.Name()), processID)
		if err != nil {
			return nil, err
		}
		if found {
			reading.processes[key] = process
		}
	}
	return reading, nil
}

// readSessionProcess reads one process, and finds nothing when it names no
// session, ended meanwhile, or is another user's: sessions run as this one.
func readSessionProcess(directory string, processID int) (processKey, sessionProcess, bool, error) {
	none := func(err error) (processKey, sessionProcess, bool, error) {
		if err == nil || errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) || errors.Is(err, syscall.ESRCH) {
			return processKey{}, sessionProcess{}, false, nil
		}
		return processKey{}, sessionProcess{}, false, fmt.Errorf("read process %d: %w", processID, err)
	}
	environment, err := os.ReadFile(filepath.Join(directory, "environ"))
	if err != nil {
		return none(err)
	}
	sessionID := sessionIDOfEnvironment(environment)
	if sessionID == "" {
		return none(nil)
	}
	stat, err := os.ReadFile(filepath.Join(directory, "stat"))
	if err != nil {
		return none(err)
	}
	memory, err := os.ReadFile(filepath.Join(directory, "statm"))
	if err != nil {
		return none(err)
	}
	process := sessionProcess{sessionID: sessionID}
	var startTick uint64
	if process.parentID, process.ticks, startTick, err = parseStat(string(stat)); err != nil {
		return none(err)
	}
	if process.memoryBytes, err = parsePrivateMemory(string(memory)); err != nil {
		return none(err)
	}
	return processKey{processID: processID, startTick: startTick}, process, true, nil
}

// sessionIDOfEnvironment is the id in the session's actions address,
// …/sessions/<id>/actions, or empty for a process with none.
func sessionIDOfEnvironment(environment []byte) string {
	for _, variable := range bytes.Split(environment, []byte{0}) {
		address, found := strings.CutPrefix(string(variable), sessionActionsURLEnvironmentVariable+"=")
		if !found {
			continue
		}
		_, session, found := strings.Cut(address, "/sessions/")
		if !found {
			return ""
		}
		sessionID, _, _ := strings.Cut(session, "/")
		return sessionID
	}
	return ""
}

// parseStat reads /proc/<pid>/stat: the parent, the processor time with that
// of the children it waited for, and the start time. The command name comes
// second, in brackets, and may hold spaces and brackets itself, so the fields
// are counted from the last closing one.
func parseStat(stat string) (parentID int, ticks, startTick uint64, err error) {
	end := strings.LastIndex(stat, ")")
	if end < 0 {
		return 0, 0, 0, fmt.Errorf("stat has no command name: %q", stat)
	}
	// Field 3, the state, is fields[0].
	fields := strings.Fields(stat[end+1:])
	if len(fields) < 20 {
		return 0, 0, 0, fmt.Errorf("stat has %d fields after the command name", len(fields))
	}
	if parentID, err = strconv.Atoi(fields[1]); err != nil {
		return 0, 0, 0, fmt.Errorf("stat's parent: %w", err)
	}
	for _, field := range fields[11:15] { // utime, stime, cutime, cstime
		value, err := strconv.ParseUint(field, 10, 64)
		if err != nil {
			return 0, 0, 0, fmt.Errorf("stat's processor times: %w", err)
		}
		ticks += value
	}
	if startTick, err = strconv.ParseUint(fields[19], 10, 64); err != nil {
		return 0, 0, 0, fmt.Errorf("stat's start time: %w", err)
	}
	return parentID, ticks, startTick, nil
}

// parsePrivateMemory reads /proc/<pid>/statm: the pages the process holds,
// less those it shares. Several copies of one program share most of their
// code, which would otherwise count once for each.
func parsePrivateMemory(statm string) (uint64, error) {
	fields := strings.Fields(statm)
	if len(fields) < 3 {
		return 0, fmt.Errorf("statm has %d fields", len(fields))
	}
	resident, err := strconv.ParseUint(fields[1], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("statm's resident pages: %w", err)
	}
	shared, err := strconv.ParseUint(fields[2], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("statm's shared pages: %w", err)
	}
	if shared > resident {
		return 0, nil
	}
	return (resident - shared) * uint64(os.Getpagesize()), nil
}
