package machineroutes

import (
	"testing"

	"github.com/kayushkin/llm-bridge/msg"
)

func TestMatchingRepositoryFolderFindsTheSameRepositoryByItsRemote(t *testing.T) {
	here := msg.RepositoryCopiesReport{RepositoriesFolder: "/home/a/repos", Copies: []msg.RepositoryCopy{
		{Path: "/home/a/repos/widget", OriginRemoteURL: "git@github.com:example/widget.git", Branch: "main"},
		{Path: "/home/a/repos/widget-wt-color", OriginRemoteURL: "git@github.com:example/widget.git", Branch: "color"},
		{Path: "/home/a/repos/notes", Branch: "main"},
		{Path: "/home/a/repos/only-here", OriginRemoteURL: "ssh://git.example/only-here.git", Branch: "main"},
	}}
	there := msg.RepositoryCopiesReport{RepositoriesFolder: "/Users/b/repos", Copies: []msg.RepositoryCopy{
		{Path: "/Users/b/repos/widget-wt-other", OriginRemoteURL: "https://github.com/Example/widget", Branch: "other"},
		{Path: "/Users/b/repos/the-widget", OriginRemoteURL: "https://github.com/Example/widget", Branch: "main"},
		{Path: "/Users/b/repos/notes", Branch: "main"},
		{Path: "/Users/b/repos/broken", OriginRemoteURL: "https://github.com/Example/widget", Branch: "color", ReadError: "timed out"},
	}}
	for _, test := range []struct{ folder, want string }{
		{"/home/a/repos/widget", "/Users/b/repos/the-widget"},
		{"/home/a/repos/widget/cmd/server", "/Users/b/repos/the-widget/cmd/server"},
		{"/home/a/repos/widget-wt-color", "/Users/b/repos/the-widget"},
		{"/home/a/repos", "/Users/b/repos"},
		{"/home/a/repos/", "/Users/b/repos"},
		// No remote, a repository the other machine has not, and a folder
		// that is in none.
		{"/home/a/repos/notes", ""},
		{"/home/a/repos/only-here", ""},
		{"/home/a/repos/widgets-of-another-name", ""},
		{"/home/a", ""},
	} {
		folder, found := matchingRepositoryFolder(here, test.folder, there)
		if folder != test.want || found != (test.want != "") {
			t.Errorf("%s: %q, %v; want %q", test.folder, folder, found, test.want)
		}
	}
}

func TestMatchingRepositoryFolderPrefersTheSameBranch(t *testing.T) {
	remote := "ssh://git.example/widget.git"
	here := msg.RepositoryCopiesReport{Copies: []msg.RepositoryCopy{{Path: "/a/widget-wt-color", OriginRemoteURL: remote, Branch: "color"}}}
	there := msg.RepositoryCopiesReport{Copies: []msg.RepositoryCopy{
		{Path: "/b/widget", OriginRemoteURL: remote, Branch: "main"},
		{Path: "/b/widget-wt-color-work", OriginRemoteURL: remote, Branch: "color"},
	}}
	if folder, _ := matchingRepositoryFolder(here, "/a/widget-wt-color", there); folder != "/b/widget-wt-color-work" {
		t.Fatalf("folder %q", folder)
	}
}
