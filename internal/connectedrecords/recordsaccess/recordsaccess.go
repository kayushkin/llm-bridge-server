// Package recordsaccess is how a command-line program reaches the
// connected-records stores (people, calendar, journal, messages, online
// activity, time ledger, photos, locations, possessions and budget) and the
// other stores it reads, all of which answer inside llm-bridge-server, each
// under its own prefix.
//
// A program sends three things on every call to the bridge:
//
//   - an administrator's bridge credential, a service principal token, as the
//     bearer, because the bridge answers nothing without a credential;
//   - owner_principal_id, the principal whose records the program imports or
//     works through, on every call to a connected-records store, reads
//     included. A service principal is an administrator, and an
//     administrator's read that names no owner spans every owner's records,
//     and a record it creates naming no owner would be the service
//     principal's own; so the owner is named on every call, never left to the
//     store to guess.
//
// The address and the token are commandlineaccess's two settings
// (LLM_BRIDGE_URL and LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN), the ones the job
// binaries under internal/automation/workers read, so a scheduler job sets
// them once for every program it runs. The owner is
// LLM_BRIDGE_RECORDS_OWNER_PRINCIPAL_ID, a principal-store id.
//
// A program declares SettingDefinitions in its registry, calls Open once early
// in main, and builds each store's address with StoreURL. Open stamps the
// process-wide default transport, so every call to the bridge carries the
// credential and the owner however it was made, and a call added later cannot
// quietly forget them.
package recordsaccess

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/kayushkin/llm-bridge-server/internal/automation/workers/shared/bridgeauth"
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/ownership"
	"github.com/kayushkin/llm-bridge-server/internal/messaging/commandlineaccess"
	"github.com/kayushkin/llm-bridge/msg"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// Where each store answers under the bridge's address.
const (
	PeoplePath         = "/people"
	CalendarPath       = "/calendar"
	JournalPath        = "/journal"
	MessagesPath       = "/messages"
	OnlineActivityPath = "/online-activity"
	TimeLedgerPath     = "/time-ledger"
	PhotosPath         = "/photos"
	LocationsPath      = "/locations"
	PossessionsPath    = "/possessions"
	BudgetPath         = "/budget"
	// ModelsPath is model-store's prefix. Its rows have no owner, so a call
	// there carries the credential and no owner.
	ModelsPath = "/models"
)

// ConnectedRecordsPaths is every prefix whose store keeps records with an
// owner: every call under one names the owner.
var ConnectedRecordsPaths = []string{PeoplePath, CalendarPath, JournalPath, MessagesPath, OnlineActivityPath,
	TimeLedgerPath, PhotosPath, LocationsPath, PossessionsPath, BudgetPath}

// Keys of the settings in a program's registry, beside commandlineaccess's
// two.
const (
	SettingRecordsOwnerPrincipalID = "llm_bridge_records_owner_principal_id"
)

// RecordsOwnerEnvironmentVariable is where a program reads whose records it
// works on.
const RecordsOwnerEnvironmentVariable = "LLM_BRIDGE_RECORDS_OWNER_PRINCIPAL_ID"

// SettingDefinitions declares the bridge's address, the credential and the
// owner. None is marked required, so a registry shared with something that
// does not call a store still builds; Read refuses an unset token or owner.
func SettingDefinitions() []servicesettings.Definition {
	return append(commandlineaccess.SettingDefinitions(), servicesettings.Definition{
		Key: SettingRecordsOwnerPrincipalID, EnvironmentVariable: RecordsOwnerEnvironmentVariable, Kind: msg.ServiceSettingKindWiring, ValueType: msg.ServiceSettingValueTypeString,
		Description: "The principal (a principal-store id, principal_000001) whose records the program imports or works through. It is sent as owner_principal_id on every call to a connected-records store: it owns what the program creates, and narrows what it reads."})
}

// Access is where a program reaches the bridge, the bearer it sends, and the
// owner it acts for.
type Access struct {
	// BridgeURL is the bridge's address with no trailing slash.
	BridgeURL string
	// Token is the bearer for every call to the bridge. Never printed.
	Token string
	// OwnerPrincipalID is the principal whose records the program works on.
	OwnerPrincipalID string
}

// Read reads the three settings, refusing a bridge address that is not a URL
// with a host, an unset token, and an owner that is not a principal id.
func Read(settings *servicesettings.Registry) (Access, error) {
	multichat, err := commandlineaccess.Read(settings)
	if err != nil {
		return Access{}, err
	}
	owner := strings.TrimSpace(settings.String(SettingRecordsOwnerPrincipalID))
	if owner == "" {
		return Access{}, fmt.Errorf("%s is not set: name the principal whose records this program works on", RecordsOwnerEnvironmentVariable)
	}
	if err := ownership.CheckPrincipalID(RecordsOwnerEnvironmentVariable, owner); err != nil {
		return Access{}, err
	}
	return Access{BridgeURL: strings.TrimRight(settings.String(commandlineaccess.SettingBridgeURL), "/"), Token: multichat.Token, OwnerPrincipalID: owner}, nil
}

// Open is Read, then StampRequests: what a program calls once, early in main.
func Open(settings *servicesettings.Registry) (Access, error) {
	access, err := Read(settings)
	if err != nil {
		return Access{}, err
	}
	if err := access.StampRequests(); err != nil {
		return Access{}, err
	}
	return access, nil
}

// StoreURL is where the store mounted under path answers, with no trailing
// slash: a route's path follows it, as in StoreURL(PeoplePath)+"/persons".
func (access Access) StoreURL(path string) string {
	return access.BridgeURL + path
}

// Multichat is the access commandlineaccess hands a program that reads
// multichat: the same bridge and the same bearer.
func (access Access) Multichat() commandlineaccess.Access {
	return commandlineaccess.Access{MultichatURL: commandlineaccess.MultichatURLUnderBridge(access.BridgeURL), Token: access.Token}
}

// StampRequests installs, as the process-wide default transport, one that
// sends the bearer on every request to the bridge's host, and
// owner_principal_id on every request under a connected-records prefix. A
// request that already names a different owner is refused rather than sent:
// a program works on one owner's records.
func (access Access) StampRequests() error {
	parsed, err := url.Parse(access.BridgeURL)
	if err != nil || parsed.Host == "" {
		return fmt.Errorf("recordsaccess: %q is not a URL with a host", access.BridgeURL)
	}
	if access.Token == "" {
		return fmt.Errorf("recordsaccess: no bearer to send to %s", access.BridgeURL)
	}
	if err := ownership.CheckPrincipalID("recordsaccess: the owner", access.OwnerPrincipalID); err != nil {
		return err
	}
	http.DefaultTransport = &stampingTransport{
		host: parsed.Host, basePath: strings.TrimRight(parsed.Path, "/"),
		token: access.Token, owner: access.OwnerPrincipalID, base: http.DefaultTransport,
	}
	http.DefaultClient.Transport = http.DefaultTransport
	return nil
}

// stampingTransport stamps the bearer and the owner on requests to one host
// only: a program also calls dash, auth-store, event-store and
// discord-signup-store, and neither the bridge's token nor the owner is their
// business.
type stampingTransport struct {
	host, basePath string
	token, owner   string
	base           http.RoundTripper
}

func (transport *stampingTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if !strings.EqualFold(request.URL.Host, transport.host) {
		return transport.base.RoundTrip(request)
	}
	stamped := request.Clone(request.Context())
	stamped.Header.Set(bridgeauth.AuthorizationHeader, "Bearer "+transport.token)
	if transport.isUnderConnectedRecords(request.URL.Path) {
		query := stamped.URL.Query()
		named := query[ownership.OwnerParameter]
		switch {
		case len(named) == 0:
			query.Set(ownership.OwnerParameter, transport.owner)
			stamped.URL.RawQuery = query.Encode()
		case len(named) != 1 || named[0] != transport.owner:
			if request.Body != nil {
				request.Body.Close()
			}
			return nil, fmt.Errorf("recordsaccess: %s %s names %s %v, and this program works on %s's records only", request.Method, request.URL.Path, ownership.OwnerParameter, named, transport.owner)
		}
	}
	return transport.base.RoundTrip(stamped)
}

func (transport *stampingTransport) isUnderConnectedRecords(path string) bool {
	path = strings.TrimPrefix(path, transport.basePath)
	for _, prefix := range ConnectedRecordsPaths {
		if path == prefix || strings.HasPrefix(path, prefix+"/") {
			return true
		}
	}
	return false
}
