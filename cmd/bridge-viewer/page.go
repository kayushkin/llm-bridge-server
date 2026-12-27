package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"

	"github.com/kayushkin/llm-bridge-server/ui"
)

// buildPage writes one HTML file that holds the viewer, the description and every
// file it names, and asks nothing of the network.
func buildPage(source *viewerSource) ([]byte, error) {
	page, err := ui.ViewerPage()
	if err != nil {
		return nil, err
	}
	packed, err := buildArchive(source.files)
	if err != nil {
		return nil, err
	}
	description := source.description
	description.Script = ""
	// encoding/json writes <, > and & as escapes, so neither can end its element.
	writtenDescription, err := json.Marshal(description)
	if err != nil {
		return nil, err
	}
	writtenArchive, err := json.Marshal(packed)
	if err != nil {
		return nil, err
	}
	script := []byte{}
	if source.script != nil {
		script = fmt.Appendf(nil, "<script>viewerKit.extend((viewer) => {\n%s\n})</script>", source.script)
		if bytes.Contains(bytes.ToLower(source.script), []byte("</script")) {
			return nil, fmt.Errorf("%s holds </script, which would end it early; write it as <\\/script", source.description.Script)
		}
	}
	for _, filling := range []struct {
		name string
		with []byte
	}{
		{"title", fmt.Appendf(nil, "<title>%s</title>", html.EscapeString(description.Title))},
		{"description", fmt.Appendf(nil, `<script type="application/json" id="viewer-description">%s</script>`, writtenDescription)},
		{"archive", fmt.Appendf(nil, `<script type="application/json" id="viewer-archive">%s</script>`, writtenArchive)},
		{"script", script},
	} {
		placeholder := []byte("\n<!--viewer:" + filling.name + "-->\n")
		if bytes.Count(page, placeholder) != 1 {
			return nil, fmt.Errorf("the viewer page has no place for its %s: it and this command are from different builds", filling.name)
		}
		page = bytes.Replace(page, placeholder, append(append([]byte("\n"), filling.with...), '\n'), 1)
	}
	return page, nil
}
