package main

import (
	"context"
	"log"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/machines/harnesslogins"
	"github.com/kayushkin/llm-bridge-server/internal/machines/runnerprotocol"
)

// The runner tells the bridge whether each harness CLI here is signed in, so
// placement does not start a session on a machine whose login has gone.

// harnessLoginsInterval is how often it asks again. A login rarely changes,
// and asking Claude Code starts node.
const harnessLoginsInterval = 5 * time.Minute

// sendHarnessLoginsWhileConnected sends the logins at once, then every
// harnessLoginsInterval and whenever a login recovery ends, until ctx ends
// with the connection.
func (c *Client) sendHarnessLoginsWhileConnected(ctx context.Context) {
	ticker := time.NewTicker(harnessLoginsInterval)
	defer ticker.Stop()
	for {
		c.sendHarnessLogins(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-c.harnessLoginsAskedAgain:
		}
	}
}

// askHarnessLoginsAgain wakes the sender; a wake already waiting is enough.
func (c *Client) askHarnessLoginsAgain() {
	select {
	case c.harnessLoginsAskedAgain <- struct{}{}:
	default:
	}
}

// sendHarnessLogins checks every harness and queues the answer. A full queue
// means the connection is stalled; the answer is dropped, since the next
// replaces it.
func (c *Client) sendHarnessLogins(ctx context.Context) {
	logins := harnesslogins.Check(ctx)
	if ctx.Err() != nil {
		return
	}
	for _, login := range logins {
		if login.State != runnerprotocol.HarnessLoggedIn {
			log.Printf("[harness-logins] %s is %s: %s", login.Harness, login.State, login.Detail)
		}
	}
	select {
	case c.outgoing <- &runnerprotocol.RunnerMessage{Type: runnerprotocol.RunnerMsgHarnessLogins, HarnessLogins: &runnerprotocol.RunnerHarnessLogins{Logins: logins}}:
	default:
		log.Printf("[harness-logins] outgoing queue full; dropped the logins")
	}
}
