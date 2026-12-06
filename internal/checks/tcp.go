package checks

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"time"
)

// TCPConfig is the configuration for a TCP check.
type TCPConfig struct {
	Host              string `json:"host"`
	Port              int    `json:"port"`
	Send              string `json:"send"`
	Expect            string `json:"expect"`
	DegradedLatencyMs int    `json:"degraded_latency_ms"`
}

type tcpChecker struct{}

// NewTCPChecker returns a TCP checker.
func NewTCPChecker() Checker { return &tcpChecker{} }

func (c *tcpChecker) Type() string { return "tcp" }

func (c *tcpChecker) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"required": ["host", "port"],
		"properties": {
			"host": {"type": "string"},
			"port": {"type": "integer", "minimum": 1, "maximum": 65535},
			"send": {"type": "string"},
			"expect": {"type": "string"},
			"degraded_latency_ms": {"type": "integer"}
		}
	}`)
}

func (c *tcpChecker) Validate(cfg json.RawMessage) error {
	var conf TCPConfig
	if err := json.Unmarshal(cfg, &conf); err != nil {
		return err
	}
	if conf.Host == "" {
		return fmt.Errorf("host is required")
	}
	if conf.Port <= 0 || conf.Port > 65535 {
		return fmt.Errorf("port must be 1-65535")
	}
	return nil
}

func (c *tcpChecker) Check(ctx context.Context, t Target) Result {
	var cfg TCPConfig
	if err := json.Unmarshal(t.Config, &cfg); err != nil {
		return Result{Status: StatusDown, Error: "invalid config: " + err.Error()}
	}

	addr := fmt.Sprintf("%s:%d", cfg.Host, cfg.Port)
	timeout := time.Duration(t.TimeoutS) * time.Second

	dnsStart := time.Now()
	addrs, err := net.DefaultResolver.LookupHost(ctx, cfg.Host)
	dnsDone := time.Now()
	dnsMs := float64(dnsDone.Sub(dnsStart).Milliseconds())

	var resolvedIP string
	if len(addrs) > 0 {
		resolvedIP = addrs[0]
	}

	connStart := time.Now()
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", addr)
	connDone := time.Now()
	if err != nil {
		return Result{
			Status: StatusDown,
			Error:  err.Error(),
			Metrics: map[string]float64{
				"latency_ms": float64(time.Since(dnsStart).Milliseconds()),
				"dns_ms":     dnsMs,
			},
		}
	}
	conn.SetDeadline(time.Now().Add(timeout)) //nolint:errcheck
	defer conn.Close()

	connectMs := float64(connDone.Sub(connStart).Milliseconds())
	latencyMs := float64(connDone.Sub(dnsStart).Milliseconds())

	if cfg.Send != "" {
		if _, err := fmt.Fprint(conn, cfg.Send); err != nil {
			return Result{Status: StatusDown, Error: "send: " + err.Error(),
				Metrics: map[string]float64{"latency_ms": latencyMs, "dns_ms": dnsMs, "connect_ms": connectMs}}
		}
		if cfg.Expect != "" {
			buf := make([]byte, len(cfg.Expect))
			if _, err := conn.Read(buf); err != nil {
				return Result{Status: StatusDown, Error: "read: " + err.Error(),
					Metrics: map[string]float64{"latency_ms": latencyMs, "dns_ms": dnsMs, "connect_ms": connectMs}}
			}
			if string(buf) != cfg.Expect {
				return Result{Status: StatusDown,
					Error:   fmt.Sprintf("expected %q got %q", cfg.Expect, string(buf)),
					Metrics: map[string]float64{"latency_ms": latencyMs, "dns_ms": dnsMs, "connect_ms": connectMs}}
			}
		}
	}

	status := StatusUp
	if cfg.DegradedLatencyMs > 0 && latencyMs >= float64(cfg.DegradedLatencyMs) {
		status = StatusDegraded
	}

	_ = resolvedIP // used in info
	return Result{
		Status:  status,
		Latency: connDone.Sub(dnsStart),
		Metrics: map[string]float64{
			"latency_ms": latencyMs,
			"dns_ms":     dnsMs,
			"connect_ms": connectMs,
		},
		Info: map[string]any{"ip": resolvedIP},
	}
}
