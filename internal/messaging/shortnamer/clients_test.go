package shortnamer

import (
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/messaging/matrix"
)

// A fake of the short-name-store contract: pages of names, a 404 namespace,
// and a 409 on a taken path.
func TestRoomFactsUsePeopleStoreNamesAndTellTheKindsApart(t *testing.T) {
	conversations := []matrix.Conversation{
		{RoomID: "!dm:x", Name: "kim_l", Platform: "discord", DirectMessagePartnerUserID: "@discord_1:x",
			Members: []matrix.ConversationMember{{UserID: "@discord_1:x", DisplayName: "kim_l"}}},
		{RoomID: "!tg:x", Name: "Bob", Platform: "telegram", Members: []matrix.ConversationMember{{UserID: "@telegram_2:x", DisplayName: "Bob"}}},
		{RoomID: "!group:x", Name: "NYC", Platform: "gmessages", MemberCount: 5,
			Members: []matrix.ConversationMember{{UserID: "@g_1:x", DisplayName: "A"}, {UserID: "@g_2:x", DisplayName: "B"}}},
		{RoomID: "!chan:x", Name: "#general", Platform: "discord", Members: []matrix.ConversationMember{{UserID: "@discord_3:x"}}},
	}
	rooms := RoomsFromConversations(conversations, map[string]string{"@discord_1:x": "Kim Park"},
		map[string]DiscordChannel{"!chan:x": {ServerID: "s", ServerName: "Pretend", ChannelName: "general"}})
	want := []struct{ kind, partner string }{{KindDirectMessage, "Kim Park"}, {KindDirectMessage, "Bob"}, {KindGroup, ""}, {KindDiscordChannel, ""}}
	for i, room := range rooms {
		if room.Kind != want[i].kind || room.DirectMessagePartnerName != want[i].partner {
			t.Errorf("room %s: %s %q, want %s %q", room.RoomID, room.Kind, room.DirectMessagePartnerName, want[i].kind, want[i].partner)
		}
	}
	if rooms[3].Discord == nil || rooms[3].Discord.ServerName != "Pretend" {
		t.Errorf("channel facts %+v", rooms[3])
	}
}
