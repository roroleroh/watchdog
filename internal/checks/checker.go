// Package checks defines the Checker interface and a registry of check types.
package checks

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// Status represents the check outcome.
type Status int

const (
	StatusDown     Status = 0
	StatusUp       Status = 1
	StatusDegraded Status = 2
)

func (s Status) String() string {
	switch s {
	case StatusDown:
		return "down"
	case StatusUp:
		return "up"
	case StatusDegraded:
		return "degraded"
	default:
		return "unknown"
	}
}

// ChildResult holds the result for a child target produced by a checker (e.g. a pterodactyl server).
type ChildResult struct {
	Status  Status
	Metrics map[string]float64
	Info    map[string]any
	Name    string // display name if different from slug
}

// Result is what a Checker returns.
type Result struct {
	Status   Status
	Latency  time.Duration
	Error    string
	Metrics  map[string]float64
	Info     map[string]any
	Children map[string]ChildResult // slug → child result (optional, for multi-target checkers)
}

// Target is the minimal target info passed to a Checker.
type Target struct {
	ID               int64
	Slug             string
	Type             string
	Config           json.RawMessage
	IntervalS        int
	TimeoutS         int
	FailThreshold    int
	RecoverThreshold int
	Tags             []string
}

// HasTag returns true if the target has the given tag.
func (t *Target) HasTag(tag string) bool {
	for _, tg := range t.Tags {
		if tg == tag {
			return true
		}
	}
	return false
}

// Checker is implemented by each check type.
type Checker interface {
	Type() string
	Schema() json.RawMessage
	Validate(cfg json.RawMessage) error
	Check(ctx context.Context, t Target) Result
}

// Registry holds all registered check types.
type Registry struct {
	checkers map[string]Checker
}

// NewRegistry creates a Registry pre-populated with all built-in checkers.
func NewRegistry() *Registry {
	r := &Registry{checkers: make(map[string]Checker)}
	r.Register(NewHTTPChecker())
	r.Register(NewTCPChecker())
	r.Register(NewPingChecker())
	r.Register(NewTLSChecker())
	r.Register(NewDNSChecker())
	r.Register(NewMySQLChecker())
	r.Register(NewPterodactylChecker())
	r.Register(NewHeartbeatChecker())
	return r
}

// Register adds a checker to the registry.
func (r *Registry) Register(c Checker) {
	r.checkers[c.Type()] = c
}

// Get returns a checker by type name.
func (r *Registry) Get(typ string) (Checker, bool) {
	c, ok := r.checkers[typ]
	return c, ok
}

// Types returns all registered type names.
func (r *Registry) Types() []string {
	var types []string
	for k := range r.checkers {
		types = append(types, k)
	}
	return types
}

// Schemas returns a map of type → JSON schema.
func (r *Registry) Schemas() map[string]json.RawMessage {
	out := make(map[string]json.RawMessage)
	for k, c := range r.checkers {
		out[k] = c.Schema()
	}
	return out
}

// Validate validates the config for the given type.
func (r *Registry) Validate(typ string, cfg json.RawMessage) error {
	c, ok := r.checkers[typ]
	if !ok {
		return fmt.Errorf("unknown check type %q", typ)
	}
	return c.Validate(cfg)
}
