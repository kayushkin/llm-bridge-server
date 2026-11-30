package gmessageswebbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"sync/atomic"
	"time"
)

// Localparts this bridge owns. Every puppet's localpart starts with
// PuppetLocalpartPrefix, which is also how multichat tells this platform's
// users apart; the bot is the appservice's sender_localpart.
const (
	PuppetLocalpartPrefix = "gmessagesweb_"
	BotLocalpart          = "gmessageswebbot"
	SelfPuppetLocalpart   = PuppetLocalpartPrefix + "self"
	BridgeProtocolID      = "gmessagesweb"
)

// MatrixClient talks to Synapse's client API as the appservice, acting as any
// user in its namespace through the user_id query parameter.
type MatrixClient struct {
	homeserverURL   string
	domain          string
	appserviceToken string
	httpClient      *http.Client
	transactionSeq  atomic.Int64
}

// NewMatrixClient makes a client for one homeserver.
func NewMatrixClient(homeserverURL, domain, appserviceToken string) *MatrixClient {
	client := &MatrixClient{homeserverURL: homeserverURL, domain: domain, appserviceToken: appserviceToken, httpClient: &http.Client{Timeout: 60 * time.Second}}
	client.transactionSeq.Store(time.Now().UnixNano())
	return client
}

// UserID turns a localpart into a full Matrix user id.
func (c *MatrixClient) UserID(localpart string) string {
	return "@" + localpart + ":" + c.domain
}

// MatrixError is a non-2xx answer from Synapse.
type MatrixError struct {
	Status  int
	ErrCode string `json:"errcode"`
	Message string `json:"error"`
	Path    string
}

func (e *MatrixError) Error() string {
	return fmt.Sprintf("matrix %s: %d %s %s", e.Path, e.Status, e.ErrCode, e.Message)
}

func (c *MatrixClient) do(ctx context.Context, method, path string, query url.Values, contentType string, body io.Reader, out any) error {
	if query == nil {
		query = url.Values{}
	}
	target := c.homeserverURL + path
	if encoded := query.Encode(); encoded != "" {
		target += "?" + encoded
	}
	request, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+c.appserviceToken)
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	response, err := c.httpClient.Do(request)
	if err != nil {
		return fmt.Errorf("matrix %s: %w", path, err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		return fmt.Errorf("matrix %s: read answer: %w", path, err)
	}
	if response.StatusCode/100 != 2 {
		matrixError := &MatrixError{Status: response.StatusCode, Path: path}
		_ = json.Unmarshal(data, matrixError)
		if matrixError.ErrCode == "" {
			matrixError.Message = string(data)
		}
		return matrixError
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("matrix %s: decode answer: %w", path, err)
		}
	}
	return nil
}

func (c *MatrixClient) doJSON(ctx context.Context, method, path string, query url.Values, in, out any) error {
	var body io.Reader
	contentType := ""
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
		contentType = "application/json"
	}
	return c.do(ctx, method, path, query, contentType, body, out)
}

func asUser(userID string) url.Values {
	return url.Values{"user_id": {userID}}
}

// RegisterPuppet creates a user in the appservice namespace. A user that
// already exists is not an error.
func (c *MatrixClient) RegisterPuppet(ctx context.Context, localpart string) error {
	err := c.doJSON(ctx, http.MethodPost, "/_matrix/client/v3/register", nil, map[string]any{
		"type": "m.login.application_service", "username": localpart, "inhibit_login": true,
	}, nil)
	if matrixError, ok := err.(*MatrixError); ok && matrixError.ErrCode == "M_USER_IN_USE" {
		return nil
	}
	return err
}

// SetDisplayName sets a user's display name.
func (c *MatrixClient) SetDisplayName(ctx context.Context, userID, displayName string) error {
	return c.doJSON(ctx, http.MethodPut, "/_matrix/client/v3/profile/"+url.PathEscape(userID)+"/displayname", asUser(userID), map[string]string{"displayname": displayName}, nil)
}

// bridgeStateContent is a portal room's m.bridge content. A one-to-one
// conversation is marked with com.beeper.room_type "dm", as the mautrix
// bridges mark theirs, so multichat names the room's one other person as its
// direct-message partner. An id that is not a Messages for web token (the
// self-test's) is logged and its room left unmarked.
func (c *MatrixClient) bridgeStateContent(conversationID, name string) map[string]any {
	token, err := ParseConversationToken(conversationID)
	if err != nil {
		log.Printf("m.bridge of conversation %s: %v; its room is not marked one-to-one", conversationID, err)
	}
	content := map[string]any{
		"bridgebot": c.UserID(BotLocalpart),
		"protocol":  map[string]string{"id": BridgeProtocolID, "displayname": "Google Messages for web"},
		"channel":   map[string]string{"id": conversationID, "displayname": name},
	}
	if token.OneToOne {
		content["com.beeper.room_type"] = "dm"
	}
	return content
}

func bridgeStateKey(conversationID string) string { return BridgeProtocolID + "://" + conversationID }

// CreatePortalRoom makes the room for one conversation, as the bridge bot, and
// invites the operator.
func (c *MatrixClient) CreatePortalRoom(ctx context.Context, name, operatorUserID, conversationID string) (string, error) {
	content := c.bridgeStateContent(conversationID, name)
	var answer struct {
		RoomID string `json:"room_id"`
	}
	err := c.doJSON(ctx, http.MethodPost, "/_matrix/client/v3/createRoom", asUser(c.UserID(BotLocalpart)), map[string]any{
		"name":          name,
		"preset":        "private_chat",
		"invite":        []string{operatorUserID},
		"is_direct":     true,
		"initial_state": []map[string]any{{"type": "m.bridge", "state_key": bridgeStateKey(conversationID), "content": content}},
	}, &answer)
	if err != nil {
		return "", err
	}
	if answer.RoomID == "" {
		return "", fmt.Errorf("createRoom answered no room_id")
	}
	return answer.RoomID, nil
}

// SetBridgeState writes a portal room's m.bridge state again, as the bridge
// bot. Synapse keeps the event it has when the content is unchanged.
func (c *MatrixClient) SetBridgeState(ctx context.Context, roomID, conversationID, name string) error {
	return c.doJSON(ctx, http.MethodPut, "/_matrix/client/v3/rooms/"+url.PathEscape(roomID)+"/state/m.bridge/"+url.PathEscape(bridgeStateKey(conversationID)),
		asUser(c.UserID(BotLocalpart)), c.bridgeStateContent(conversationID, name), nil)
}

// SetRoomName renames a room, as the bridge bot.
func (c *MatrixClient) SetRoomName(ctx context.Context, roomID, name string) error {
	return c.doJSON(ctx, http.MethodPut, "/_matrix/client/v3/rooms/"+url.PathEscape(roomID)+"/state/m.room.name/", asUser(c.UserID(BotLocalpart)), map[string]string{"name": name}, nil)
}

// InviteAndJoin brings a puppet into a room: the bot invites it, it joins.
func (c *MatrixClient) InviteAndJoin(ctx context.Context, roomID, userID string) error {
	err := c.doJSON(ctx, http.MethodPost, "/_matrix/client/v3/rooms/"+url.PathEscape(roomID)+"/invite", asUser(c.UserID(BotLocalpart)), map[string]string{"user_id": userID}, nil)
	if matrixError, ok := err.(*MatrixError); ok && matrixError.Status == http.StatusForbidden {
		// Already in the room, or already invited: the join below decides.
		err = nil
	}
	if err != nil {
		return err
	}
	return c.doJSON(ctx, http.MethodPost, "/_matrix/client/v3/rooms/"+url.PathEscape(roomID)+"/join", asUser(userID), map[string]any{}, nil)
}

// SendMessage sends an m.room.message as userID, dated timestampMilliseconds.
func (c *MatrixClient) SendMessage(ctx context.Context, roomID, userID string, timestampMilliseconds int64, content map[string]any) (string, error) {
	query := asUser(userID)
	if timestampMilliseconds > 0 {
		query.Set("ts", strconv.FormatInt(timestampMilliseconds, 10))
	}
	transactionID := "gmweb" + strconv.FormatInt(c.transactionSeq.Add(1), 10)
	var answer struct {
		EventID string `json:"event_id"`
	}
	err := c.doJSON(ctx, http.MethodPut, "/_matrix/client/v3/rooms/"+url.PathEscape(roomID)+"/send/m.room.message/"+transactionID, query, content, &answer)
	if err != nil {
		return "", err
	}
	return answer.EventID, nil
}

// SendNotice posts an m.notice from the bridge bot, for things the operator
// must see in the room itself.
func (c *MatrixClient) SendNotice(ctx context.Context, roomID, text string) error {
	_, err := c.SendMessage(ctx, roomID, c.UserID(BotLocalpart), 0, map[string]any{"msgtype": "m.notice", "body": text})
	return err
}

// UploadMedia stores bytes in the media repository and returns the mxc:// uri.
func (c *MatrixClient) UploadMedia(ctx context.Context, userID, filename, mimeType string, data []byte) (string, error) {
	query := asUser(userID)
	query.Set("filename", filename)
	var answer struct {
		ContentURI string `json:"content_uri"`
	}
	if err := c.do(ctx, http.MethodPost, "/_matrix/media/v3/upload", query, mimeType, bytes.NewReader(data), &answer); err != nil {
		return "", err
	}
	if answer.ContentURI == "" {
		return "", fmt.Errorf("upload answered no content_uri")
	}
	return answer.ContentURI, nil
}
