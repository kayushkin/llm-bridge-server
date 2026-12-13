// Package anthropic fetches Claude OAuth subscription usage from Anthropic.
//
// Mirrors what the Claude Code dashboard scrapes: the /api/oauth/usage endpoint
// returns rolling utilization for the 5-hour and 7-day windows (plus per-model
// 7-day buckets for Opus/Sonnet, OAuth apps, cowork), and since late 2026 a
// `limits` list that also names limits on one model, such as Fable's share of
// the week. Auth is the Claude OAuth access token from
// ~/.claude/.credentials.json (written by the Claude Code CLI).
//
// On 2026-12-12 the endpoint answered five_hour as null for a Max 20x account
// and carried the week twice: as seven_day and as the `limits` entry
// weekly_all. The Fable limit came only in `limits`, as weekly_scoped.
package anthropic

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/agents/usage"
)

const (
	usageEndpoint = "https://api.anthropic.com/api/oauth/usage"
	betaHeader    = "oauth-2025-04-20"
)

// Window names exposed in ProviderLimits.Windows.
const (
	WindowFiveHour       = "five_hour"
	WindowSevenDay       = "seven_day"
	WindowSevenDayOAuth  = "seven_day_oauth_apps"
	WindowSevenDayOpus   = "seven_day_opus"
	WindowSevenDaySonnet = "seven_day_sonnet"
	WindowSevenDayCowork = "seven_day_cowork"
	WindowExtraUsage     = "extra_usage"
)

// rawWindow matches the wire format. Utilization is 0–100. resets_at is ISO-8601.
type rawWindow struct {
	Utilization float64 `json:"utilization"`
	ResetsAt    *string `json:"resets_at"`
}

type rawExtra struct {
	IsEnabled    bool     `json:"is_enabled"`
	MonthlyLimit *float64 `json:"monthly_limit"`
	UsedCredits  *float64 `json:"used_credits"`
	Utilization  *float64 `json:"utilization"`
}

type rawResponse struct {
	FiveHour       *rawWindow `json:"five_hour"`
	SevenDay       *rawWindow `json:"seven_day"`
	SevenDayOAuth  *rawWindow `json:"seven_day_oauth_apps"`
	SevenDayOpus   *rawWindow `json:"seven_day_opus"`
	SevenDaySonnet *rawWindow `json:"seven_day_sonnet"`
	SevenDayCowork *rawWindow `json:"seven_day_cowork"`
	ExtraUsage     *rawExtra  `json:"extra_usage"`
	Limits         []rawLimit `json:"limits"`
}

// rawLimit is one entry of the answer's `limits` list.
type rawLimit struct {
	Kind           string         `json:"kind"`
	Group          string         `json:"group"`
	Percent        *float64       `json:"percent"`
	PercentPrecise *float64       `json:"percent_precise"`
	ResetsAt       *string        `json:"resets_at"`
	Scope          *rawLimitScope `json:"scope"`
}

// rawLimitScope says what part of the subscription a `limits` entry covers.
// Only a model scope has been seen; a surface scope's shape is unknown, so a
// non-null one is refused rather than read as covering the whole subscription.
type rawLimitScope struct {
	Model   *rawLimitScopeModel `json:"model"`
	Surface json.RawMessage     `json:"surface"`
}

type rawLimitScopeModel struct {
	ID          *string `json:"id"`
	DisplayName string  `json:"display_name"`
}

// limitKindWindow is the window an unscoped `limits` entry repeats: the same
// limit the answer's own field already carries. An unscoped kind not named
// here is kept under its own name, so a new account-wide limit is read and
// gates calls from its first answer.
var limitKindWindow = map[string]string{
	"weekly_all": WindowSevenDay,
}

// Credentials holds the relevant subset of ~/.claude/.credentials.json.
type Credentials struct {
	AccessToken      string
	RefreshToken     string
	SubscriptionType string
	RateLimitTier    string
}

// LoadCredentials reads ~/.claude/.credentials.json.
func LoadCredentials() (*Credentials, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("home dir: %w", err)
	}
	path := filepath.Join(home, ".claude", ".credentials.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	var wire struct {
		ClaudeAiOauth struct {
			AccessToken      string `json:"accessToken"`
			RefreshToken     string `json:"refreshToken"`
			SubscriptionType string `json:"subscriptionType"`
			RateLimitTier    string `json:"rateLimitTier"`
		} `json:"claudeAiOauth"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if wire.ClaudeAiOauth.AccessToken == "" {
		return nil, fmt.Errorf("no oauth access token in %s", path)
	}
	return &Credentials{
		AccessToken:      wire.ClaudeAiOauth.AccessToken,
		RefreshToken:     wire.ClaudeAiOauth.RefreshToken,
		SubscriptionType: wire.ClaudeAiOauth.SubscriptionType,
		RateLimitTier:    wire.ClaudeAiOauth.RateLimitTier,
	}, nil
}

// Collector fetches and normalizes Anthropic subscription limits.
type Collector struct {
	HTTPClient *http.Client
}

// New returns a Collector with sane defaults.
func New() *Collector {
	return &Collector{HTTPClient: &http.Client{Timeout: 10 * time.Second}}
}

// Fetch hits Anthropic's OAuth usage endpoint and returns a normalized snapshot
// alongside the raw response body (for storage / debugging).
func (c *Collector) Fetch() (*usage.ProviderLimits, []byte, error) {
	creds, err := LoadCredentials()
	if err != nil {
		return nil, nil, err
	}

	req, err := http.NewRequest("GET", usageEndpoint, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+creds.AccessToken)
	req.Header.Set("anthropic-beta", betaHeader)

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("anthropic API: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, body, fmt.Errorf("read body: %w", err)
	}
	if resp.StatusCode != 200 {
		return nil, body, fmt.Errorf("anthropic API returned %d: %s", resp.StatusCode, string(body))
	}

	out, err := parseResponse(body, creds, time.Now())
	if err != nil {
		return nil, body, err
	}
	return out, body, nil
}

// parseResponse turns one answer of the usage endpoint into a snapshot. A
// window or `limits` entry it cannot read is an error that names it, so a
// changed answer fails loudly instead of reporting a wrong number.
func parseResponse(body []byte, creds *Credentials, now time.Time) (*usage.ProviderLimits, error) {
	var raw rawResponse
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("parse response: %w", err)
	}

	out := &usage.ProviderLimits{
		Provider:   "anthropic",
		PlanType:   creds.SubscriptionType,
		Tier:       creds.RateLimitTier,
		SnapshotAt: now.Unix(),
		Source:     "api",
		Windows:    map[string]*usage.LimitWindow{},
	}
	addWindow := func(key string, w *rawWindow) error {
		if w == nil {
			return nil
		}
		resetsAt, given, err := resetTime(w.ResetsAt)
		if err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
		window := &usage.LimitWindow{UsedPercent: w.Utilization}
		if given {
			window.ResetsAt = &resetsAt
		}
		out.Windows[key] = window
		return nil
	}
	for _, window := range []struct {
		key string
		raw *rawWindow
	}{
		{WindowFiveHour, raw.FiveHour},
		{WindowSevenDay, raw.SevenDay},
		{WindowSevenDayOAuth, raw.SevenDayOAuth},
		{WindowSevenDayOpus, raw.SevenDayOpus},
		{WindowSevenDaySonnet, raw.SevenDaySonnet},
		{WindowSevenDayCowork, raw.SevenDayCowork},
	} {
		if err := addWindow(window.key, window.raw); err != nil {
			return nil, err
		}
	}

	if raw.ExtraUsage != nil && raw.ExtraUsage.IsEnabled && raw.ExtraUsage.Utilization != nil {
		out.Windows[WindowExtraUsage] = &usage.LimitWindow{UsedPercent: *raw.ExtraUsage.Utilization}
	}

	for index, limit := range raw.Limits {
		key, window, err := limitWindow(limit)
		if err != nil {
			return nil, fmt.Errorf("limits[%d]: %w", index, err)
		}
		if _, carried := out.Windows[key]; carried && window.Scope == nil {
			// The answer's own field already carries this limit.
			continue
		}
		if _, taken := out.Windows[key]; taken {
			return nil, fmt.Errorf("limits[%d]: two limits read as window %s", index, key)
		}
		out.Windows[key] = window
	}

	return out, nil
}

// limitWindow reads one `limits` entry as the window it is stored under.
func limitWindow(limit rawLimit) (string, *usage.LimitWindow, error) {
	if limit.Kind == "" {
		return "", nil, fmt.Errorf("an entry with no kind")
	}
	usedPercent := limit.PercentPrecise
	if usedPercent == nil {
		usedPercent = limit.Percent
	}
	if usedPercent == nil {
		return "", nil, fmt.Errorf("%s has neither percent nor percent_precise", limit.Kind)
	}
	resetsAt, given, err := resetTime(limit.ResetsAt)
	if err != nil {
		return "", nil, fmt.Errorf("%s: %w", limit.Kind, err)
	}
	window := &usage.LimitWindow{UsedPercent: *usedPercent}
	if given {
		window.ResetsAt = &resetsAt
	}
	if limit.Scope == nil {
		if key, repeated := limitKindWindow[limit.Kind]; repeated {
			return key, window, nil
		}
		return limit.Kind, window, nil
	}
	if surface := bytes.TrimSpace(limit.Scope.Surface); len(surface) > 0 && !bytes.Equal(surface, []byte("null")) {
		return "", nil, fmt.Errorf("%s is scoped to a surface, which this reader does not know how to read: %s", limit.Kind, surface)
	}
	model := limit.Scope.Model
	if model == nil {
		return "", nil, fmt.Errorf("%s has a scope naming neither a model nor a surface", limit.Kind)
	}
	scope := &usage.LimitScope{Kind: limit.Kind, ModelLabel: model.DisplayName}
	if model.ID != nil {
		scope.ModelID = *model.ID
	}
	// The window's name only tells one scoped window from another in the
	// snapshot and its history. The provider's model id names it when the
	// provider sends one; until then the shown name is all there is.
	scopeName := scope.ModelID
	if scopeName == "" {
		scopeName = scope.ModelLabel
	}
	if scopeName == "" {
		return "", nil, fmt.Errorf("%s is scoped to a model with neither an id nor a name", limit.Kind)
	}
	window.Scope = scope
	return limit.Kind + "_" + windowNamePart(scopeName), window, nil
}

// windowNamePart is name in lower case, with every run of characters other
// than letters and digits made one underscore.
func windowNamePart(name string) string {
	var part strings.Builder
	underscore := false
	for _, character := range strings.ToLower(name) {
		if (character >= 'a' && character <= 'z') || (character >= '0' && character <= '9') {
			part.WriteRune(character)
			underscore = false
			continue
		}
		if !underscore && part.Len() > 0 {
			part.WriteByte('_')
			underscore = true
		}
	}
	return strings.TrimSuffix(part.String(), "_")
}

// resetTime reads a reset time. given is false when the answer leaves it
// out; a time it cannot read is an error naming the text.
func resetTime(text *string) (resetsAt int64, given bool, err error) {
	if text == nil || *text == "" {
		return 0, false, nil
	}
	parsed, err := time.Parse(time.RFC3339, *text)
	if err != nil {
		return 0, false, fmt.Errorf("resets_at %q is not an RFC 3339 time: %w", *text, err)
	}
	return parsed.Unix(), true, nil
}
