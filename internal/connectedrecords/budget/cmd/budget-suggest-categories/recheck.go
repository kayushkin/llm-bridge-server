package main

import (
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/budget"
)

// recheck has two models, each on its own and neither told the category a
// transaction has, sort transactions again, and records one suggestion for
// each: confirmed when either model gives the category it already has, the
// new category when both give the same other one, cannot_tell when both say
// only the owner knows, and a question for a person otherwise. It changes no
// category: a decision on the suggestions does.
func (r runner) recheck(secondModelRole string, limit, batchSize, concurrency int, notCheckedSince int64, maximumCost float64) error {
	if secondModelRole == r.modelRole {
		return fmt.Errorf("both model roles are %q; a recheck needs two models", secondModelRole)
	}
	if batchSize < 1 || concurrency < 1 {
		return fmt.Errorf("-batch %d and -concurrency %d must each be at least 1", batchSize, concurrency)
	}
	var candidates []budget.RecheckCandidate
	if err := r.getJSON(fmt.Sprintf("%s/category-suggestions/recheck-candidates?limit=%d&not_checked_since=%d", r.budgetStoreURL, limit, notCheckedSince), &candidates); err != nil {
		return fmt.Errorf("read candidates: %w", err)
	}
	if len(candidates) == 0 {
		log.Printf("nothing to recheck")
		return nil
	}
	taxonomy, categoryByValue, err := r.taxonomy(false)
	if err != nil {
		return fmt.Errorf("build taxonomy: %w", err)
	}
	paths := map[string]string{}
	for path, id := range categoryByValue {
		paths[id] = path
	}
	log.Printf("rechecking %d transactions against %d categories with %s and %s, %d per batch", len(candidates), len(categoryByValue), r.modelRole, secondModelRole, batchSize)

	runKey := time.Now().UTC().Format("20060102T150405")
	var (
		group    sync.WaitGroup
		lock     sync.Mutex
		failures []error
		totals   recheckTotals
		slots    = make(chan struct{}, concurrency)
	)
	for start := 0; start < len(candidates); start += batchSize {
		batch := candidates[start:min(start+batchSize, len(candidates))]
		number := start / batchSize
		group.Add(1)
		go func() {
			defer group.Done()
			asked := make([]budget.SuggestionCandidate, len(batch))
			for i, c := range batch {
				asked[i] = c.SuggestionCandidate
			}
			var readings [2]reading
			var errors [2]error
			var both sync.WaitGroup
			for side, role := range []string{r.modelRole, secondModelRole} {
				both.Add(1)
				go func() {
					defer both.Done()
					slots <- struct{}{}
					defer func() { <-slots }()
					readings[side], errors[side] = r.ask(role, fmt.Sprintf("%s-recheck-%s-%d-%d", commandName, runKey, number, side), asked, taxonomy, categoryByValue, maximumCost)
				}()
			}
			both.Wait()
			lock.Lock()
			defer lock.Unlock()
			for side := range errors {
				if errors[side] != nil {
					failures = append(failures, fmt.Errorf("batch %d: %w", number, errors[side]))
					return
				}
			}
			combined, counted := combineReadings(batch, readings, paths)
			if _, err := r.record(combined); err != nil {
				failures = append(failures, fmt.Errorf("batch %d: %w", number, err))
				return
			}
			totals.add(counted)
			log.Printf("batch %d: %+v", number, counted)
		}()
	}
	group.Wait()
	log.Printf("all batches: %+v", totals)
	if len(failures) > 0 {
		return fmt.Errorf("%d batches failed, and nothing was recorded for them; the first: %w", len(failures), failures[0])
	}
	return nil
}

// recheckTotals counts what a recheck found.
type recheckTotals struct {
	Confirmed, BothGiveAnother, ReadersDiffer, NeitherCanTell, Unanswered int
}

func (t *recheckTotals) add(other recheckTotals) {
	t.Confirmed += other.Confirmed
	t.BothGiveAnother += other.BothGiveAnother
	t.ReadersDiffer += other.ReadersDiffer
	t.NeitherCanTell += other.NeitherCanTell
	t.Unanswered += other.Unanswered
}

// combineReadings makes one suggestion per transaction from the two models'
// answers. An item either model did not answer is left out, so a later run
// with -not-checked-since reads it again.
func combineReadings(batch []budget.RecheckCandidate, readings [2]reading, paths map[string]string) (budget.SuggestionBatch, recheckTotals) {
	var answers [2]map[string]budget.SuggestionInput
	for side, read := range readings {
		answers[side] = map[string]budget.SuggestionInput{}
		for _, suggestion := range read.suggestions {
			answers[side][suggestion.TransactionID] = suggestion
		}
	}
	said := func(side int, answer budget.SuggestionInput) string {
		path := paths[answer.CategoryID]
		if answer.CategoryID == "" {
			path = needsOperatorValue
		}
		return fmt.Sprintf("%s: %s, %d%% (%s)", readings[side].model, path, int(answer.Confidence*100+0.5), answer.Rationale)
	}
	out := budget.SuggestionBatch{
		OperationID: readings[0].operationID + "," + readings[1].operationID,
		Model:       readings[0].model + "," + readings[1].model,
		Suggestions: []budget.SuggestionInput{},
	}
	var totals recheckTotals
	for _, candidate := range batch {
		first, answeredFirst := answers[0][candidate.TransactionID]
		second, answeredSecond := answers[1][candidate.TransactionID]
		if !answeredFirst || !answeredSecond {
			totals.Unanswered++
			continue
		}
		suggestion := budget.SuggestionInput{
			TransactionID:      candidate.TransactionID,
			ReplacesCategoryID: candidate.CategoryID,
			Rationale:          said(0, first) + "; " + said(1, second),
		}
		switch {
		case first.CategoryID == candidate.CategoryID || second.CategoryID == candidate.CategoryID:
			totals.Confirmed++
			suggestion.CategoryID = candidate.CategoryID
			suggestion.Confidence = confidenceIn(candidate.CategoryID, first, second)
		case first.CategoryID != "" && first.CategoryID == second.CategoryID:
			totals.BothGiveAnother++
			suggestion.CategoryID = first.CategoryID
			suggestion.Confidence = min(first.Confidence, second.Confidence)
			suggestion.NeedsReview = first.NeedsReview || second.NeedsReview
		case first.CategoryID == "" && second.CategoryID == "":
			// Nothing speaks against the category it has, so nobody is asked.
			totals.NeitherCanTell++
		default:
			totals.ReadersDiffer++
			suggestion.NeedsReview = true
		}
		out.Suggestions = append(out.Suggestions, suggestion)
	}
	return out, totals
}

// confidenceIn is the lower of the two confidences when both models gave the
// category, and otherwise the confidence of the one that did.
func confidenceIn(categoryID string, first, second budget.SuggestionInput) float64 {
	switch {
	case first.CategoryID != categoryID:
		return second.Confidence
	case second.CategoryID != categoryID:
		return first.Confidence
	}
	return min(first.Confidence, second.Confidence)
}
