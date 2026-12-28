package main

import (
	"errors"
	"log"
)

// errHasEnded says that a program ended after the list with it was made.
var errHasEnded = errors.New("the program has ended")

// refusals are the programs Windows would not let the guard describe or stop,
// by process id. One such program must not end the guard, which protects
// against all the others. Each is mentioned once, not at every reading.
type refusals map[uint32]refusal

type refusal struct{ describe, stop bool }

// describeAll describes the programs with these ids, but for those that have
// ended and those Windows refuses to describe or to stop. A program is refused
// for a moment as it starts or ends, so each is asked about again every time.
func (refused refusals) describeAll(processIDs []uint32, describe func(processID uint32) (program, error)) []program {
	running := make(map[uint32]bool, len(processIDs))
	for _, processID := range processIDs {
		running[processID] = true
	}
	for processID := range refused {
		if !running[processID] {
			delete(refused, processID) // Windows gives the id to another program
		}
	}
	var programs []program
	for _, processID := range processIDs {
		if refused[processID].stop {
			continue
		}
		described, err := describe(processID)
		if errors.Is(err, errHasEnded) {
			continue
		}
		if err != nil {
			if !refused[processID].describe {
				log.Printf("leaving process %d alone, which Windows does not let the guard read: %v", processID, err)
				refused[processID] = refusal{describe: true}
			}
			continue
		}
		programs = append(programs, described)
	}
	return programs
}

// toStop remembers that a program could not be stopped.
func (refused refusals) toStop(chosen program, err error) {
	log.Printf("could not stop %s (process %d), which holds %.1f GB of memory: %v", chosen.name, chosen.processID, float64(chosen.resident)/gibibyte, err)
	refused[chosen.processID] = refusal{stop: true}
}
