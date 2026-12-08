package login

// A session posting token lets a session's agent post into its own session —
// share a file, or offer an action for a person to confirm — and do nothing
// else. It cannot run an action: confirming one takes the session's owner.
//
// Every local harness child gets one in LLM_BRIDGE_SESSION_POSTING_TOKEN, with
// the addresses to post to in LLM_BRIDGE_SESSION_FILES_URL and
// LLM_BRIDGE_SESSION_ACTIONS_URL. It is not the session agent token
// (session_agent_token.go): that one acts as the session's principal at the
// store proxies, so it is minted only for a session started as a principal —
// and on this host no session is (2026-09-27: 0 of 1,098 in a week). An agent
// showing the user an image needs no principal. It needs to prove which
// session it is, and this token proves exactly that.
//
// It is accepted on one route class, routeSessionOwnerOrItsAgentPostsIntoSession,
// and only for the session it names. It is signed with the demo login signing
// key under its own domain separator, so it can never verify as a login cookie
// or a session agent token, nor they as it. It is bound to one spawn: every
// spawn draws a new spawn key, records it (session_posting_spawns) and signs
// it into the token, so a token from an earlier spawn, one copied out of a
// transcript included, is refused once the session is spawned again, and a
// session that no longer exists refuses it. The delegate routes
// (delegate_sessions.go) also refuse it once its session has ended. Until 2026-09-28 it was the
// session file token, in LLM_BRIDGE_SESSION_FILE_TOKEN, and could only share
// files.

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"

	"github.com/kayushkin/llm-bridge-server/internal/access/requestcaller"

	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// Names of the variables every local harness child receives for posting into
// its session.
const (
	SessionPostingTokenEnvironmentVariable = "LLM_BRIDGE_SESSION_POSTING_TOKEN"
	SessionFilesURLEnvironmentVariable     = "LLM_BRIDGE_SESSION_FILES_URL"
	SessionActionsURLEnvironmentVariable   = "LLM_BRIDGE_SESSION_ACTIONS_URL"
	SessionImagesURLEnvironmentVariable    = "LLM_BRIDGE_SESSION_IMAGES_URL"
	// SessionSubscriptionsURLEnvironmentVariable is where bridge-subscribe
	// makes, lists and ends the session's subscriptions.
	SessionSubscriptionsURLEnvironmentVariable = "LLM_BRIDGE_SESSION_SUBSCRIPTIONS_URL"
)

// v2 tokens also carry the spawn they were minted for (session_posting_spawns
// in the store); a v1 token, which named only the session, verifies no more.
const sessionPostingTokenPrefix = "llm-bridge-session-posting-token-v2"

const sessionPostingTokenSignatureDomain = "llm-bridge-server session posting token v2\x00"

// EncodeSessionPostingToken signs a token naming sessionID and the spawn it
// was minted for.
//
// Shape: <prefix>.<base64url session id>.<base64url spawn key>.<signature>.
// The session id is base64url-encoded because a caller-minted session id may
// contain dots.
func (codec *HarnessChildTokenSigner) EncodeSessionPostingToken(sessionID, spawnKey string) string {
	signedPortion := sessionPostingTokenPrefix + "." + base64.RawURLEncoding.EncodeToString([]byte(sessionID)) +
		"." + base64.RawURLEncoding.EncodeToString([]byte(spawnKey))
	return signedPortion + "." + codec.sessionPostingTokenSignature(signedPortion)
}

func (codec *HarnessChildTokenSigner) sessionPostingTokenSignature(signedPortion string) string {
	mac := hmac.New(sha256.New, codec.SigningKey)
	mac.Write([]byte(sessionPostingTokenSignatureDomain))
	mac.Write([]byte(signedPortion))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// DecodeSessionPostingToken verifies a token's signature and returns the
// session and spawn it names. It does not say the spawn is still the
// session's: VerifiedPostingSession does.
func (codec *HarnessChildTokenSigner) DecodeSessionPostingToken(token string) (sessionID, spawnKey string, err error) {
	parts := strings.Split(token, ".")
	if len(parts) != 4 || parts[0] != sessionPostingTokenPrefix {
		return "", "", errors.New("not a session posting token")
	}
	signedPortion := parts[0] + "." + parts[1] + "." + parts[2]
	if !hmac.Equal([]byte(parts[3]), []byte(codec.sessionPostingTokenSignature(signedPortion))) {
		return "", "", errors.New("session posting token signature does not verify")
	}
	sessionBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || len(sessionBytes) == 0 {
		return "", "", errors.New("session posting token names a malformed session id")
	}
	spawnBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(spawnBytes) == 0 {
		return "", "", errors.New("session posting token names a malformed spawn")
	}
	return string(sessionBytes), string(spawnBytes), nil
}

// VerifiedPostingSession verifies a session posting token and returns the
// session it belongs to, refusing one minted for an earlier spawn of that
// session: each spawn records a new spawn key, so a token copied out of a
// transcript dies when the session is next spawned.
func (s *Service) VerifiedPostingSession(token string) (*store.Session, *requestcaller.CredentialError) {
	sessionID, spawnKey, err := s.HarnessChildTokenSigner().DecodeSessionPostingToken(strings.TrimSpace(token))
	if err != nil {
		return nil, requestcaller.NewCredentialError(http.StatusUnauthorized, "invalid_session_posting_token", err.Error())
	}
	session, err := s.Store.GetSession(sessionID)
	if err != nil {
		return nil, requestcaller.NewCredentialError(http.StatusUnauthorized, "invalid_session_posting_token", fmt.Sprintf(
			"the session posting token names session %s, which this server does not have", sessionID))
	}
	currentSpawnKey, recorded, err := s.Store.SessionPostingSpawnKey(sessionID)
	if err != nil {
		return nil, requestcaller.NewCredentialError(http.StatusInternalServerError, "session_posting_spawn_unreadable", err.Error())
	}
	if !recorded || !hmac.Equal([]byte(spawnKey), []byte(currentSpawnKey)) {
		return nil, requestcaller.NewCredentialError(http.StatusUnauthorized, "session_posting_token_from_an_earlier_spawn", fmt.Sprintf(
			"this posting token was minted for an earlier spawn of session %s; only the token its current agent was given is accepted", sessionID))
	}
	return session, nil
}

// NewSessionPostingSpawnKey draws the random value one spawn's token carries.
func NewSessionPostingSpawnKey() (string, error) {
	key := make([]byte, 24)
	if _, err := rand.Read(key); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(key), nil
}

// SessionPostingEnvironmentForInstance is SessionPostingEnvironment for a spawn
// on inst. A local child receives environment variables directly and a runner
// child through RunnerSpawn.Env; the ssh transport has no way to deliver them,
// and StartOnInstance refuses a session that carries any there. Posting is an
// extra, so on ssh the session starts without it and the log says so. The
// addresses are this server's, which a runner reaches through its tunnel.
func (s *Service) SessionPostingEnvironmentForInstance(session *store.Session, inst *msg.Instance) []string {
	if inst.Machine == nil || inst.Machine.Transport == msg.TransportSSH {
		transport := msg.Transport("unknown")
		if inst.Machine != nil {
			transport = inst.Machine.Transport
		}
		log.Printf("[session-posting] %s: instance %s uses the %s transport, which cannot deliver environment variables; the agent cannot share files or offer actions", session.SessionID, inst.ID, transport)
		return nil
	}
	return s.SessionPostingEnvironment(session)
}

// SessionPostingEnvironment returns the variables that let a session's agent
// post into it. Nothing when this server's own address is unknown, and no
// files address when file-store is not wired: posting is an extra, and a spawn
// must not fail for want of it.
func (s *Service) SessionPostingEnvironment(session *store.Session) []string {
	gatewayURL := s.gatewayURLForSessionAgents()
	if gatewayURL == "" {
		log.Printf("[session-posting] %s: neither LLMBRIDGE_PUBLIC_URL nor LLMBRIDGE_LISTEN_ADDR gives this server's address; the agent cannot share files or offer actions", session.SessionID)
		return nil
	}
	spawnKey, err := NewSessionPostingSpawnKey()
	if err != nil {
		log.Printf("[session-posting] %s: draw a spawn key: %v; the agent cannot share files or offer actions", session.SessionID, err)
		return nil
	}
	if err := s.Store.RecordSessionPostingSpawn(session.SessionID, spawnKey); err != nil {
		log.Printf("[session-posting] %s: %v; the agent cannot share files or offer actions", session.SessionID, err)
		return nil
	}
	return s.sessionPostingEnvironmentForSpawn(session, gatewayURL, spawnKey)
}

// SessionPostingEnvironmentOfCurrentSpawn returns the same variables for the
// spawn the session already has, without drawing a new one: a button's shell
// command gets them, so bridge-peer, bridge-button and bridge-share-file work
// there as they do in the agent's own shell, and the agent's token stays
// valid. Nothing, with the reason logged, when the session has never been
// spawned or this server's address is unknown.
func (s *Service) SessionPostingEnvironmentOfCurrentSpawn(session *store.Session) []string {
	gatewayURL := s.gatewayURLForSessionAgents()
	if gatewayURL == "" {
		log.Printf("[session-posting] %s: neither LLMBRIDGE_PUBLIC_URL nor LLMBRIDGE_LISTEN_ADDR gives this server's address; a button's command cannot post into the session", session.SessionID)
		return nil
	}
	spawnKey, recorded, err := s.Store.SessionPostingSpawnKey(session.SessionID)
	if err != nil {
		log.Printf("[session-posting] %s: read the spawn key: %v; a button's command cannot post into the session", session.SessionID, err)
		return nil
	}
	if !recorded {
		log.Printf("[session-posting] %s: the session has no recorded spawn; a button's command cannot post into the session", session.SessionID)
		return nil
	}
	return s.sessionPostingEnvironmentForSpawn(session, gatewayURL, spawnKey)
}

func (s *Service) sessionPostingEnvironmentForSpawn(session *store.Session, gatewayURL, spawnKey string) []string {
	sessionURL := fmt.Sprintf("%s/sessions/%s", gatewayURL, url.PathEscape(session.SessionID))
	environment := []string{
		SessionPostingTokenEnvironmentVariable + "=" + s.HarnessChildTokenSigner().EncodeSessionPostingToken(session.SessionID, spawnKey),
		SessionActionsURLEnvironmentVariable + "=" + sessionURL + "/actions",
		SessionSubscriptionsURLEnvironmentVariable + "=" + sessionURL + "/subscriptions",
	}
	if s.FileStore() != nil {
		environment = append(environment,
			SessionFilesURLEnvironmentVariable+"="+sessionURL+"/files",
			SessionImagesURLEnvironmentVariable+"="+sessionURL+"/images")
	}
	return environment
}
