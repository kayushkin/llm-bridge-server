package googlemessagesweb

// MessageContent is the content of an m.room.message this bridge sends.
type MessageContent struct {
	MessageType string     `json:"msgtype"`
	Body        string     `json:"body"`
	URL         string     `json:"url,omitempty"`
	Info        *MediaInfo `json:"info,omitempty"`
	// NewContent and RelatesTo make the message an edit of another.
	NewContent *MessageContent  `json:"m.new_content,omitempty"`
	RelatesTo  *MessageRelation `json:"m.relates_to,omitempty"`
}

// MediaInfo describes the file behind a message's URL.
type MediaInfo struct {
	MimeType string `json:"mimetype"`
	Size     int    `json:"size"`
}

// MessageRelation ties a message to the one it edits.
type MessageRelation struct {
	RelationType string `json:"rel_type"`
	EventID      string `json:"event_id"`
}

func textContent(text string) MessageContent {
	return MessageContent{MessageType: "m.text", Body: text}
}

func noticeContent(text string) MessageContent {
	return MessageContent{MessageType: "m.notice", Body: text}
}

// editOf is content as an edit that takes the place of the event eventID. Its
// own top level is what a client that knows no edits shows.
func editOf(eventID string, content MessageContent) MessageContent {
	edit := content
	edit.NewContent = &content
	edit.RelatesTo = &MessageRelation{RelationType: "m.replace", EventID: eventID}
	return edit
}
