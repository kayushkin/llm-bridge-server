package db

import (
	"slices"
	"testing"
	"time"
)

func TestTicketOverview(t *testing.T) {
	store := newTestStore(t)
	_, err := store.db.Exec(`
		INSERT INTO boards (id,name,created_at,updated_at) VALUES ('b','Desk',now(),now());
		INSERT INTO columns (id,board_id,name,position,lifecycle_state,created_at,updated_at) VALUES
			('open','b','Open',1,'open',now(),now()), ('done','b','Done',2,'resolved',now(),now());
		INSERT INTO items (id,type,title,tags,created_at,updated_at)
			SELECT id, 'todo', id, '["tag"]', created, created FROM (VALUES
				('ticket',now()-interval '9 days'),('recent',now()),('plain',now()),
				('old',now()-interval '12 days'),('deleted',now())) AS fixture(id,created);
		UPDATE items SET deleted_at=now() WHERE id='deleted';
		INSERT INTO placements SELECT id,'b',CASE WHEN id IN ('recent','old') THEN 'done' ELSE 'open' END,
			1,now(),now() FROM items;
		INSERT INTO tickets (card_id, requester_principal_id, channel, created_at, updated_at)
			SELECT id,'requester','email',now(),now() FROM items WHERE id <> 'plain';
		INSERT INTO card_assignments VALUES ('ticket','owner','',now());
		INSERT INTO card_links VALUES ('a','ticket','email','mail:a','',now()),('b','recent','email','mail:a','',now()),
			('c','ticket','project','project','',now());
		INSERT INTO card_events (id,card_id,board_id,kind,clock_state,detail,occurred_at,recorded_at,supersedes_event_id) VALUES
			('first','ticket','','email_received','running','{"entity_ref":"mail:a"}','2026-01-05',now(),''),
			('fix','ticket','','email_received','running','{"entity_ref":"mail:a"}','2026-01-02T00:00:00Z',now(),'first'),
			('removed','ticket','','email_sent','paused','{"entity_ref":"mail:b"}','2026-01-06',now(),''),
			('other','ticket','other','email_sent','paused','{"entity_ref":"mail:a"}','2026-01-08',now(),'');`)
	if err != nil {
		t.Fatal(err)
	}
	boards, err := store.ListMatchingBoards(false, true)
	if err != nil || len(boards) != 1 || boards[0].ID != "b" {
		t.Fatalf("ticket boards: %v, %v", boards, err)
	}
	for window, want := range map[string][]string{
		"week_open": {"recent", "ticket"}, "all": {"recent", "ticket", "old"},
		"open": {"ticket"}, "resolved": {"recent", "old"},
	} {
		view, err := store.TicketOverview("b", window, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, row := range view.Tickets {
			ids = append(ids, row.CardID)
			if row.CardID == "ticket" {
				if row.LastEmailAt == nil || row.LastEmailAt.Format(time.RFC3339) != "2026-01-02T00:00:00Z" ||
					!slices.Equal(row.AssigneeIDs, []string{"owner"}) || !slices.Equal(row.ProjectIDs, []string{"project"}) {
					t.Fatalf("wrong ticket: %+v", row)
				}
			} else if row.LastEmailAt != nil {
				t.Fatalf("invented mail date on %s", row.CardID)
			}
			if (len(row.SharedEmailRefs) > 0) != (row.CardID != "old" && (window == "week_open" || window == "all")) {
				t.Fatalf("wrong shared links for %s in %s", row.CardID, window)
			}
		}
		if !slices.Equal(ids, want) {
			t.Fatalf("%s: got %v, want %v", window, ids, want)
		}
	}
	if _, err := store.db.Exec(`UPDATE items SET deleted_at = now() WHERE id <> 'plain'`); err != nil {
		t.Fatal(err)
	}
	boards, err = store.ListMatchingBoards(false, true)
	if err != nil || len(boards) != 0 {
		t.Fatalf("board with only ordinary cards should be excluded: %v, %v", boards, err)
	}
}
