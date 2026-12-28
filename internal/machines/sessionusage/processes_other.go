//go:build !linux

package sessionusage

import "github.com/kayushkin/llm-bridge/msg"

type processReading struct{}

// collect measures nothing here: a nil answer says so.
func (c *Collector) collect() ([]msg.MachineSessionUsage, error) { return nil, nil }
