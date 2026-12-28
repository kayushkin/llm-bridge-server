package server

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/kayushkin/llm-bridge/msg"
)

// ErrNothingToPreview says an event holds nothing any view of a chat draws, so a
// stream of previews leaves it out.
var ErrNothingToPreview = errors.New("the event holds nothing a chat draws")

// systemSubtypeThinkingTokens is Claude Code's count of the tokens it has thought so
// far. It comes many times a second and nothing reads it: on 2026-12-28 it was 3,982
// of the 13,000 events replayed on opening eighteen chats.
const systemSubtypeThinkingTokens = "thinking_tokens"

// PreviewEvent returns an event as a chat stream of previews sends it, or
// ErrNothingToPreview.
//
// It is the reading page's rule (projectForReading, previewToolPayloads) applied to one
// event: no `raw`, tool payloads cut to toolPayloadPreviewBytes with the cut marked, and
// images named but not carried. Without it a tool result went out up to four times over
// — in `raw` twice, in the image block and in the output — and opening eighteen chats
// replayed 54 MB. The whole entry is at GET /sessions/{id}/entries/{eventId}, and an
// image's bytes at …/entries/{eventId}/images/{index}.
//
// It works on the JSON rather than on msg.Event, so a field this binary does not know
// goes through untouched.
func PreviewEvent(data json.RawMessage) (json.RawMessage, error) {
	var event eventFields
	if err := json.Unmarshal(data, &event); err != nil {
		return nil, fmt.Errorf("read event: %w", err)
	}
	var eventType msg.EventType
	if err := event.read("type", &eventType); err != nil {
		return nil, err
	}
	shorten, special := previewOfType[eventType]
	if !special {
		shorten = dropRaw
	}
	if err := shorten(event); err != nil {
		return nil, err
	}
	return json.Marshal(event)
}

// previewOfType is how each type of event that needs more than dropRaw is shortened.
var previewOfType = map[msg.EventType]func(eventFields) error{
	msg.EventSystem:     previewSystemEvent,
	msg.EventToolCall:   previewToolCall,
	msg.EventToolResult: previewToolResult,
}

func dropRaw(event eventFields) error {
	delete(event, "raw")
	return nil
}

// eventFields is a JSON object with its values left as they came, so reading one field
// of an event never parses the megabytes beside it.
type eventFields map[string]json.RawMessage

// read decodes one field, leaving value alone when the object has no such field.
func (fields eventFields) read(name string, value any) error {
	encoded, present := fields[name]
	if !present {
		return nil
	}
	if err := json.Unmarshal(encoded, value); err != nil {
		return fmt.Errorf("read %s: %w", name, err)
	}
	return nil
}

func (fields eventFields) set(name string, value any) error {
	encoded, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("write %s: %w", name, err)
	}
	fields[name] = encoded
	return nil
}

// previewSystemEvent drops `raw`, keeping only what names a Codex message's phase,
// which is nowhere else on the event (codexMessagePhases).
func previewSystemEvent(event eventFields) error {
	var system msg.SystemEvent
	if err := event.read("system", &system); err != nil {
		return err
	}
	if system.Subtype == systemSubtypeThinkingTokens {
		return ErrNothingToPreview
	}
	var harness msg.Harness
	if err := event.read("harness", &harness); err != nil {
		return err
	}
	if harness != msg.HarnessCodex || !carriesCodexMessagePhase(&system) {
		return dropRaw(event)
	}
	var notification codexItemNotification
	if err := event.read("raw", &notification); err != nil {
		return err
	}
	return event.set("raw", notification)
}

// previewToolCall shortens the input of a tool call.
func previewToolCall(event eventFields) error {
	delete(event, "raw")
	var call eventFields
	if err := event.read("tool_call", &call); err != nil {
		return err
	}
	input := call["input"]
	if len(input) <= toolPayloadPreviewBytes {
		return nil
	}
	shortened, cut := previewJSONValue(input)
	if !cut {
		return nil
	}
	call["input"] = shortened
	return event.setCut("tool_call", call, "input", len(input))
}

// setCut writes back an object one of whose fields was shortened, with that field's
// first size beside it.
func (fields eventFields) setCut(name string, object eventFields, shortenedField string, wholeBytes int) error {
	if err := object.set(shortenedField+"_truncated", true); err != nil {
		return err
	}
	if err := object.set(shortenedField+"_bytes", wholeBytes); err != nil {
		return err
	}
	return fields.set(name, object)
}

// previewToolResult shortens the output of a tool result and empties its images.
func previewToolResult(event eventFields) error {
	delete(event, "raw")
	var result eventFields
	if err := event.read("tool_result", &result); err != nil {
		return err
	}
	var output string
	if err := result.read("output", &output); err != nil {
		return err
	}
	if output == "" {
		fromOTel, err := saysOnlyThatAToolFinished(event, result)
		if err != nil {
			return err
		}
		if fromOTel {
			return ErrNothingToPreview
		}
	}
	var content []msg.ContentBlock
	if err := result.read("content", &content); err != nil {
		return err
	}
	if emptyImages(content) {
		if err := result.set("content", content); err != nil {
			return err
		}
	}
	if len(output) <= toolPayloadPreviewBytes {
		return event.set("tool_result", result)
	}
	if err := result.set("output", truncateUTF8(output, toolPayloadPreviewBytes)); err != nil {
		return err
	}
	return event.setCut("tool_result", result, "output", len(output))
}

// saysOnlyThatAToolFinished is isEmptyOTelToolResult for an event whose output is
// already known to be empty.
func saysOnlyThatAToolFinished(event, result eventFields) (bool, error) {
	var toolID string
	if err := result.read("tool_id", &toolID); err != nil {
		return false, err
	}
	var extensions map[string]json.RawMessage
	if err := event.read("extensions", &extensions); err != nil {
		return false, err
	}
	return toolID == "" && eventSource(&msg.Event{Extensions: extensions}) == sourceOTel, nil
}

// emptyImages takes the bytes out of every image block, leaving its place and type,
// and reports whether there were any. The bytes are asked for by that place.
func emptyImages(content []msg.ContentBlock) bool {
	emptied := false
	for i := range content {
		if image := content[i].Image; image != nil && image.Source.Kind == msg.MediaBase64 {
			image.Source.Data = ""
			emptied = true
		}
	}
	return emptied
}
