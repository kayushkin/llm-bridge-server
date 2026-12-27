//go:build !windows

package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "llm-bridge-memory-guard runs on Windows; build it with GOOS=windows")
	os.Exit(1)
}
