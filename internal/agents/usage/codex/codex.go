// Package codex reads the live Codex subscription limits from the Codex CLI.
//
// It starts `codex app-server`, the JSON-RPC interface the Codex IDE extension
// uses, and asks it `account/rateLimits/read`. The CLI answers from OpenAI's
// servers with its own stored login and refreshes that login itself, so this
// package never reads ~/.codex/auth.json or holds a token.
//
// The answer covers every Codex client on the account — other machines, the IDE
// extension, cloud tasks — which the local session logs this package used to
// read could not see. It also carries the account's rate-limit reset credits:
// resets of the limits OpenAI grants, which a person may use before the windows
// reset by themselves. UseResetCredit uses one, through
// `account/rateLimitResetCredit/consume`.
package codex

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/kayushkin/llm-bridge-server/internal/childprocessenv"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/agents/usage"
)

// Window names exposed in ProviderLimits.Windows.
//
// The CLI names its windows primary and secondary; they are keyed by length:
// 300 minutes → five_hour, 10080 → weekly, anything else → "<n>m". A window that
// omits its length keys on its position, the only fact left that tells it apart.
// Windows is read by programs (the autoworker gates on Windows["weekly"]), so two
// windows must never share a key.
const (
	WindowFiveHour  = "five_hour"
	WindowWeekly    = "weekly"
	WindowPrimary   = "primary"
	WindowSecondary = "secondary"
)

// SourceAppServer is the ProviderLimits.Source this package reports.
const SourceAppServer = "app-server"

// rateLimitWindow is one window as `account/rateLimits/read` returns it.
type rateLimitWindow struct {
	UsedPercent        float64 `json:"usedPercent"`
	WindowDurationMins *int64  `json:"windowDurationMins"`
	ResetsAt           *int64  `json:"resetsAt"` // unix seconds
}

type rateLimitSnapshot struct {
	LimitID   string           `json:"limitId"`
	Primary   *rateLimitWindow `json:"primary"`
	Secondary *rateLimitWindow `json:"secondary"`
	PlanType  *string          `json:"planType"`
}

type rateLimitsReadResult struct {
	RateLimits            *rateLimitSnapshot   `json:"rateLimits"`
	RateLimitResetCredits *resetCreditsSummary `json:"rateLimitResetCredits"`
}

// resetCreditsSummary is rateLimitResetCredits as `account/rateLimits/read`
// returns it. Credits null means Codex sent only the count; an empty list means
// it looked and found none available. The list may be shorter than the count.
type resetCreditsSummary struct {
	AvailableCount *int64        `json:"availableCount"`
	Credits        []resetCredit `json:"credits"`
}

// resetCredit is one reset credit as Codex describes it. title, description
// and expiresAt may be null.
type resetCredit struct {
	ID          string  `json:"id"`
	ResetType   string  `json:"resetType"`
	Status      string  `json:"status"`
	GrantedAt   *int64  `json:"grantedAt"`
	ExpiresAt   *int64  `json:"expiresAt"`
	Title       *string `json:"title"`
	Description *string `json:"description"`
}

// useResetCreditParams are the params of `account/rateLimitResetCredit/consume`.
// The idempotency key names one attempt: sent again, Codex answers
// alreadyRedeemed rather than use a second credit.
type useResetCreditParams struct {
	CreditID       string `json:"creditId"`
	IdempotencyKey string `json:"idempotencyKey"`
}

type useResetCreditResult struct {
	Outcome string `json:"outcome"`
}

// Client talks to a Codex CLI's app-server about the account: it reads the
// limits and their reset credits, and uses a reset credit.
type Client struct {
	// Command is the resolved path of the codex executable.
	Command string
	// Timeout bounds one whole exchange, from starting the process to its exit.
	Timeout time.Duration
}

// New resolves command (a path, or a name looked up on PATH) and returns a Client
// for it. It fails when the executable cannot be found.
func New(command string, timeout time.Duration) (*Client, error) {
	if command == "" {
		return nil, errors.New("codex command is empty")
	}
	resolved, err := exec.LookPath(command)
	if err != nil {
		return nil, fmt.Errorf("resolve codex command %q: %w", command, err)
	}
	return &Client{Command: resolved, Timeout: timeout}, nil
}

// Read starts `codex app-server`, asks it for the account's rate limits and
// returns them with the raw JSON-RPC result.
func (c *Client) Read(ctx context.Context) (*usage.ProviderLimits, []byte, error) {
	raw, err := c.call(ctx, methodReadRateLimits, nil)
	if err != nil {
		return nil, nil, err
	}
	var result rateLimitsReadResult
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, nil, fmt.Errorf("decode %s result: %w", methodReadRateLimits, err)
	}
	if result.RateLimits == nil {
		return nil, nil, fmt.Errorf("%s returned no rateLimits: %s", methodReadRateLimits, raw)
	}
	out, err := normalize(result.RateLimits, time.Now())
	if err != nil {
		return nil, nil, err
	}
	// A read with no summary carries no reset credits: Codex sent none.
	if result.RateLimitResetCredits != nil {
		if out.ResetCredits, err = normalizeResetCredits(*result.RateLimitResetCredits); err != nil {
			return nil, nil, err
		}
	}
	return out, raw, nil
}

// UseResetCredit asks Codex to use the reset credit creditID now, and returns
// Codex's outcome word as it sent it: reset, nothingToReset, noCredit or
// alreadyRedeemed. Send the same idempotencyKey to retry an attempt whose
// answer never arrived, so that Codex cannot use a second credit for it.
func (c *Client) UseResetCredit(ctx context.Context, creditID, idempotencyKey string) (string, error) {
	if creditID == "" || idempotencyKey == "" {
		return "", fmt.Errorf("a reset credit id and an idempotency key are both required (got %q and %q)", creditID, idempotencyKey)
	}
	params, err := json.Marshal(useResetCreditParams{CreditID: creditID, IdempotencyKey: idempotencyKey})
	if err != nil {
		return "", err
	}
	raw, err := c.call(ctx, methodUseResetCredit, params)
	if err != nil {
		return "", err
	}
	var result useResetCreditResult
	if err := json.Unmarshal(raw, &result); err != nil {
		return "", fmt.Errorf("decode %s result: %w", methodUseResetCredit, err)
	}
	if result.Outcome == "" {
		return "", fmt.Errorf("%s answered no outcome: %s", methodUseResetCredit, raw)
	}
	return result.Outcome, nil
}

// call starts `codex app-server`, sends it one request after the handshake and
// returns the raw result.
func (c *Client) call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()

	// read-only sandbox and no approvals: this process only answers questions.
	cmd := exec.CommandContext(ctx, c.Command, "-s", "read-only", "-a", "never", "app-server")
	// The server's own secrets never reach a process it starts.
	cmd.Env = childprocessenv.EnvironmentWithoutServerSecrets()
	// The npm `codex` is a node wrapper around the native binary. Give the pair its
	// own process group so a timeout kills both, not just the wrapper.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("codex app-server stdin: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("codex app-server stdout: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start codex app-server: %w", err)
	}

	raw, exchangeErr := exchange(stdin, stdout, method, params)
	// Closing stdin is how a client says it is done; the server exits on EOF.
	closeErr := stdin.Close()
	waitErr := cmd.Wait()

	if exchangeErr != nil {
		if ctx.Err() != nil {
			exchangeErr = fmt.Errorf("%w (timed out after %s)", exchangeErr, c.Timeout)
		}
		return nil, fmt.Errorf("codex app-server: %w%s", exchangeErr, stderrSuffix(&stderr))
	}
	if waitErr != nil {
		return nil, fmt.Errorf("codex app-server exited badly after answering %s: %w%s", method, waitErr, stderrSuffix(&stderr))
	}
	if closeErr != nil && !errors.Is(closeErr, os.ErrClosed) {
		return nil, fmt.Errorf("codex app-server: close stdin after answering %s: %w", method, closeErr)
	}
	return raw, nil
}

// rpcMessage covers the three shapes the server writes: a response (id with
// result or error), a notification (method, no id) and a server request.
type rpcMessage struct {
	ID     *int64          `json:"id"`
	Method string          `json:"method"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

const (
	initializeRequestID = 1
	requestID           = 2

	methodReadRateLimits = "account/rateLimits/read"
	methodUseResetCredit = "account/rateLimitResetCredit/consume"
)

// rpcRequest is one message this client writes: a request when ID is set, a
// notification when it is not.
type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      *int64          `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type initializeParams struct {
	ClientInfo clientInfo `json:"clientInfo"`
}

type clientInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// exchange runs the handshake and one request over newline-delimited
// JSON-RPC, and returns that request's raw result.
func exchange(stdin io.Writer, stdout io.Reader, method string, params json.RawMessage) (json.RawMessage, error) {
	lines := bufio.NewScanner(stdout)
	lines.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	send := func(message rpcRequest) error {
		message.JSONRPC = "2.0"
		encoded, err := json.Marshal(message)
		if err != nil {
			return err
		}
		_, err = stdin.Write(append(encoded, '\n'))
		return err
	}

	initialize, err := json.Marshal(initializeParams{ClientInfo: clientInfo{Name: "usage-store", Version: "1"}})
	if err != nil {
		return nil, err
	}
	initializeID := int64(initializeRequestID)
	if err := send(rpcRequest{ID: &initializeID, Method: "initialize", Params: initialize}); err != nil {
		return nil, fmt.Errorf("send initialize: %w", err)
	}
	if _, err := awaitResponse(lines, initializeRequestID, "initialize"); err != nil {
		return nil, err
	}
	if err := send(rpcRequest{Method: "initialized"}); err != nil {
		return nil, fmt.Errorf("send initialized: %w", err)
	}
	id := int64(requestID)
	if err := send(rpcRequest{ID: &id, Method: method, Params: params}); err != nil {
		return nil, fmt.Errorf("send %s: %w", method, err)
	}
	return awaitResponse(lines, requestID, method)
}

// awaitResponse reads until the response to id arrives, skipping notifications.
func awaitResponse(lines *bufio.Scanner, id int64, method string) (json.RawMessage, error) {
	for lines.Scan() {
		var message rpcMessage
		if err := json.Unmarshal(lines.Bytes(), &message); err != nil {
			return nil, fmt.Errorf("undecodable line while waiting for %s: %w: %.200s", method, err, lines.Text())
		}
		if message.ID == nil || *message.ID != id || message.Method != "" {
			continue
		}
		if message.Error != nil {
			return nil, fmt.Errorf("%s failed: %d %s", method, message.Error.Code, message.Error.Message)
		}
		return message.Result, nil
	}
	if err := lines.Err(); err != nil {
		return nil, fmt.Errorf("read while waiting for %s: %w", method, err)
	}
	return nil, fmt.Errorf("output ended before the %s response", method)
}

func stderrSuffix(stderr *bytes.Buffer) string {
	text := strings.TrimSpace(stderr.String())
	if text == "" {
		return ""
	}
	if len(text) > 2000 {
		text = text[len(text)-2000:]
	}
	return "; stderr: " + text
}

// normalize maps the CLI's primary/secondary windows onto stable keys.
//
// It fails rather than let one window overwrite another: two windows sharing a key
// means the snapshot contradicts itself, and keeping the last one would report one
// limit where the provider stated two.
func normalize(snap *rateLimitSnapshot, fetchedAt time.Time) (*usage.ProviderLimits, error) {
	out := &usage.ProviderLimits{
		Provider:   "codex",
		SnapshotAt: fetchedAt.Unix(),
		Source:     SourceAppServer,
		Windows:    map[string]*usage.LimitWindow{},
	}
	if snap.PlanType != nil {
		out.PlanType = *snap.PlanType
	}
	addWindow := func(w *rateLimitWindow, position string) error {
		if w == nil {
			return nil
		}
		key := keyForWindow(w.WindowDurationMins, position)
		if existing, taken := out.Windows[key]; taken {
			return fmt.Errorf(
				"codex limits at %s: %s window and an earlier window both key on %q (%.2f%% vs %.2f%%); refusing to drop one",
				fetchedAt.UTC().Format(time.RFC3339), position, key, existing.UsedPercent, w.UsedPercent)
		}
		out.Windows[key] = &usage.LimitWindow{
			UsedPercent:   w.UsedPercent,
			WindowMinutes: w.WindowDurationMins,
			ResetsAt:      w.ResetsAt,
		}
		return nil
	}
	if err := addWindow(snap.Primary, WindowPrimary); err != nil {
		return nil, err
	}
	if err := addWindow(snap.Secondary, WindowSecondary); err != nil {
		return nil, err
	}
	return out, nil
}

// keyForWindow names a window by its length, or by its position when the length
// is absent. position must be unique within one snapshot.
func keyForWindow(minutes *int64, position string) string {
	if minutes == nil {
		return position
	}
	switch *minutes {
	case 300:
		return WindowFiveHour
	case 10080:
		return WindowWeekly
	default:
		return fmt.Sprintf("%dm", *minutes)
	}
}

// normalizeResetCredits reads Codex's reset credits. A summary in a shape this
// cannot read is an error naming the field, never a credit with a part left
// out.
func normalizeResetCredits(summary resetCreditsSummary) (*usage.ResetCredits, error) {
	if summary.AvailableCount == nil {
		return nil, errors.New("rateLimitResetCredits has no availableCount")
	}
	out := &usage.ResetCredits{AvailableCount: *summary.AvailableCount}
	if summary.Credits == nil {
		return out, nil
	}
	out.Credits = make([]usage.ResetCredit, 0, len(summary.Credits))
	for index, credit := range summary.Credits {
		switch {
		case credit.ID == "":
			return nil, fmt.Errorf("rateLimitResetCredits.credits[%d] has no id", index)
		case credit.ResetType == "":
			return nil, fmt.Errorf("rateLimitResetCredits.credits[%d] (%s) has no resetType", index, credit.ID)
		case credit.Status == "":
			return nil, fmt.Errorf("rateLimitResetCredits.credits[%d] (%s) has no status", index, credit.ID)
		case credit.GrantedAt == nil:
			return nil, fmt.Errorf("rateLimitResetCredits.credits[%d] (%s) has no grantedAt", index, credit.ID)
		}
		out.Credits = append(out.Credits, usage.ResetCredit{
			ID:          credit.ID,
			ResetType:   credit.ResetType,
			Status:      credit.Status,
			GrantedAt:   *credit.GrantedAt,
			ExpiresAt:   credit.ExpiresAt,
			Title:       stringOrEmpty(credit.Title),
			Description: stringOrEmpty(credit.Description),
		})
	}
	return out, nil
}

func stringOrEmpty(text *string) string {
	if text == nil {
		return ""
	}
	return *text
}
