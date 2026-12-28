package budget

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// suggestionStatuses: pending waits for the operator; accepted took the
// model's category; edited took the operator's instead; rejected took
// nothing; superseded was replaced by a newer suggestion; stale found the
// transaction already sorted by someone else when it was decided; confirmed
// names the category the transaction already had, so there is nothing to
// decide, and says which model checked it and when; cannot_tell is a recheck
// in which no model could tell without the owner, so the category stays and
// nobody is asked.
var suggestionStatuses = []string{"pending", "accepted", "edited", "rejected", "superseded", "stale", "confirmed", "cannot_tell"}

// CategorySuggestion is a model's category for one transaction, with what
// the operator needs to judge it.
type CategorySuggestion struct {
	ID                string  `json:"id"`
	TransactionID     string  `json:"transaction_id"`
	CategoryID        string  `json:"category_id"` // empty: the model said a person must decide
	CategoryPath      string  `json:"category_path"`
	Confidence        float64 `json:"confidence"`
	Rationale         string  `json:"rationale"`
	NeedsReview       bool    `json:"needs_review"`
	Model             string  `json:"model"`
	OperationID       string  `json:"operation_id"`
	Status            string  `json:"status"`
	DecidedCategoryID string  `json:"decided_category_id"`
	DecidedAt         int64   `json:"decided_at"`
	DecidedBy         string  `json:"decided_by"`
	DecisionBasis     string  `json:"decision_basis"` // vocabulary.go: decisionBases; empty until decided
	// The category the transaction had when this was suggested, which an
	// accept replaces; empty when it was Uncategorized.
	ReplacesCategoryID   string `json:"replaces_category_id"`
	ReplacesCategoryPath string `json:"replaces_category_path"`
	CreatedAt            int64  `json:"created_at"`
	// The transaction, for reading without a second call.
	OccurredOn  string `json:"occurred_on"`
	Description string `json:"description"`
	AmountCents int64  `json:"amount_cents"` // the category side: spending positive, money in negative
	AccountID   string `json:"account_id"`
	AccountName string `json:"account_name"`
}

// SuggestionCandidate is a transaction still wholly Uncategorized with no
// pending suggestion: what a categorizer should look at next.
type SuggestionCandidate struct {
	TransactionID string `json:"transaction_id"`
	OccurredOn    string `json:"occurred_on"`
	Description   string `json:"description"`
	AmountCents   int64  `json:"amount_cents"` // the category side: spending positive, money in negative
	AccountName   string `json:"account_name"`
	AccountKind   string `json:"account_kind"`
	PayeeName     string `json:"payee_name"`
}

// CategoryPaths names every category by its path, "Food > Groceries", for
// showing to a person or a model. Keyed by id.
func (s *Ledger) CategoryPaths() (map[string]string, error) {
	categories, err := s.ListCategories()
	if err != nil {
		return nil, err
	}
	byID := map[string]Category{}
	for _, c := range categories {
		byID[c.ID] = c
	}
	paths := map[string]string{}
	for _, c := range categories {
		parts := []string{c.Name}
		for parent := c.ParentID; parent != ""; parent = byID[parent].ParentID {
			parts = append([]string{byID[parent].Name}, parts...)
		}
		paths[c.ID] = strings.Join(parts, " > ")
	}
	return paths, nil
}

// onlyCategoryPosting is a transaction's posting on category when that is its
// one category posting, or "" when the transaction is split or stands in
// another category.
func onlyCategoryPosting(q queryer, transactionID, category string) (string, error) {
	rows, err := q.Query(`SELECT id, category_id FROM postings WHERE transaction_id = $1 AND category_id IS NOT NULL`, transactionID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var postingID, categoryID string
	count := 0
	for rows.Next() {
		if err := rows.Scan(&postingID, &categoryID); err != nil {
			return "", err
		}
		count++
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	if count != 1 || categoryID != category {
		return "", nil
	}
	return postingID, nil
}

// ListSuggestionCandidates returns up to limit transactions, newest first,
// that are wholly Uncategorized and have no pending suggestion; with before
// set ('YYYY-MM-DD'), only those dated earlier.
func (s *Ledger) ListSuggestionCandidates(limit int, before string) ([]SuggestionCandidate, error) {
	limit, err := pageLimit(limit, 200, 2000)
	if err != nil {
		return nil, err
	}
	if err := validDate("before", before, false); err != nil {
		return nil, err
	}
	uncategorized, err := categoryIDForRole(s.db, "uncategorized")
	if err != nil {
		return nil, err
	}
	// One row per transaction: its one category posting, and its first
	// account posting by number (SQLite's GROUP BY took whichever it met).
	rows, err := s.db.Query(`SELECT id, occurred_on, description, amount_cents, account_name, account_kind, payee_name FROM (
		SELECT DISTINCT ON (t.id) t.id, t.occurred_on, t.seq, t.description, pc.amount_cents, a.name AS account_name, a.kind AS account_kind, COALESCE(py.name,'') AS payee_name
		FROM transactions t
		JOIN postings pc ON pc.transaction_id = t.id AND pc.category_id = $1
		JOIN postings pa ON pa.transaction_id = t.id AND pa.account_id IS NOT NULL
		JOIN accounts a ON a.id = pa.account_id
		LEFT JOIN payees py ON py.id = t.payee_id
		WHERE t.status != 'void'
		AND (SELECT COUNT(*) FROM postings p WHERE p.transaction_id = t.id AND p.category_id IS NOT NULL) = 1
		AND NOT EXISTS (SELECT 1 FROM category_suggestions cs WHERE cs.transaction_id = t.id AND cs.status = 'pending')
		AND ($2 = '' OR t.occurred_on < $3)
		ORDER BY t.id, pa.seq) candidates
		ORDER BY occurred_on DESC, seq DESC LIMIT $4`, uncategorized, before, before, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SuggestionCandidate{}
	for rows.Next() {
		var c SuggestionCandidate
		if err := rows.Scan(&c.TransactionID, &c.OccurredOn, &c.Description, &c.AmountCents, &c.AccountName, &c.AccountKind, &c.PayeeName); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// RecheckCandidate is a transaction that already has a category, for models
// to read again. CategoryID and CategorySource are for the caller to compare
// answers with, never for the model, which would lean toward them.
type RecheckCandidate struct {
	SuggestionCandidate
	CategoryID     string `json:"category_id"`
	CategorySource string `json:"category_source"` // vocabulary.go: categorySources
}

// ListRecheckCandidates returns up to limit transactions, newest first, that
// are one account posting and one posting on an expense or income category,
// have no pending suggestion, and have no suggestion made since
// notCheckedSince (epoch seconds; 0 asks for every one). A split transaction
// is a person's own work or a loan's schedule, so it is not offered.
func (s *Ledger) ListRecheckCandidates(limit int, notCheckedSince int64) ([]RecheckCandidate, error) {
	limit, err := pageLimit(limit, 200, 2000)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT t.id, t.occurred_on, t.description, pc.amount_cents, a.name, a.kind, COALESCE(py.name,''), pc.category_id
		FROM transactions t
		JOIN postings pc ON pc.transaction_id = t.id AND pc.category_id IS NOT NULL
		JOIN categories c ON c.id = pc.category_id
		JOIN postings pa ON pa.transaction_id = t.id AND pa.account_id IS NOT NULL
		JOIN accounts a ON a.id = pa.account_id
		LEFT JOIN payees py ON py.id = t.payee_id
		WHERE t.status != 'void' AND c.kind IN ('expense','income')
		AND (SELECT COUNT(*) FROM postings p WHERE p.transaction_id = t.id) = 2
		AND NOT EXISTS (SELECT 1 FROM category_suggestions cs WHERE cs.transaction_id = t.id AND (cs.status = 'pending' OR ($1 > 0 AND cs.created_at >= $1)))
		ORDER BY t.occurred_on DESC, t.seq DESC LIMIT $2`, notCheckedSince, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RecheckCandidate{}
	for rows.Next() {
		var c RecheckCandidate
		if err := rows.Scan(&c.TransactionID, &c.OccurredOn, &c.Description, &c.AmountCents, &c.AccountName, &c.AccountKind, &c.PayeeName, &c.CategoryID); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	for i := range out {
		if out[i].CategorySource, err = categorySource(s.db, out[i].TransactionID, out[i].CategoryID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// categorySource says where the category a transaction has came from: the
// basis of the newest decision that wrote it, else its payee's default
// category, else unrecorded.
func categorySource(q queryer, transactionID, categoryID string) (string, error) {
	var written, basis string
	err := q.QueryRow(`SELECT COALESCE(decided_category_id, category_id, ''), decision_basis FROM category_suggestions
		WHERE transaction_id = $1 AND status IN ('accepted','edited') ORDER BY decided_at DESC, seq DESC LIMIT 1`, transactionID).Scan(&written, &basis)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if err == nil && written == categoryID {
		return basis, nil
	}
	var payeeDefault string
	if err := q.QueryRow(`SELECT COALESCE(p.default_category_id,'') FROM transactions t LEFT JOIN payees p ON p.id = t.payee_id WHERE t.id = $1`, transactionID).Scan(&payeeDefault); err != nil {
		return "", err
	}
	if payeeDefault == categoryID {
		return categorySourcePayeeRule, nil
	}
	return categorySourceUnrecorded, nil
}

// SuggestionInput is one suggestion as a categorizer reports it.
type SuggestionInput struct {
	TransactionID string  `json:"transaction_id"`
	CategoryID    string  `json:"category_id"`
	Confidence    float64 `json:"confidence"`
	Rationale     string  `json:"rationale"`
	NeedsReview   bool    `json:"needs_review"`
	// The category the transaction had when it was read, for a recheck. A
	// suggestion naming the same one is recorded as confirmed, and one naming
	// none that needs no review as cannot_tell.
	ReplacesCategoryID string `json:"replaces_category_id"`
}

// SuggestionBatch is one categorizer run's suggestions.
type SuggestionBatch struct {
	OperationID string            `json:"operation_id"`
	Model       string            `json:"model"`
	Suggestions []SuggestionInput `json:"suggestions"`
}

// CreateSuggestions records a run's suggestions. A category must be an
// expense or income category; an empty one means a person must decide. Each
// supersedes any pending suggestion for the same transaction. All or nothing.
func (s *Ledger) CreateSuggestions(batch SuggestionBatch) (int, error) {
	if strings.TrimSpace(batch.OperationID) == "" || strings.TrimSpace(batch.Model) == "" {
		return 0, fmt.Errorf("%w: operation_id and model are required: say what produced the suggestions", ErrInvalid)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	now := s.unixNow()
	// sortable refuses a category no transaction may be sorted into.
	sortable := func(i int, field, id string) error {
		var kind string
		if err := tx.QueryRow(`SELECT kind FROM categories WHERE id = $1`, id).Scan(&kind); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("%w: suggestion %d %s %q does not exist", ErrInvalid, i, field, id)
			}
			return err
		}
		if kind != "expense" && kind != "income" {
			return fmt.Errorf("%w: suggestion %d %s names a %s category; only expense and income categories may be suggested or replaced", ErrInvalid, i, field, kind)
		}
		return nil
	}
	for i, in := range batch.Suggestions {
		if err := requireExists(tx, "transactions", fmt.Sprintf("suggestion %d transaction_id", i), in.TransactionID); err != nil {
			return 0, err
		}
		if in.Confidence < 0 || in.Confidence > 1 {
			return 0, fmt.Errorf("%w: suggestion %d confidence %v is not between 0 and 1", ErrInvalid, i, in.Confidence)
		}
		var categoryID, replacesCategoryID any
		status := "pending"
		if in.CategoryID != "" {
			if err := sortable(i, "category_id", in.CategoryID); err != nil {
				return 0, err
			}
			categoryID = in.CategoryID
		}
		if in.ReplacesCategoryID != "" {
			if err := sortable(i, "replaces_category_id", in.ReplacesCategoryID); err != nil {
				return 0, err
			}
			replacesCategoryID = in.ReplacesCategoryID
			status = recheckedStatus(in)
		}
		if _, err := tx.Exec(`UPDATE category_suggestions SET status = 'superseded', decided_at = $1, decided_by = 'budget-store: a newer suggestion replaced it' WHERE transaction_id = $2 AND status = 'pending'`, now, in.TransactionID); err != nil {
			return 0, err
		}
		seq, id, err := mintID(tx, "category_suggestions", "category_suggestion")
		if err != nil {
			return 0, err
		}
		if _, err := tx.Exec(`INSERT INTO category_suggestions (seq, id, transaction_id, category_id, confidence, rationale, needs_review, model, operation_id, status, replaces_category_id, created_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`,
			seq, id, in.TransactionID, categoryID, in.Confidence, in.Rationale, boolInt(in.NeedsReview), batch.Model, batch.OperationID, status, replacesCategoryID, now); err != nil {
			return 0, err
		}
	}
	return len(batch.Suggestions), tx.Commit()
}

// recheckedStatus is the status a recheck's suggestion starts with: pending
// only when it leaves something for a person to decide.
func recheckedStatus(in SuggestionInput) string {
	switch {
	case in.CategoryID == in.ReplacesCategoryID:
		return "confirmed"
	case in.CategoryID == "" && !in.NeedsReview:
		return "cannot_tell"
	}
	return "pending"
}

// ListSuggestions returns suggestions with the given status (all when
// empty), with each transaction's date, text, amount and account, ordered by
// suggested category and then date, so a reviewer reads like with like.
func (s *Ledger) ListSuggestions(status string, limit int) ([]CategorySuggestion, error) {
	if status != "" {
		if err := requireOneOf("status", status, suggestionStatuses); err != nil {
			return nil, err
		}
	}
	limit, err := pageLimit(limit, 2000, 5000)
	if err != nil {
		return nil, err
	}
	paths, err := s.CategoryPaths()
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT cs.id, cs.transaction_id, COALESCE(cs.category_id,''), cs.confidence, cs.rationale, cs.needs_review, cs.model, cs.operation_id,
		cs.status, COALESCE(cs.decided_category_id,''), cs.decided_at, cs.decided_by, cs.decision_basis, COALESCE(cs.replaces_category_id,''), cs.created_at, t.occurred_on, t.description,
		COALESCE((SELECT SUM(amount_cents) FROM postings WHERE transaction_id = t.id AND category_id IS NOT NULL), 0),
		COALESCE((SELECT a.id FROM postings p JOIN accounts a ON a.id = p.account_id WHERE p.transaction_id = t.id ORDER BY p.seq LIMIT 1), ''),
		COALESCE((SELECT a.name FROM postings p JOIN accounts a ON a.id = p.account_id WHERE p.transaction_id = t.id ORDER BY p.seq LIMIT 1), '')
		FROM category_suggestions cs JOIN transactions t ON t.id = cs.transaction_id
		WHERE ($1 = '' OR cs.status = $2) ORDER BY cs.seq LIMIT $3`, status, status, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CategorySuggestion{}
	for rows.Next() {
		var c CategorySuggestion
		var needsReview int
		if err := rows.Scan(&c.ID, &c.TransactionID, &c.CategoryID, &c.Confidence, &c.Rationale, &needsReview, &c.Model, &c.OperationID,
			&c.Status, &c.DecidedCategoryID, &c.DecidedAt, &c.DecidedBy, &c.DecisionBasis, &c.ReplacesCategoryID, &c.CreatedAt, &c.OccurredOn, &c.Description, &c.AmountCents, &c.AccountID, &c.AccountName); err != nil {
			return nil, err
		}
		c.NeedsReview = needsReview == 1
		c.CategoryPath = paths[c.CategoryID]
		c.ReplacesCategoryPath = paths[c.ReplacesCategoryID]
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// SuggestionDecision is the operator's answer to one suggestion: accept, or
// reject. CategoryID on an accept overrides the model's category.
type SuggestionDecision struct {
	SuggestionID string `json:"suggestion_id"`
	Action       string `json:"action"` // accept | reject
	CategoryID   string `json:"category_id"`
}

// DecisionResult counts what DecideSuggestions did.
type DecisionResult struct {
	Accepted int      `json:"accepted"`
	Edited   int      `json:"edited"`
	Rejected int      `json:"rejected"`
	Stale    []string `json:"stale"` // suggestions whose transaction someone already sorted or split
}

// DecideSuggestions applies decisions. Accepting writes the category onto the
// transaction's one category posting, while that still stands where it stood
// when the suggestion was made: on Uncategorized, or on the category the
// suggestion replaces. A transaction someone sorted or split meanwhile is
// left alone and its suggestion marked stale. basis is one of decisionBases,
// a person's when empty; a decision on any other basis that would replace a
// category a person chose is a conflict.
// A decision on a suggestion that is not pending is a 409. decidedBy says
// who decided, in their words, and is kept on every suggestion decided, so a
// category the operator chose can be told from one they let a model guess.
// All or nothing.
func (s *Ledger) DecideSuggestions(decidedBy, basis string, decisions []SuggestionDecision) (DecisionResult, error) {
	result := DecisionResult{Stale: []string{}}
	decidedBy = strings.TrimSpace(decidedBy)
	if decidedBy == "" {
		return result, fmt.Errorf("%w: decided_by is required: say who decided", ErrInvalid)
	}
	if basis == "" {
		basis = decisionBasisPerson
	}
	if err := requireOneOf("decision_basis", basis, decisionBases); err != nil {
		return result, err
	}
	if len(decisions) == 0 {
		return result, fmt.Errorf("%w: no decisions", ErrInvalid)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	uncategorized, err := categoryIDForRole(tx, "uncategorized")
	if err != nil {
		return result, err
	}
	pass := decisionPass{tx: tx, uncategorized: uncategorized, decidedBy: decidedBy, basis: basis, now: s.unixNow()}
	for i, d := range decisions {
		status, err := pass.decide(d)
		if err != nil {
			return result, fmt.Errorf("decision %d: %w", i, err)
		}
		switch status {
		case "accepted":
			result.Accepted++
		case "edited":
			result.Edited++
		case "rejected":
			result.Rejected++
		case "stale":
			result.Stale = append(result.Stale, d.SuggestionID)
		}
	}
	return result, tx.Commit()
}

// decisionPass is what every decision of one DecideSuggestions call shares.
type decisionPass struct {
	tx            *sql.Tx
	uncategorized string // the category id a suggestion that replaces none stands on
	decidedBy     string
	basis         string
	now           int64
}

// decide applies one decision and answers the status its suggestion now has.
func (p decisionPass) decide(d SuggestionDecision) (string, error) {
	var transactionID, suggested, status, replaces string
	err := p.tx.QueryRow(`SELECT transaction_id, COALESCE(category_id,''), status, COALESCE(replaces_category_id,'') FROM category_suggestions WHERE id = $1`, d.SuggestionID).Scan(&transactionID, &suggested, &status, &replaces)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("%w: suggestion %q does not exist", ErrInvalid, d.SuggestionID)
	}
	if err != nil {
		return "", err
	}
	if status != "pending" {
		return "", fmt.Errorf("%w: %s is already %s", ErrConflict, d.SuggestionID, status)
	}
	switch d.Action {
	case "reject":
		return "rejected", p.settle(d.SuggestionID, "rejected", "")
	case "accept":
	default:
		return "", fmt.Errorf("%w: action %q is not accept or reject", ErrInvalid, d.Action)
	}
	chosen, err := p.chosenCategory(d, suggested)
	if err != nil {
		return "", err
	}
	postingID, err := p.postingToSort(transactionID, replaces)
	if err != nil {
		return "", err
	}
	if postingID == "" {
		return "stale", p.settle(d.SuggestionID, "stale", "")
	}
	if _, err := p.tx.Exec(`UPDATE postings SET category_id = $1 WHERE id = $2`, chosen, postingID); err != nil {
		return "", err
	}
	if _, err := p.tx.Exec(`UPDATE transactions SET updated_at = $1 WHERE id = $2`, p.now, transactionID); err != nil {
		return "", err
	}
	if chosen != suggested {
		return "edited", p.settle(d.SuggestionID, "edited", chosen)
	}
	return "accepted", p.settle(d.SuggestionID, "accepted", "")
}

// chosenCategory is the category an accept writes: the one the decision names,
// or else the suggested one, and always one a transaction may be sorted into.
func (p decisionPass) chosenCategory(d SuggestionDecision, suggested string) (string, error) {
	chosen := suggested
	if d.CategoryID != "" {
		chosen = d.CategoryID
	}
	if chosen == "" {
		return "", fmt.Errorf("%w: %s has no suggested category; give category_id to accept it", ErrInvalid, d.SuggestionID)
	}
	var kind string
	err := p.tx.QueryRow(`SELECT kind FROM categories WHERE id = $1`, chosen).Scan(&kind)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("%w: category_id %q does not exist", ErrInvalid, chosen)
	}
	if err != nil {
		return "", err
	}
	if kind != "expense" && kind != "income" {
		return "", fmt.Errorf("%w: a transaction can only be sorted into an expense or income category, not %s", ErrInvalid, kind)
	}
	return chosen, nil
}

// postingToSort is the transaction's one category posting while it stands
// where it stood when the suggestion was made, and "" once someone has sorted
// or split it. A category a person chose is a conflict for any other basis.
func (p decisionPass) postingToSort(transactionID, replaces string) (string, error) {
	if replaces == "" {
		return onlyCategoryPosting(p.tx, transactionID, p.uncategorized)
	}
	postingID, err := onlyCategoryPosting(p.tx, transactionID, replaces)
	if err != nil || postingID == "" || p.basis == decisionBasisPerson {
		return postingID, err
	}
	source, err := categorySource(p.tx, transactionID, replaces)
	if err != nil {
		return "", err
	}
	if source == decisionBasisPerson || source == categorySourceUnrecorded {
		return "", fmt.Errorf("%w: a person chose the category of %s, so only a person's decision replaces it", ErrConflict, transactionID)
	}
	return postingID, nil
}

// settle writes how a suggestion was decided. decidedCategoryID is the
// category an edit chose in place of the suggested one, else "".
func (p decisionPass) settle(suggestionID, status, decidedCategoryID string) error {
	_, err := p.tx.Exec(`UPDATE category_suggestions SET status = $1, decided_category_id = NULLIF($2, ''), decided_at = $3, decided_by = $4, decision_basis = $5 WHERE id = $6`,
		status, decidedCategoryID, p.now, p.decidedBy, p.basis, suggestionID)
	return err
}
