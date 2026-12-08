package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/access/requestcaller"
	"github.com/kayushkin/llm-bridge-server/internal/access/signin"
	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge/msg"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

const (
	// makeLinkCommandName names the command in its settings errors.
	makeLinkCommandName = "sign-in-store make-link"
	// makeLinkVariablePrefix opens every variable make-link reads, and every
	// one its settings file may set. The command owns it, so a set variable
	// under it that nothing declares is refused as a misspelling.
	makeLinkVariablePrefix       = "SIGN_IN_STORE_MAKE_LINK_"
	makeLinkSettingsFileVariable = makeLinkVariablePrefix + "SETTINGS_FILE"

	settingSettingsFile        = "settings_file"
	settingBridgeURL           = "bridge_url"
	settingBridgeTokenFile     = "bridge_token_file"
	settingBridgeAdministrator = "bridge_administrator_principal_id"

	// bridgeSignInLinksPath is POST /sign-in-links behind the bridge's
	// /sign-in/ prefix.
	bridgeSignInLinksPath = "/sign-in/sign-in-links"
	bridgeCallTimeout     = 30 * time.Second
	// bridgeAnswerLimit is far above any link's answer.
	bridgeAnswerLimit = 1 << 20

	// madeThroughBridgeNote opens the line written to standard error. The
	// consolidation landing reads it to check which store made a link.
	madeThroughBridgeNote = "made through llm-bridge-server"
)

// makeLinkSettingDefinitions declares every variable make-link reads, from
// the environment or from its settings file.
func makeLinkSettingDefinitions(homeDirectory string) []servicesettings.Definition {
	text := msg.ServiceSettingValueTypeString
	return []servicesettings.Definition{
		{Key: settingSettingsFile, EnvironmentVariable: makeLinkSettingsFileVariable, Kind: msg.ServiceSettingKindPath, ValueType: text,
			Default:     filepath.Join(homeDirectory, ".config", "sign-in-store", "make-link.env"),
			Description: "A host-local file of " + makeLinkVariablePrefix + " lines read beside the environment, because make-link runs from a login shell (sudo -iu) that has none of the bridge unit's environment. Read, never sourced; it must be readable and writable by its owner alone, since it says where the service token is sent."},
		{Key: settingBridgeURL, EnvironmentVariable: makeLinkVariablePrefix + "BRIDGE_URL", Kind: msg.ServiceSettingKindWiring, ValueType: text,
			Description: "llm-bridge-server's address. make-link asks its POST /sign-in/sign-in-links for the link. https, or http to a loopback address only, since the service token travels with the call."},
		{Key: settingBridgeTokenFile, EnvironmentVariable: makeLinkVariablePrefix + "BRIDGE_TOKEN_FILE", Kind: msg.ServiceSettingKindPath, ValueType: text,
			Description: "A file, readable by its owner alone, whose " + config.ServiceTokenEnvironmentVariable + "= line make-link presents to the bridge."},
		{Key: settingBridgeAdministrator, EnvironmentVariable: makeLinkVariablePrefix + "BRIDGE_ADMINISTRATOR_PRINCIPAL_ID", Kind: msg.ServiceSettingKindWiring, ValueType: text,
			Description: "The administrator the bridge records as having made the link (X-Principal-Id)."},
	}
}

func newMakeLinkSettingsRegistry(environment servicesettings.Environment, homeDirectory string) (*servicesettings.Registry, error) {
	return servicesettings.New(makeLinkCommandName, []string{makeLinkVariablePrefix}, makeLinkSettingDefinitions(homeDirectory), environment)
}

// makeLinkSettings reads make-link's settings: the process environment and
// the lines of its settings file. The file may set only make-link's own
// variables, none that the environment sets too. A missing file sets nothing.
func makeLinkSettings(process servicesettings.Environment, homeDirectory string) (*servicesettings.Registry, string, error) {
	fromEnvironment, err := newMakeLinkSettingsRegistry(process, homeDirectory)
	if err != nil {
		return nil, "", err
	}
	settingsFile := fromEnvironment.String(settingSettingsFile)
	fileVariables, err := readMakeLinkSettingsFile(settingsFile)
	if err != nil {
		return nil, "", err
	}
	if len(fileVariables) == 0 {
		return fromEnvironment, settingsFile, nil
	}
	merged := map[string]string{}
	for _, name := range process.Names() {
		if value, ok := process.Lookup(name); ok {
			merged[name] = value
		}
	}
	for name, value := range fileVariables {
		if _, alsoSet := merged[name]; alsoSet {
			return nil, "", fmt.Errorf("%s sets %s, which the environment sets too; set it in one place", settingsFile, name)
		}
		merged[name] = value
	}
	settings, err := newMakeLinkSettingsRegistry(servicesettings.MapEnvironment(merged), homeDirectory)
	return settings, settingsFile, err
}

// readMakeLinkSettingsFile reads KEY=value lines, skipping blank lines and
// lines that start with #.
func readMakeLinkSettingsFile(path string) (map[string]string, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("make-link settings file: %w", err)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("make-link settings file %s is mode %o; it must be readable and writable by its owner alone, since it says where the service token goes", path, info.Mode().Perm())
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("make-link settings file: %w", err)
	}
	variables := map[string]string{}
	for number, line := range strings.Split(string(content), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, value, found := strings.Cut(line, "=")
		if !found {
			return nil, fmt.Errorf("%s line %d is not KEY=value", path, number+1)
		}
		if !strings.HasPrefix(name, makeLinkVariablePrefix) || name == makeLinkSettingsFileVariable {
			return nil, fmt.Errorf("%s line %d sets %s; the file holds only make-link's own %s settings", path, number+1, name, makeLinkVariablePrefix)
		}
		if _, twice := variables[name]; twice {
			return nil, fmt.Errorf("%s sets %s twice", path, name)
		}
		variables[name] = value
	}
	return variables, nil
}

// makeLinkBridge is where make-link asks for a link, and with what.
type makeLinkBridge struct {
	baseURL                  string
	serviceToken             string
	administratorPrincipalID string
}

// makeLinkBridgeFromSettings needs all three bridge settings: make-link has
// no other way to make a link.
func makeLinkBridgeFromSettings(settings *servicesettings.Registry, settingsFile string) (makeLinkBridge, error) {
	baseURL := strings.TrimRight(settings.String(settingBridgeURL), "/")
	tokenFile := settings.String(settingBridgeTokenFile)
	administrator := settings.String(settingBridgeAdministrator)
	if baseURL == "" {
		return makeLinkBridge{}, fmt.Errorf("%sBRIDGE_URL is not set: make-link asks llm-bridge-server for the link, so %s (owner-only) or the environment must set it, with %sBRIDGE_TOKEN_FILE and %sBRIDGE_ADMINISTRATOR_PRINCIPAL_ID",
			makeLinkVariablePrefix, settingsFile, makeLinkVariablePrefix, makeLinkVariablePrefix)
	}
	if err := checkBridgeAddress(baseURL); err != nil {
		return makeLinkBridge{}, err
	}
	if tokenFile == "" {
		return makeLinkBridge{}, fmt.Errorf("%sBRIDGE_URL is set but %sBRIDGE_TOKEN_FILE is not", makeLinkVariablePrefix, makeLinkVariablePrefix)
	}
	if !strings.HasPrefix(administrator, "principal_") {
		return makeLinkBridge{}, fmt.Errorf("%sBRIDGE_ADMINISTRATOR_PRINCIPAL_ID is %q, not a principal id", makeLinkVariablePrefix, administrator)
	}
	token, err := readBridgeServiceTokenFile(tokenFile)
	if err != nil {
		return makeLinkBridge{}, err
	}
	return makeLinkBridge{baseURL: baseURL, serviceToken: token, administratorPrincipalID: administrator}, nil
}

// checkBridgeAddress allows https anywhere and http to a loopback address
// only: the service token travels with every call.
func checkBridgeAddress(address string) error {
	parsed, err := url.Parse(address)
	if err != nil || parsed.Host == "" {
		return fmt.Errorf("%sBRIDGE_URL %q is not an address", makeLinkVariablePrefix, address)
	}
	switch parsed.Scheme {
	case "https":
		return nil
	case "http":
		host := parsed.Hostname()
		if ip := net.ParseIP(host); host == "localhost" || (ip != nil && ip.IsLoopback()) {
			return nil
		}
		return fmt.Errorf("%sBRIDGE_URL %q sends the service token over plain http to a host that is not this one; use https", makeLinkVariablePrefix, address)
	default:
		return fmt.Errorf("%sBRIDGE_URL %q is neither http nor https", makeLinkVariablePrefix, address)
	}
}

// readBridgeServiceTokenFile answers the LLMBRIDGE_SERVICE_TOKEN line of path
// and nothing else of it. An error never carries the token.
func readBridgeServiceTokenFile(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("bridge service token file: %w", err)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("bridge service token file %s is mode %o; it must be readable by its owner alone", path, info.Mode().Perm())
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("bridge service token file: %w", err)
	}
	for _, line := range strings.Split(string(content), "\n") {
		if value, found := strings.CutPrefix(strings.TrimSpace(line), config.ServiceTokenEnvironmentVariable+"="); found {
			if value = strings.TrimSpace(value); value != "" {
				return value, nil
			}
		}
	}
	return "", fmt.Errorf("bridge service token file %s holds no %s line with a value", path, config.ServiceTokenEnvironmentVariable)
}

// bridgeClient follows no redirect: the service token is a header of our
// own, which Go's client would carry to wherever a redirect points.
var bridgeClient = &http.Client{
	Timeout:       bridgeCallTimeout,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// makeSignInLinkThroughBridge asks the bridge's POST /sign-in/sign-in-links
// for a link for principalID, as the configured administrator, and answers
// the link and its address. The bridge checks that the principal may sign in.
func makeSignInLinkThroughBridge(ctx context.Context, bridge makeLinkBridge, principalID string) (signin.SignInLink, string, error) {
	body, err := json.Marshal(signin.MakeSignInLinkRequest{PrincipalID: principalID})
	if err != nil {
		return signin.SignInLink{}, "", err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, bridge.baseURL+bridgeSignInLinksPath, bytes.NewReader(body))
	if err != nil {
		return signin.SignInLink{}, "", err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set(requestcaller.ServiceTokenHeader, bridge.serviceToken)
	request.Header.Set(requestcaller.PrincipalIdentityHeader, bridge.administratorPrincipalID)
	response, err := bridgeClient.Do(request)
	if err != nil {
		return signin.SignInLink{}, "", fmt.Errorf("llm-bridge-server at %s: %w", bridge.baseURL, err)
	}
	defer response.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(response.Body, bridgeAnswerLimit))
	if err != nil {
		return signin.SignInLink{}, "", fmt.Errorf("reading llm-bridge-server's answer: %w", err)
	}
	if response.StatusCode != http.StatusCreated {
		return signin.SignInLink{}, "", fmt.Errorf("llm-bridge-server at %s answered %d: %s", bridge.baseURL, response.StatusCode, strings.TrimSpace(string(answer)))
	}
	var made signin.MadeSignInLink
	if err := json.Unmarshal(answer, &made); err != nil {
		return signin.SignInLink{}, "", fmt.Errorf("llm-bridge-server's answer is not a link: %w", err)
	}
	if made.URL == "" || made.Link.ID == "" || made.Link.PrincipalID != principalID {
		return signin.SignInLink{}, "", fmt.Errorf("llm-bridge-server answered 201 without a link for %s", principalID)
	}
	return made.Link, made.URL, nil
}

// makeLinkFromCommandLine is the whole of `make-link <principal_id>`: it
// reads the settings, asks the bridge, and answers the link, its address,
// and the line saying where it was made.
func makeLinkFromCommandLine(ctx context.Context, process servicesettings.Environment, homeDirectory, principalID string) (signin.SignInLink, string, string, error) {
	settings, settingsFile, err := makeLinkSettings(process, homeDirectory)
	if err != nil {
		return signin.SignInLink{}, "", "", err
	}
	bridge, err := makeLinkBridgeFromSettings(settings, settingsFile)
	if err != nil {
		return signin.SignInLink{}, "", "", err
	}
	link, address, err := makeSignInLinkThroughBridge(ctx, bridge, principalID)
	return link, address, fmt.Sprintf("%s at %s, as %s", madeThroughBridgeNote, bridge.baseURL, bridge.administratorPrincipalID), err
}
