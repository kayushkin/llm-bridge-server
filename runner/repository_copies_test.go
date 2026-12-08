package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/machines/runnerprotocol"
)

func TestTheRunnerSendsTheCopiesUnderItsUsersRepos(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	repository := filepath.Join(home, "repos", "project")
	if output, err := exec.Command("git", "init", "--quiet", "--initial-branch=main", repository).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, output)
	}
	client := &Client{outgoing: make(chan *runnerprotocol.RunnerMessage, 1)}

	client.sendRepositoryCopies(t.Context())

	sent := <-client.outgoing
	if sent.Type != runnerprotocol.RunnerMsgRepositoryCopies || sent.RepositoryCopies == nil {
		t.Fatalf("sent %+v, want a repository_copies frame", sent)
	}
	report := sent.RepositoryCopies
	if report.RepositoriesFolder != filepath.Join(home, "repos") || len(report.Copies) != 1 || report.Copies[0].Path != repository || report.Copies[0].Branch != "main" {
		t.Fatalf("report %+v", report)
	}
}

func TestARunnerWithNoReposFolderSendsAnEmptyReport(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	client := &Client{outgoing: make(chan *runnerprotocol.RunnerMessage, 1)}

	client.sendRepositoryCopies(t.Context())

	sent := <-client.outgoing
	if sent.RepositoryCopies == nil || len(sent.RepositoryCopies.Copies) != 0 || sent.RepositoryCopies.FolderReadError != "" {
		t.Fatalf("sent %+v, want an empty report with no error", sent.RepositoryCopies)
	}
}
