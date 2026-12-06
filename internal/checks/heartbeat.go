package checks

import (
	"context"
	"encoding/json"
	"fmt"
)

// HeartbeatConfig is the configuration for a heartbeat target.
// Heartbeats are not "checked" by the scheduler — they receive ingest POSTs.
// The check here is called only to verify that the heartbeat has been received
// within the expected window; this is done by the engine, not this method.
type HeartbeatConfig struct {
	ExpectedIntervalS int `json:"expected_interval_s"`
	GraceS            int `json:"grace_s"`
}

type heartbeatChecker struct{}

// NewHeartbeatChecker returns a heartbeat checker.
func NewHeartbeatChecker() Checker { return &heartbeatChecker{} }

func (h *heartbeatChecker) Type() string { return "heartbeat" }

func (h *heartbeatChecker) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"required": ["expected_interval_s"],
		"properties": {
			"expected_interval_s": {"type": "integer", "minimum": 1},
			"grace_s": {"type": "integer", "default": 60}
		}
	}`)
}

func (h *heartbeatChecker) Validate(cfg json.RawMessage) error {
	var c HeartbeatConfig
	if err := json.Unmarshal(cfg, &c); err != nil {
		return err
	}
	if c.ExpectedIntervalS <= 0 {
		return fmt.Errorf("expected_interval_s must be > 0")
	}
	return nil
}

// Check for heartbeat is a no-op — heartbeats are driven by ingest, not polling.
// The engine handles missed-heartbeat detection.
func (h *heartbeatChecker) Check(ctx context.Context, t Target) Result {
	return Result{Status: StatusUp}
}
