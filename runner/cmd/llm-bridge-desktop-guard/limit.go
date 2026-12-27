package main

import (
	"fmt"
	"time"
)

const gibibyte = 1 << 30

// Physical memory over the limit must stay there this long before a program
// is stopped: it comes and goes, and a full one only makes the machine slow.
// Commit gets no patience. When it runs out, every program on the machine
// fails, the owner's too, and one test program reserved 5 GB more a second.
const physicalPatience = 10 * time.Second

// Stopping a program that holds less than this would not help.
const smallestWorthStopping = 1 * gibibyte

// memoryReading is Windows' memory at one moment. Commit is what programs
// have reserved, and its limit is physical memory plus the page file.
type memoryReading struct {
	physicalTotal, physicalAvailable uint64
	commitLimit, commitAvailable     uint64
}

// program is one running program that was started from WSL.
type program struct {
	processID uint32
	name      string
	resident  uint64 // in physical memory
	reserved  uint64 // counted against the commit limit
}

// limiter decides when a program has to be stopped.
type limiter struct {
	maximumPercent float64

	physicalOverSince time.Time // zero while under the limit
}

// over takes a reading and says whether, and why, a program has to be stopped
// now. measure is how much of what ran out a program holds.
func (l *limiter) over(now time.Time, reading memoryReading) (reason string, measure func(program) uint64, stop bool) {
	commitPercent := percentUsed(reading.commitLimit, reading.commitAvailable)
	if commitPercent > l.maximumPercent {
		return fmt.Sprintf("programs had reserved %.1f%% of what Windows can give out (limit %.0f%%)", commitPercent, l.maximumPercent),
			func(p program) uint64 { return p.reserved }, true
	}
	physicalPercent := percentUsed(reading.physicalTotal, reading.physicalAvailable)
	if physicalPercent <= l.maximumPercent {
		l.startAgain()
		return "", nil, false
	}
	if l.physicalOverSince.IsZero() {
		l.physicalOverSince = now
	}
	if now.Sub(l.physicalOverSince) < physicalPatience {
		return "", nil, false
	}
	return fmt.Sprintf("%.1f%% of memory was in use for %s (limit %.0f%%)", physicalPercent, physicalPatience, l.maximumPercent),
		func(p program) uint64 { return p.resident }, true
}

// startAgain gives the machine the full patience again: memory is back under
// the limit, or a program was stopped and its memory is on its way back.
func (l *limiter) startAgain() { l.physicalOverSince = time.Time{} }

func percentUsed(total, available uint64) float64 {
	return float64(total-available) * 100 / float64(total)
}

// largest is the program that holds the most by measure, if any holds enough
// to be worth stopping.
func largest(programs []program, measure func(program) uint64) (program, bool) {
	var found program
	for _, candidate := range programs {
		if measure(candidate) > measure(found) {
			found = candidate
		}
	}
	return found, measure(found) >= smallestWorthStopping
}
