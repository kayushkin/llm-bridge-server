package usage

// SessionWeeklyShare separates the cost before the current window from the
// session's live total. The UI can update the share as each new call arrives.
type SessionWeeklyShare struct {
	SessionID       string   `json:"session_id"`
	Provider        string   `json:"provider"`
	SnapshotAt      int64    `json:"snapshot_at"`
	StaleAfter      int64    `json:"stale_after"`
	ResetsAt        int64    `json:"resets_at"`
	AccountPercent  float64  `json:"account_percent"`
	WeeklyUSD       *float64 `json:"weekly_usd,omitempty"`
	MeasuredPercent float64  `json:"measured_percent"`
	PreviousUSD     float64  `json:"previous_usd"`
	PreviousPercent *float64 `json:"previous_percent,omitempty"`
}
