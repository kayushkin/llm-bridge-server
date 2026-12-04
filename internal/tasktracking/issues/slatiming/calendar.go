// Package slatiming works out how a ticket stands against a published SLA
// policy: how much working time a calendar counts between two instants, when
// a target runs out, and what a card's events say about its first response
// and its resolution.
//
// Nothing here is stored and nothing here reads a database. Every figure is
// computed from the definition, the ticket's start and the card's events, so
// the event log stays the only source, as it is for the board's own timing in
// package timeaccounting.
package slatiming

import (
	"fmt"
	"sort"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/model"
)

// minutesInterval is one working interval as minutes past midnight.
type minutesInterval struct{ start, end int }

// Calendar is a model.SLACalendar ready to measure with.
type Calendar struct {
	location *time.Location
	week     map[time.Weekday][]minutesInterval
	holidays map[string]bool
}

// CompileCalendar reads a definition's calendar. It fails only on a calendar
// Validate would have refused, or on a zone the system's zone database has
// lost since the revision was written.
func CompileCalendar(definition model.SLACalendar) (*Calendar, error) {
	location, err := time.LoadLocation(definition.TZID)
	if err != nil {
		return nil, fmt.Errorf("the calendar's zone %q cannot be loaded: %w", definition.TZID, err)
	}
	calendar := &Calendar{location: location, week: map[time.Weekday][]minutesInterval{}, holidays: map[string]bool{}}
	for _, day := range definition.Week {
		weekday, known := day.Weekday()
		if !known {
			return nil, fmt.Errorf("the calendar names day %q", day.Day)
		}
		for _, interval := range day.Intervals {
			start, end, err := interval.SLAIntervalMinutes()
			if err != nil {
				return nil, err
			}
			calendar.week[weekday] = append(calendar.week[weekday], minutesInterval{start, end})
		}
	}
	for _, holiday := range definition.Holidays {
		calendar.holidays[holiday.Date] = true
	}
	return calendar, nil
}

// span is a half-open stretch of real time.
type span struct{ from, to time.Time }

// civilDate is a calendar date with no zone.
type civilDate struct {
	year  int
	month time.Month
	day   int
}

func civilDateOf(instant time.Time, location *time.Location) civilDate {
	year, month, day := instant.In(location).Date()
	return civilDate{year, month, day}
}

func (d civilDate) addDays(days int) civilDate {
	shifted := time.Date(d.year, d.month, d.day+days, 0, 0, 0, 0, time.UTC)
	return civilDate{shifted.Year(), shifted.Month(), shifted.Day()}
}

func (d civilDate) weekday() time.Weekday {
	return time.Date(d.year, d.month, d.day, 0, 0, 0, 0, time.UTC).Weekday()
}

func (d civilDate) String() string {
	return time.Date(d.year, d.month, d.day, 0, 0, 0, 0, time.UTC).Format(model.HolidayDateLayout)
}

// The widest a zone's offset from UTC gets is under a day either way, so a
// wall-clock time on a date can only fall inside this margin of the same
// reading taken as UTC.
const widestZoneOffset = 26 * time.Hour

// spansOfWallClockInterval is every real instant whose wall-clock time in the
// calendar's zone, on date, is at or after startMinutes and before
// endMinutes.
//
// It goes by the zone's own periods of constant offset rather than by adding
// minutes to midnight. Within one such period, wall-clock time is the instant
// plus a fixed offset, so the interval is one stretch there; across a change
// of offset the stretches are found separately. On the day clocks go forward
// the skipped hour belongs to no period and is not counted, and on the day
// they go back the repeated hour is in two periods and is counted twice,
// because it happened twice.
func (c *Calendar) spansOfWallClockInterval(date civilDate, startMinutes, endMinutes int) []span {
	// The wall-clock bounds, written as if they were UTC.
	wallStart := time.Date(date.year, date.month, date.day, 0, startMinutes, 0, 0, time.UTC)
	wallEnd := time.Date(date.year, date.month, date.day, 0, endMinutes, 0, 0, time.UTC)
	var spans []span
	cursor := wallStart.Add(-widestZoneOffset).In(c.location)
	limit := wallEnd.Add(widestZoneOffset)
	for !cursor.After(limit) {
		_, offsetSeconds := cursor.Zone()
		offset := time.Duration(offsetSeconds) * time.Second
		periodEnd := c.endOfConstantOffset(cursor, limit)
		// The period is taken from the cursor on, not from where the zone
		// says it began: everything before the cursor is already covered.
		from, to := wallStart.Add(-offset), wallEnd.Add(-offset)
		if from.Before(cursor) {
			from = cursor
		}
		if to.After(periodEnd) {
			to = periodEnd
		}
		if to.After(from) {
			spans = append(spans, span{from, to})
		}
		cursor = periodEnd.In(c.location)
	}
	return spans
}

// endOfConstantOffset is an instant after cursor up to which the zone's
// offset from UTC is what it is at cursor: the zone's next change of offset,
// or a point before it. It is never past the next change, and it is always
// after cursor, so a walk that steps to it always moves on and never steps
// over a change. Past limit it is not looked for: one second after limit is
// answered instead.
//
// The zone's own report of where its current period ends (ZoneBounds) is
// used when it is after cursor and at an instant where the offset really is
// still the same just before it. It cannot be relied on alone: for a date
// past the end of the zone's table of changes, Go answers the end of the
// year for a period that has no change in it, worked out as the year's start
// plus 365 days, which in a leap year is a day short, so on 31 December the
// "end" it gives is in the past. Then the end is found by looking: hour by
// hour for the first different offset, then by halving down to the second.
func (c *Calendar) endOfConstantOffset(cursor, limit time.Time) time.Time {
	offsetAt := func(instant time.Time) int {
		_, offset := instant.In(c.location).Zone()
		return offset
	}
	offset := offsetAt(cursor)
	beyond := limit.Add(time.Second)
	if !beyond.After(cursor) {
		beyond = cursor.Add(time.Second)
	}
	if _, reported := cursor.In(c.location).ZoneBounds(); reported.IsZero() {
		// No change of offset ever again.
		return beyond
	} else if reported.After(cursor) && offsetAt(reported.Add(-time.Second)) == offset {
		if reported.After(beyond) {
			return beyond
		}
		return reported
	}
	sameUntil := cursor
	for sameUntil.Before(beyond) {
		next := sameUntil.Add(time.Hour)
		if offsetAt(next) != offset {
			// The change is after sameUntil and at or before next.
			low, high := sameUntil, next
			for high.Sub(low) > time.Second {
				middle := low.Add(high.Sub(low) / 2).Truncate(time.Second)
				if !middle.After(low) {
					break
				}
				if offsetAt(middle) == offset {
					low = middle
				} else {
					high = middle
				}
			}
			return high
		}
		sameUntil = next
	}
	return beyond
}

// workingSpansOfDate is the working time of one date, in order.
func (c *Calendar) workingSpansOfDate(date civilDate) []span {
	if c.holidays[date.String()] {
		return nil
	}
	var spans []span
	for _, interval := range c.week[date.weekday()] {
		spans = append(spans, c.spansOfWallClockInterval(date, interval.start, interval.end)...)
	}
	// On the day clocks go back, the second pass of an early interval comes
	// after the first pass of a later one, so wall-clock order is not the
	// order things happened in.
	sort.SliceStable(spans, func(i, j int) bool { return spans[i].from.Before(spans[j].from) })
	return spans
}

// WorkingSecondsBetween is how much of the time from `from` up to `to` the
// calendar counts. It is 0 when to is not after from.
func (c *Calendar) WorkingSecondsBetween(from, to time.Time) float64 {
	if !to.After(from) {
		return 0
	}
	total := time.Duration(0)
	// A day's working time can reach just past either end of the date as the
	// instants see it, so the walk starts a day early and ends a day late.
	last := civilDateOf(to, c.location).addDays(1)
	for date := civilDateOf(from, c.location).addDays(-1); !dateAfter(date, last); date = date.addDays(1) {
		for _, working := range c.workingSpansOfDate(date) {
			lower, upper := working.from, working.to
			if from.After(lower) {
				lower = from
			}
			if to.Before(upper) {
				upper = to
			}
			if upper.After(lower) {
				total += upper.Sub(lower)
			}
		}
	}
	return total.Seconds()
}

func dateAfter(a, b civilDate) bool {
	return time.Date(a.year, a.month, a.day, 0, 0, 0, 0, time.UTC).After(time.Date(b.year, b.month, b.day, 0, 0, 0, 0, time.UTC))
}

// The furthest ahead a deadline is looked for. A target is at most ten years
// of working seconds, and a calendar may work as little as a minute a week,
// so a search has to end somewhere: past this the deadline is reported as not
// found rather than looked for without end.
const deadlineSearchDays = 40 * 366

// AddWorkingSeconds is the instant at which the calendar has counted seconds
// of working time since from: the deadline of a target that starts running
// at from. ok is false when the calendar does not count that much within the
// search limit, and then there is no deadline to report.
func (c *Calendar) AddWorkingSeconds(from time.Time, seconds float64) (deadline time.Time, ok bool) {
	remaining := time.Duration(seconds * float64(time.Second))
	if remaining <= 0 {
		return from, true
	}
	date := civilDateOf(from, c.location).addDays(-1)
	for searched := 0; searched < deadlineSearchDays; searched, date = searched+1, date.addDays(1) {
		for _, working := range c.workingSpansOfDate(date) {
			lower := working.from
			if from.After(lower) {
				lower = from
			}
			if !working.to.After(lower) {
				continue
			}
			available := working.to.Sub(lower)
			if remaining <= available {
				return lower.Add(remaining), true
			}
			remaining -= available
		}
	}
	return time.Time{}, false
}
