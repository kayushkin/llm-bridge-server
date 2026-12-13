package machineroutes

import (
	"context"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/machines/harnesslogins"
)

// StartLocalHarnessLoginChecks asks this machine's harness CLIs whether they
// are signed in at once and every harnesslogins.CheckInterval until ctx ends,
// the cadence a runner keeps for its machine, and keeps each answer on the
// harness manager for placement, the machine page and the sign-in alert.
func (s *Service) StartLocalHarnessLoginChecks(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(harnesslogins.CheckInterval)
		defer ticker.Stop()
		for {
			logins := harnesslogins.Check(ctx)
			if ctx.Err() != nil {
				return
			}
			s.Harness.RecordLocalHarnessLogins(logins)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}
