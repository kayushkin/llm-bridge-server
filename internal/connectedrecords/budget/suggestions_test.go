package budget

import (
	"errors"
	"testing"
)

func TestSuggestionsWaitForTheOperatorAndOnlyAnAcceptWritesACategory(t *testing.T) {
	s := openTestStore(t)
	checking := mustAccount(t, s, AccountInput{Name: "Checking", Kind: "checking"})
	mustImport(t, s, "wells_fargo_csv", checking.ID, wellsFargoHeader+
		`"11/03/2026","AIRLINE TICKET","-300.00","","Posted"`+"\n"+
		`"11/02/2026","TIRE SHOP","-200.00","","Posted"`+"\n"+
		`"11/01/2026","PAYMENT TO A FRIEND","-40.00","","Posted"`+"\n"+
		`"10/31/2026","HARDWARE STORE","-25.00","","Posted"`+"\n")
	flights, _ := s.CreateCategory(Category{Name: "Flights", Kind: "expense"})
	car, _ := s.CreateCategory(Category{Name: "Car", Kind: "expense"})
	household, _ := s.CreateCategory(Category{Name: "Household", Kind: "expense"})
	candidates, err := s.ListSuggestionCandidates(10, "")
	if err != nil || len(candidates) != 4 {
		t.Fatalf("candidates = %v, %v", candidates, err)
	}
	byText := map[string]string{}
	for _, c := range candidates {
		byText[c.Description] = c.TransactionID
	}
	if _, err := s.CreateSuggestions(SuggestionBatch{OperationID: "operation_test", Model: "test-model", Suggestions: []SuggestionInput{
		{TransactionID: byText["AIRLINE TICKET"], CategoryID: flights.ID, Confidence: 0.95},
		{TransactionID: byText["TIRE SHOP"], CategoryID: flights.ID, Confidence: 0.4},
		{TransactionID: byText["PAYMENT TO A FRIEND"], Confidence: 0.9, Rationale: "a person"},
		{TransactionID: byText["HARDWARE STORE"], CategoryID: household.ID, Confidence: 0.8},
	}}); err != nil {
		t.Fatal(err)
	}
	if spending, _ := s.SpendingByCategory("2026-11"); len(spending) != 1 || spending[0].CategoryID == flights.ID {
		t.Fatalf("a suggestion changed the books before anyone accepted it: %+v", spending)
	}
	if left, _ := s.ListSuggestionCandidates(10, ""); len(left) != 0 {
		t.Fatalf("transactions with a pending suggestion are still candidates: %+v", left)
	}
	pending, err := s.ListSuggestions("pending", 0)
	if err != nil || len(pending) != 4 {
		t.Fatalf("pending = %v, %v", pending, err)
	}
	id := map[string]string{}
	for _, p := range pending {
		id[p.Description] = p.ID
	}
	// Someone sorts the hardware purchase by hand before the review.
	if _, err := s.SetTransactionCategories(byText["HARDWARE STORE"], []CategorySplit{{CategoryID: household.ID, AmountCents: 2500}}); err != nil {
		t.Fatal(err)
	}
	result, err := s.DecideSuggestions("the operator, in a test", "", []SuggestionDecision{
		{SuggestionID: id["AIRLINE TICKET"], Action: "accept"},
		{SuggestionID: id["TIRE SHOP"], Action: "accept", CategoryID: car.ID},
		{SuggestionID: id["PAYMENT TO A FRIEND"], Action: "reject"},
		{SuggestionID: id["HARDWARE STORE"], Action: "accept"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Accepted != 1 || result.Edited != 1 || result.Rejected != 1 || len(result.Stale) != 1 {
		t.Fatalf("result = %+v", result)
	}
	spending, _ := s.SpendingByCategory("2026-11")
	totals := map[string]int64{}
	for _, c := range spending {
		totals[c.CategoryID] = c.TotalCents
	}
	if totals[flights.ID] != 30000 || totals[car.ID] != 20000 {
		t.Fatalf("November = %+v, want the ticket under Flights and the tires under Car", spending)
	}
	if _, err := s.DecideSuggestions("the operator, in a test", "", []SuggestionDecision{{SuggestionID: id["AIRLINE TICKET"], Action: "reject"}}); !errors.Is(err, ErrConflict) {
		t.Fatalf("deciding a suggestion twice = %v, want a conflict", err)
	}
	// The rejected one is a candidate again for a later run.
	if again, _ := s.ListSuggestionCandidates(10, ""); len(again) != 1 || again[0].Description != "PAYMENT TO A FRIEND" {
		t.Fatalf("candidates after review = %+v", again)
	}
}

func TestSuggestionsRefuseEquityCategoriesAndUnknownTransactions(t *testing.T) {
	s := openTestStore(t)
	categories, _ := s.ListCategories()
	var opening string
	for _, c := range categories {
		if c.Role == "opening_balances" {
			opening = c.ID
		}
	}
	checking := mustAccount(t, s, AccountInput{Name: "Checking", Kind: "checking"})
	mustImport(t, s, "wells_fargo_csv", checking.ID, wellsFargoHeader+`"11/03/2026","X","-1.00","","Posted"`+"\n")
	candidates, _ := s.ListSuggestionCandidates(1, "")
	if _, err := s.CreateSuggestions(SuggestionBatch{OperationID: "o", Model: "m", Suggestions: []SuggestionInput{{TransactionID: candidates[0].TransactionID, CategoryID: opening, Confidence: 0.5}}}); !errors.Is(err, ErrInvalid) {
		t.Errorf("suggesting an equity category = %v, want invalid", err)
	}
	if _, err := s.CreateSuggestions(SuggestionBatch{OperationID: "o", Model: "m", Suggestions: []SuggestionInput{{TransactionID: "transaction_999999", Confidence: 0.5}}}); !errors.Is(err, ErrInvalid) {
		t.Errorf("suggesting for a missing transaction = %v, want invalid", err)
	}
}

func TestADecisionNeedsToSayWhoDecidedAndCandidatesFilterByDate(t *testing.T) {
	s := openTestStore(t)
	checking := mustAccount(t, s, AccountInput{Name: "Checking", Kind: "checking"})
	mustImport(t, s, "wells_fargo_csv", checking.ID, wellsFargoHeader+
		`"11/03/2026","NEW","-1.00","","Posted"`+"\n"+
		`"09/03/2026","OLD","-2.00","","Posted"`+"\n")
	old, err := s.ListSuggestionCandidates(10, "2026-10-06")
	if err != nil || len(old) != 1 || old[0].Description != "OLD" {
		t.Fatalf("candidates before 2026-10-06 = %+v, %v", old, err)
	}
	household, _ := s.CreateCategory(Category{Name: "Household", Kind: "expense"})
	if _, err := s.CreateSuggestions(SuggestionBatch{OperationID: "o", Model: "m", Suggestions: []SuggestionInput{{TransactionID: old[0].TransactionID, CategoryID: household.ID, Confidence: 0.5}}}); err != nil {
		t.Fatal(err)
	}
	pending, _ := s.ListSuggestions("pending", 0)
	if _, err := s.DecideSuggestions("  ", "", []SuggestionDecision{{SuggestionID: pending[0].ID, Action: "accept"}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a decision with no decided_by = %v, want invalid", err)
	}
	if _, err := s.DecideSuggestions("a standing instruction", "", []SuggestionDecision{{SuggestionID: pending[0].ID, Action: "accept"}}); err != nil {
		t.Fatal(err)
	}
	accepted, _ := s.ListSuggestions("accepted", 0)
	if len(accepted) != 1 || accepted[0].DecidedBy != "a standing instruction" {
		t.Fatalf("accepted = %+v", accepted)
	}
	read, err := s.GetTransaction(old[0].TransactionID)
	if err != nil || read.CategoryDecision == nil || read.CategoryDecision.DecidedBy != "a standing instruction" {
		t.Fatalf("the transaction does not say who decided its category: %+v, %v", read.CategoryDecision, err)
	}
	home, _ := s.CreateCategory(Category{Name: "Home", Kind: "expense"})
	under, _ := s.CreateCategory(Category{Name: "Furniture", Kind: "expense", ParentID: home.ID})
	if _, err := s.SetTransactionCategories(old[0].TransactionID, []CategorySplit{{CategoryID: under.ID, AmountCents: 200}}); err != nil {
		t.Fatal(err)
	}
	if byParent, _ := s.ListTransactions(TransactionFilter{CategoryID: home.ID, IncludeSubcategories: true}); len(byParent) != 1 {
		t.Fatalf("a parent category with include_subcategories = %+v, want the furniture purchase", byParent)
	}
	if onlyParent, _ := s.ListTransactions(TransactionFilter{CategoryID: home.ID}); len(onlyParent) != 0 {
		t.Fatalf("a parent category alone = %+v, want nothing", onlyParent)
	}
	monthly, err := s.SpendingByMonth("2026-09", "2026-11")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, m := range monthly {
		got[m.Month+" "+m.Kind] += m.TotalCents
	}
	if got["2026-09 expense"] != 200 || got["2026-11 uncategorized"] != 100 {
		t.Fatalf("monthly = %+v", monthly)
	}
}

// recheckedLedger holds four sorted transactions, one for each way a category
// comes about, and answers their ids by description.
func recheckedLedger(t *testing.T) (*Ledger, map[string]string, Category, Category) {
	t.Helper()
	s := openTestStore(t)
	food, _ := s.CreateCategory(Category{Name: "Food", Kind: "expense"})
	home, _ := s.CreateCategory(Category{Name: "Home", Kind: "expense"})
	if _, err := s.CreatePayee(Payee{Name: "Grocer", DefaultCategoryID: food.ID, Patterns: []string{"GROCER"}}); err != nil {
		t.Fatal(err)
	}
	checking := mustAccount(t, s, AccountInput{Name: "Checking", Kind: "checking"})
	mustImport(t, s, "wells_fargo_csv", checking.ID, wellsFargoHeader+
		`"11/04/2026","GROCER 12","-10.00","","Posted"`+"\n"+
		`"11/03/2026","CHOSEN BY A PERSON","-20.00","","Posted"`+"\n"+
		`"11/02/2026","A BEST GUESS","-30.00","","Posted"`+"\n"+
		`"11/01/2026","SORTED BY HAND","-40.00","","Posted"`+"\n")
	id := map[string]string{}
	transactions, err := s.ListTransactions(TransactionFilter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, transaction := range transactions {
		id[transaction.Description] = transaction.ID
	}
	for text, basis := range map[string]string{"CHOSEN BY A PERSON": "", "A BEST GUESS": "best_guess"} {
		decide(t, s, SuggestionInput{TransactionID: id[text], CategoryID: food.ID, Confidence: 0.5}, basis)
	}
	if _, err := s.SetTransactionCategories(id["SORTED BY HAND"], []CategorySplit{{CategoryID: food.ID, AmountCents: 4000}}); err != nil {
		t.Fatal(err)
	}
	return s, id, food, home
}

func decide(t *testing.T, s *Ledger, in SuggestionInput, basis string) {
	t.Helper()
	if err := tryToDecide(t, s, in, basis); err != nil {
		t.Fatal(err)
	}
}

func tryToDecide(t *testing.T, s *Ledger, in SuggestionInput, basis string) error {
	t.Helper()
	if _, err := s.CreateSuggestions(SuggestionBatch{OperationID: "o", Model: "m", Suggestions: []SuggestionInput{in}}); err != nil {
		t.Fatal(err)
	}
	pending, err := s.ListSuggestions("pending", 0)
	if err != nil || len(pending) == 0 {
		t.Fatalf("pending = %+v, %v", pending, err)
	}
	_, err = s.DecideSuggestions("a test", basis, []SuggestionDecision{{SuggestionID: pending[len(pending)-1].ID, Action: "accept"}})
	return err
}

func categoryOf(t *testing.T, s *Ledger, transactionID string) string {
	t.Helper()
	transaction, err := s.GetTransaction(transactionID)
	if err != nil {
		t.Fatal(err)
	}
	for _, posting := range transaction.Postings {
		if posting.CategoryID != "" {
			return posting.CategoryID
		}
	}
	return ""
}

func TestARecheckOffersEverySortedTransactionWithWhereItsCategoryCameFrom(t *testing.T) {
	s, _, food, _ := recheckedLedger(t)
	candidates, err := s.ListRecheckCandidates(10, 0)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, c := range candidates {
		if c.CategoryID != food.ID {
			t.Errorf("%s has category %s, want %s", c.Description, c.CategoryID, food.ID)
		}
		got[c.Description] = c.CategorySource
	}
	want := map[string]string{"GROCER 12": "payee_rule", "CHOSEN BY A PERSON": "person", "A BEST GUESS": "best_guess", "SORTED BY HAND": "unrecorded"}
	for text, source := range want {
		if got[text] != source {
			t.Errorf("%s: source %q, want %q", text, got[text], source)
		}
	}
	if len(got) != len(want) {
		t.Errorf("candidates = %v, want %v", got, want)
	}
}

func TestOnlyAPersonReplacesACategoryAPersonChose(t *testing.T) {
	s, id, food, home := recheckedLedger(t)
	for text, refused := range map[string]bool{"GROCER 12": false, "A BEST GUESS": false, "CHOSEN BY A PERSON": true, "SORTED BY HAND": true} {
		err := tryToDecide(t, s, SuggestionInput{TransactionID: id[text], CategoryID: home.ID, ReplacesCategoryID: food.ID, Confidence: 0.9}, "readers_agreed")
		if refused != errors.Is(err, ErrConflict) || (!refused && err != nil) {
			t.Errorf("%s: readers' decision = %v, want refused %v", text, err, refused)
		}
		want := home.ID
		if refused {
			want = food.ID
		}
		if got := categoryOf(t, s, id[text]); got != want {
			t.Errorf("%s: category %s, want %s", text, got, want)
		}
	}
	decide(t, s, SuggestionInput{TransactionID: id["CHOSEN BY A PERSON"], CategoryID: home.ID, ReplacesCategoryID: food.ID, Confidence: 0.9}, "person")
	if got := categoryOf(t, s, id["CHOSEN BY A PERSON"]); got != home.ID {
		t.Errorf("a person's own decision left the category at %s, want %s", got, home.ID)
	}
}

func TestARecheckThatAgreesIsConfirmedAndOneThatWaitedTooLongIsStale(t *testing.T) {
	s, id, food, home := recheckedLedger(t)
	if _, err := s.CreateSuggestions(SuggestionBatch{OperationID: "o1,o2", Model: "m1,m2", Suggestions: []SuggestionInput{
		{TransactionID: id["GROCER 12"], CategoryID: food.ID, ReplacesCategoryID: food.ID, Confidence: 0.9},
		{TransactionID: id["A BEST GUESS"], CategoryID: home.ID, ReplacesCategoryID: food.ID, Confidence: 0.9},
	}}); err != nil {
		t.Fatal(err)
	}
	if confirmed, _ := s.ListSuggestions("confirmed", 0); len(confirmed) != 1 || confirmed[0].TransactionID != id["GROCER 12"] {
		t.Fatalf("confirmed = %+v", confirmed)
	}
	pending, _ := s.ListSuggestions("pending", 0)
	if len(pending) != 1 || pending[0].ReplacesCategoryPath != "Food" {
		t.Fatalf("pending = %+v, want the best guess, replacing Food", pending)
	}
	// Everything read since the clock's now, or waiting, is left out.
	if left, _ := s.ListRecheckCandidates(10, 1_800_000_000); len(left) != 1 || left[0].Description != "SORTED BY HAND" {
		t.Fatalf("not checked since now = %+v", left)
	}
	if _, err := s.SetTransactionCategories(id["A BEST GUESS"], []CategorySplit{{CategoryID: home.ID, AmountCents: 1000}, {CategoryID: food.ID, AmountCents: 2000}}); err != nil {
		t.Fatal(err)
	}
	result, err := s.DecideSuggestions("a test", "readers_agreed", []SuggestionDecision{{SuggestionID: pending[0].ID, Action: "accept"}})
	if err != nil || len(result.Stale) != 1 {
		t.Fatalf("deciding on a transaction split meanwhile = %+v, %v, want it stale", result, err)
	}
}

func TestARecheckAsksAPersonOnlyWhenAModelNamesAnotherCategory(t *testing.T) {
	s, id, food, _ := recheckedLedger(t)
	if _, err := s.CreateSuggestions(SuggestionBatch{OperationID: "o1,o2", Model: "m1,m2", Suggestions: []SuggestionInput{
		{TransactionID: id["A BEST GUESS"], ReplacesCategoryID: food.ID},
		{TransactionID: id["GROCER 12"], ReplacesCategoryID: food.ID, NeedsReview: true},
	}}); err != nil {
		t.Fatal(err)
	}
	if untold, _ := s.ListSuggestions("cannot_tell", 0); len(untold) != 1 || untold[0].TransactionID != id["A BEST GUESS"] {
		t.Errorf("cannot_tell = %+v, want the one no model could tell", untold)
	}
	if pending, _ := s.ListSuggestions("pending", 0); len(pending) != 1 || pending[0].TransactionID != id["GROCER 12"] {
		t.Errorf("pending = %+v, want the one the models differ on", pending)
	}
	if got := categoryOf(t, s, id["A BEST GUESS"]); got != food.ID {
		t.Errorf("category %s, want it left at %s", got, food.ID)
	}
}

func TestAPayeesDefaultCategoryChangesAndMovesNoTransaction(t *testing.T) {
	s, id, food, home := recheckedLedger(t)
	payees, _ := s.ListPayees()
	if _, err := s.SetPayeeDefaultCategory(payees[0].ID, nil); !errors.Is(err, ErrInvalid) {
		t.Errorf("no category given = %v, want invalid", err)
	}
	missing := "category_999999"
	if _, err := s.SetPayeeDefaultCategory(payees[0].ID, &missing); !errors.Is(err, ErrInvalid) {
		t.Errorf("a missing category = %v, want invalid", err)
	}
	changed, err := s.SetPayeeDefaultCategory(payees[0].ID, &home.ID)
	if err != nil || changed.DefaultCategoryID != home.ID {
		t.Fatalf("changed = %+v, %v", changed, err)
	}
	if got := categoryOf(t, s, id["GROCER 12"]); got != food.ID {
		t.Errorf("changing the payee moved a transaction to %s", got)
	}
}
