package checks

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net"
	"time"

	probing "github.com/prometheus-community/pro-bing"
)

// PingConfig is the configuration for a ping check.
type PingConfig struct {
	Host              string  `json:"host"`
	Count             int     `json:"count"`
	Interval          float64 `json:"interval"`
	DegradedLatencyMs int     `json:"degraded_latency_ms"`
}

type pingChecker struct{}

// NewPingChecker returns a ping checker.
func NewPingChecker() Checker { return &pingChecker{} }

func (p *pingChecker) Type() string { return "ping" }

func (p *pingChecker) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"required": ["host"],
		"properties": {
			"host": {"type": "string"},
			"count": {"type": "integer", "default": 5},
			"interval": {"type": "number", "default": 0.5},
			"degraded_latency_ms": {"type": "integer"}
		}
	}`)
}

func (p *pingChecker) Validate(cfg json.RawMessage) error {
	var c PingConfig
	if err := json.Unmarshal(cfg, &c); err != nil {
		return err
	}
	if c.Host == "" {
		return fmt.Errorf("host is required")
	}
	return nil
}

func (p *pingChecker) Check(ctx context.Context, t Target) Result {
	var cfg PingConfig
	cfg.Count = 5
	cfg.Interval = 0.5
	if err := json.Unmarshal(t.Config, &cfg); err != nil {
		return Result{Status: StatusDown, Error: "invalid config: " + err.Error()}
	}

	// Resolve IP
	addrs, err := net.DefaultResolver.LookupHost(ctx, cfg.Host)
	resolvedIP := ""
	if err != nil {
		return Result{Status: StatusDown, Error: "dns: " + err.Error()}
	}
	if len(addrs) > 0 {
		resolvedIP = addrs[0]
	}

	pinger, err := probing.NewPinger(cfg.Host)
	if err != nil {
		return Result{Status: StatusDown, Error: "pinger: " + err.Error()}
	}
	pinger.Count = cfg.Count
	pinger.Interval = time.Duration(cfg.Interval * float64(time.Second))
	pinger.Timeout = time.Duration(t.TimeoutS) * time.Second
	pinger.SetPrivileged(true) // requires CAP_NET_RAW

	if err := pinger.RunWithContext(ctx); err != nil {
		return Result{Status: StatusDown, Error: "ping: " + err.Error()}
	}

	stats := pinger.Statistics()
	if stats.PacketsRecv == 0 {
		return Result{
			Status: StatusDown,
			Error:  fmt.Sprintf("100%% packet loss to %s", cfg.Host),
			Metrics: map[string]float64{
				"loss_pct": 100,
			},
			Info: map[string]any{"ip": resolvedIP},
		}
	}

	// Calculate jitter (std dev of RTTs)
	jitter := 0.0
	if len(stats.Rtts) > 1 {
		mean := stats.AvgRtt.Seconds() * 1000
		var sumSq float64
		for _, rtt := range stats.Rtts {
			diff := rtt.Seconds()*1000 - mean
			sumSq += diff * diff
		}
		jitter = math.Sqrt(sumSq / float64(len(stats.Rtts)))
	}

	avgMs := stats.AvgRtt.Seconds() * 1000
	status := StatusUp
	if cfg.DegradedLatencyMs > 0 && avgMs >= float64(cfg.DegradedLatencyMs) {
		status = StatusDegraded
	}

	return Result{
		Status:  status,
		Latency: stats.AvgRtt,
		Metrics: map[string]float64{
			"rtt_min_ms": stats.MinRtt.Seconds() * 1000,
			"rtt_avg_ms": avgMs,
			"rtt_max_ms": stats.MaxRtt.Seconds() * 1000,
			"jitter_ms":  jitter,
			"loss_pct":   stats.PacketLoss,
		},
		Info: map[string]any{"ip": resolvedIP},
	}
}
