package api_test

import (
	"testing"
)

// The board's card list, a column's card page and search read limit and offset
// with the parse error thrown away. ?limit=abc became 0, which on a column means
// the WHOLE column and on search the default page, so the caller got a 200 and a
// page it never asked for. Each now refuses the value with a 400.
func TestCardListsAndSearchRefuseALimitThatIsNotAWholeNumber(t *testing.T) {
	h, _, cleanup := setup(t)
	defer cleanup()
	boardID := mkBoard(t, h, "Limits")
	columnID := mkColumn(t, h, boardID, "To do", "")

	for _, path := range []string{
		"/boards/" + boardID + "/cards?limit=abc",
		"/boards/" + boardID + "/cards?limit=-5",
		"/columns/" + columnID + "/cards?limit=abc",
		"/columns/" + columnID + "/cards?limit=-5",
		"/columns/" + columnID + "/cards?offset=abc",
		"/columns/" + columnID + "/cards?offset=-1",
		"/search?q=invoice&limit=abc",
		"/search?q=invoice&limit=-5",
	} {
		if w := do(t, h, "GET", path, nil); w.Code != 400 {
			t.Errorf("GET %s = %d, want 400 (body %s)", path, w.Code, w.Body.String())
		}
	}
	for _, path := range []string{
		"/boards/" + boardID + "/cards",
		"/boards/" + boardID + "/cards?limit=5",
		"/columns/" + columnID + "/cards?limit=5&offset=0",
		"/search?q=invoice&limit=5",
	} {
		if w := do(t, h, "GET", path, nil); w.Code != 200 {
			t.Errorf("GET %s = %d, want 200 (body %s)", path, w.Code, w.Body.String())
		}
	}
}
