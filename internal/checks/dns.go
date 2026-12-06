package checks

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"time"
)

// DNSConfig is the configuration for a DNS check.
type DNSConfig struct {
	Name              string   `json:"name"`
	RecordType        string   `json:"record_type"`
	Resolver          string   `json:"resolver"`
	Expect            []string `json:"expect"`
	DegradedLatencyMs int      `json:"degraded_latency_ms"`
}

type dnsChecker struct{}

// NewDNSChecker returns a DNS checker.
func NewDNSChecker() Checker { return &dnsChecker{} }

func (d *dnsChecker) Type() string { return "dns" }

func (d *dnsChecker) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"required": ["name"],
		"properties": {
			"name": {"type": "string"},
			"record_type": {"type": "string", "default": "A"},
			"resolver": {"type": "string"},
			"expect": {"type": "array", "items": {"type": "string"}},
			"degraded_latency_ms": {"type": "integer"}
		}
	}`)
}

func (d *dnsChecker) Validate(cfg json.RawMessage) error {
	var c DNSConfig
	if err := json.Unmarshal(cfg, &c); err != nil {
		return err
	}
	if c.Name == "" {
		return fmt.Errorf("name is required")
	}
	return nil
}

func (d *dnsChecker) Check(ctx context.Context, t Target) Result {
	var cfg DNSConfig
	cfg.RecordType = "A"
	if err := json.Unmarshal(t.Config, &cfg); err != nil {
		return Result{Status: StatusDown, Error: "invalid config: " + err.Error()}
	}

	resolver := net.DefaultResolver
	if cfg.Resolver != "" {
		resolver = &net.Resolver{
			PreferGo: true,
			Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
				d := net.Dialer{}
				return d.DialContext(ctx, "udp", cfg.Resolver+":53")
			},
		}
	}

	start := time.Now()
	var answers []string
	var resolveErr error

	switch strings.ToUpper(cfg.RecordType) {
	case "A", "AAAA":
		addrs, err := resolver.LookupHost(ctx, cfg.Name)
		resolveErr = err
		answers = addrs
	case "CNAME":
		cname, err := resolver.LookupCNAME(ctx, cfg.Name)
		resolveErr = err
		if err == nil {
			answers = []string{cname}
		}
	case "MX":
		mxs, err := resolver.LookupMX(ctx, cfg.Name)
		resolveErr = err
		for _, mx := range mxs {
			answers = append(answers, mx.Host)
		}
	case "TXT":
		txts, err := resolver.LookupTXT(ctx, cfg.Name)
		resolveErr = err
		answers = txts
	case "NS":
		nss, err := resolver.LookupNS(ctx, cfg.Name)
		resolveErr = err
		for _, ns := range nss {
			answers = append(answers, ns.Host)
		}
	default:
		// fallback to A
		addrs, err := resolver.LookupHost(ctx, cfg.Name)
		resolveErr = err
		answers = addrs
	}

	resolveMs := float64(time.Since(start).Milliseconds())

	if resolveErr != nil {
		return Result{
			Status:  StatusDown,
			Error:   resolveErr.Error(),
			Metrics: map[string]float64{"resolve_ms": resolveMs, "answer_count": 0},
		}
	}

	// Check expected answers
	status := StatusUp
	errMsg := ""
	if len(cfg.Expect) > 0 {
		for _, exp := range cfg.Expect {
			found := false
			for _, ans := range answers {
				if strings.EqualFold(ans, exp) || strings.TrimSuffix(ans, ".") == strings.TrimSuffix(exp, ".") {
					found = true
					break
				}
			}
			if !found {
				status = StatusDown
				errMsg = fmt.Sprintf("expected answer %q not found (got: %v)", exp, answers)
				break
			}
		}
	}

	if cfg.DegradedLatencyMs > 0 && resolveMs >= float64(cfg.DegradedLatencyMs) && status == StatusUp {
		status = StatusDegraded
	}

	return Result{
		Status:  status,
		Latency: time.Since(start),
		Error:   errMsg,
		Metrics: map[string]float64{
			"resolve_ms":   resolveMs,
			"answer_count": float64(len(answers)),
		},
		Info: map[string]any{"answers": strings.Join(answers, ",")},
	}
}
