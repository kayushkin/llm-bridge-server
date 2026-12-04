package slatiming

import (
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/model"
)

func day(code string, intervals ...string) model.SLAWorkingDay {
	working := model.SLAWorkingDay{Day: code}
	for index := 0; index+1 < len(intervals); index += 2 {
		working.Intervals = append(working.Intervals, model.SLAWorkingInterval{Start: intervals[index], End: intervals[index+1]})
	}
	return working
}

func weekdaysNineToFive(tzid string, holidays ...string) model.SLACalendar {
	calendar := model.SLACalendar{TZID: tzid}
	for _, code := range []string{"MO", "TU", "WE", "TH", "FR"} {
		calendar.Week = append(calendar.Week, day(code, "09:00", "17:00"))
	}
	for _, date := range holidays {
		calendar.Holidays = append(calendar.Holidays, model.SLAHoliday{Date: date})
	}
	return calendar
}

func everyHourOfEveryDay(tzid string) model.SLACalendar {
	calendar := model.SLACalendar{TZID: tzid}
	for _, code := range []string{"MO", "TU", "WE", "TH", "FR", "SA", "SU"} {
		calendar.Week = append(calendar.Week, day(code, "00:00", "24:00"))
	}
	return calendar
}

func compiled(t *testing.T, definition model.SLACalendar) *Calendar {
	t.Helper()
	if err := definition.Validate(); err != nil {
		t.Fatalf("the test's calendar is not valid: %v", err)
	}
	calendar, err := CompileCalendar(definition)
	if err != nil {
		t.Fatalf("CompileCalendar: %v", err)
	}
	return calendar
}

// at reads a wall-clock time in a zone, written "2026-03-09 10:00".
func at(t *testing.T, tzid, wallClock string) time.Time {
	t.Helper()
	location, err := time.LoadLocation(tzid)
	if err != nil {
		t.Fatalf("zone %s: %v", tzid, err)
	}
	instant, err := time.ParseInLocation("2006-01-02 15:04", wallClock, location)
	if err != nil {
		t.Fatalf("time %q: %v", wallClock, err)
	}
	return instant
}

func wantSeconds(t *testing.T, what string, got float64, want time.Duration) {
	t.Helper()
	if got != want.Seconds() {
		t.Errorf("%s: counted %v, want %v", what, time.Duration(got*float64(time.Second)), want)
	}
}

func wantDeadline(t *testing.T, what string, calendar *Calendar, from time.Time, target time.Duration, want time.Time) {
	t.Helper()
	got, found := calendar.AddWorkingSeconds(from, target.Seconds())
	if !found {
		t.Errorf("%s: no deadline found, want %s", what, want)
		return
	}
	if !got.Equal(want) {
		t.Errorf("%s: deadline %s, want %s", what, got.In(want.Location()), want)
	}
}

func TestWorkingTimeCountsOnlyInsideTheCalendarsIntervals(t *testing.T) {
	const zone = "America/Chicago"
	calendar := compiled(t, weekdaysNineToFive(zone))
	// 2026-06-01 is a Monday.
	wantSeconds(t, "inside one day", calendar.WorkingSecondsBetween(at(t, zone, "2026-06-01 10:00"), at(t, zone, "2026-06-01 12:30")), 150*time.Minute)
	wantSeconds(t, "overnight", calendar.WorkingSecondsBetween(at(t, zone, "2026-06-01 16:00"), at(t, zone, "2026-06-02 10:00")), 2*time.Hour)
	wantSeconds(t, "over a weekend", calendar.WorkingSecondsBetween(at(t, zone, "2026-06-05 16:00"), at(t, zone, "2026-06-08 10:00")), 2*time.Hour)
	wantSeconds(t, "all outside working time", calendar.WorkingSecondsBetween(at(t, zone, "2026-06-06 08:00"), at(t, zone, "2026-06-07 20:00")), 0)
	wantSeconds(t, "a whole week", calendar.WorkingSecondsBetween(at(t, zone, "2026-06-01 00:00"), at(t, zone, "2026-06-08 00:00")), 40*time.Hour)
	wantSeconds(t, "backwards", calendar.WorkingSecondsBetween(at(t, zone, "2026-06-02 10:00"), at(t, zone, "2026-06-01 10:00")), 0)

	wantDeadline(t, "inside one day", calendar, at(t, zone, "2026-06-01 10:00"), 2*time.Hour, at(t, zone, "2026-06-01 12:00"))
	wantDeadline(t, "ends exactly at closing", calendar, at(t, zone, "2026-06-01 15:00"), 2*time.Hour, at(t, zone, "2026-06-01 17:00"))
	wantDeadline(t, "runs into the next day", calendar, at(t, zone, "2026-06-01 16:00"), 2*time.Hour, at(t, zone, "2026-06-02 10:00"))
	wantDeadline(t, "starts outside working time", calendar, at(t, zone, "2026-06-06 13:00"), 30*time.Minute, at(t, zone, "2026-06-08 09:30"))
	wantDeadline(t, "nothing left to count", calendar, at(t, zone, "2026-06-06 13:00"), 0, at(t, zone, "2026-06-06 13:00"))
}

func TestAHolidayCountsNoWorkingTime(t *testing.T) {
	const zone = "America/Chicago"
	// 2026-12-25 is a Friday.
	calendar := compiled(t, weekdaysNineToFive(zone, "2026-12-25"))
	wantSeconds(t, "the holiday", calendar.WorkingSecondsBetween(at(t, zone, "2026-12-25 00:00"), at(t, zone, "2026-12-26 00:00")), 0)
	wantSeconds(t, "the day before it", calendar.WorkingSecondsBetween(at(t, zone, "2026-12-24 00:00"), at(t, zone, "2026-12-25 00:00")), 8*time.Hour)
	wantDeadline(t, "over the holiday and the weekend", calendar, at(t, zone, "2026-12-24 16:00"), 2*time.Hour, at(t, zone, "2026-12-28 10:00"))

	// The holiday is a date in the calendar's zone, not in UTC: at 20:00 in
	// Chicago on the 24th it is already the 25th in UTC, and the evening
	// shift of the 24th still counts.
	evenings := compiled(t, model.SLACalendar{TZID: zone, Week: []model.SLAWorkingDay{day("TH", "18:00", "23:00"), day("FR", "18:00", "23:00")},
		Holidays: []model.SLAHoliday{{Date: "2026-12-25"}}})
	wantSeconds(t, "the evening before the holiday", evenings.WorkingSecondsBetween(at(t, zone, "2026-12-24 12:00"), at(t, zone, "2026-12-26 12:00")), 5*time.Hour)
}

func TestTheHoursCountedOnADaylightSavingDayAreTheHoursThatExisted(t *testing.T) {
	const zone = "America/Chicago"
	allHours := compiled(t, everyHourOfEveryDay(zone))
	// Clocks go forward on 2026-03-08 and back on 2026-11-01, both Sundays.
	wantSeconds(t, "the day clocks go forward", allHours.WorkingSecondsBetween(at(t, zone, "2026-03-08 00:00"), at(t, zone, "2026-03-09 00:00")), 23*time.Hour)
	wantSeconds(t, "the day clocks go back", allHours.WorkingSecondsBetween(at(t, zone, "2026-11-01 00:00"), at(t, zone, "2026-11-02 00:00")), 25*time.Hour)

	smallHours := compiled(t, model.SLACalendar{TZID: zone, Week: []model.SLAWorkingDay{day("SU", "01:00", "03:00")}})
	wantSeconds(t, "an interval over the skipped hour", smallHours.WorkingSecondsBetween(at(t, zone, "2026-03-07 12:00"), at(t, zone, "2026-03-08 12:00")), time.Hour)
	wantSeconds(t, "an interval over the repeated hour", smallHours.WorkingSecondsBetween(at(t, zone, "2026-10-31 12:00"), at(t, zone, "2026-11-01 12:00")), 3*time.Hour)
	wantSeconds(t, "an ordinary Sunday", smallHours.WorkingSecondsBetween(at(t, zone, "2026-06-06 12:00"), at(t, zone, "2026-06-07 12:00")), 2*time.Hour)

	// An interval wholly inside the skipped hour never happened.
	skipped := compiled(t, model.SLACalendar{TZID: zone, Week: []model.SLAWorkingDay{day("SU", "02:15", "02:45")}})
	wantSeconds(t, "an interval inside the skipped hour", skipped.WorkingSecondsBetween(at(t, zone, "2026-03-07 12:00"), at(t, zone, "2026-03-08 12:00")), 0)

	// The office opens at 09:00 by the wall clock on the Monday after the
	// change, whichever offset that is. Counting from midnight plus nine
	// hours would open it at 10:00 in spring and 08:00 in autumn.
	office := compiled(t, weekdaysNineToFive(zone))
	wantDeadline(t, "over the weekend clocks go forward", office, at(t, zone, "2026-03-06 16:00"), 2*time.Hour, at(t, zone, "2026-03-09 10:00"))
	wantDeadline(t, "over the weekend clocks go back", office, at(t, zone, "2026-10-30 16:00"), 2*time.Hour, at(t, zone, "2026-11-02 10:00"))
	if deadline, _ := office.AddWorkingSeconds(at(t, zone, "2026-03-06 16:00"), 7200); deadline.UTC().Hour() != 15 {
		t.Errorf("the Monday after clocks go forward, 10:00 in Chicago is 15:00 UTC; the deadline is %s", deadline.UTC())
	}

	// A working day that spans the change itself: a night shift on the
	// Sunday, 00:00 to 06:00, is five real hours in spring and seven in
	// autumn, and a four-hour target started at midnight ends at 05:00 by
	// the wall clock in spring and at 03:00 in autumn.
	night := compiled(t, model.SLACalendar{TZID: zone, Week: []model.SLAWorkingDay{day("SU", "00:00", "06:00")}})
	wantSeconds(t, "a night shift over the skipped hour", night.WorkingSecondsBetween(at(t, zone, "2026-03-07 12:00"), at(t, zone, "2026-03-08 12:00")), 5*time.Hour)
	wantSeconds(t, "a night shift over the repeated hour", night.WorkingSecondsBetween(at(t, zone, "2026-10-31 12:00"), at(t, zone, "2026-11-01 12:00")), 7*time.Hour)
	wantDeadline(t, "four hours over the skipped hour", night, at(t, zone, "2026-03-08 00:00"), 4*time.Hour, at(t, zone, "2026-03-08 05:00"))
	wantDeadline(t, "four hours over the repeated hour", night, at(t, zone, "2026-11-01 00:00"), 4*time.Hour, at(t, zone, "2026-11-01 03:00"))
}

func TestCalendarsInOtherZones(t *testing.T) {
	// A zone half an hour off the hour.
	kolkata := compiled(t, weekdaysNineToFive("Asia/Kolkata"))
	wantDeadline(t, "Kolkata", kolkata, at(t, "Asia/Kolkata", "2026-06-01 16:30"), time.Hour, at(t, "Asia/Kolkata", "2026-06-02 09:30"))
	if opening := at(t, "Asia/Kolkata", "2026-06-01 09:00").UTC(); opening.Hour() != 3 || opening.Minute() != 30 {
		t.Fatalf("09:00 in Kolkata should be 03:30 UTC, got %s", opening)
	}

	// The same instants are different working time on different calendars.
	from, to := at(t, "UTC", "2026-06-01 00:00"), at(t, "UTC", "2026-06-01 12:00")
	wantSeconds(t, "Kolkata, a UTC morning", kolkata.WorkingSecondsBetween(from, to), 8*time.Hour)
	wantSeconds(t, "Chicago, the same UTC morning", compiled(t, weekdaysNineToFive("America/Chicago")).WorkingSecondsBetween(from, to), 0)

	// A southern zone, whose clocks go forward in September and back in
	// April, and whose Monday starts before UTC's.
	auckland := compiled(t, everyHourOfEveryDay("Pacific/Auckland"))
	wantSeconds(t, "Auckland, the day clocks go forward", auckland.WorkingSecondsBetween(at(t, "Pacific/Auckland", "2026-09-27 00:00"), at(t, "Pacific/Auckland", "2026-09-28 00:00")), 23*time.Hour)
	wantSeconds(t, "Auckland, the day clocks go back", auckland.WorkingSecondsBetween(at(t, "Pacific/Auckland", "2026-04-05 00:00"), at(t, "Pacific/Auckland", "2026-04-06 00:00")), 25*time.Hour)

	// A zone whose clocks change by half an hour.
	lordHowe := compiled(t, everyHourOfEveryDay("Australia/Lord_Howe"))
	wantSeconds(t, "Lord Howe, the day clocks go forward", lordHowe.WorkingSecondsBetween(at(t, "Australia/Lord_Howe", "2026-10-04 00:00"), at(t, "Australia/Lord_Howe", "2026-10-05 00:00")), 23*time.Hour+30*time.Minute)

	// A zone with no daylight saving, read from far ahead of UTC.
	kiritimati := compiled(t, weekdaysNineToFive("Pacific/Kiritimati"))
	wantSeconds(t, "Kiritimati", kiritimati.WorkingSecondsBetween(at(t, "Pacific/Kiritimati", "2026-06-01 08:00"), at(t, "Pacific/Kiritimati", "2026-06-01 18:00")), 8*time.Hour)
}

func TestAnIntervalMayEndAtMidnightAndCarryOnTheNextDay(t *testing.T) {
	const zone = "Europe/Berlin"
	calendar := compiled(t, model.SLACalendar{TZID: zone, Week: []model.SLAWorkingDay{day("SA", "22:00", "24:00"), day("SU", "00:00", "02:00")}})
	// 2026-06-06 is a Saturday.
	wantSeconds(t, "a shift over midnight", calendar.WorkingSecondsBetween(at(t, zone, "2026-06-06 12:00"), at(t, zone, "2026-06-07 12:00")), 4*time.Hour)
	wantDeadline(t, "a target over midnight", calendar, at(t, zone, "2026-06-06 23:00"), 2*time.Hour, at(t, zone, "2026-06-07 01:00"))
	wantDeadline(t, "a target ending at midnight", calendar, at(t, zone, "2026-06-06 23:00"), time.Hour, at(t, zone, "2026-06-07 00:00"))

	split := compiled(t, model.SLACalendar{TZID: zone, Week: []model.SLAWorkingDay{day("MO", "09:00", "12:00", "13:00", "17:00")}})
	wantSeconds(t, "a day with a lunch break", split.WorkingSecondsBetween(at(t, zone, "2026-06-01 00:00"), at(t, zone, "2026-06-02 00:00")), 7*time.Hour)
	wantDeadline(t, "a target over the lunch break", split, at(t, zone, "2026-06-01 11:00"), 2*time.Hour, at(t, zone, "2026-06-01 14:00"))
}

func TestADeadlineIsWhereTheCalendarHasCountedTheTarget(t *testing.T) {
	// Whatever the start and the target, the working time from the start to
	// the deadline is the target, daylight-saving days included.
	for _, zone := range []string{"America/Chicago", "Pacific/Auckland", "Australia/Lord_Howe", "Asia/Kolkata", "Europe/London"} {
		for _, definition := range []model.SLACalendar{weekdaysNineToFive(zone, "2026-03-09", "2026-11-02"), everyHourOfEveryDay(zone),
			{TZID: zone, Week: []model.SLAWorkingDay{day("SA", "22:00", "24:00"), day("SU", "00:00", "06:00", "23:00", "24:00")}}} {
			calendar := compiled(t, definition)
			for _, start := range []string{"2026-03-06 16:10", "2026-03-08 01:30", "2026-04-04 22:00", "2026-09-26 23:15", "2026-10-03 12:00", "2026-10-30 16:59", "2026-11-01 00:30"} {
				from := at(t, zone, start)
				for _, target := range []time.Duration{time.Second, 45 * time.Minute, 4 * time.Hour, 30 * time.Hour, 200 * time.Hour} {
					deadline, found := calendar.AddWorkingSeconds(from, target.Seconds())
					if !found {
						t.Fatalf("%s from %s for %v: no deadline", zone, start, target)
					}
					if counted := calendar.WorkingSecondsBetween(from, deadline); counted != target.Seconds() {
						t.Errorf("%s from %s for %v: the deadline %s is %v of working time away", zone, start, target, deadline, time.Duration(counted*float64(time.Second)))
					}
					if earlier := calendar.WorkingSecondsBetween(from, deadline.Add(-time.Second)); earlier >= target.Seconds() {
						t.Errorf("%s from %s for %v: the target was already counted a second before the deadline %s", zone, start, target, deadline)
					}
				}
			}
		}
	}
}

func TestATargetTheCalendarNeverCountsHasNoDeadline(t *testing.T) {
	// One minute a week is under 35 hours in forty years.
	calendar := compiled(t, model.SLACalendar{TZID: "UTC", Week: []model.SLAWorkingDay{day("MO", "09:00", "09:01")}})
	if deadline, found := calendar.AddWorkingSeconds(at(t, "UTC", "2026-06-01 00:00"), (100 * time.Hour).Seconds()); found {
		t.Errorf("a deadline was reported for a target the calendar does not count: %s", deadline)
	}
	wantDeadline(t, "a target it does count", calendar, at(t, "UTC", "2026-06-01 00:00"), 2*time.Minute, at(t, "UTC", "2026-06-08 09:01"))
}

func TestACalendarThatIsNotValidDoesNotCompile(t *testing.T) {
	for name, definition := range map[string]model.SLACalendar{
		"an unknown zone":             {TZID: "Mars/Olympus", Week: []model.SLAWorkingDay{day("MO", "09:00", "17:00")}},
		"an unknown day":              {TZID: "UTC", Week: []model.SLAWorkingDay{day("XX", "09:00", "17:00")}},
		"an interval that ends early": {TZID: "UTC", Week: []model.SLAWorkingDay{day("MO", "17:00", "09:00")}},
		"a start of 24:00":            {TZID: "UTC", Week: []model.SLAWorkingDay{day("MO", "24:00", "24:00")}},
	} {
		if definition.Validate() == nil {
			t.Errorf("%s: Validate accepted it", name)
		}
		if _, err := CompileCalendar(definition); err == nil {
			t.Errorf("%s: CompileCalendar accepted it", name)
		}
	}
	for name, definition := range map[string]model.SLACalendar{
		"no zone":                      {Week: []model.SLAWorkingDay{day("MO", "09:00", "17:00")}},
		"an offset for a zone":         {TZID: "+05:30", Week: []model.SLAWorkingDay{day("MO", "09:00", "17:00")}},
		"no working day":               {TZID: "UTC"},
		"a day with no interval":       {TZID: "UTC", Week: []model.SLAWorkingDay{{Day: "MO"}}},
		"a day listed twice":           {TZID: "UTC", Week: []model.SLAWorkingDay{day("MO", "09:00", "12:00"), day("MO", "13:00", "17:00")}},
		"intervals that overlap":       {TZID: "UTC", Week: []model.SLAWorkingDay{day("MO", "09:00", "13:00", "12:00", "17:00")}},
		"a holiday that is not a date": {TZID: "UTC", Week: []model.SLAWorkingDay{day("MO", "09:00", "17:00")}, Holidays: []model.SLAHoliday{{Date: "25/12/2026"}}},
		"a holiday listed twice":       {TZID: "UTC", Week: []model.SLAWorkingDay{day("MO", "09:00", "17:00")}, Holidays: []model.SLAHoliday{{Date: "2026-12-25"}, {Date: "2026-12-25"}}},
	} {
		if definition.Validate() == nil {
			t.Errorf("%s: Validate accepted it", name)
		}
	}
}

func TestDatesPastTheZoneTableAreCountedLikeAnyOther(t *testing.T) {
	// Past the end of a zone's table of changes Go works the periods out
	// from the zone's rule, and reports a leap year's last period as ending
	// a day before the year does. Working time over that day still counts,
	// and a search that passes it still ends.
	const zone = "America/Chicago"
	allHours := compiled(t, everyHourOfEveryDay(zone))
	wantSeconds(t, "the end of a leap year", allHours.WorkingSecondsBetween(at(t, zone, "2040-12-30 00:00"), at(t, zone, "2041-01-02 00:00")), 72*time.Hour)
	wantSeconds(t, "the day clocks go forward in 2044", allHours.WorkingSecondsBetween(at(t, zone, "2044-03-13 00:00"), at(t, zone, "2044-03-14 00:00")), 23*time.Hour)
	wantDeadline(t, "a deadline over the end of a leap year", allHours, at(t, zone, "2040-12-30 12:00"), 48*time.Hour, at(t, zone, "2041-01-01 12:00"))
	oneMinuteAWeek := compiled(t, model.SLACalendar{TZID: zone, Week: []model.SLAWorkingDay{day("MO", "09:00", "09:01")}})
	if deadline, found := oneMinuteAWeek.AddWorkingSeconds(at(t, zone, "2026-06-01 00:00"), (100 * time.Hour).Seconds()); found {
		t.Errorf("a deadline was reported for a target the calendar does not count: %s", deadline)
	}
}
