package main

import (
	"context"
	"log"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/machines/repositorycopies"
	"github.com/kayushkin/llm-bridge-server/internal/machines/runnerprotocol"
	"github.com/kayushkin/llm-bridge-server/internal/productiondefaults"
)

// The runner tells the bridge what each git work tree under its user's
// ~/repos holds — branch, commits not pushed, files not committed — so a
// person can see where this machine's copy of a repository has drifted from
// the others'.

// sendRepositoryCopiesWhileConnected sends a reading at once, then every
// repositorycopies.ReadInterval, until ctx ends with the connection.
func (c *Client) sendRepositoryCopiesWhileConnected(ctx context.Context) {
	ticker := time.NewTicker(repositorycopies.ReadInterval)
	defer ticker.Stop()
	for {
		c.sendRepositoryCopies(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// sendRepositoryCopies reads every copy and queues the report. A full queue
// means the connection is stalled; the report is dropped, since the next
// replaces it.
func (c *Client) sendRepositoryCopies(ctx context.Context) {
	report := repositorycopies.Read(ctx, productiondefaults.RepositoriesFolder())
	if ctx.Err() != nil {
		return
	}
	if report.FolderReadError != "" {
		log.Printf("[repository-copies] read %s: %s", report.RepositoriesFolder, report.FolderReadError)
	}
	for _, repositoryCopy := range report.Copies {
		if repositoryCopy.ReadError != "" {
			log.Printf("[repository-copies] read %s: %s", repositoryCopy.Path, repositoryCopy.ReadError)
		}
	}
	select {
	case c.outgoing <- &runnerprotocol.RunnerMessage{Type: runnerprotocol.RunnerMsgRepositoryCopies, RepositoryCopies: &report}:
	default:
		log.Printf("[repository-copies] outgoing queue full; dropped the report")
	}
}
