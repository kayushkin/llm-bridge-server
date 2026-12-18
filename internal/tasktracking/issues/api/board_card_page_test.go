package api_test

import (
	"fmt"
	"net/url"
	"reflect"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/model"
)

func TestGlobalBoardPageFiltersBeforePagingAcrossColumns(t *testing.T) {
	d := buildContentDesk(t)
	response := requestAs(t, d.h, asService, "POST", "/boards/"+d.boardID+"/columns", model.CreateColumnRequest{Name: "Resolved"})
	mustStatus(t, response, 201, "second column")
	var column model.Column
	decodeSuccessfulResponse(t, response, &column)
	mustStatus(t, requestAs(t, d.h, asService, "PATCH", "/columns/"+column.ID, map[string]any{"lifecycle_state": "resolved"}), 200, "lifecycle")
	priority := 4
	response = requestAs(t, d.h, asService, "POST", "/boards/"+d.boardID+"/cards", model.CreateCardRequest{Title: "late urgent", Priority: &priority, ColumnID: column.ID})
	mustStatus(t, response, 201, "card in second column")
	var created model.CardView
	decodeSuccessfulResponse(t, response, &created)
	d.titleOf[created.Placement.CardID] = "late urgent"
	base := "/boards/" + d.boardID + "/card-page"
	var seen []string
	for offset := 0; offset < 6; offset += 2 {
		w := requestAs(t, d.h, asService, "GET", fmt.Sprintf("%s?limit=2&offset=%d&sort=priority", base, offset), nil)
		mustStatus(t, w, 200, "global page")
		var page model.BoardCardPage
		decodeSuccessfulResponse(t, w, &page)
		if page.Total != 6 || len(page.Cards) != 2 || len(page.Columns) != 2 {
			t.Fatalf("wrong page: %+v", page)
		}
		seen = append(seen, d.titles(page.Cards)...)
	}
	if want := []string{"late urgent", "chargeback", "printer", "invoice", "laptop", "refund"}; !reflect.DeepEqual(seen, want) {
		t.Fatalf("global order %v, want %v", seen, want)
	}
	for _, test := range []struct {
		query string
		want  []string
		total int
	}{
		{"exclude_lifecycle=resolved&sort=priority&limit=2", []string{"chargeback", "printer"}, 5},
		{"lifecycle=resolved&limit=25", []string{"late urgent"}, 1},
		{"assignee=" + alice + "&limit=25", []string{"invoice"}, 1},
		{"unassigned=true&tag=billing&priority=3&limit=1", []string{"chargeback"}, 1},
		{"q=INVOICE&limit=1", []string{"invoice"}, 1},
		{"card_id=" + created.Placement.CardID + "&limit=1", []string{"late urgent"}, 1},
		{"card_id=absent&limit=1", []string{}, 0},
		{"priority_label=absent&limit=1", []string{}, 0},
		{"created_from=" + url.QueryEscape("2030-01-01T00:00:00Z") + "&limit=1", []string{}, 0},
		{"limit=2&offset=999", []string{}, 6},
	} {
		w := requestAs(t, d.h, asService, "GET", base+"?"+test.query, nil)
		mustStatus(t, w, 200, test.query)
		var page model.BoardCardPage
		decodeSuccessfulResponse(t, w, &page)
		if got := d.titles(page.Cards); !reflect.DeepEqual(got, test.want) || page.Total != test.total {
			t.Errorf("%s: cards %v total %d", test.query, got, page.Total)
		}
	}
	for _, query := range []string{"limit=0", "limit=1&offset=-1", "limit=1&lifecycle=guess", "limit=1&sort=guess", "limit=1&created_from=bad", "limit=1&priority=3&priority_label=other"} {
		mustStatus(t, requestAs(t, d.h, asService, "GET", base+"?"+query, nil), 400, query)
	}
}

func TestGlobalBoardPageRequiresBoardViewAccess(t *testing.T) {
	h, grants, _ := setupWithPrincipalEnforcement(t)
	f := buildTwoBoards(t, h, grants)
	mustStatus(t, requestAs(t, h, asPrincipal(bob), "GET", "/boards/"+f.financeBoardID+"/card-page?limit=25", nil), 200, "read-only granted board")
	mustStatus(t, requestAs(t, h, asPrincipal(bob), "GET", "/boards/"+f.supportBoardID+"/card-page?limit=25", nil), 404, "ungranted board")
	mustStatus(t, requestAs(t, h, nil, "GET", "/boards/"+f.financeBoardID+"/card-page?limit=25", nil), 401, "anonymous board")
}

func TestTicketOverviewChecksBoardAccessBeforeRevision(t *testing.T) {
	h, grants, _ := setupWithPrincipalEnforcement(t)
	f := buildTwoBoards(t, h, grants)
	path := "/boards/" + f.financeBoardID + "/ticket-overview?window=open"
	headers := asPrincipal(bob)
	first := requestAs(t, h, headers, "GET", path, nil)
	mustStatus(t, first, 200, "granted board")
	tag := first.Header().Get("ETag")
	if tag == "" {
		t.Fatal("missing overview revision")
	}
	for _, condition := range []string{tag, `"older", W/` + tag, "*"} {
		headers["If-None-Match"] = condition
		unchanged := requestAs(t, h, headers, "GET", path, nil)
		mustStatus(t, unchanged, 304, "unchanged overview")
		if unchanged.Body.Len() != 0 || unchanged.Header().Get("ETag") != tag {
			t.Fatalf("expected the same ETag and no body for %s", condition)
		}
	}
	headers["If-None-Match"] = tag
	mustStatus(t, requestAs(t, h, headers, "GET", "/boards/"+f.supportBoardID+"/ticket-overview?window=open", nil), 404, "ungranted board")
	mustStatus(t, requestAs(t, h, nil, "GET", path, nil), 401, "anonymous")
	mustStatus(t, requestAs(t, h, headers, "GET", path+"x", nil), 400, "unknown window")
	mkLifecycleColumn(t, h, f.financeBoardID, "Another", model.TicketLifecycleNew)
	mustStatus(t, requestAs(t, h, headers, "GET", path, nil), 200, "changed columns")
}

func TestTicketOverviewEmptyBoardReturnsArrays(t *testing.T) {
	h, _, cleanup := setup(t)
	defer cleanup()
	boardID := mkBoard(t, h, "Empty")
	response := do(t, h, "GET", "/boards/"+boardID+"/ticket-overview?window=all", nil)
	var overview model.TicketOverview
	decodeSuccessfulResponse(t, response, &overview)
	if overview.BoardID != boardID || overview.Columns == nil || overview.Tickets == nil {
		t.Fatalf("expected the board ID and two arrays, got %s", response.Body.String())
	}
}
