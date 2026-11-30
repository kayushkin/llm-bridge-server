package config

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

	"github.com/kayushkin/llm-bridge/servicesettings"
)

// The two commands refuse to run without what they need, naming the variable,
// as requireEnv and the MCP server's own check did before 2026-09-21.
func TestTheCommandsRefuseToRunWithoutTheirSettings(t *testing.T) {
	send, err := NewSendCommandSettingsRegistry(servicesettings.MapEnvironment(map[string]string{"MULTICHAT_URL": "http://localhost:8402"}))
	if err != nil {
		t.Fatal(err)
	}
	err = send.CheckRequired()
	if err == nil || !strings.Contains(err.Error(), "AUTH_STORE_URL is unset") || !strings.Contains(err.Error(), "AUTH_STORE_TOKEN is unset") || strings.Contains(err.Error(), "MULTICHAT_URL is unset") {
		t.Errorf("multichat-send with only MULTICHAT_URL = %v, want both auth-store variables named and nothing else", err)
	}

	mcpServer, err := NewMCPServerSettingsRegistry(servicesettings.MapEnvironment(nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := mcpServer.CheckRequired(); err == nil || !strings.Contains(err.Error(), "MULTICHAT_TOKEN is unset") || !strings.Contains(err.Error(), "tool-store provisions it") {
		t.Errorf("multichat-mcp with nothing set = %v, want MULTICHAT_TOKEN named with where it comes from", err)
	}

	// Both start in environments full of other services' variables, so neither
	// owns a prefix and neither refuses a stranger.
	crowded := servicesettings.MapEnvironment(map[string]string{
		"MULTICHAT_URL": "http://localhost:8402", "AUTH_STORE_URL": "http://localhost:8303", "AUTH_STORE_TOKEN": "t",
		"MULTICHAT_TOKEN": "t", "MULTICHAT_DB": "/srv/multichat.db", "KANBAN_STORE_URL": "x",
	})
	if _, err := NewSendCommandSettingsRegistry(crowded); err != nil {
		t.Errorf("multichat-send refused a crowded environment: %v", err)
	}
	if _, err := NewMCPServerSettingsRegistry(crowded); err != nil {
		t.Errorf("multichat-mcp refused a crowded environment: %v", err)
	}
}

// Every environment variable each command's code reads by name is declared
// for that command, and the rest of multichat reads none.
func TestEveryEnvironmentVariableTheCodeReadsIsDeclared(t *testing.T) {
	declaredFor := func(definitions []servicesettings.Definition) map[string]bool {
		declared := map[string]bool{}
		for _, definition := range definitions {
			declared[definition.EnvironmentVariable] = true
		}
		return declared
	}
	// Inside the server multichat reads no variable: this server declares
	// its settings (internal/config) and hands them in.
	server := map[string]bool{}
	commands := map[string]map[string]bool{
		filepath.Join("cmd", "multichat-send"):          declaredFor(SendCommandSettingDefinitions()),
		filepath.Join("cmd", "multichat-mcp"):           declaredFor(MCPServerSettingDefinitions()),
		filepath.Join("cmd", "multichat-backfill-room"): declaredFor(RoomBackfillCommandSettingDefinitions()),
	}
	// multichat's root, internal/messaging: its packages sit directly under
	// it, beside googlemessagesweb, which declares its own settings.
	const repositoryRoot = ".."

	filesRead := 0
	for _, top := range []string{"."} {
		err := filepath.WalkDir(filepath.Join(repositoryRoot, top), func(path string, entry fs.DirEntry, err error) error {
			if err == nil && entry.IsDir() && entry.Name() == "googlemessagesweb" {
				return filepath.SkipDir
			}
			if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			declared := server
			relative, _ := filepath.Rel(repositoryRoot, path)
			for directory, commandDeclared := range commands {
				if filepath.Dir(relative) == directory {
					declared = commandDeclared
				}
			}
			file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
			if err != nil {
				return err
			}
			filesRead++
			ast.Inspect(file, func(node ast.Node) bool {
				call, isCall := node.(*ast.CallExpr)
				if !isCall {
					return true
				}
				selector, isSelector := call.Fun.(*ast.SelectorExpr)
				if !isSelector {
					return true
				}
				packageName, isIdentifier := selector.X.(*ast.Ident)
				if !isIdentifier || packageName.Name != "os" {
					return true
				}
				switch selector.Sel.Name {
				case "Environ":
					t.Errorf("%s reads the whole environment, which no declaration can be held to", path)
				case "Getenv", "LookupEnv":
					literal, isLiteral := call.Args[0].(*ast.BasicLit)
					if !isLiteral {
						t.Errorf("%s reads an environment variable whose name is computed, which no declaration can be held to", path)
						return true
					}
					name, _ := strconv.Unquote(literal.Value)
					if !declared[name] {
						t.Errorf("%s reads %s, which its binary's definitions do not declare", path, name)
					}
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	// The walk starts two directories above this package, which is the
	// repository root. If the package moves, the walk would read the wrong tree
	// and pass.
	for _, command := range []string{"multichat-send", "multichat-mcp"} {
		if _, err := os.Stat(filepath.Join(repositoryRoot, "cmd", command, "main.go")); err != nil {
			t.Fatalf("the scan starts somewhere that is not the repository root: %v", err)
		}
	}
	if filesRead < 10 {
		t.Fatalf("the scan read %d files; it is not looking at the service", filesRead)
	}
}
