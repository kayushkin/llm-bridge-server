package main

import (
	"testing"
	"time"
)

func readingAt(physicalPercent, commitPercent uint64) memoryReading {
	return memoryReading{
		physicalTotal: 100 * gibibyte, physicalAvailable: (100 - physicalPercent) * gibibyte,
		commitLimit: 100 * gibibyte, commitAvailable: (100 - commitPercent) * gibibyte,
	}
}

// secondsUntilStop feeds one reading a second and returns the second at which
// the limiter first asks for a stop, or -1.
func secondsUntilStop(l *limiter, seconds int, at func(second int) memoryReading) (int, func(program) uint64) {
	start := time.Unix(1000, 0)
	for second := range seconds {
		if _, measure, stop := l.over(start.Add(time.Duration(second)*time.Second), at(second)); stop {
			return second, measure
		}
	}
	return -1, nil
}

func TestStopsOnlyAfterMemoryStaysOverTheLimit(t *testing.T) {
	for _, test := range []struct {
		name string
		at   func(second int) memoryReading
		want int
	}{
		{"at the limit", func(int) memoryReading { return readingAt(90, 90) }, -1},
		{"physical memory over", func(int) memoryReading { return readingAt(95, 50) }, 10},
		{"commit over", func(int) memoryReading { return readingAt(50, 95) }, 0},
		{"physical memory dips under every five seconds", func(second int) memoryReading {
			if second%5 == 0 {
				return readingAt(80, 50)
			}
			return readingAt(99, 50)
		}, -1},
	} {
		if got, _ := secondsUntilStop(&limiter{maximumPercent: 90}, 60, test.at); got != test.want {
			t.Errorf("%s: asked for a stop at second %d, want %d", test.name, got, test.want)
		}
	}
}

func TestStopsTheProgramThatHoldsMostOfWhatRanOut(t *testing.T) {
	programs := []program{
		{processID: 1, name: "resident.exe", resident: 8 * gibibyte, reserved: 9 * gibibyte},
		{processID: 2, name: "reserved.exe", resident: 2 * gibibyte, reserved: 41 * gibibyte},
		{processID: 3, name: "small.exe", resident: 100 << 20, reserved: 200 << 20},
	}
	_, byCommit := secondsUntilStop(&limiter{maximumPercent: 90}, 60, func(int) memoryReading { return readingAt(50, 95) })
	if got, found := largest(programs, byCommit); !found || got.processID != 2 {
		t.Errorf("commit ran out: chose %+v (%t), want reserved.exe", got, found)
	}
	_, byResident := secondsUntilStop(&limiter{maximumPercent: 90}, 60, func(int) memoryReading { return readingAt(95, 50) })
	if got, found := largest(programs, byResident); !found || got.processID != 1 {
		t.Errorf("physical memory ran out: chose %+v (%t), want resident.exe", got, found)
	}
	if got, found := largest(programs[2:], byResident); found {
		t.Errorf("chose %+v, which holds too little to help", got)
	}
}

func TestStartAgainGivesTheFullPatience(t *testing.T) {
	l := &limiter{maximumPercent: 90}
	over := func(int) memoryReading { return readingAt(95, 50) }
	secondsUntilStop(l, 60, over)
	l.startAgain()
	if got, _ := secondsUntilStop(l, 60, over); got != 10 {
		t.Errorf("after a stop, asked for the next at second %d, want 10", got)
	}
}
