package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"time"
)

var errNoChrome = errors.New("no Chrome or Chromium was found on this machine; set CHROME_BIN to one")

// findChrome answers the Chrome to check a page in: CHROME_BIN, one on PATH, the
// usual macOS places, or the newest a Playwright install left behind.
func findChrome() (string, error) {
	if chosen := os.Getenv("CHROME_BIN"); chosen != "" {
		if _, err := exec.LookPath(chosen); err != nil {
			return "", fmt.Errorf("CHROME_BIN: %w", err)
		}
		return chosen, nil
	}
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "chrome"} {
		if path, err := exec.LookPath(name); err == nil {
			return path, nil
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	patterns := []string{
		filepath.Join(home, ".cache/ms-playwright/chromium-*/chrome-linux*/chrome"),
		filepath.Join(home, ".cache/ms-playwright/chromium_headless_shell-*/chrome-*/*headless*shell"),
	}
	if runtime.GOOS == "darwin" {
		patterns = append([]string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
			filepath.Join(home, "Applications/Google Chrome.app/Contents/MacOS/Google Chrome"),
		}, filepath.Join(home, "Library/Caches/ms-playwright/chromium-*/chrome-mac*/*.app/Contents/MacOS/*"))
	}
	for _, pattern := range patterns {
		found, err := filepath.Glob(pattern)
		if err != nil {
			return "", err
		}
		if len(found) > 0 {
			slices.Sort(found)
			return found[len(found)-1], nil
		}
	}
	return "", errNoChrome
}

// browserPage is one headless page driven over Chrome's DevTools protocol, on a
// pipe rather than a port so nothing else can reach it.
type browserPage struct {
	command   *exec.Cmd
	commands  io.WriteCloser
	profile   string
	sessionID string
	stderr    *bytes.Buffer

	lock    sync.Mutex
	next    int
	waiting map[int]chan devToolsMessage
	loaded  chan struct{}
	ended   chan struct{}
	faults  []string
}

type devToolsMessage struct {
	ID     int             `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func openBrowserPage(ctx context.Context) (*browserPage, error) {
	chrome, err := findChrome()
	if err != nil {
		return nil, err
	}
	profile, err := os.MkdirTemp("", "bridge-viewer-chrome-")
	if err != nil {
		return nil, err
	}
	chromeReads, commands, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	answers, chromeWrites, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	page := &browserPage{
		profile: profile, commands: commands, stderr: &bytes.Buffer{},
		waiting: map[int]chan devToolsMessage{}, loaded: make(chan struct{}, 1), ended: make(chan struct{}),
	}
	arguments := []string{
		"--headless=new", "--remote-debugging-pipe", "--user-data-dir=" + profile, "--no-first-run", "--no-default-browser-check",
		"--hide-scrollbars", "--mute-audio", "--disable-background-timer-throttling", "--disable-renderer-backgrounding",
		// Draws 3D on the processor where the machine has no graphics card.
		"--enable-unsafe-swiftshader", "--ignore-gpu-blocklist",
	}
	if os.Geteuid() == 0 {
		// Chrome refuses to start its sandbox as root, which is what a container runs as.
		arguments = append(arguments, "--no-sandbox")
	}
	page.command = exec.CommandContext(ctx, chrome, append(arguments, "about:blank")...)
	page.command.Stderr = page.stderr
	// Chrome reads commands from descriptor 3 and answers on 4.
	page.command.ExtraFiles = []*os.File{chromeReads, chromeWrites}
	if err := page.command.Start(); err != nil {
		os.RemoveAll(profile)
		return nil, err
	}
	chromeReads.Close()
	chromeWrites.Close()
	go page.listen(answers)
	if err := page.attach(ctx); err != nil {
		page.close()
		return nil, fmt.Errorf("Chrome did not start: %w\n%s", err, lastLines(page.stderr.String(), 6))
	}
	return page, nil
}

func lastLines(text string, count int) string {
	lines := bytes.Split(bytes.TrimSpace([]byte(text)), []byte("\n"))
	return string(bytes.Join(lines[max(0, len(lines)-count):], []byte("\n")))
}

func (page *browserPage) listen(answers io.ReadCloser) {
	defer answers.Close()
	defer close(page.ended)
	reader := bufio.NewReaderSize(answers, 1<<20)
	for {
		written, err := reader.ReadBytes(0)
		if err != nil {
			return
		}
		var message devToolsMessage
		if err := json.Unmarshal(written[:len(written)-1], &message); err != nil {
			page.addFault("Chrome sent something unreadable: " + err.Error())
			continue
		}
		if message.ID != 0 {
			page.lock.Lock()
			answer := page.waiting[message.ID]
			delete(page.waiting, message.ID)
			page.lock.Unlock()
			if answer != nil {
				answer <- message
			}
			continue
		}
		page.onEvent(message)
	}
}

func (page *browserPage) addFault(fault string) {
	page.lock.Lock()
	defer page.lock.Unlock()
	if !slices.Contains(page.faults, fault) {
		page.faults = append(page.faults, fault)
	}
}

func (page *browserPage) onEvent(message devToolsMessage) {
	switch message.Method {
	case "Page.loadEventFired":
		select {
		case page.loaded <- struct{}{}:
		default:
		}
	case "Runtime.exceptionThrown":
		var thrown struct {
			ExceptionDetails exceptionDetails `json:"exceptionDetails"`
		}
		if json.Unmarshal(message.Params, &thrown) == nil {
			page.addFault("error on the page: " + thrown.ExceptionDetails.String())
		}
	case "Runtime.consoleAPICalled":
		var called struct {
			Type string `json:"type"`
			Args []struct {
				Value       any    `json:"value"`
				Description string `json:"description"`
			} `json:"args"`
		}
		if json.Unmarshal(message.Params, &called) != nil || called.Type != "error" {
			return
		}
		words := "console error:"
		for _, argument := range called.Args {
			if argument.Value != nil {
				words += fmt.Sprintf(" %v", argument.Value)
			} else {
				words += " " + argument.Description
			}
		}
		page.addFault(words)
	case "Log.entryAdded":
		var added struct {
			Entry struct {
				Level string `json:"level"`
				Text  string `json:"text"`
				URL   string `json:"url"`
			} `json:"entry"`
		}
		if json.Unmarshal(message.Params, &added) == nil && added.Entry.Level == "error" {
			page.addFault("browser error: " + added.Entry.Text + " " + added.Entry.URL)
		}
	}
}

type exceptionDetails struct {
	Text      string `json:"text"`
	Exception struct {
		Description string `json:"description"`
		Value       any    `json:"value"`
	} `json:"exception"`
}

func (details exceptionDetails) String() string {
	if details.Exception.Description != "" {
		return details.Exception.Description
	}
	if details.Exception.Value != nil {
		return fmt.Sprintf("%s %v", details.Text, details.Exception.Value)
	}
	return details.Text
}

// call sends one DevTools command and reads its answer into result, when given.
func (page *browserPage) call(ctx context.Context, method string, params any, result any) error {
	page.lock.Lock()
	page.next++
	id := page.next
	answer := make(chan devToolsMessage, 1)
	page.waiting[id] = answer
	command := map[string]any{"id": id, "method": method, "params": params}
	if page.sessionID != "" {
		command["sessionId"] = page.sessionID
	}
	written, err := json.Marshal(command)
	if err == nil {
		_, err = page.commands.Write(append(written, 0))
	}
	page.lock.Unlock()
	if err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	select {
	case <-ctx.Done():
		return fmt.Errorf("%s: %w", method, context.Cause(ctx))
	case <-page.ended:
		return fmt.Errorf("%s: Chrome closed before answering", method)
	case message := <-answer:
		if message.Error != nil {
			return fmt.Errorf("%s: %s", method, message.Error.Message)
		}
		if result == nil {
			return nil
		}
		return json.Unmarshal(message.Result, result)
	}
}

func (page *browserPage) attach(ctx context.Context) error {
	var targets struct {
		TargetInfos []struct {
			TargetID string `json:"targetId"`
			Type     string `json:"type"`
		} `json:"targetInfos"`
	}
	target := ""
	for target == "" {
		if err := page.call(ctx, "Target.getTargets", map[string]any{}, &targets); err != nil {
			return err
		}
		for _, info := range targets.TargetInfos {
			if info.Type == "page" {
				target = info.TargetID
			}
		}
		if target == "" {
			select {
			case <-ctx.Done():
				return context.Cause(ctx)
			case <-time.After(20 * time.Millisecond):
			}
		}
	}
	var attached struct {
		SessionID string `json:"sessionId"`
	}
	if err := page.call(ctx, "Target.attachToTarget", map[string]any{"targetId": target, "flatten": true}, &attached); err != nil {
		return err
	}
	page.sessionID = attached.SessionID
	for _, domain := range []string{"Page.enable", "Runtime.enable", "Log.enable"} {
		if err := page.call(ctx, domain, map[string]any{}, nil); err != nil {
			return err
		}
	}
	return nil
}

func (page *browserPage) resize(ctx context.Context, width, height int, phone bool) error {
	if err := page.call(ctx, "Emulation.setTouchEmulationEnabled", map[string]any{"enabled": phone}, nil); err != nil {
		return err
	}
	return page.call(ctx, "Emulation.setDeviceMetricsOverride", map[string]any{"width": width, "height": height, "deviceScaleFactor": 1, "mobile": phone}, nil)
}

func (page *browserPage) open(ctx context.Context, address string) error {
	var opened struct {
		ErrorText string `json:"errorText"`
	}
	if err := page.call(ctx, "Page.navigate", map[string]any{"url": address}, &opened); err != nil {
		return err
	}
	if opened.ErrorText != "" {
		return fmt.Errorf("%s: %s", address, opened.ErrorText)
	}
	select {
	case <-page.loaded:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("opening the page: %w", context.Cause(ctx))
	}
}

// evaluate runs JavaScript, waits for its promise, and reads its value into result.
func (page *browserPage) evaluate(ctx context.Context, expression string, result any) error {
	var evaluated struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		ExceptionDetails *exceptionDetails `json:"exceptionDetails"`
	}
	err := page.call(ctx, "Runtime.evaluate", map[string]any{"expression": expression, "awaitPromise": true, "returnByValue": true}, &evaluated)
	if err != nil {
		return err
	}
	if evaluated.ExceptionDetails != nil {
		return errors.New(evaluated.ExceptionDetails.String())
	}
	if result == nil || len(evaluated.Result.Value) == 0 {
		return nil
	}
	return json.Unmarshal(evaluated.Result.Value, result)
}

func (page *browserPage) screenshot(ctx context.Context) ([]byte, error) {
	var taken struct {
		Data []byte `json:"data"`
	}
	err := page.call(ctx, "Page.captureScreenshot", map[string]any{"format": "png"}, &taken)
	return taken.Data, err
}

func (page *browserPage) close() {
	page.commands.Close()
	if page.command.Process != nil {
		page.command.Process.Kill()
	}
	// Killed on purpose, so how it ended says nothing.
	_ = page.command.Wait()
	os.RemoveAll(page.profile)
}
