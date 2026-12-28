package server

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func previewOf(t *testing.T, event string) map[string]any {
	t.Helper()
	preview, err := PreviewEvent(json.RawMessage(event))
	if err != nil {
		t.Fatalf("preview %.120s: %v", event, err)
	}
	var fields map[string]any
	if err := json.Unmarshal(preview, &fields); err != nil {
		t.Fatal(err)
	}
	return fields
}

func objectIn(t *testing.T, fields map[string]any, name string) map[string]any {
	t.Helper()
	object, ok := fields[name].(map[string]any)
	if !ok {
		t.Fatalf("no object %q in %v", name, fields)
	}
	return object
}

func TestAPreviewDropsRawAndKeepsFieldsThisBinaryDoesNotKnow(t *testing.T) {
	event := previewOf(t, `{"type":"result","turn_id":"t","result":{"text":"done","brand_new":1},"raw":{"big":"copy"},"also_new":[1,2]}`)
	if _, present := event["raw"]; present {
		t.Fatalf("raw was sent: %v", event)
	}
	if objectIn(t, event, "result")["brand_new"] != 1.0 || len(event["also_new"].([]any)) != 2 {
		t.Fatalf("unknown fields must pass through: %v", event)
	}
}

func TestAPreviewShortensToolPayloadsAndSaysHowMuchThereIs(t *testing.T) {
	long := strings.Repeat("é", toolPayloadPreviewBytes)
	encodedInput := `{"command":"ls","description":"` + long + `"}`
	call := objectIn(t, previewOf(t, `{"type":"tool_call","tool_call":{"tool_id":"a","name":"Bash","input":`+encodedInput+`}}`), "tool_call")
	input := call["input"].(map[string]any)
	if input["command"] != "ls" || len(input["description"].(string)) > toolPayloadPreviewBytes {
		t.Fatalf("the input keeps its shape with its long strings cut: %.200v", input)
	}
	if call["input_truncated"] != true || call["input_bytes"] != float64(len(encodedInput)) {
		t.Fatalf("truncated=%v bytes=%v, want true and %d", call["input_truncated"], call["input_bytes"], len(encodedInput))
	}

	result := objectIn(t, previewOf(t, `{"type":"tool_result","tool_result":{"tool_id":"a","name":"Bash","output":"`+long+`","is_error":true}}`), "tool_result")
	if len(result["output"].(string)) > toolPayloadPreviewBytes || result["output_truncated"] != true || result["output_bytes"] != float64(len(long)) || result["is_error"] != true {
		t.Fatalf("output of %d bytes, truncated=%v bytes=%v", len(result["output"].(string)), result["output_truncated"], result["output_bytes"])
	}

	short := objectIn(t, previewOf(t, `{"type":"tool_result","tool_result":{"tool_id":"a","name":"Bash","output":"ok"}}`), "tool_result")
	if _, marked := short["output_truncated"]; marked || short["output"] != "ok" {
		t.Fatalf("a short output is whole and unmarked: %v", short)
	}
}

func TestAPreviewNamesAnImageWithoutItsBytes(t *testing.T) {
	result := objectIn(t, previewOf(t, `{"type":"tool_result","tool_result":{"tool_id":"a","name":"Read","output":"","content":[
		{"type":"text","text_block":{"text":"a caption"}},
		{"type":"image","image_block":{"source":{"kind":"base64","media_type":"image/png","data":"QUJD"}}}]}}`), "tool_result")
	content := result["content"].([]any)
	image := objectIn(t, objectIn(t, content[1].(map[string]any), "image_block"), "source")
	if len(content) != 2 || image["media_type"] != "image/png" || image["data"] != "" {
		t.Fatalf("the image keeps its place and type and loses its bytes: %v", content)
	}
}

func TestAPreviewKeepsTheCodexMessagePhase(t *testing.T) {
	event := previewOf(t, `{"type":"system","harness":"codex","system":{"subtype":"item_started"},"raw":{"item":{"id":"i1","type":"agentMessage","phase":"final_answer","text":"long"}}}`)
	item := objectIn(t, objectIn(t, event, "raw"), "item")
	if item["phase"] != "final_answer" || item["id"] != "i1" || item["text"] != nil {
		t.Fatalf("want only what names the phase, got %v", item)
	}
}

func TestEventsThatDrawNothingHaveNoPreview(t *testing.T) {
	for _, event := range []string{
		`{"type":"system","system":{"subtype":"thinking_tokens"}}`,
		`{"type":"tool_result","tool_result":{"name":"Bash"},"extensions":{"source":"otel"}}`,
	} {
		if _, err := PreviewEvent(json.RawMessage(event)); !errors.Is(err, ErrNothingToPreview) {
			t.Errorf("%s: want ErrNothingToPreview, got %v", event, err)
		}
	}
	for _, event := range []string{
		`{"type":"system","system":{"subtype":"compact_boundary"}}`,
		`{"type":"tool_result","tool_result":{"tool_id":"a","name":"Bash"},"extensions":{"source":"otel"}}`,
		`{"type":"tool_result","tool_result":{"name":"Bash"}}`,
	} {
		previewOf(t, event)
	}
}

// A chat holds a tool call from the page or from the stream and must draw the same.
func TestAPreviewCutsAToolPayloadWhereThePageDoes(t *testing.T) {
	long := strings.Repeat("line of output\n", 1000)
	output, err := json.Marshal(long)
	if err != nil {
		t.Fatal(err)
	}
	streamed := objectIn(t, previewOf(t, `{"type":"tool_result","tool_result":{"tool_id":"a","name":"Bash","output":`+string(output)+`}}`), "tool_result")

	entry := Entry{ToolResult: output}
	previewToolPayloads(&entry)
	var onPage string
	if err := json.Unmarshal(entry.ToolResult, &onPage); err != nil {
		t.Fatal(err)
	}
	if streamed["output"] != onPage || streamed["output_bytes"] != float64(entry.ToolResultBytes) || !entry.ToolResultTruncated {
		t.Fatalf("the stream sends %d bytes of %v, the page %d of %d", len(streamed["output"].(string)), streamed["output_bytes"], len(onPage), entry.ToolResultBytes)
	}
}
