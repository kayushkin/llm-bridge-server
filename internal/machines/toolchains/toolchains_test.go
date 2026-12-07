package toolchains

import (
	"context"
	"testing"
)

func TestParseKeepsOnlyKnownToolsWithAbsolutePaths(t *testing.T) {
	output := []byte("Welcome to the profile banner\ncargo\t/home/u/.cargo/bin/cargo\nnot-a-tool\t/usr/bin/x\ngo\trelative/go\nnode\t/usr/bin/node\n")
	found := parse(output)
	if len(found) != 2 || found[0].Name != "cargo" || found[1].Name != "node" {
		t.Fatalf("parse = %+v, want cargo and node", found)
	}
	if !Has(found, Cargo) || Has(found, "go") {
		t.Fatalf("Has disagrees with %+v", found)
	}
}

func TestDetectRunsALoginShell(t *testing.T) {
	// What it finds depends on the test host; that it runs does not.
	if _, err := Detect(context.Background()); err != nil {
		t.Fatal(err)
	}
}
