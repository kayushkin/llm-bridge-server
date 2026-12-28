// Package atstake asks git whether an irreversible git command would lose
// anything, just before the command runs. Package irreversibleactions says
// what kind of action a tool call is; four weeks of its git findings were
// nearly all harmless, because the branch had been merged or pushed, the tree
// was clean, or the stash was already applied (measured 2026-12-07), and git
// can tell those apart from the rest.
//
// It only reads: every git command here changes nothing, takes no lock, and
// never talks to a remote, so what it says of a remote branch is as fresh as
// the clone's last fetch or push. It answers for the state before the tool
// call starts. A file the call itself writes, or a branch it merges first, is
// not in the answer.
//
// Ignored files count as nothing to lose, as they do for git worktree remove:
// they are nearly always build output.
package atstake

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/kayushkin/llm-bridge-server/internal/access/irreversibleactions"
)

// Answer is whether an action would lose something.
type Answer string

const (
	Yes     Answer = "yes"
	No      Answer = "no"
	Unknown Answer = "unknown"
)

// Stake is the answer for one finding.
type Stake struct {
	AtStake Answer
	// GitSaid is what the answer rests on, in one line: names of files,
	// branches and commits, never the command.
	GitSaid string
}

func yes(format string, values ...any) Stake { return Stake{Yes, fmt.Sprintf(format, values...)} }
func no(format string, values ...any) Stake  { return Stake{No, fmt.Sprintf(format, values...)} }

// UnknownBecause is the answer when git was not asked.
func UnknownBecause(reason string) Stake { return Stake{Unknown, reason} }

// Judge answers each finding of one tool call, in order. A git command that
// fails, or runs past ctx's deadline, makes that finding's answer Unknown with
// git's reason.
func Judge(ctx context.Context, findings []irreversibleactions.Finding) []Stake {
	deleted := referencesDeletedBy(findings)
	stakes := make([]Stake, len(findings))
	for i, finding := range findings {
		switch {
		case finding.Git == nil:
			stakes[i] = UnknownBecause("no check for this rule")
		case finding.Git.UnknownBecause != "":
			stakes[i] = UnknownBecause(finding.Git.UnknownBecause)
		default:
			stake, err := judgeLoss(ctx, repository{finding.Git.Directory}, finding.Git.Loss, deleted)
			if err != nil {
				stake = UnknownBecause(reasonOf(ctx, err))
			}
			stakes[i] = stake
		}
	}
	return stakes
}

func reasonOf(ctx context.Context, err error) string {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "git did not answer in time"
	}
	return err.Error()
}

// referencesDeletedBy lists the branches a call deletes, by full reference
// name. One of them cannot vouch for another: two branches on the same commit
// hold each other's work only until the call deletes both.
func referencesDeletedBy(findings []irreversibleactions.Finding) []string {
	var deleted []string
	for _, finding := range findings {
		if finding.Git == nil {
			continue
		}
		if branches, ok := finding.Git.Loss.(irreversibleactions.BranchDeletion); ok {
			deleted = append(deleted, branches.References...)
		}
		if remote, ok := finding.Git.Loss.(irreversibleactions.RemoteBranchDeletion); ok {
			for _, branch := range remote.Branches {
				deleted = append(deleted, remoteReference(remote.Remote, branch))
			}
		}
	}
	return deleted
}

func judgeLoss(ctx context.Context, repo repository, loss irreversibleactions.GitLoss, deleted []string) (Stake, error) {
	switch loss := loss.(type) {
	case irreversibleactions.WorktreeRemoval:
		return judgeWorktreeRemoval(ctx, repo, loss, deleted)
	case irreversibleactions.BranchDeletion:
		return judgeEach(loss.References, func(reference string) (Stake, error) {
			return judgeBranchDeletion(ctx, repo, reference, deleted)
		})
	case irreversibleactions.RemoteBranchDeletion:
		return judgeRemoteBranchDeletion(ctx, repo, loss, deleted)
	case irreversibleactions.TrackedFileOverwrite:
		return judgeTrackedFileOverwrite(ctx, repo, loss)
	case irreversibleactions.UntrackedFileDeletion:
		return judgeUntrackedFileDeletion(ctx, repo, loss)
	case irreversibleactions.StashDrop:
		return judgeStashDrop(ctx, repo, loss)
	}
	return Stake{}, fmt.Errorf("no check for %T", loss)
}

// judgeEach joins the answers for the several things one command deletes:
// yes when any is yes, else unknown when any is unknown.
func judgeEach(names []string, judge func(name string) (Stake, error)) (Stake, error) {
	answers := map[Answer]bool{}
	said := make([]string, 0, len(names))
	for _, name := range names {
		stake, err := judge(name)
		if err != nil {
			return Stake{}, err
		}
		answers[stake.AtStake] = true
		said = append(said, stake.GitSaid)
	}
	joined := Stake{No, strings.Join(said, "; ")}
	if answers[Unknown] {
		joined.AtStake = Unknown
	}
	if answers[Yes] {
		joined.AtStake = Yes
	}
	return joined, nil
}

// counted writes "3 changed files: a.go, b.go, c.go and 2 more"-style lists.
func counted(what string, names []string) string {
	const shown = 3
	listed := strings.Join(names[:min(shown, len(names))], ", ")
	if more := len(names) - shown; more > 0 {
		listed += fmt.Sprintf(" and %d more", more)
	}
	return fmt.Sprintf("%d %s: %s", len(names), what, listed)
}

func without(words, removed []string) []string {
	return slices.DeleteFunc(slices.Clone(words), func(word string) bool { return slices.Contains(removed, word) })
}
