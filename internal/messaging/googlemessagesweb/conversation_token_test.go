package gmessageswebbridge

import (
	"encoding/base64"
	"testing"
)

func token(fields ...[2]string) string {
	var raw []byte
	for _, field := range fields {
		number := field[0][0] - '0'
		raw = append(raw, number<<3|2, byte(len(field[1])))
		raw = append(raw, field[1]...)
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

func TestParseConversationTokenTellsOneToOneFromGroup(t *testing.T) {
	direct, err := ParseConversationToken(token([2]string{"1", "\x01\x02\x03\x04\x05\x06\x07\x08"}, [2]string{"2", "39"}))
	if err != nil {
		t.Fatal(err)
	}
	if !direct.OneToOne || direct.GoogleConversationID != "39" {
		t.Fatalf("one-to-one token read as %+v", direct)
	}
	group, err := ParseConversationToken(token([2]string{"2", "22"}))
	if err != nil {
		t.Fatal(err)
	}
	if group.OneToOne || group.GoogleConversationID != "22" {
		t.Fatalf("group token read as %+v", group)
	}
}

func TestParseConversationTokenRefusesWhatItCannotRead(t *testing.T) {
	for _, bad := range []string{"not base64!", token([2]string{"1", "x"}), base64.RawURLEncoding.EncodeToString([]byte{0x08, 0x01})} {
		if _, err := ParseConversationToken(bad); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}
