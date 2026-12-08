package store

import (
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

func TestCountChatsWithBriefRevisionsCountsChatsNotRevisions(t *testing.T) {
	s := testStore(t)
	for _, revision := range []struct{ sessionID, id string }{{"br_1", "sbrev_1"}, {"br_1", "sbrev_2"}, {"br_2", "sbrev_3"}} {
		if err := s.ApplySessionBriefUpdate(SessionBriefUpdate{SessionID: revision.sessionID,
			Revision: msg.SessionBriefRevision{ID: revision.id, OverallGoal: "g"}}); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	if count, err := s.CountChatsWithBriefRevisionsBetween(now.Add(-time.Hour), now.Add(time.Hour)); err != nil || count != 2 {
		t.Fatalf("count %d, %v; want 2 chats", count, err)
	}
	if count, err := s.CountChatsWithBriefRevisionsBetween(now.Add(-48*time.Hour), now.Add(-24*time.Hour)); err != nil || count != 0 {
		t.Fatalf("an earlier window: count %d, %v; want 0", count, err)
	}
}
