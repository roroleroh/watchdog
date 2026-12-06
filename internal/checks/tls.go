package checks

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"time"
)

// TLSConfig is the configuration for a TLS check.
type TLSConfig struct {
	Host              string `json:"host"`
	Port              int    `json:"port"`
	SNI               string `json:"sni"`
	Starttls          string `json:"starttls"` // smtp, imap, none
	DegradedLatencyMs int    `json:"degraded_latency_ms"`
}

type tlsChecker struct{}

// NewTLSChecker returns a TLS checker.
func NewTLSChecker() Checker { return &tlsChecker{} }

func (c *tlsChecker) Type() string { return "tls" }

func (c *tlsChecker) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"required": ["host"],
		"properties": {
			"host": {"type": "string"},
			"port": {"type": "integer", "default": 443},
			"sni": {"type": "string"},
			"starttls": {"type": "string", "enum": ["smtp", "imap", "none"], "default": "none"},
			"degraded_latency_ms": {"type": "integer"}
		}
	}`)
}

func (c *tlsChecker) Validate(cfg json.RawMessage) error {
	var conf TLSConfig
	if err := json.Unmarshal(cfg, &conf); err != nil {
		return err
	}
	if conf.Host == "" {
		return fmt.Errorf("host is required")
	}
	return nil
}

func (c *tlsChecker) Check(ctx context.Context, t Target) Result {
	var cfg TLSConfig
	cfg.Port = 443
	cfg.Starttls = "none"
	if err := json.Unmarshal(t.Config, &cfg); err != nil {
		return Result{Status: StatusDown, Error: "invalid config: " + err.Error()}
	}

	sni := cfg.SNI
	if sni == "" {
		sni = cfg.Host
	}

	addr := fmt.Sprintf("%s:%d", cfg.Host, cfg.Port)
	timeout := time.Duration(t.TimeoutS) * time.Second

	var d net.Dialer
	start := time.Now()
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return Result{Status: StatusDown, Error: "dial: " + err.Error()}
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(timeout)) //nolint:errcheck

	// STARTTLS negotiation
	if cfg.Starttls == "smtp" {
		buf := make([]byte, 512)
		conn.Read(buf) //nolint:errcheck
		fmt.Fprintf(conn, "EHLO watchdog\r\n")
		conn.Read(buf) //nolint:errcheck
		fmt.Fprintf(conn, "STARTTLS\r\n")
		conn.Read(buf) //nolint:errcheck
	} else if cfg.Starttls == "imap" {
		buf := make([]byte, 512)
		conn.Read(buf) //nolint:errcheck
		fmt.Fprintf(conn, ". STARTTLS\r\n")
		conn.Read(buf) //nolint:errcheck
	}

	tlsStart := time.Now()
	tlsConn := tls.Client(conn, &tls.Config{ServerName: sni})
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		return Result{Status: StatusDown, Error: "tls handshake: " + err.Error()}
	}
	tlsDone := time.Now()
	defer tlsConn.Close()

	total := time.Since(start)
	handshakeMs := float64(tlsDone.Sub(tlsStart).Milliseconds())

	state := tlsConn.ConnectionState()
	certs := state.PeerCertificates
	if len(certs) == 0 {
		return Result{Status: StatusDown, Error: "no peer certificates"}
	}

	cert := certs[0]
	daysLeft := time.Until(cert.NotAfter).Hours() / 24

	// Hostname validation
	hostnameOk := cert.VerifyHostname(sni) == nil

	// Chain validation
	chainOk := true
	for i, c2 := range certs[1:] {
		_ = i
		now := time.Now()
		if now.Before(c2.NotBefore) || now.After(c2.NotAfter) {
			chainOk = false
			break
		}
	}

	// SANs
	var sans []string
	sans = append(sans, cert.DNSNames...)
	for _, ip := range cert.IPAddresses {
		sans = append(sans, ip.String())
	}

	status := StatusUp
	if daysLeft <= 0 {
		status = StatusDown
	} else if daysLeft <= 3 {
		status = StatusDown // critical
	} else if daysLeft <= 14 {
		status = StatusDegraded // warning
	}
	if cfg.DegradedLatencyMs > 0 && total >= time.Duration(cfg.DegradedLatencyMs)*time.Millisecond {
		if status == StatusUp {
			status = StatusDegraded
		}
	}

	return Result{
		Status:  status,
		Latency: total,
		Metrics: map[string]float64{
			"cert_days_left": daysLeft,
			"handshake_ms":   handshakeMs,
			"chain_len":      float64(len(certs)),
		},
		Info: map[string]any{
			"issuer":      cert.Issuer.CommonName,
			"subject":     cert.Subject.CommonName,
			"sans":        strings.Join(sans, ","),
			"not_after":   cert.NotAfter.Format(time.RFC3339),
			"tls_version": tlsVersionString(state.Version),
			"cipher":      tls.CipherSuiteName(state.CipherSuite),
			"hostname_ok": hostnameOk,
			"chain_ok":    chainOk,
		},
	}
}

func tlsVersionString(v uint16) string {
	switch v {
	case tls.VersionTLS10:
		return "TLS 1.0"
	case tls.VersionTLS11:
		return "TLS 1.1"
	case tls.VersionTLS12:
		return "TLS 1.2"
	case tls.VersionTLS13:
		return "TLS 1.3"
	default:
		return fmt.Sprintf("0x%04x", v)
	}
}
