package main

import (
	"bytes"
	"errors"
	"log"
	"os"
	"strings"
	"testing"
)

// loggedBy is what the guard prints while do runs.
func loggedBy(t *testing.T, do func()) string {
	t.Helper()
	var printed bytes.Buffer
	log.SetOutput(&printed)
	defer log.SetOutput(os.Stderr)
	do()
	return printed.String()
}

func TestAProgramWindowsRefusesToDescribeIsLeftOutAndMentionedOnce(t *testing.T) {
	refused := refusals{}
	describe := func(processID uint32) (program, error) {
		switch processID {
		case 7:
			return program{}, errors.New("QueryFullProcessImageName: Access is denied.")
		case 8:
			return program{}, errHasEnded
		}
		return program{processID: processID, name: "client.exe"}, nil
	}
	printed := loggedBy(t, func() {
		for range 5 {
			programs := refused.describeAll([]uint32{6, 7, 8, 9}, describe)
			if len(programs) != 2 || programs[0].processID != 6 || programs[1].processID != 9 {
				t.Fatalf("described %+v, want processes 6 and 9", programs)
			}
		}
	})
	if got := strings.Count(printed, "\n"); got != 1 || !strings.Contains(printed, "process 7 ") {
		t.Errorf("printed %q, want one line about process 7", printed)
	}
	printed = loggedBy(t, func() {
		refused.describeAll([]uint32{6}, describe)
		refused.describeAll([]uint32{6, 7}, describe)
	})
	if got := strings.Count(printed, "\n"); got != 1 {
		t.Errorf("printed %q after its id went to another program, want one line", printed)
	}
}

func TestAProgramThatIsBrieflyUnreadableIsFollowedAfterwards(t *testing.T) {
	refused, isStarting := refusals{}, true
	describe := func(processID uint32) (program, error) {
		if isStarting {
			return program{}, errors.New("Access is denied.")
		}
		return program{processID: processID, resident: 40 * gibibyte}, nil
	}
	loggedBy(t, func() { refused.describeAll([]uint32{7}, describe) })
	isStarting = false
	if programs := refused.describeAll([]uint32{7}, describe); len(programs) != 1 {
		t.Errorf("described %+v, want process 7", programs)
	}
}

func TestTheNextLargestIsChosenWhenOneCannotBeStopped(t *testing.T) {
	refused := refusals{}
	describe := func(processID uint32) (program, error) {
		return program{processID: processID, resident: uint64(processID) * gibibyte}, nil
	}
	resident := func(p program) uint64 { return p.resident }
	for _, want := range []uint32{9, 6} {
		chosen, found := largest(refused.describeAll([]uint32{6, 9}, describe), resident)
		if !found || chosen.processID != want {
			t.Fatalf("chose %+v (%t), want process %d", chosen, found, want)
		}
		printed := loggedBy(t, func() { refused.toStop(chosen, errors.New("Access is denied.")) })
		if !strings.Contains(printed, "Access is denied.") {
			t.Errorf("printed %q, want why", printed)
		}
	}
}
