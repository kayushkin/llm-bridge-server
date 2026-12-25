package googlemessagesweb

import (
	"fmt"
	"sync"
	"time"
)

// ExtensionSilenceAllowed is how long the extension may go without asking for
// work before texts count as stopped. It asks every five seconds.
const ExtensionSilenceAllowed = 30 * time.Minute

// extensionActivity is when the extension was last at work and what it last
// said about its tab, in memory: a restart starts it afresh.
type extensionActivity struct {
	mutex       sync.Mutex
	startedAt   time.Time
	lastWorkAt  time.Time
	tabReport   string
	tabReportAt time.Time
}

func newExtensionActivity() *extensionActivity { return &extensionActivity{startedAt: time.Now()} }

// askedForWork notes a request only a Messages tab that shows the
// conversation list makes.
func (activity *extensionActivity) askedForWork(at time.Time) {
	activity.mutex.Lock()
	defer activity.mutex.Unlock()
	activity.lastWorkAt = at
}

// reportedTab notes what the extension says about the tab, and answers
// whether that is news.
func (activity *extensionActivity) reportedTab(report string, at time.Time) bool {
	activity.mutex.Lock()
	defer activity.mutex.Unlock()
	news := report != activity.tabReport
	activity.tabReport, activity.tabReportAt = report, at
	return news
}

// problem says why texts are not arriving, or "" while they are. Before the
// first request the server's own start stands in for it.
func (activity *extensionActivity) problem(at time.Time) string {
	activity.mutex.Lock()
	defer activity.mutex.Unlock()
	since, last := activity.startedAt, "since this server started"
	if !activity.lastWorkAt.IsZero() {
		since, last = activity.lastWorkAt, "since "+activity.lastWorkAt.UTC().Format(time.RFC3339)
	}
	if at.Sub(since) <= ExtensionSilenceAllowed {
		return ""
	}
	if activity.tabReportAt.IsZero() {
		return fmt.Sprintf("no Google Messages tab has asked for work %s, and the extension has said nothing: is the computer it runs on up, online and running Chrome?", last)
	}
	return fmt.Sprintf("no Google Messages tab has asked for work %s; at %s the extension said: %s", last, activity.tabReportAt.UTC().Format(time.RFC3339), activity.tabReport)
}
