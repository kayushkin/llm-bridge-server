package harnessconfig

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/kayushkin/llm-bridge-server/internal/agents/tools"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

const KeyDevinReadOnlyServers = "devin_read_only_servers"

// The prehook reads the stored policy, not the temporary MCP file with credentials.
func DevinReadOnlyServers(sess *store.Session, cfg map[string]json.RawMessage) (map[int64]tools.ReadOnlyMCPServer, error) {
	if sess.Harness != msg.HarnessDevin || cfg[KeyBuiltInToolAllowListPinnedFor] == nil {
		return nil, nil //nolint:nilnil // No pinned list means the session is unrestricted.
	}
	var servers map[int64]tools.ReadOnlyMCPServer
	if err := json.Unmarshal(cfg[KeyDevinReadOnlyServers], &servers); err != nil {
		return nil, fmt.Errorf("read Devin MCP policy: %w", err)
	}
	if len(servers) == 0 || sess.BundleID == "" {
		return nil, errors.New("restricted Devin session has no read-only MCP bundle")
	}
	return servers, nil
}
