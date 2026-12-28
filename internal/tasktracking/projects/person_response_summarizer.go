package projects

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/kayushkin/llm-bridge/msg"
)

// The summarizer writes, for each recorded response, what the assistant's
// reply before it said: the reply itself when it is short, otherwise a few
// sentences a model writes. The reply is read back from the session log by
// the event range the response holds, never copied here whole.

// PersonResponseSummarizerCaller is the caller this store names on its
// summary calls.
const PersonResponseSummarizerCaller = "project-store-person-responses"

const (
	// personResponseVerbatimCharacters is the longest reply kept whole.
	personResponseVerbatimCharacters = 600
	// personResponseReplyTailCharacters is how much of a long reply the
	// model is shown: its end, where a reply puts its question or offer.
	personResponseReplyTailCharacters = 12000
	// A model call summarizes at most this many replies, of at most this
	// many characters together.
	personResponseRepliesPerModelCall    = 6
	personResponseCharactersPerModelCall = 48000
	// personResponseMaximumSummaryAttempts is how many failed calls leave a
	// response summary_failed.
	personResponseMaximumSummaryAttempts = 3
	// personResponseConcurrentModelCalls is how many calls one pass makes
	// at once.
	personResponseConcurrentModelCalls = 2
)

const personResponseSummarizerSystemPrompt = `You summarize replies an AI assistant wrote in a chat with a person, so that someone who reads only the person's next message can tell what it answers.

For each reply, write at most three plain sentences saying what the assistant said, did, asked or offered. Keep the names, numbers, ids, file names and commands it gave, and the exact questions or choices it put to the person: the person's next message most often answers those. Do not judge the reply, and add nothing it did not say. When a reply's start is cut, summarize what is shown.`

// PersonResponseSummariesPerPass is how many pending responses a pass
// settles, as main sets it: at most 10 model calls of 6 replies.
const PersonResponseSummariesPerPass = 60

// PersonResponseSummarizer runs summary passes.
type PersonResponseSummarizer struct {
	Store  *Store
	Owners *Owners
	// ModelRole is read before each pass: the model-store role asked for
	// summaries. Empty leaves every long reply waiting.
	ModelRole func() string
	// ResponsesPerPass is how many pending responses one pass settles at
	// most.
	ResponsesPerPass int

	running sync.Mutex
}

// PersonResponseSummarizerReport is what one pass did.
type PersonResponseSummarizerReport struct {
	Pending  int `json:"pending"`
	NoReply  int `json:"no_reply"`
	Verbatim int `json:"verbatim"`
	// Summarized is how many a model summarized; Failed how many calls
	// failed for, of which GaveUp are summary_failed now.
	Summarized int `json:"summarized"`
	Failed     int `json:"failed"`
	GaveUp     int `json:"gave_up"`
	// WaitingForAModelRole is how many long replies wait because no model
	// role is set.
	WaitingForAModelRole int      `json:"waiting_for_a_model_role"`
	Errors               []string `json:"errors"`
}

// replyToSummarize is one long reply, as the model is shown it.
type replyToSummarize struct {
	response PersonResponse
	shown    string
}

// Run settles the newest pending responses.
func (summarizer *PersonResponseSummarizer) Run(ctx context.Context) (PersonResponseSummarizerReport, error) {
	if !summarizer.running.TryLock() {
		return PersonResponseSummarizerReport{}, fmt.Errorf("%w: a summary pass is already running", ErrConflict)
	}
	defer summarizer.running.Unlock()
	report := PersonResponseSummarizerReport{Errors: []string{}}
	bridge, err := summarizer.Owners.bridge("the session log")
	if err != nil {
		return report, err
	}
	pending, err := summarizer.Store.PendingPersonResponses(summarizer.ResponsesPerPass)
	if err != nil {
		return report, err
	}
	report.Pending = len(pending)
	modelRole := summarizer.ModelRole()
	var settled []PersonResponseSummary
	var long []replyToSummarize
	for _, response := range pending {
		texts, err := bridge.AssistantTextBetween(ctx, response.SessionID, response.AnsweringFromEventID, response.EventID)
		if err := askOwner("llm-bridge-server, the session log", err); err != nil {
			return report, err
		}
		reply := strings.TrimSpace(strings.Join(texts, "\n\n"))
		switch {
		case reply == "":
			settled = append(settled, PersonResponseSummary{ResponseID: response.ID, Kind: PersonResponseSummaryNoReply, Attempts: response.SummaryAttempts})
			report.NoReply++
		case utf8.RuneCountInString(reply) <= personResponseVerbatimCharacters:
			settled = append(settled, PersonResponseSummary{ResponseID: response.ID, Kind: PersonResponseSummaryVerbatim, Summary: reply, Attempts: response.SummaryAttempts})
			report.Verbatim++
		case modelRole == "":
			report.WaitingForAModelRole++
		default:
			long = append(long, replyToSummarize{response: response, shown: lastCharacters(reply, personResponseReplyTailCharacters)})
		}
	}
	if err := summarizer.Store.SettlePersonResponseSummaries(settled); err != nil {
		return report, err
	}

	batches := replyBatches(long)
	outcomes := make([][]PersonResponseSummary, len(batches))
	failures := make([]error, len(batches))
	var workers sync.WaitGroup
	slots := make(chan struct{}, personResponseConcurrentModelCalls)
	for index := range batches {
		workers.Add(1)
		go func(index int) {
			defer workers.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			outcomes[index], failures[index] = summarizer.summarize(ctx, batches[index], modelRole)
		}(index)
	}
	workers.Wait()
	for index, summaries := range outcomes {
		if failures[index] != nil {
			report.Errors = append(report.Errors, failures[index].Error())
		}
		for _, summary := range summaries {
			switch summary.Kind {
			case PersonResponseSummaryWritten:
				report.Summarized++
			case PersonResponseSummaryFailed:
				report.Failed++
				report.GaveUp++
			default:
				report.Failed++
			}
		}
		if err := summarizer.Store.SettlePersonResponseSummaries(summaries); err != nil {
			return report, err
		}
	}
	return report, nil
}

// replyBatches groups the long replies into model calls.
func replyBatches(replies []replyToSummarize) [][]replyToSummarize {
	var batches [][]replyToSummarize
	var batch []replyToSummarize
	characters := 0
	for _, reply := range replies {
		length := utf8.RuneCountInString(reply.shown)
		if len(batch) > 0 && (len(batch) == personResponseRepliesPerModelCall || characters+length > personResponseCharactersPerModelCall) {
			batches = append(batches, batch)
			batch, characters = nil, 0
		}
		batch = append(batch, reply)
		characters += length
	}
	if len(batch) > 0 {
		batches = append(batches, batch)
	}
	return batches
}

// personResponseSummariesAnswer is the model's answer for one call.
type personResponseSummariesAnswer struct {
	Summaries []struct {
		Reply   string `json:"reply"`
		Summary string `json:"summary"`
	} `json:"summaries"`
}

// modelAnswerSchema is the part of JSON Schema this module's model calls use to
// hold an answer to its shape.
type modelAnswerSchema struct {
	Type                 string                       `json:"type"`
	Description          string                       `json:"description,omitempty"`
	Properties           map[string]modelAnswerSchema `json:"properties,omitempty"`
	Required             []string                     `json:"required,omitempty"`
	Items                *modelAnswerSchema           `json:"items,omitempty"`
	Enum                 []string                     `json:"enum,omitempty"`
	Minimum              *float64                     `json:"minimum,omitempty"`
	Maximum              *float64                     `json:"maximum,omitempty"`
	AdditionalProperties *bool                        `json:"additionalProperties,omitempty"`
}

// summarize makes one model call for a batch, and answers what to settle for
// each reply in it: its summary, or a failed attempt. The error says why the
// call failed, when it did.
func (summarizer *PersonResponseSummarizer) summarize(ctx context.Context, batch []replyToSummarize, modelRole string) ([]PersonResponseSummary, error) {
	ids := make([]string, len(batch))
	var prompt strings.Builder
	for index, reply := range batch {
		ids[index] = reply.response.ID
		fmt.Fprintf(&prompt, "## Reply %s\n\n", reply.response.ID)
		prompt.WriteString(fencedText(reply.shown))
		prompt.WriteString("\n")
	}
	closed := false
	schema, err := json.Marshal(modelAnswerSchema{Type: "object", AdditionalProperties: &closed, Required: []string{"summaries"},
		Properties: map[string]modelAnswerSchema{"summaries": {Type: "array", Items: &modelAnswerSchema{
			Type: "object", AdditionalProperties: &closed, Required: []string{"reply", "summary"},
			Properties: map[string]modelAnswerSchema{
				"reply":   {Type: "string", Enum: ids, Description: "The id of the reply summarized."},
				"summary": {Type: "string", Description: "At most three plain sentences."},
			},
		}}}})
	if err != nil {
		return nil, err
	}
	failAll := func(callErr error) ([]PersonResponseSummary, error) {
		summaries := make([]PersonResponseSummary, len(batch))
		for index, reply := range batch {
			summaries[index] = failedSummaryAttempt(reply.response, callErr.Error())
		}
		return summaries, callErr
	}
	bridge, err := summarizer.Owners.bridge("a model call")
	if err != nil {
		return failAll(err)
	}
	modelContext, cancel := context.WithTimeout(ctx, modelCallTimeout)
	defer cancel()
	answer, err := bridge.OneShot(modelContext, msg.OneShotRequest{Prompt: prompt.String(), SystemPrompt: personResponseSummarizerSystemPrompt,
		ModelRole: modelRole, Caller: PersonResponseSummarizerCaller, Schema: schema})
	if err := askOwner("llm-bridge-server, the one-shot router", err); err != nil {
		return failAll(fmt.Errorf("summarize %d replies: %w", len(batch), err))
	}
	var decoded personResponseSummariesAnswer
	if len(answer.Parsed) == 0 {
		return failAll(fmt.Errorf("summarize %d replies: the model (%s) answered with no structured output", len(batch), answer.Model))
	}
	if err := json.Unmarshal(answer.Parsed, &decoded); err != nil {
		return failAll(fmt.Errorf("summarize %d replies: the model's (%s) answer does not fit the schema: %w", len(batch), answer.Model, err))
	}
	written := map[string]string{}
	for _, summary := range decoded.Summaries {
		if text := strings.TrimSpace(summary.Summary); text != "" {
			written[summary.Reply] = text
		}
	}
	summaries := make([]PersonResponseSummary, len(batch))
	var missing []string
	for index, reply := range batch {
		text, found := written[reply.response.ID]
		if !found {
			missing = append(missing, reply.response.ID)
			summaries[index] = failedSummaryAttempt(reply.response, fmt.Sprintf("the model (%s) wrote no summary of this reply", answer.Model))
			continue
		}
		summaries[index] = PersonResponseSummary{ResponseID: reply.response.ID, Kind: PersonResponseSummaryWritten, Summary: text, Model: answer.Model,
			Attempts: reply.response.SummaryAttempts + 1}
	}
	if len(missing) > 0 {
		return summaries, fmt.Errorf("the model (%s) wrote no summary of %s", answer.Model, strings.Join(missing, ", "))
	}
	return summaries, nil
}

// failedSummaryAttempt is one more failed attempt for a response: pending
// again while it has tries left, summary_failed after the last.
func failedSummaryAttempt(response PersonResponse, reason string) PersonResponseSummary {
	attempts := response.SummaryAttempts + 1
	kind := PersonResponseSummaryPending
	if attempts >= personResponseMaximumSummaryAttempts {
		kind = PersonResponseSummaryFailed
	}
	return PersonResponseSummary{ResponseID: response.ID, Kind: kind, Error: reason, Attempts: attempts}
}

// lastCharacters is the end of the text, at most limit characters of it, with
// a line saying how much was left out before it.
func lastCharacters(text string, limit int) string {
	characters := []rune(text)
	if len(characters) <= limit {
		return text
	}
	return fmt.Sprintf("[The first %d characters of this reply are left out.]\n\n%s", len(characters)-limit, string(characters[len(characters)-limit:]))
}
