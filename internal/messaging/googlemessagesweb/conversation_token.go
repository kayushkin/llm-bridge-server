package gmessageswebbridge

import (
	"encoding/base64"
	"fmt"
	"strings"
)

// A Messages for web conversation id is the token in the page's address
// (/web/conversations/<token>): base64url of a protobuf message made of
// length-delimited fields. Field 2 is Google's own conversation id, the one
// mautrix-gmessages puts after its login prefix ("1.39" is conversation 39).
// A one-to-one conversation's token also carries field 1; a group's carries
// field 2 alone. Measured 2026-10-30 against every conversation both this
// bridge and mautrix-gmessages carried: all 18 the mautrix bridge marked
// one-to-one had field 1, none of its 25 groups did.

// ConversationToken is what a conversation id says.
type ConversationToken struct {
	// GoogleConversationID is field 2.
	GoogleConversationID string
	// OneToOne is true when field 1 is present.
	OneToOne bool
}

// ParseConversationToken reads a conversation id. A token that is not
// base64url protobuf of length-delimited fields, or has no field 2, is an
// error: the page changed what it puts in its addresses.
func ParseConversationToken(conversationID string) (ConversationToken, error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(conversationID, "="))
	if err != nil {
		return ConversationToken{}, fmt.Errorf("conversation id %q is not base64url: %w", conversationID, err)
	}
	var token ConversationToken
	for index := 0; index < len(raw); {
		key, used := readVarint(raw[index:])
		if used == 0 {
			return ConversationToken{}, fmt.Errorf("conversation id %q: a field key runs past the end", conversationID)
		}
		index += used
		if key&7 != 2 {
			return ConversationToken{}, fmt.Errorf("conversation id %q: field %d has wire type %d, not length-delimited", conversationID, key>>3, key&7)
		}
		length, used := readVarint(raw[index:])
		if used == 0 || index+used+int(length) > len(raw) {
			return ConversationToken{}, fmt.Errorf("conversation id %q: field %d runs past the end", conversationID, key>>3)
		}
		index += used
		value := raw[index : index+int(length)]
		index += int(length)
		switch key >> 3 {
		case 1:
			token.OneToOne = true
		case 2:
			token.GoogleConversationID = string(value)
		}
	}
	if token.GoogleConversationID == "" {
		return ConversationToken{}, fmt.Errorf("conversation id %q has no Google conversation id (field 2)", conversationID)
	}
	return token, nil
}

// readVarint reads a protobuf varint; used is 0 when it does not end.
func readVarint(data []byte) (value uint64, used int) {
	for shift := 0; used < len(data) && shift < 64; shift += 7 {
		b := data[used]
		used++
		value |= uint64(b&0x7f) << shift
		if b&0x80 == 0 {
			return value, used
		}
	}
	return 0, 0
}
