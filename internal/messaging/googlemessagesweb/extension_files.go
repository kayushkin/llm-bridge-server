package gmessageswebbridge

import (
	"embed"
	"io/fs"
)

//go:embed extension
var embeddedExtension embed.FS

// ExtensionFiles is the Chrome extension, served to the Mac as a tarball.
func ExtensionFiles() fs.FS {
	files, err := fs.Sub(embeddedExtension, "extension")
	if err != nil {
		panic(err)
	}
	return files
}
