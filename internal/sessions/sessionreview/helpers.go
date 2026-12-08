package sessionreview

import "errors"

// jsonSchema is the part of JSON Schema the review's model calls use.
type jsonSchema struct {
	Type       string                `json:"type"`
	Properties map[string]jsonSchema `json:"properties,omitempty"`
	Required   []string              `json:"required,omitempty"`
	Items      *jsonSchema           `json:"items,omitempty"`
	Enum       []string              `json:"enum,omitempty"`
	MaxLength  int                   `json:"maxLength,omitempty"`
}

// ignoreStateConflict treats a change another reader made first as done: a
// review or draft settled twice at once is settled once, either way.
func ignoreStateConflict(err error) error {
	if errors.Is(err, ErrStateConflict) {
		return nil
	}
	return err
}

func keepHead(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}

// keepHeadAndTail keeps a quarter of the limit from the start and the rest
// from the end, where a reply says what it came to.
func keepHeadAndTail(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	head := limit / 4
	tail := limit - head
	return string(runes[:head]) + "\n\n[… middle left out …]\n\n" + string(runes[len(runes)-tail:])
}
