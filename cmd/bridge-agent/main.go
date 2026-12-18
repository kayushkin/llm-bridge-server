// bridge-agent delegates a single prompt to a fresh llm-bridge session that
// runs with an explicitly chosen MCP bundle, waits for the turn to finish, and
// prints the agent's final text on stdout.
//
// It exists because MCP servers are a per-process cost. Claude Code spawns
// every configured stdio MCP server at session start whether or not the
// session ever calls one, and the browser MCPs (playwright, chrome-devtools)
// cost ~890MB per session. Sessions therefore run with NO MCP servers by
// default; a session that genuinely needs one shells out to this CLI, which
// spawns a separate short-lived session carrying only the requested bundle.
//
// A Claude Code Task() subagent cannot do this job: it runs in-process inside
// its parent and shares the parent's MCP connections, so it has no process of
// its own to attach a different MCP config to. The delegate has to be a real
// bridge session, which is what this CLI creates.
//
// The bundle is a plain Claude Code MCP config file under ~/.claude/mcp/.
// It reaches the harness through CreateSessionRequest.HarnessConfig, which
// llm-bridge-server merges verbatim into the harness start params; the
// claudecode harness turns mcp_config/strict_mcp_config into --mcp-config and
// --strict-mcp-config. The server never has to understand the bundle.
//
// llm-bridge-server answers every session route with 401 to a caller with no
// credential, so the CLI must say who it is, in one of two ways:
//
//   - LLMBRIDGE_SERVICE_TOKEN in the environment, as the scheduler's binaries
//     do: the CLI is then the internal service, and --principal, if given, is
//     sent as X-Principal-Id so the delegate belongs to that person. The server
//     strips this token from every harness child, so an agent session never has
//     it.
//   - LLM_BRIDGE_SESSION_POSTING_TOKEN, which the server gives every local and
//     runner harness child: the CLI is then the agent of that session, and the
//     server creates the delegate under that session, as that session's
//     principal, and lets the CLI reach only its own delegates. This is how an
//     agent session runs the CLI. --principal is then optional, and one that is
//     not the session's principal is refused by the server.
//
// With neither, the CLI stops before it calls the server, rather than guess
// whose delegate it is starting.
//
// When the bundle runs the Playwright MCP, the delegate's browser is recorded
// and each video shared into the chat of the session that ran this command
// (browser_video.go); -record-browser-video=false turns that off.
//
//	bridge-agent --mcp browser "open the board and screenshot it"
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/textutil"
	"github.com/kayushkin/llm-bridge/msg"
)

const (
	defaultServer  = "http://localhost:8160"
	defaultTimeout = 15 * time.Minute

	// serviceTokenEnvironmentVariable and serviceTokenHeader are the names
	// llm-bridge-server's internal/config and internal/server read.
	serviceTokenEnvironmentVariable = "LLMBRIDGE_SERVICE_TOKEN"
	serviceTokenHeader              = "X-LLM-Bridge-Service-Token"
	principalIDHeader               = "X-Principal-Id"

	// sessionPostingTokenEnvironmentVariable is the token llm-bridge-server
	// gives a harness child to act for its own session.
	sessionPostingTokenEnvironmentVariable = "LLM_BRIDGE_SESSION_POSTING_TOKEN"
)

// bundleDir holds Claude Code MCP config files, one per bundle. The "none"
// bundle is an empty mcpServers map: combined with strict_mcp_config it is how
// a session is spawned with no MCP servers at all.
func bundleDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		fatal("cannot resolve home directory: %v", err)
	}
	return filepath.Join(home, ".claude", "mcp")
}

func main() {
	var (
		bundle      = flag.String("mcp", "none", "MCP bundle to load — a config file name under ~/.claude/mcp (e.g. browser). \"none\" spawns with no MCP servers.")
		server      = flag.String("server", envOr("LLMBRIDGE_SERVER", defaultServer), "llm-bridge-server base URL")
		harness     = flag.String("harness", "", "harness to run the delegate on (defaults to the named instance or the server default)")
		instance    = flag.String("instance", os.Getenv("LLMBRIDGE_INSTANCE"), "harness instance id (defaults to the server's default instance)")
		needs       = flag.String("needs", "", "comma-separated needs the delegate's machine must meet, e.g. rust,gpu; with -instance empty the server places every delegate, and with needs it picks a machine that meets them. GET /placement-needs lists them")
		manager     = flag.String("manager-session", os.Getenv("LLM_BRIDGE_SESSION_ID"), "bridge session id the delegate sits under in the session tree (defaults to the session this command runs in)")
		purpose     = flag.String("purpose", msg.PurposeDelegate, "session purpose — a registered slug, not a description of the task (see -list-purposes)")
		timeout     = flag.Duration("timeout", defaultTimeout, "give up if the turn has not finished within this duration")
		rawJSON     = flag.Bool("json", false, "print the full result event as JSON instead of just its text")
		computerUse = flag.Bool("computer-use", false, "give the delegate its runner machine's computer-use tool (mcp__llm-bridge-computer-use__computer); the instance must be on a runner machine whose owner switched computer use on")
		keep        = flag.Bool("keep", false, "leave the delegate session running instead of stopping it after the result")
		recordVideo = flag.Bool("record-browser-video", true, "when the bundle runs the Playwright MCP and the delegate runs on this session's machine, record its browser and share each video into this session's chat")
		principal   = flag.String("principal", "", "principal-store id (principal_000001) the delegate session belongs to. With "+serviceTokenEnvironmentVariable+" it is sent as the principal the service acts for; with "+sessionPostingTokenEnvironmentVariable+" the delegate runs as this session's principal, and naming another is refused")

		listPurposes = flag.Bool("list-purposes", false, "print the registered session purposes and exit")
	)
	// Declared apart from the block above so gofmt leaves its alignment alone.
	placeByFirstMessage := flag.Bool("place-by-first-message", false, "let the server choose the delegate's machine from the prompt: a model reads it for its needs, and work that needs nothing only this server's machine has goes to the runner machine with the most free memory. Needs -instance and -needs empty, and records no browser video")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: bridge-agent [flags] <prompt>\n\n"+
			"Runs <prompt> in a fresh llm-bridge session loaded with the named MCP bundle,\n"+
			"prints the final text, and stops the session. Reads the prompt from stdin if\n"+
			"no positional argument is given.\n\nflags:\n")
		flag.PrintDefaults()
	}
	flag.Parse()

	if *listPurposes {
		for _, p := range msg.KnownPurposes() {
			if p.SupersededBy != "" {
				continue
			}
			fmt.Printf("%-20s %-12s %s\n", p.Name, p.Type, p.Summary)
		}
		return
	}

	// Purpose is a slug from a known list, and this flag is where that stopped
	// being true. Its old help text — "session purpose recorded on the session
	// row" — read as an invitation to describe the task, so callers wrote
	// "browser verification + A/B perf" and "waitwell-dmv-api-recon"
	// into a column meant for grouping and filtering. Every unregistered
	// purpose in the sessions table came through here.
	//
	// What the run is *about* belongs in the prompt, which already becomes the
	// session's display name. Purpose says what kind of session it is, and for
	// anything bridge-agent starts that is "delegate".
	if _, known := msg.LookupPurpose(*purpose); !known {
		fatal("unknown purpose %q — purpose is a category, not a description of the task.\n"+
			"Run bridge-agent -list-purposes to see the registered slugs, or leave the flag unset for %q.\n"+
			"To add a new one, add it to msg/purpose.go in the llm-bridge repo.",
			*purpose, msg.PurposeDelegate)
	}

	prompt := strings.TrimSpace(strings.Join(flag.Args(), " "))
	if prompt == "" {
		piped, err := io.ReadAll(os.Stdin)
		if err != nil {
			fatal("read prompt from stdin: %v", err)
		}
		prompt = strings.TrimSpace(string(piped))
	}
	if prompt == "" {
		flag.Usage()
		os.Exit(2)
	}

	// Named MCP bundles and computer use require Claude Code's launcher.
	// Otherwise let the server resolve the instance or apply its default.
	if *harness == "" && *instance == "" && (*bundle != "none" || *computerUse) {
		*harness = string(msg.HarnessClaudeCode)
	}
	harnessConfig, err := loadBundle(*bundle)
	if err == nil && *computerUse {
		harnessConfig["computer_use"] = true
	}
	if err != nil {
		fatal("%v", err)
	}

	placementNeeds := parsePlacementNeeds(*needs)
	if len(placementNeeds) > 0 && *instance != "" {
		fatal("-needs lets the server pick the machine, so -instance (or LLMBRIDGE_INSTANCE) must be empty; it is %q", *instance)
	}
	if *placeByFirstMessage && (len(placementNeeds) > 0 || *instance != "") {
		fatal("-place-by-first-message lets the server pick the machine from the prompt, so -needs and -instance (or LLMBRIDGE_INSTANCE) must be empty")
	}
	settings := delegateSessionSettings{harness: *harness, instance: *instance, managerSessionID: *manager, purpose: *purpose,
		placementNeeds: placementNeeds, placeByFirstMessage: *placeByFirstMessage}

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	ctx, cancelTimeout := context.WithTimeout(ctx, *timeout)
	defer cancelTimeout()

	agent, err := authenticatedDelegate(strings.TrimRight(*server, "/"), os.Getenv(serviceTokenEnvironmentVariable), os.Getenv(sessionPostingTokenEnvironmentVariable), *principal)
	if err != nil {
		fatal("%v", err)
	}

	// A recorded delegate is created without starting, so the machine the
	// server put it on can be checked before its browser is pointed at a
	// config file on this one; the send below starts it.
	videoDirectory := ""
	recordedHarnessConfig := harnessConfig
	// Recording needs the delegate's machine before the prompt is sent, and
	// a delegate placed by its prompt has none until then.
	if *recordVideo && !settings.placeByFirstMessage {
		videoDirectory, recordedHarnessConfig, err = withBrowserVideoRecording(harnessConfig)
		if err != nil {
			fatal("%v", err)
		}
	}
	// A delegate placed by its prompt starts at the send, once its machine
	// is chosen.
	sessionID, err := agent.createSession(ctx, settings, prompt, recordedHarnessConfig, videoDirectory == "" && !settings.placeByFirstMessage)
	if err != nil {
		fatal("create delegate session: %v", err)
	}
	if videoDirectory != "" {
		sameMachine, reason, err := agent.delegateSharesThisMachine(ctx, sessionID, os.Getenv("LLM_BRIDGE_SESSION_ID"))
		if err != nil {
			agent.stop(sessionID)
			fatal("%v", err)
		}
		if sameMachine {
			prompt += closeTheBrowserBeforeAnswering
		} else {
			fmt.Fprintf(os.Stderr, "[bridge-agent] not recording the browser: %s; starting session %s again without recording\n", reason, sessionID)
			agent.stop(sessionID)
			if err := os.RemoveAll(videoDirectory); err != nil {
				fatal("remove the unused browser video folder: %v", err)
			}
			videoDirectory = ""
			sessionID, err = agent.createSession(ctx, settings, prompt, harnessConfig, true)
			if err != nil {
				fatal("create delegate session: %v", err)
			}
		}
	}
	fmt.Fprintf(os.Stderr, "[bridge-agent] session %s (mcp=%s)\n", sessionID, *bundle)

	// Subscribe before sending so the result cannot land in the gap between
	// the send returning and the stream opening.
	events, closeStream, err := agent.subscribe(ctx, sessionID)
	if err != nil {
		agent.stop(sessionID)
		fatal("subscribe to session events: %v", err)
	}
	defer closeStream()

	if err := agent.send(ctx, sessionID, prompt); err != nil {
		agent.stop(sessionID)
		fatal("send prompt: %v", err)
	}

	result, err := waitForResult(ctx, events)
	if !*keep {
		agent.stop(sessionID)
	}
	if err != nil {
		fatal("%v", err)
	}

	if *rawJSON {
		out, _ := json.MarshalIndent(result, "", "  ")
		fmt.Println(string(out))
	} else {
		fmt.Println(result.Text)
	}
	if videoDirectory != "" {
		if err := shareBrowserVideosIntoThisSession(videoDirectory); err != nil {
			fatal("%v", err)
		}
	}
	if result.IsError {
		os.Exit(1)
	}
}

// loadBundle returns the HarnessConfig that pins the delegate to exactly the
// MCP servers in the named bundle. strict_mcp_config makes the harness ignore
// every other MCP configuration source (user scope, project scope), so the
// bundle is the whole truth about what the delegate can reach.
//
// mcp_config carries the bundle's JSON itself, not its path: Claude Code's
// --mcp-config takes either, and a path on this host means nothing to a
// session on a runner machine, where Claude Code stopped with "MCP config
// file not found: /home/kayushkincom/.claude/mcp/none.json"
// (br_1792016058819150718, 2026-10-14).
func loadBundle(name string) (map[string]any, error) {
	path := filepath.Join(bundleDir(), name+".json")
	content, err := os.ReadFile(path)
	if err != nil {
		available, _ := filepath.Glob(filepath.Join(bundleDir(), "*.json"))
		for i, a := range available {
			available[i] = strings.TrimSuffix(filepath.Base(a), ".json")
		}
		return nil, fmt.Errorf("no MCP bundle %q at %s (available: %s): %w",
			name, path, strings.Join(available, ", "), err)
	}
	var bundle struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(content, &bundle); err != nil || bundle.MCPServers == nil {
		return nil, fmt.Errorf("MCP bundle %s is not a Claude Code MCP config with an mcpServers object (%v)", path, err)
	}
	return map[string]any{
		"mcp_config":        string(content),
		"strict_mcp_config": true,
	}, nil
}

type delegate struct {
	client *http.Client
	server string
	// serviceToken, when set, goes on every request as the internal service's
	// credential, and actingPrincipalID with it.
	serviceToken      string
	actingPrincipalID string
	// sessionPostingToken, when serviceToken is empty, goes on every request as
	// "Authorization: Bearer": the CLI is then the agent of the session that
	// token belongs to. requestedPrincipalID is sent in the create body, so the
	// server refuses it when it is not that session's principal.
	sessionPostingToken  string
	requestedPrincipalID string
}

// authenticatedDelegate returns a delegate that every server route it calls
// will accept: the service token when the environment holds one, otherwise
// the session posting token. It fails when it has neither, so a missing
// credential is reported before a session is attempted.
func authenticatedDelegate(server, serviceToken, sessionPostingToken, principalID string) (*delegate, error) {
	if serviceToken != "" {
		return &delegate{client: &http.Client{}, server: server, serviceToken: serviceToken, actingPrincipalID: principalID}, nil
	}
	if sessionPostingToken != "" {
		return &delegate{client: &http.Client{}, server: server, sessionPostingToken: sessionPostingToken, requestedPrincipalID: principalID}, nil
	}
	return nil, fmt.Errorf("no credential for llm-bridge-server: run this inside a bridge session, which sets %s, or set %s when running as an internal service",
		sessionPostingTokenEnvironmentVariable, serviceTokenEnvironmentVariable)
}

// do sends a request to the server with the delegate's credential on it.
func (d *delegate) do(req *http.Request) (*http.Response, error) {
	if d.serviceToken != "" {
		req.Header.Set(serviceTokenHeader, d.serviceToken)
		if d.actingPrincipalID != "" {
			req.Header.Set(principalIDHeader, d.actingPrincipalID)
		}
	} else {
		req.Header.Set("Authorization", "Bearer "+d.sessionPostingToken)
	}
	return d.client.Do(req)
}

// delegateSessionSettings is what the flags say about the delegate session
// itself.
type delegateSessionSettings struct {
	harness, instance, managerSessionID, purpose string
	placementNeeds                               []msg.PlacementNeed
	placeByFirstMessage                          bool
}

// parsePlacementNeeds splits -needs; the server checks each against its
// vocabulary and names any it does not know.
func parsePlacementNeeds(flagValue string) []msg.PlacementNeed {
	var needs []msg.PlacementNeed
	for _, need := range strings.Split(flagValue, ",") {
		if need = strings.TrimSpace(need); need != "" {
			needs = append(needs, msg.PlacementNeed(need))
		}
	}
	return needs
}

func (d *delegate) createSession(ctx context.Context, settings delegateSessionSettings, prompt string, harnessConfig map[string]any, autoStart bool) (string, error) {
	cfg, err := json.Marshal(harnessConfig)
	if err != nil {
		return "", fmt.Errorf("marshal harness config: %w", err)
	}
	body, err := json.Marshal(msg.CreateSessionRequest{
		Harness:             msg.Harness(settings.harness),
		InstanceID:          settings.instance,
		PlacementNeeds:      settings.placementNeeds,
		PlaceByFirstMessage: settings.placeByFirstMessage,
		ManagerSessionID:    settings.managerSessionID,
		DisplayName:         displayName(prompt),
		Type:                msg.SessionTypeAutonomous,
		Purpose:             settings.purpose,
		Origin:              "bridge-agent",
		AutoStart:           autoStart,
		HarnessConfig:       cfg,
		PrincipalID:         d.requestedPrincipalID,
	})
	if err != nil {
		return "", err
	}

	resp, err := d.post(ctx, "/sessions", body)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return "", httpError(resp)
	}

	var created struct {
		SessionID string `json:"session_id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil {
		return "", fmt.Errorf("decode create response: %w", err)
	}
	if created.SessionID == "" {
		return "", fmt.Errorf("server returned no session_id")
	}
	return created.SessionID, nil
}

// escapePathSegment percent-encodes a session id so it occupies exactly one
// path segment on the wire.
//
// The id is llm-bridge-server's, not this process's: createSession reads it
// out of the create answer's session_id field and every call below aims at it.
// Concatenated raw, an id carrying "/", "?" or "#" addresses a different
// endpoint than the one asked for, and does so silently — net/http drops a
// fragment and everything after it before the request leaves, and the server
// routes on the path alone, so the wrong request gets an ordinary answer.
// stop is the sharpest of the three: a stop aimed at the wrong endpoint
// leaves the delegate session running.
//
// PathEscape is a no-op for every well-formed session id, so no legitimate
// call changes.
func escapePathSegment(segment string) string {
	return url.PathEscape(segment)
}

func (d *delegate) send(ctx context.Context, sessionID, prompt string) error {
	body, err := json.Marshal(msg.SendMessageRequest{Message: prompt})
	if err != nil {
		return err
	}
	resp, err := d.post(ctx, "/sessions/"+escapePathSegment(sessionID)+"/send", body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return httpError(resp)
	}
	return nil
}

// stop tears the delegate down. llm-bridge-server also reaps delegate sessions
// on their first result, but this makes the teardown synchronous with the CLI
// exiting so the MCP servers are gone by the time the caller reads stdout.
// A stop the server could not be reached for, or refused, is a warning on
// stderr: the CLI is exiting either way, and the delegate may still be running.
func (d *delegate) stop(sessionID string) {
	if err := d.requestStop(sessionID); err != nil {
		fmt.Fprintf(os.Stderr, "[bridge-agent] warning: stop session %s: %v\n", sessionID, err)
	}
}

// requestStop asks llm-bridge-server to stop the session and returns an error
// when the request fails or the server answers with anything but 2xx — a 404
// or 403 means the delegate was not stopped.
func (d *delegate) requestStop(sessionID string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	resp, err := d.post(ctx, "/sessions/"+escapePathSegment(sessionID)+"/stop", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return httpError(resp)
	}
	return nil
}

// subscribe opens the SSE event stream and decodes each frame into a msg.Event.
func (d *delegate) subscribe(ctx context.Context, sessionID string) (<-chan msg.Event, func(), error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.server+"/sessions/"+escapePathSegment(sessionID)+"/events", nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Accept", "text/event-stream")

	resp, err := d.do(req)
	if err != nil {
		return nil, nil, err
	}
	if resp.StatusCode >= 300 {
		defer resp.Body.Close()
		return nil, nil, httpError(resp)
	}

	events := make(chan msg.Event)
	go func() {
		defer close(events)
		defer resp.Body.Close()
		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
		for scanner.Scan() {
			payload, ok := strings.CutPrefix(scanner.Text(), "data:")
			if !ok {
				continue
			}
			var ev msg.Event
			if err := json.Unmarshal([]byte(strings.TrimSpace(payload)), &ev); err != nil {
				continue
			}
			select {
			case events <- ev:
			case <-ctx.Done():
				return
			}
		}
	}()
	return events, func() { resp.Body.Close() }, nil
}

// waitForResult consumes the stream until the turn produces its result. An
// error event or the session dropping into a terminal state ends the wait too,
// so a delegate that dies never hangs the caller until the timeout.
func waitForResult(ctx context.Context, events <-chan msg.Event) (*msg.ResultEvent, error) {
	for {
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("timed out waiting for the delegate's result: %w", ctx.Err())
		case ev, open := <-events:
			if !open {
				return nil, fmt.Errorf("event stream closed before the delegate produced a result")
			}
			switch ev.Type {
			case msg.EventResult:
				if ev.Result == nil {
					return nil, fmt.Errorf("server sent a result event with no result payload")
				}
				return ev.Result, nil
			case msg.EventError:
				return nil, fmt.Errorf("delegate failed: %s", errorText(ev))
			}
		}
	}
}

func errorText(ev msg.Event) string {
	if ev.Error != nil && ev.Error.Message != "" {
		return ev.Error.Message
	}
	return "harness reported an error with no message"
}

func displayName(prompt string) string {
	const maxRunes = 80
	name := strings.Join(strings.Fields(prompt), " ")
	if truncated := textutil.TruncateToRuneLimit(name, maxRunes); truncated != name {
		name = truncated + "…"
	}
	return "delegate: " + name
}

func (d *delegate) post(ctx context.Context, path string, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.server+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	return d.do(req)
}

func httpError(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(body)))
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func fatal(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "bridge-agent: "+format+"\n", args...)
	os.Exit(1)
}
