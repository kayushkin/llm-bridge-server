package ui

import (
	"embed"
	"errors"
	"io/fs"
)

// viewerFiles holds viewer.html when scripts/build-ui.sh had run before this
// binary was compiled. It is apart from builtFiles so that bridge-viewer does
// not carry the whole front end.
//
//go:embed all:built/viewer
var viewerFiles embed.FS

// ViewerVocabulary is the JSON list of the viewer's features, looks, layouts and
// standard views, read by the page itself and by cmd/bridge-viewer.
//
//go:embed bridge-ui/src/viewerKit/vocabulary.json
var ViewerVocabulary []byte

// ViewerPage returns the page that cmd/bridge-viewer fills in.
func ViewerPage() ([]byte, error) {
	page, err := viewerFiles.ReadFile("built/viewer/viewer.html")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errors.New("this bridge-viewer was compiled before its page was built: run scripts/build-ui.sh, then build it again")
	}
	return page, err
}
