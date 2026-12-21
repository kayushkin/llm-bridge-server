package usage

import (
	"context"
	"math"
	"time"
)

// WeeklyRate pairs the increase in a provider's weekly meter with the
// growth in all its sessions' API prices over the same complete hours.
type WeeklyRate struct {
	Start   int64
	USD     float64
	Percent float64
}

func (rate WeeklyRate) WeeklyUSD() *float64 {
	// Whole-percent meters can round either endpoint by half a point.
	// Require at least five points to reduce the effect of rounding.
	if rate.Percent < 5 || rate.USD <= 0 {
		return nil
	}
	weekly := 100 * rate.USD / rate.Percent
	return &weekly
}

// SuccessfulResets excludes refused and unanswered attempts. A reset outside
// this server is visible in the meter history instead.
func (s *Store) SuccessfulResets(ctx context.Context, provider string, since int64) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT finished_at FROM reset_credit_uses
		WHERE provider = $1 AND finished_at >= $2 AND state = $3 AND outcome = 'reset'
		ORDER BY finished_at`, provider, since, ResetCreditUseAnswered)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var resets []int64
	for rows.Next() {
		var at int64
		if err := rows.Scan(&at); err != nil {
			return nil, err
		}
		resets = append(resets, at)
	}
	return resets, rows.Err()
}

const hourSeconds = int64(time.Hour / time.Second)

// The provider can move a reset timestamp by a few seconds between reads.
// Only a material shift marks a new window on its own.
func weeklyBoundary(before, after LimitHistoryRow, credit int64) (start int64, comparable bool) {
	if before.PlanType != after.PlanType || before.Tier != after.Tier {
		return after.SnapshotAt, false
	}
	if credit > before.SnapshotAt {
		return credit, true
	}
	if before.ResetsAt != nil && *before.ResetsAt > before.SnapshotAt && *before.ResetsAt <= after.SnapshotAt {
		return *before.ResetsAt, true
	}
	// Codex can keep advancing the end of an unused window until the first call.
	moved := before.UsedPercent > 0 && before.ResetsAt != nil && after.ResetsAt != nil &&
		math.Abs(float64(*before.ResetsAt-*after.ResetsAt)) > float64(hourSeconds/4)
	if moved || after.UsedPercent < before.UsedPercent {
		// An unexplained restart can be a different subscription even
		// when the provider kept both the plan and tier strings.
		return after.SnapshotAt, false
	}
	return 0, true
}

// WeeklyRates reads the unscoped weekly window in time order. Never subtract
// readings across a boundary. A scheduled reset or confirmed credit can
// reuse earlier samples until the new window has enough of its own.
func WeeklyRates(history []LimitHistoryRow, resets []int64, hourlyUSD map[int64]float64) []WeeklyRate {
	if len(history) == 0 {
		return nil
	}
	start, first := history[0].SnapshotAt, 0
	var rates []WeeklyRate
	var prior WeeklyRate
	for i, reading := range history {
		if i == 0 {
			continue
		}
		var credit int64
		for len(resets) > 0 && resets[0] <= reading.SnapshotAt {
			credit, resets = resets[0], resets[1:]
		}
		boundary, comparable := weeklyBoundary(history[i-1], reading, credit)
		if boundary == 0 {
			continue
		}
		rate := matchedWeeklyRate(start, history[first:i], hourlyUSD, prior)
		rates = append(rates, rate)
		prior = WeeklyRate{}
		if comparable {
			prior = rate
		}
		first, start = i, boundary
	}
	return append(rates, matchedWeeklyRate(start, history[first:], hourlyUSD, prior))
}

func matchedWeeklyRate(start int64, readings []LimitHistoryRow, hourlyUSD map[int64]float64, prior WeeklyRate) WeeklyRate {
	// Match each clock hour to its nearest reading within 15 minutes.
	// A missing endpoint, an exhausted meter or an unpriced hour cannot
	// tell us how many API dollars a percentage point represents.
	nearest := make(map[int64]LimitHistoryRow)
	for _, reading := range readings {
		if reading.Scope != nil || reading.ResetsAt != nil && *reading.ResetsAt <= reading.SnapshotAt {
			continue
		}
		hour := (reading.SnapshotAt + hourSeconds/2) / hourSeconds * hourSeconds
		distance := math.Abs(float64(reading.SnapshotAt - hour))
		if distance > float64(hourSeconds/4) {
			continue
		}
		if old, ok := nearest[hour]; !ok || distance < math.Abs(float64(old.SnapshotAt-hour)) {
			nearest[hour] = reading
		}
	}
	rate := WeeklyRate{Start: start}
	firstHour := (start + hourSeconds - 1) / hourSeconds * hourSeconds
	for hour := firstHour; hour+hourSeconds <= readings[len(readings)-1].SnapshotAt; hour += hourSeconds {
		before, okBefore := nearest[hour]
		after, okAfter := nearest[hour+hourSeconds]
		if !okBefore || !okAfter || hourlyUSD[hour] <= 0 || after.UsedPercent >= 100 {
			continue
		}
		rate.USD += hourlyUSD[hour]
		rate.Percent += after.UsedPercent - before.UsedPercent
	}
	if rate.WeeklyUSD() == nil && prior.Percent > 0 {
		rate.USD += prior.USD
		rate.Percent += prior.Percent
	}
	return rate
}

// ApplyPreviousCosts prices each earlier part of the session with its own
// window's rate. Any cost before the history began makes the total unknown.
func (share *SessionWeeklyShare) ApplyPreviousCosts(rates []WeeklyRate, totals []float64) {
	share.PreviousUSD = totals[len(totals)-1]
	if totals[0] > 0 {
		return
	}
	var percent float64
	for i, total := range totals[1:] {
		if total == totals[i] {
			continue
		}
		weekly := rates[i].WeeklyUSD()
		if weekly == nil || total < totals[i] {
			return
		}
		percent += 100 * (total - totals[i]) / *weekly
	}
	share.PreviousPercent = &percent
}
