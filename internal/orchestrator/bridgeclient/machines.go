package bridgeclient

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/agents/usage"
	"github.com/kayushkin/llm-bridge/msg"
)

// MachineLoads reads how loaded each machine was over window and which
// sessions loaded it (GET /machines/load).
func (c *Client) MachineLoads(ctx context.Context, window time.Duration) ([]msg.MachineLoad, error) {
	var out []msg.MachineLoad
	err := c.do(ctx, http.MethodGet, fmt.Sprintf("/machines/load?minutes=%d", int(window.Minutes())), nil, &out)
	return out, err
}

// UsageLimits reads how much of each subscription's windows is used, by
// provider (GET /usage/api/usage/limits). A provider nobody signed in to is
// nil.
func (c *Client) UsageLimits(ctx context.Context) (map[string]*usage.ProviderLimits, error) {
	var out map[string]*usage.ProviderLimits
	err := c.do(ctx, http.MethodGet, "/usage/api/usage/limits", nil, &out)
	return out, err
}
