package signin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// authStoreApplicationName is how auth-store's audit trail names this store
// when it reads a credential. It keeps the standalone service's name, so the
// audit and any grant auth-store keeps per application stay the same.
const authStoreApplicationName = "sign-in-store"

// errNotFoundUpstream is another store answering 404.
var errNotFoundUpstream = errors.New("not found upstream")

// kindThatSignsIn is principal-store's kind for a person. Only a person signs
// in here: a group is a set of principals, a contact is an outside party, and
// a peer server acts through its own token.
const kindThatSignsIn = "human"

// Principal is the part of principal-store's record this service reads.
type Principal struct {
	ID              string `json:"id"`
	Kind            string `json:"kind"`
	DisplayName     string `json:"display_name"`
	DisabledAt      int64  `json:"disabled_at"`
	IsAdministrator bool   `json:"is_administrator"`
	Groups          []struct {
		ID string `json:"id"`
	} `json:"groups"`
}

// GroupIDs is the ids of the active groups the principal is in.
func (principal Principal) GroupIDs() []string {
	ids := make([]string, 0, len(principal.Groups))
	for _, group := range principal.Groups {
		ids = append(ids, group.ID)
	}
	return ids
}

// refusalToSignIn says why a principal may not sign in, or nil.
func (principal Principal) refusalToSignIn() error {
	if principal.Kind != kindThatSignsIn {
		return fmt.Errorf("%w: %s is a %q principal, and only a person signs in", ErrMayNotSignIn, principal.ID, principal.Kind)
	}
	if principal.DisabledAt != 0 {
		return fmt.Errorf("%w: %s is disabled in principal-store", ErrMayNotSignIn, principal.ID)
	}
	return nil
}

// ErrMayNotSignIn is a principal that exists but may not sign in.
var ErrMayNotSignIn = errors.New("may not sign in")

// principalCacheLifetime is how long principal-store's answer about one
// principal is reused. It is the delay on a change there: disable someone and
// their session keeps working for up to this long. The film player asks every
// few seconds of playback, so asking every time would be thousands of reads.
const principalCacheLifetime = 30 * time.Second

// PrincipalDirectory is principal-store as this store needs it, answered in
// process by the server that mounts the routes. Principal and
// PrincipalOfIdentity return an error wrapping ErrNotFound for a principal
// principal-store does not have or an identity bound to nobody; LinkIdentity
// returns one wrapping ErrIdentityAlreadyBound when the identity is bound
// already, to anyone. Any other error is principal-store failing to answer.
type PrincipalDirectory interface {
	Principal(ctx context.Context, principalID string) (Principal, error)
	PrincipalOfIdentity(ctx context.Context, provider, tenantID, subject string) (Principal, error)
	LinkIdentity(ctx context.Context, principalID, provider, tenantID, subject, linkedBy, note string) error
}

// ErrIdentityAlreadyBound is principal-store refusing a link because the
// identity is bound to someone already.
var ErrIdentityAlreadyBound = errors.New("identity already bound")

// PeopleDirectory is people-store as sign-in reads it, answered in process
// by the server that mounts the routes. Sign-in has no caller to narrow to,
// so the server decides whose records it trusts. Each answers nil when
// nobody is found, and an error when people-store cannot say.
type PeopleDirectory interface {
	// PersonOwningHandle is the person whose records hold the handle.
	PersonOwningHandle(ctx context.Context, kind, value string) (*Person, error)
	// PersonPointingAtPrincipal is the person whose principal_id is this
	// principal, with their chat handles. Two such people is an error, not a
	// pick.
	PersonPointingAtPrincipal(ctx context.Context, principalID string) (*Person, error)
}

// Directory reads principal-store through a PrincipalDirectory, people-store
// through a PeopleDirectory, and auth-store and multichat over HTTP.
type Directory struct {
	principals      PrincipalDirectory
	people          PeopleDirectory
	multichatURL    string
	authStoreURL    string
	authStoreToken  string
	multichatCredID string
	// multichatClient carries requests to multichat when it answers in this
	// process, with no token; nil sends them over the network with the token
	// in multichatCredID.
	multichatClient *http.Client
	client          *http.Client
	now             func() time.Time

	cacheMutex sync.Mutex
	cache      map[string]cachedPrincipal
}

type cachedPrincipal struct {
	principal Principal
	readAt    time.Time
}

// DirectoryConfig is where the services outside this process are.
type DirectoryConfig struct {
	People                PeopleDirectory
	MultichatURL string
	// MultichatClient is set when multichat answers in this process: requests
	// to MultichatURL go through it and carry no token.
	MultichatClient       *http.Client
	AuthStoreURL          string
	AuthStoreToken        string
	MultichatCredentialID string
}

// NewDirectory builds a Directory over principals and the services config names.
func NewDirectory(principals PrincipalDirectory, config DirectoryConfig) *Directory {
	trim := func(raw string) string { return strings.TrimRight(raw, "/") }
	return &Directory{
		principals: principals, people: config.People,
		multichatURL: trim(config.MultichatURL), authStoreURL: trim(config.AuthStoreURL),
		authStoreToken: config.AuthStoreToken, multichatCredID: config.MultichatCredentialID, multichatClient: config.MultichatClient,
		client: &http.Client{Timeout: 15 * time.Second}, now: time.Now, cache: map[string]cachedPrincipal{},
	}
}

// clientFor is the client a request to rawURL goes out on: multichat's in
// this process, or the network.
func (d *Directory) clientFor(rawURL string) *http.Client {
	if d.multichatClient != nil && strings.HasPrefix(rawURL, d.multichatURL+"/") {
		return d.multichatClient
	}
	return d.client
}

func (d *Directory) getJSON(ctx context.Context, rawURL string, headers map[string]string, out any) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	response, err := d.clientFor(rawURL).Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 4<<20))
	if err != nil {
		return err
	}
	if response.StatusCode == http.StatusNotFound {
		return fmt.Errorf("%w: GET %s: %s", errNotFoundUpstream, rawURL, strings.TrimSpace(string(body)))
	}
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s answered %d: %s", rawURL, response.StatusCode, strings.TrimSpace(string(body)))
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("GET %s: parse: %w", rawURL, err)
	}
	return nil
}

// Principal returns principal-store's record, from the cache when it was read
// less than principalCacheLifetime ago. A missing principal wraps ErrNotFound.
func (d *Directory) Principal(ctx context.Context, principalID string) (Principal, error) {
	d.cacheMutex.Lock()
	cached, known := d.cache[principalID]
	d.cacheMutex.Unlock()
	if known && d.now().Sub(cached.readAt) < principalCacheLifetime {
		return cached.principal, nil
	}
	principal, err := d.principals.Principal(ctx, principalID)
	if err != nil {
		return Principal{}, err
	}
	if principal.ID != principalID || principal.Kind == "" {
		return Principal{}, fmt.Errorf("principal-store answered for %q kind %q, not %s", principal.ID, principal.Kind, principalID)
	}
	d.cacheMutex.Lock()
	d.cache[principalID] = cachedPrincipal{principal: principal, readAt: d.now()}
	d.cacheMutex.Unlock()
	return principal, nil
}

// Person is the part of people-store's person this service reads.
type Person struct {
	ID          string           `json:"id"`
	PrincipalID string           `json:"principal_id"`
	Identities  []PersonIdentity `json:"identities"`
}

// PersonIdentity is one handle of a Person.
type PersonIdentity struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

// errPeopleDirectoryMissing is a Directory built with no people-store.
var errPeopleDirectoryMissing = errors.New("people-store: this sign-in directory was built without people-store")

// PersonOwningHandle resolves a handle through people-store, or nil when
// nobody owns it.
func (d *Directory) PersonOwningHandle(ctx context.Context, kind, value string) (*Person, error) {
	if d.people == nil {
		return nil, errPeopleDirectoryMissing
	}
	person, err := d.people.PersonOwningHandle(ctx, kind, value)
	if err != nil {
		return nil, fmt.Errorf("people-store: %w", err)
	}
	return person, nil
}

// PersonPointingAtPrincipal finds, through people-store, the person whose
// principal_id is this principal, with their chat handles; nil when nobody
// points at it. Two people pointing at one principal is an error, not a pick.
func (d *Directory) PersonPointingAtPrincipal(ctx context.Context, principalID string) (*Person, error) {
	if d.people == nil {
		return nil, errPeopleDirectoryMissing
	}
	person, err := d.people.PersonPointingAtPrincipal(ctx, principalID)
	if err != nil {
		return nil, fmt.Errorf("people-store: %w", err)
	}
	return person, nil
}

// resolveCredential reads a secret from auth-store at the time of use, so a
// rotated one is used at once. reason goes in auth-store's audit trail.
func (d *Directory) resolveCredential(ctx context.Context, credentialID, reason string) (string, error) {
	var resolved struct {
		AccessToken string `json:"access_token"`
		APIKey      string `json:"api_key"`
	}
	headers := map[string]string{"Authorization": "Bearer " + d.authStoreToken, "X-Auth-App": authStoreApplicationName, "X-Auth-Reason": reason}
	if err := d.getJSON(ctx, d.authStoreURL+"/api/credentials/"+url.PathEscape(credentialID)+"/resolve", headers, &resolved); err != nil {
		return "", fmt.Errorf("auth-store credential %s: %w", credentialID, err)
	}
	if resolved.AccessToken != "" {
		return resolved.AccessToken, nil
	}
	if resolved.APIKey != "" {
		return resolved.APIKey, nil
	}
	return "", fmt.Errorf("auth-store credential %s holds no secret", credentialID)
}

// multichatToken is multichat's bearer.
func (d *Directory) multichatToken(ctx context.Context) (string, error) {
	if d.multichatClient != nil {
		return "", nil
	}
	return d.resolveCredential(ctx, d.multichatCredID, "send a sign-in link through multichat")
}

// PrincipalOfIdentity is the principal an outside identity is bound to in
// principal-store, or ErrNotFound when none is. It is never cached: a
// sign-in reads the binding as it is now.
func (d *Directory) PrincipalOfIdentity(ctx context.Context, provider, tenantID, subject string) (Principal, error) {
	principal, err := d.principals.PrincipalOfIdentity(ctx, provider, tenantID, subject)
	if err != nil {
		return Principal{}, err
	}
	if principal.ID == "" {
		return Principal{}, fmt.Errorf("principal-store resolved %s identity %s to no principal", provider, subject)
	}
	return principal, nil
}

// LinkIdentity binds an outside identity to a principal in principal-store.
func (d *Directory) LinkIdentity(ctx context.Context, principalID, provider, tenantID, subject, linkedBy, note string) error {
	return d.principals.LinkIdentity(ctx, principalID, provider, tenantID, subject, linkedBy, note)
}

// directRoomWith finds the one-to-one conversation with a bridged chat
// account: a room of at most three members (the person, the operator and
// the bridge bot) that holds that account.
func (d *Directory) directRoomWith(ctx context.Context, token, chatAccount string) (string, error) {
	var conversations []struct {
		RoomID      string `json:"room_id"`
		MemberCount int    `json:"member_count"`
		Members     []struct {
			UserID string `json:"user_id"`
		} `json:"members"`
	}
	if err := d.getJSON(ctx, d.multichatURL+"/api/conversations", map[string]string{"Authorization": "Bearer " + token}, &conversations); err != nil {
		return "", fmt.Errorf("multichat: %w", err)
	}
	for _, conversation := range conversations {
		if conversation.MemberCount > 3 {
			continue
		}
		for _, member := range conversation.Members {
			if member.UserID == chatAccount {
				return conversation.RoomID, nil
			}
		}
	}
	return "", nil
}

func (d *Directory) send(ctx context.Context, token, roomID, body string) error {
	payload, err := json.Marshal(map[string]string{"body": body})
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, d.multichatURL+"/api/conversations/"+url.PathEscape(roomID)+"/send", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := d.clientFor(request.URL.String()).Do(request)
	if err != nil {
		return fmt.Errorf("multichat: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode/100 != 2 {
		text, _ := io.ReadAll(io.LimitReader(response.Body, 500))
		return fmt.Errorf("multichat answered %d: %s", response.StatusCode, strings.TrimSpace(string(text)))
	}
	return nil
}

// SendToPersonsChat sends body to the person's one-to-one chat on an account
// whose multichat user id starts with one of chatAccountPrefixes. It reports
// whether a room was found.
func (d *Directory) SendToPersonsChat(ctx context.Context, person *Person, chatAccountPrefixes []string, body string) (bool, error) {
	token, err := d.multichatToken(ctx)
	if err != nil {
		return false, err
	}
	for _, identity := range person.Identities {
		if identity.Kind != "matrix_user" {
			continue
		}
		for _, prefix := range chatAccountPrefixes {
			if !strings.HasPrefix(identity.Value, prefix) {
				continue
			}
			room, err := d.directRoomWith(ctx, token, identity.Value)
			if err != nil {
				return false, err
			}
			if room != "" {
				return true, d.send(ctx, token, room, body)
			}
		}
	}
	return false, nil
}
