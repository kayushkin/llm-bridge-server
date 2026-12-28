package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// searchFlags are the flags search and deep-search take beside the common ones.
type searchFlags struct {
	since, until, project, repo, machine *string
	everySession                         *bool
	timeLimitSeconds                     *int
}

func searchFlagsOf(flags *flag.FlagSet) searchFlags {
	return searchFlags{
		since:            flags.String("since", "", "search: only chats a person wrote in on or after this day (2026-12-01, Pacific) or RFC 3339 time"),
		until:            flags.String("until", "", "search: only chats a person wrote in up to this day, which counts, or before this RFC 3339 time"),
		project:          flags.String("project", "", "search: only chats filed under this project (id or name) or one below it"),
		repo:             flags.String("repo", "", "search: only chats that changed this repository (id or name)"),
		machine:          flags.String("machine", "", "search: only chats on this machine (id or name) or instance (id)"),
		everySession:     flags.Bool("all", false, "search: delegates, scheduled jobs and workers too, not only chats"),
		timeLimitSeconds: flags.Int("time-limit", 60, "deep-search: how many seconds to read, 120 at most"),
	}
}

// bounds sets since and until on a query, each when given.
func (narrow searchFlags) bounds(query url.Values, zone *time.Location) error {
	for name, value := range map[string]string{"since": *narrow.since, "until": *narrow.until} {
		if value == "" {
			continue
		}
		at, err := time.Parse(time.RFC3339, value)
		if err != nil {
			at, err = time.ParseInLocation(time.DateOnly, value, zone)
			if err != nil {
				return fmt.Errorf("--%s must be a day like 2026-12-01 or an RFC 3339 time, not %q", name, value)
			}
			if name == "until" {
				at = at.AddDate(0, 0, 1)
			}
		}
		query.Set(name, at.Format(time.RFC3339))
	}
	return nil
}

func (narrow searchFlags) searchQuery(text, harness string, limit int, zone *time.Location) (url.Values, error) {
	query := url.Values{}
	for name, value := range map[string]string{"q": strings.TrimSpace(text), "project": *narrow.project, "repo": *narrow.repo, "machine": *narrow.machine, "harness": harness} {
		if value != "" {
			query.Set(name, value)
		}
	}
	if err := narrow.bounds(query, zone); err != nil {
		return nil, err
	}
	if len(query) == 0 {
		return nil, errors.New("give some words to search for, or a filter")
	}
	if *narrow.everySession {
		query.Set("every_session", "true")
	}
	query.Set("limit", strconv.Itoa(limit))
	return query, nil
}

func (narrow searchFlags) deepSearchQuery(text string, limit int, zone *time.Location) (url.Values, error) {
	if *narrow.project+*narrow.repo+*narrow.machine != "" || *narrow.everySession {
		return nil, errors.New("deep-search takes --since, --until, --time-limit and --limit; it reads every session")
	}
	query := url.Values{"q": {text}, "limit": {strconv.Itoa(limit)}, "time_limit_seconds": {strconv.Itoa(*narrow.timeLimitSeconds)}}
	return query, narrow.bounds(query, zone)
}

type searchHit struct {
	session
	MatchCount int `json:"match_count"`
	Excerpt    *struct {
		SentAt time.Time `json:"sent_at"`
		Text   string    `json:"text"`
	} `json:"excerpt"`
}

func search(c *client, out io.Writer, zone *time.Location, query url.Values) error {
	var hits []searchHit
	if err := c.get("/sessions/search?"+query.Encode(), &hits); err != nil {
		return err
	}
	for _, hit := range hits {
		printSession(out, zone, hit.session, hit.MatchCount)
		if hit.Excerpt != nil {
			fmt.Fprintf(out, "    %s: %s\n", hit.Excerpt.SentAt.In(zone).Format("Jan 02 15:04"), hit.Excerpt.Text)
		}
	}
	if len(hits) == 0 {
		fmt.Fprintln(out, "no chat matches by name, goal or message; deep-search reads whole transcripts")
	}
	return nil
}

type deepSearchResult struct {
	Hits []struct {
		SessionID  string `json:"session_id"`
		MatchCount int    `json:"match_count"`
	} `json:"hits"`
	Complete   bool       `json:"complete"`
	ReadBackTo *time.Time `json:"read_back_to"`
}

func deepSearch(c *client, out io.Writer, zone *time.Location, query url.Values) error {
	var result deepSearchResult
	if err := c.get("/sessions/deep-search?"+query.Encode(), &result); err != nil {
		return err
	}
	for _, hit := range result.Hits {
		var found session
		if err := c.get("/sessions/"+url.PathEscape(hit.SessionID), &found); err != nil {
			// The session log keeps sessions the bridge no longer has; say so
			// rather than drop the hit.
			fmt.Fprintf(out, "%s  (%d matches; the server has no session by this id: %v)\n", hit.SessionID, hit.MatchCount, err)
			continue
		}
		printSession(out, zone, found, hit.MatchCount)
	}
	if len(result.Hits) == 0 {
		fmt.Fprintln(out, "no session matches")
	}
	switch {
	case result.Complete:
	case result.ReadBackTo == nil:
		fmt.Fprintln(out, "out of time before anything was read; try again, or give --since and --until")
	default:
		fmt.Fprintf(out, "read back to %s only; for older ones add --until %s\n",
			result.ReadBackTo.In(zone).Format("Jan 02 2006 15:04"), result.ReadBackTo.UTC().Format(time.RFC3339))
	}
	return nil
}
