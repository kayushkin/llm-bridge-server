// Command budget-suggest-categories asks a model to suggest a category for
// each transaction budget-store holds as Uncategorized, and records the
// suggestions there for the operator to accept, change or reject. It writes
// no category onto any transaction itself.
//
// With -recheck it reads transactions that already have a category instead,
// and asks two models, neither told the category (recheck.go).
//
// Each batch is one classification.run operation on llm-bridge-server, with
// the store's own categories as the only answers allowed. budget-store and
// the operations answer inside the bridge, reached through recordsaccess's
// three settings (LLM_BRIDGE_URL, LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN and
// LLM_BRIDGE_RECORDS_OWNER_PRINCIPAL_ID, whose books).
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/budget"
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/recordsaccess"
	"github.com/kayushkin/llm-bridge/msg"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// needsOperatorValue is the answer a model gives when only the operator can
// say what a transaction was for.
const needsOperatorValue = "Needs the operator"

const categoryAxis = "category"

func main() {
	limit := flag.Int("limit", 200, "the most transactions to categorize in this run")
	batchSize := flag.Int("batch", 100, "transactions per classification.run operation")
	maximumCostPerBatch := flag.Float64("max-cost-per-batch", 2, "list-price ceiling in US dollars for one operation")
	before := flag.String("before", "", "only transactions dated before this day (YYYY-MM-DD)")
	mustChoose := flag.Bool("must-choose", false, "offer no \""+needsOperatorValue+"\" answer, so the model gives its best guess for every transaction; for when the operator asked for best guesses")
	recheck := flag.Bool("recheck", false, "read transactions that already have a category again, with both model roles, and record what they say")
	notCheckedSince := flag.Int64("not-checked-since", 0, "with -recheck, leave out transactions a model has read since this moment (epoch seconds), to carry on a run that stopped")
	concurrency := flag.Int("concurrency", 1, "with -recheck, operations to run at once; the server runs a few at a time for everyone")
	flag.Parse()

	settings, err := newSettingsRegistry(servicesettings.ProcessEnvironment())
	if err != nil {
		log.Fatalf("read settings: %v", err)
	}
	if err := settings.CheckRequired(); err != nil {
		log.Fatalf("read settings: %v", err)
	}
	access, err := recordsaccess.Open(settings)
	if err != nil {
		log.Fatalf("read settings: %v", err)
	}
	run := runner{
		budgetStoreURL: access.StoreURL(recordsaccess.BudgetPath),
		bridgeURL:      access.BridgeURL,
		organizationID: settings.String(settingOrganizationID),
		modelRole:      settings.String(settingModelRole),
		client:         &http.Client{Timeout: 60 * time.Second},
	}

	if *recheck {
		if err := run.recheck(settings.String(settingSecondModelRole), *limit, *batchSize, *concurrency, *notCheckedSince, *maximumCostPerBatch); err != nil {
			log.Fatalf("recheck: %v", err)
		}
		return
	}

	var candidates []budget.SuggestionCandidate
	if err := run.getJSON(fmt.Sprintf("%s/category-suggestions/candidates?limit=%d&before=%s", run.budgetStoreURL, *limit, url.QueryEscape(*before)), &candidates); err != nil {
		log.Fatalf("read candidates: %v", err)
	}
	if len(candidates) == 0 {
		log.Printf("nothing to categorize")
		return
	}
	taxonomy, categoryByValue, err := run.taxonomy(*mustChoose)
	if err != nil {
		log.Fatalf("build taxonomy: %v", err)
	}
	log.Printf("categorizing %d transactions against %d categories, %d per batch, model role %s, must choose %v", len(candidates), len(categoryByValue), *batchSize, run.modelRole, *mustChoose)
	runKey := time.Now().UTC().Format("20060102T150405")
	for start := 0; start < len(candidates); start += *batchSize {
		batch := candidates[start:min(start+*batchSize, len(candidates))]
		created, err := run.categorize(runKey, start / *batchSize, batch, taxonomy, categoryByValue, *maximumCostPerBatch)
		if err != nil {
			log.Fatalf("batch starting at %d: %v", start, err)
		}
		log.Printf("batch %d: %d suggestions recorded", start / *batchSize, created)
	}
}

type runner struct {
	budgetStoreURL, bridgeURL, organizationID, modelRole string
	client                                               *http.Client
}

// taxonomy offers every expense and income category by its path, plus, unless
// mustChoose, the answer that sends a transaction to the operator. It returns
// the map from
// each offered value back to the category id it stands for; the map lives
// only for this run, built from the same read.
func (r runner) taxonomy(mustChoose bool) (msg.ClassificationTaxonomy, map[string]string, error) {
	var categories []budget.Category
	if err := r.getJSON(r.budgetStoreURL+"/categories", &categories); err != nil {
		return msg.ClassificationTaxonomy{}, nil, err
	}
	var paths map[string]string
	if err := r.getJSON(r.budgetStoreURL+"/category-paths", &paths); err != nil {
		return msg.ClassificationTaxonomy{}, nil, err
	}
	categoryByValue := map[string]string{}
	var values []msg.ClassificationValue
	for _, c := range categories {
		if c.ArchivedAt != 0 || (c.Kind != "expense" && c.Kind != "income") {
			continue
		}
		path := paths[c.ID]
		if _, taken := categoryByValue[path]; taken {
			return msg.ClassificationTaxonomy{}, nil, fmt.Errorf("two categories share the path %q; rename one", path)
		}
		categoryByValue[path] = c.ID
		description := "money spent"
		if c.Kind == "income" {
			description = "money received"
		}
		values = append(values, msg.ClassificationValue{ID: c.ID, Name: path, Description: description})
	}
	sort.Slice(values, func(i, j int) bool { return values[i].Name < values[j].Name })
	axisDescription := "What the money was for. Choose the most specific category that fits; a parent category only when no child fits. Refunds of a purchase go under Refunds."
	if mustChoose {
		axisDescription += " The account holder asked for your best guess on every transaction, so always choose one, and put how unsure you are in the confidence and rationale. A payment to a person: guess from the note, the amount and the rest of the text."
	} else {
		values = append(values, msg.ClassificationValue{Name: needsOperatorValue,
			Description: "Only the account holder can say what this was for: a payment to or from a person (Venmo, Zelle, Cash App, a PayPal transfer to a person, a check), a transfer whose other side is unclear, or a merchant you cannot identify from the text. A PayPal or Square charge that names a merchant is a purchase from that merchant, not this."})
	}
	taxonomy := msg.ClassificationTaxonomy{
		Name:   "budget categories",
		Domain: "one transaction from a person's own checking account, credit card or retirement account; the text gives the date, the account, the bank's description and whether money was spent or received",
		Axes: []msg.ClassificationAxis{{
			Name:        categoryAxis,
			Description: axisDescription,
			Values:      values,
			Required:    true,
		}},
	}
	if err := taxonomy.Validate(); err != nil {
		return msg.ClassificationTaxonomy{}, nil, err
	}
	return taxonomy, categoryByValue, nil
}

func itemText(c budget.SuggestionCandidate) string {
	direction := fmt.Sprintf("spent $%d.%02d", c.AmountCents/100, c.AmountCents%100)
	if c.AmountCents < 0 {
		direction = fmt.Sprintf("received $%d.%02d", -c.AmountCents/100, (-c.AmountCents)%100)
	}
	text := fmt.Sprintf("%s | %s account %q | %s | %s", c.OccurredOn, c.AccountKind, c.AccountName, c.Description, direction)
	if c.PayeeName != "" {
		text += " | payee: " + c.PayeeName
	}
	return text
}

func (r runner) categorize(runKey string, batchNumber int, batch []budget.SuggestionCandidate, taxonomy msg.ClassificationTaxonomy, categoryByValue map[string]string, maximumCost float64) (int, error) {
	answer, err := r.ask(r.modelRole, fmt.Sprintf("%s-%s-%d", commandName, runKey, batchNumber), batch, taxonomy, categoryByValue, maximumCost)
	if err != nil {
		return 0, err
	}
	return r.record(budget.SuggestionBatch{OperationID: answer.operationID, Model: answer.model, Suggestions: answer.suggestions})
}

// reading is one model's answer to a batch, a suggestion per item answered.
type reading struct {
	operationID, model string
	suggestions        []budget.SuggestionInput
}

// ask has one model role sort a batch, as one classification.run operation.
func (r runner) ask(modelRole, idempotencyKey string, batch []budget.SuggestionCandidate, taxonomy msg.ClassificationTaxonomy, categoryByValue map[string]string, maximumCost float64) (reading, error) {
	items := make([]msg.ClassificationItem, len(batch))
	for i, c := range batch {
		items[i] = msg.ClassificationItem{ID: c.TransactionID, Text: itemText(c)}
	}
	input, err := json.Marshal(msg.ClassificationRunInput{Taxonomy: &taxonomy, Items: items, Model: modelRole})
	if err != nil {
		return reading{}, err
	}
	intent, err := json.Marshal(msg.OperationIntent{
		Type:           msg.OperationTypeClassificationRun,
		OrganizationID: r.organizationID,
		IdempotencyKey: idempotencyKey,
		Input:          input,
		MaximumCostUSD: maximumCost,
	})
	if err != nil {
		return reading{}, err
	}
	var receipt msg.OperationReceipt
	if err := r.send(http.MethodPost, r.bridgeURL+"/operations", intent, &receipt); err != nil {
		return reading{}, fmt.Errorf("start operation: %w", err)
	}
	deadline := time.Now().Add(20 * time.Minute)
	for !receipt.State.IsTerminal() {
		if time.Now().After(deadline) {
			return reading{}, fmt.Errorf("operation %s still %s after 20 minutes", receipt.ID, receipt.State)
		}
		time.Sleep(5 * time.Second)
		if err := r.send(http.MethodGet, r.bridgeURL+"/operations/"+receipt.ID, nil, &receipt); err != nil {
			return reading{}, fmt.Errorf("read operation %s: %w", receipt.ID, err)
		}
	}
	if receipt.State != msg.OperationStateSucceeded {
		return reading{}, fmt.Errorf("operation %s ended %s: %s", receipt.ID, receipt.State, receiptError(receipt))
	}
	var result msg.ClassificationRunResult
	if err := json.Unmarshal(receipt.Result, &result); err != nil {
		return reading{}, fmt.Errorf("operation %s result: %w", receipt.ID, err)
	}
	asked := map[string]bool{}
	for _, c := range batch {
		asked[c.TransactionID] = true
	}
	suggestions := []budget.SuggestionInput{}
	for _, item := range result.Items {
		if !asked[item.ID] {
			return reading{}, fmt.Errorf("operation %s answered for %q, which this batch did not ask about", receipt.ID, item.ID)
		}
		suggestion := budget.SuggestionInput{TransactionID: item.ID, Confidence: item.Confidence, Rationale: item.Rationale, NeedsReview: item.NeedsReview}
		values := item.Values[categoryAxis]
		switch {
		case len(values) == 1 && values[0] != needsOperatorValue:
			categoryID, found := categoryByValue[values[0]]
			if !found {
				return reading{}, fmt.Errorf("operation %s gave %s the value %q, which this run did not offer", receipt.ID, item.ID, values[0])
			}
			suggestion.CategoryID = categoryID
		case len(values) == 1:
			// The model says the operator must decide: no category.
		default:
			suggestion.NeedsReview = true
		}
		suggestions = append(suggestions, suggestion)
	}
	return reading{operationID: receipt.ID, model: answeredBy(receipt), suggestions: suggestions}, nil
}

// record keeps a batch of suggestions in budget-store.
func (r runner) record(batch budget.SuggestionBatch) (int, error) {
	body, err := json.Marshal(batch)
	if err != nil {
		return 0, err
	}
	var created map[string]int
	if err := r.send(http.MethodPost, r.budgetStoreURL+"/category-suggestions", body, &created); err != nil {
		return 0, fmt.Errorf("record suggestions from %s: %w", batch.OperationID, err)
	}
	return created["created"], nil
}

// answeredBy names every model that answered, from the receipt's model_call
// evidence. A receipt with none is an error upstream; it is recorded as
// "unrecorded" rather than guessed.
func answeredBy(receipt msg.OperationReceipt) string {
	var models []string
	for _, evidence := range receipt.Evidence {
		if evidence.Kind != "model_call" {
			continue
		}
		var detail struct {
			AnsweredBy string `json:"answered_by"`
		}
		if json.Unmarshal(evidence.Detail, &detail) == nil && detail.AnsweredBy != "" && !slices.Contains(models, detail.AnsweredBy) {
			models = append(models, detail.AnsweredBy)
		}
	}
	if len(models) == 0 {
		log.Printf("operation %s has no model_call evidence naming a model", receipt.ID)
		return "unrecorded"
	}
	return strings.Join(models, ",")
}

func receiptError(receipt msg.OperationReceipt) string {
	if receipt.Error == nil {
		return "no error recorded"
	}
	text, _ := json.Marshal(receipt.Error)
	return string(text)
}

func (r runner) getJSON(url string, into any) error {
	return r.send(http.MethodGet, url, nil, into)
}

// send makes one call. Every call goes to the bridge, and the default
// transport recordsaccess stamped carries the credential and the owner.
func (r runner) send(method, url string, body []byte, into any) error {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	request, err := http.NewRequestWithContext(ctx, method, url, reader)
	if err != nil {
		return err
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := r.client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	answer, err := io.ReadAll(response.Body)
	if err != nil {
		return err
	}
	if response.StatusCode >= 300 {
		return fmt.Errorf("%s %s answered %s: %s", method, url, response.Status, strings.TrimSpace(string(answer)))
	}
	return json.Unmarshal(answer, into)
}
