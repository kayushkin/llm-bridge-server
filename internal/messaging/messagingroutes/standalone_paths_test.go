package messagingroutes

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/httproutes"
)

// pathsOtherStoresServeUnderAPI are the one-segment multichat paths another
// store on this host also serves under /api (mailstack's /api/accounts and
// /api/messages, and many a store's /api/health, /api/search and /api/tags),
// so finding "/api/accounts" in the repo says nothing about multichat.
var pathsOtherStoresServeUnderAPI = map[string]bool{
	"/accounts": true, "/messages": true, "/health": true, "/search": true, "/tags": true,
}

// standaloneMultichatPaths are multichat's paths as the standalone service
// served them, under /api: the fixed part of each route Mount registers under
// /messaging, before its first {parameter}, less the ones another store
// shares.
func standaloneMultichatPaths(t *testing.T) []string {
	mux := httproutes.NewRecordingMux()
	(&Routes{}).Mount(mux)
	seen := map[string]bool{}
	var paths []string
	for _, pattern := range mux.Patterns() {
		_, path, _ := strings.Cut(pattern, " ")
		rest, isMultichat := strings.CutPrefix(path, MessagingMountPrefix+"/")
		if !isMultichat {
			continue
		}
		fixed := "/" + strings.TrimRight(strings.SplitN(rest, "{", 2)[0], "/")
		if pathsOtherStoresServeUnderAPI[fixed] || seen[fixed] {
			continue
		}
		seen[fixed] = true
		paths = append(paths, "/api"+fixed)
	}
	if len(paths) < 20 {
		t.Fatalf("found %d multichat paths in Mount; the scan is not reading its routes", len(paths))
	}
	return paths
}

// repositoryRoot is the folder holding go.mod.
func repositoryRoot(t *testing.T) string {
	directory, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(directory, "go.mod")); err == nil {
			return directory
		}
		parent := filepath.Dir(directory)
		if parent == directory {
			t.Fatal("no go.mod above the test's folder")
		}
		directory = parent
	}
}

// TestNoCallerNamesMultichatsStandalonePaths holds every Go file and shell
// script in the repo, tests aside, to multichat's paths in this server:
// multichat answers at /messaging with no /api, in process at the paths
// behind it, so a string naming one of its routes under /api is a caller
// still built for the standalone service, which is gone. A file outside
// multichat's own folder that mentions multichat may not append a bare "/api"
// to a base either, which is how the old command-line tools built those
// paths; multichat's own code calls other services' /api routes.
func TestNoCallerNamesMultichatsStandalonePaths(t *testing.T) {
	oldPaths := standaloneMultichatPaths(t)
	root := repositoryRoot(t)
	filesRead := 0
	check := func(file, text string, mentionsMultichat bool) {
		for _, old := range oldPaths {
			if strings.Contains(text, old) {
				t.Errorf("%s names %q, multichat's standalone path; it is %s%s in llm-bridge-server", file, text, MessagingMountPrefix, strings.TrimPrefix(old, "/api"))
			}
		}
		if mentionsMultichat && (text == "/api" || text == "/api/") {
			t.Errorf("%s appends %q to a base in a file about multichat; multichat's paths have no /api", file, text)
		}
	}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			switch entry.Name() {
			case ".git", "node_modules", "ui", "docs":
				return filepath.SkipDir
			}
			return nil
		}
		relative, _ := filepath.Rel(root, path)
		switch {
		case strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go"):
			source, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			parsed, err := parser.ParseFile(token.NewFileSet(), path, source, 0)
			if err != nil {
				return err
			}
			filesRead++
			mentionsMultichat := strings.Contains(strings.ToLower(string(source)), "multichat") &&
				!strings.HasPrefix(filepath.ToSlash(relative), "internal/messaging/")
			ast.Inspect(parsed, func(node ast.Node) bool {
				if literal, isLiteral := node.(*ast.BasicLit); isLiteral && literal.Kind == token.STRING {
					if text, err := strconv.Unquote(literal.Value); err == nil {
						check(relative, text, mentionsMultichat)
					}
				}
				return true
			})
		case strings.HasSuffix(path, ".sh"):
			source, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			filesRead++
			for number, line := range strings.Split(string(source), "\n") {
				if strings.HasPrefix(strings.TrimSpace(line), "#") {
					continue
				}
				check(relative+":"+strconv.Itoa(number+1), line, false)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if filesRead < 500 {
		t.Fatalf("read %d files from %s; the scan is not looking at the repo", filesRead, root)
	}
}
