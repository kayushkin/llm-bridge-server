package facepasses

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/photos"
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/photos/internal/photocontext"
)

// photoMessage is the chat message a photo came in and the messages sent
// around it, read from message-store.
type photoMessage struct {
	sender, caption string
	around          []string
}

var fileNameLike = regexp.MustCompile(`(?i)^[^\s]+\.(jpe?g|png|gif|webp|heic|mp4|mov)$`)

// messageReader reads the message each photo came in, once per photo.
// Several questions may read through it at once.
type messageReader struct {
	web             photocontext.Client
	messageStoreURL string
	multichatURL    string
	multichatToken  string
	mutex           sync.Mutex
	messages        map[string]photoMessage // photo id → its message
}

func newMessageReader(web photocontext.Client, messageStoreURL, multichatURL, multichatToken string) *messageReader {
	return &messageReader{web: web, messageStoreURL: messageStoreURL, multichatURL: multichatURL, multichatToken: multichatToken,
		messages: map[string]photoMessage{}}
}

func (r *messageReader) messageOf(ctx context.Context, photo photos.Photo) (photoMessage, error) {
	r.mutex.Lock()
	cached, seen := r.messages[photo.ID]
	r.mutex.Unlock()
	if seen {
		return cached, nil
	}
	found, err := r.read(ctx, photo)
	if err != nil {
		return photoMessage{}, err
	}
	r.mutex.Lock()
	r.messages[photo.ID] = found
	r.mutex.Unlock()
	return found, nil
}

func (r *messageReader) read(ctx context.Context, photo photos.Photo) (photoMessage, error) {
	messageID := ""
	switch {
	case strings.HasPrefix(photo.SourcePath, "chat_message_"):
		messageID = photo.SourcePath
	case strings.HasPrefix(photo.SourcePath, "message_"):
		var logged struct {
			Messages []struct {
				DiscordMessageID string `json:"discord_message_id"`
			} `json:"messages"`
		}
		err := r.web.GetJSON(ctx, r.multichatURL+"/message-log/"+url.PathEscape(photo.SourcePath), map[string]string{"Authorization": "Bearer " + r.multichatToken}, &logged)
		if errors.Is(err, photocontext.ErrNotFound) || (err == nil && (len(logged.Messages) == 0 || logged.Messages[0].DiscordMessageID == "")) {
			return photoMessage{}, nil
		}
		if err != nil {
			return photoMessage{}, fmt.Errorf("multichat %s: %w", photo.SourcePath, err)
		}
		var found struct {
			Messages []struct {
				ID string `json:"id"`
			} `json:"messages"`
		}
		if err := r.web.GetJSON(ctx, r.messageStoreURL+"/messages?"+url.Values{"source": {"discord"}, "source_ref": {logged.Messages[0].DiscordMessageID}}.Encode(), nil, &found); err != nil {
			return photoMessage{}, fmt.Errorf("message-store discord %s: %w", logged.Messages[0].DiscordMessageID, err)
		}
		if len(found.Messages) == 0 {
			return photoMessage{}, nil
		}
		messageID = found.Messages[0].ID
	default:
		return photoMessage{}, nil
	}
	type stored struct {
		ID             string `json:"id"`
		ConversationID string `json:"conversation_id"`
		Body           string `json:"body"`
		SentAt         int64  `json:"sent_at"`
		SenderName     string `json:"sender_name"`
		SenderPersonID string `json:"sender_person_id"`
	}
	var message stored
	if err := r.web.GetJSON(ctx, r.messageStoreURL+"/messages/"+url.PathEscape(messageID), nil, &message); errors.Is(err, photocontext.ErrNotFound) {
		return photoMessage{}, nil
	} else if err != nil {
		return photoMessage{}, fmt.Errorf("message-store %s: %w", messageID, err)
	}
	result := photoMessage{sender: message.SenderName}
	if message.SenderPersonID != "" {
		result.sender = fmt.Sprintf("%s (%s)", message.SenderName, message.SenderPersonID)
	}
	if body := strings.TrimSpace(message.Body); body != "" && !fileNameLike.MatchString(body) {
		result.caption = body
	}
	var around struct {
		Messages []stored `json:"messages"`
	}
	query := url.Values{"conversation": {message.ConversationID}, "after": {fmt.Sprint(message.SentAt - messageWindowMillis)},
		"before": {fmt.Sprint(message.SentAt + messageWindowMillis)}, "order": {"oldest"}, "limit": {"40"}}
	if err := r.web.GetJSON(ctx, r.messageStoreURL+"/messages?"+query.Encode(), nil, &around); err != nil {
		return photoMessage{}, fmt.Errorf("message-store around %s: %w", messageID, err)
	}
	// The messages closest in time to the photo's, its own left out.
	sort.SliceStable(around.Messages, func(i, j int) bool {
		return abs(around.Messages[i].SentAt-message.SentAt) < abs(around.Messages[j].SentAt-message.SentAt)
	})
	for _, each := range around.Messages {
		if len(result.around) >= messagesAroundAPhoto {
			break
		}
		body := strings.TrimSpace(each.Body)
		if each.ID == message.ID || body == "" || fileNameLike.MatchString(body) {
			continue
		}
		if len(body) > 200 {
			body = body[:200] + "…"
		}
		result.around = append(result.around, fmt.Sprintf("%s: %s", each.SenderName, body))
	}
	return result, nil
}

func abs(value int64) int64 {
	if value < 0 {
		return -value
	}
	return value
}
