// Package scripts holds the runner's shell scripts. This file builds
// install.sh into every program that imports the package, so
// llm-bridge-server serves the installer of its own commit at
// /api/runner/install.sh without reading any checkout on disk.
package scripts

import _ "embed"

// InstallScript is runner/scripts/install.sh as it stood when the program
// was built.
//
//go:embed install.sh
var InstallScript []byte
