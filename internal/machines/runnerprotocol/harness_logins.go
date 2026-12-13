package runnerprotocol

import (
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

// RunnerMsgHarnessLogins says whether each harness CLI on the runner's
// machine is signed in to its provider. Runner → server, at connect, every
// harnesslogins.CheckInterval, and after a login recovery ends.
const RunnerMsgHarnessLogins RunnerMessageType = "harness_logins"

// HarnessLoginState is what a harness's own status command said.
type HarnessLoginState string

const (
	// HarnessLoggedIn: the CLI says it is signed in.
	HarnessLoggedIn HarnessLoginState = "logged_in"
	// HarnessLoggedOut: the CLI says it is not signed in, or is not installed.
	// A session of that harness there fails at its first turn.
	HarnessLoggedOut HarnessLoginState = "logged_out"
	// HarnessLoginUnknown: the status command itself failed, so nothing is
	// known either way.
	HarnessLoginUnknown HarnessLoginState = "unknown"
)

// HarnessLogin is one harness's login on one machine.
type HarnessLogin struct {
	Harness msg.Harness       `json:"harness"`
	State   HarnessLoginState `json:"state"`
	// Detail is one plain sentence: how it is signed in, or why not.
	Detail string `json:"detail"`
	// ExpiresAt is when the login itself ends, or nil when the CLI does not
	// say. For Claude Code it is the refresh token's expiry: refreshing the
	// access token does not move it, so the harness stops working then unless
	// someone signs in again.
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	CheckedAt time.Time  `json:"checked_at"`
}

// RunnerHarnessLogins is the payload of a RunnerMsgHarnessLogins frame.
type RunnerHarnessLogins struct {
	Logins []HarnessLogin `json:"logins"`
}
