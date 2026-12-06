package checks

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"strconv"
	"strings"
	"time"
)

// HTTPConfig is the configuration for an HTTP check.
type HTTPConfig struct {
	URL                string            `json:"url"`
	Method             string            `json:"method"`
	Headers            map[string]string `json:"headers"`
	Body               string            `json:"body"`
	ExpectStatus       []any             `json:"expect_status"` // ints or "2xx" etc.
	Keyword            string            `json:"keyword"`
	KeywordAbsent      string            `json:"keyword_absent"`
	JSONPath           string            `json:"json_path"`        // dotted path, e.g. "data.0.status"
	JSONPathExpect     string            `json:"json_path_expect"` // expected string value
	FollowRedirects    bool              `json:"follow_redirects"`
	MaxRedirects       int               `json:"max_redirects"`
	InsecureSkipVerify bool              `json:"insecure_skip_verify"`
	DegradedLatencyMs  int               `json:"degraded_latency_ms"`
}

// httpChecker implements an HTTP check.
type httpChecker struct{}

// NewHTTPChecker returns an HTTP checker.
func NewHTTPChecker() Checker { return &httpChecker{} }

func (h *httpChecker) Type() string { return "http" }

func (h *httpChecker) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"required": ["url"],
		"properties": {
			"url": {"type": "string", "format": "uri"},
			"method": {"type": "string", "default": "GET"},
			"headers": {"type": "object"},
			"body": {"type": "string"},
			"expect_status": {"type": "array"},
			"keyword": {"type": "string"},
			"keyword_absent": {"type": "string"},
			"follow_redirects": {"type": "boolean", "default": true},
			"max_redirects": {"type": "integer", "default": 10},
			"insecure_skip_verify": {"type": "boolean"},
			"degraded_latency_ms": {"type": "integer"}
		}
	}`)
}

func (h *httpChecker) Validate(cfg json.RawMessage) error {
	var c HTTPConfig
	if err := json.Unmarshal(cfg, &c); err != nil {
		return err
	}
	if c.URL == "" {
		return fmt.Errorf("url is required")
	}
	return nil
}

func (h *httpChecker) Check(ctx context.Context, t Target) Result {
	var cfg HTTPConfig
	cfg.Method = "GET"
	cfg.FollowRedirects = true
	cfg.MaxRedirects = 10
	if err := json.Unmarshal(t.Config, &cfg); err != nil {
		return Result{Status: StatusDown, Error: "invalid config: " + err.Error()}
	}

	// Timing trackers
	var dnsStart, dnsDone, connStart, connDone, tlsStart, tlsDone, firstByte time.Time
	var tlsEnabled bool

	trace := &httptrace.ClientTrace{
		DNSStart: func(_ httptrace.DNSStartInfo) { dnsStart = time.Now() },
		DNSDone:  func(_ httptrace.DNSDoneInfo) { dnsDone = time.Now() },
		ConnectStart: func(_, _ string) {
			connStart = time.Now()
			if dnsStart.IsZero() {
				dnsStart = connStart
				dnsDone = connStart
			}
		},
		ConnectDone: func(_, _ string, _ error) { connDone = time.Now() },
		TLSHandshakeStart: func() {
			tlsStart = time.Now()
			tlsEnabled = true
		},
		TLSHandshakeDone:     func(_ tls.ConnectionState, _ error) { tlsDone = time.Now() },
		GotFirstResponseByte: func() { firstByte = time.Now() },
	}

	reqCtx := httptrace.WithClientTrace(ctx, trace)

	var body io.Reader
	if cfg.Body != "" {
		body = strings.NewReader(cfg.Body)
	}

	req, err := http.NewRequestWithContext(reqCtx, cfg.Method, cfg.URL, body)
	if err != nil {
		return Result{Status: StatusDown, Error: "build request: " + err.Error()}
	}
	for k, v := range cfg.Headers {
		req.Header.Set(k, v)
	}

	tlsCfg := &tls.Config{InsecureSkipVerify: cfg.InsecureSkipVerify} //nolint:gosec
	transport := &http.Transport{TLSClientConfig: tlsCfg}

	var redirectCount int
	var finalURL string

	client := &http.Client{
		Transport: transport,
		Timeout:   time.Duration(t.TimeoutS) * time.Second,
	}
	if !cfg.FollowRedirects {
		client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		}
	} else if cfg.MaxRedirects > 0 {
		client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			redirectCount++
			if redirectCount > cfg.MaxRedirects {
				return http.ErrUseLastResponse
			}
			return nil
		}
	}

	start := time.Now()
	resp, err := client.Do(req)
	total := time.Since(start)
	if err != nil {
		return Result{Status: StatusDown, Error: err.Error(),
			Metrics: map[string]float64{"latency_ms": float64(total.Milliseconds())}}
	}
	defer resp.Body.Close()

	finalURL = resp.Request.URL.String()

	bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20)) // 1 MB
	transferDone := time.Now()

	// Status check
	status := StatusUp
	expectedOk := len(cfg.ExpectStatus) == 0 || httpStatusMatch(resp.StatusCode, cfg.ExpectStatus)
	if !expectedOk {
		status = StatusDown
	}

	// Keyword checks
	bodyStr := string(bodyBytes)
	errMsg := ""
	if cfg.Keyword != "" && !strings.Contains(bodyStr, cfg.Keyword) {
		status = StatusDown
		errMsg = fmt.Sprintf("keyword %q not found in body", cfg.Keyword)
	}
	if cfg.KeywordAbsent != "" && strings.Contains(bodyStr, cfg.KeywordAbsent) {
		status = StatusDown
		errMsg = fmt.Sprintf("keyword_absent %q found in body", cfg.KeywordAbsent)
	}
	if cfg.JSONPath != "" {
		val, err := jsonPathExtract(bodyBytes, cfg.JSONPath)
		if err != nil {
			status = StatusDown
			errMsg = fmt.Sprintf("json_path %q: %v", cfg.JSONPath, err)
		} else if cfg.JSONPathExpect != "" && val != cfg.JSONPathExpect {
			status = StatusDown
			errMsg = fmt.Sprintf("json_path %q: got %q, expected %q", cfg.JSONPath, val, cfg.JSONPathExpect)
		}
	}
	if !expectedOk && errMsg == "" {
		errMsg = fmt.Sprintf("unexpected status %d", resp.StatusCode)
	}

	// Degraded latency
	if status == StatusUp && cfg.DegradedLatencyMs > 0 && total >= time.Duration(cfg.DegradedLatencyMs)*time.Millisecond {
		status = StatusDegraded
	}

	// Build metrics
	metrics := map[string]float64{
		"latency_ms":  float64(total.Milliseconds()),
		"status_code": float64(resp.StatusCode),
		"body_bytes":  float64(len(bodyBytes)),
		"redirects":   float64(redirectCount),
	}
	if !dnsStart.IsZero() && !dnsDone.IsZero() {
		metrics["dns_ms"] = float64(dnsDone.Sub(dnsStart).Milliseconds())
	}
	if !connStart.IsZero() && !connDone.IsZero() {
		metrics["connect_ms"] = float64(connDone.Sub(connStart).Milliseconds())
	}
	if tlsEnabled && !tlsStart.IsZero() && !tlsDone.IsZero() {
		metrics["tls_ms"] = float64(tlsDone.Sub(tlsStart).Milliseconds())
	}
	if !firstByte.IsZero() {
		metrics["ttfb_ms"] = float64(firstByte.Sub(start).Milliseconds())
	}
	if !firstByte.IsZero() && !transferDone.IsZero() {
		metrics["transfer_ms"] = float64(transferDone.Sub(firstByte).Milliseconds())
	}

	// TLS cert info
	info := map[string]any{
		"final_url":    finalURL,
		"http_version": resp.Proto,
	}
	if s := resp.Header.Get("Server"); s != "" {
		info["server"] = s
	}
	if resp.TLS != nil && len(resp.TLS.PeerCertificates) > 0 {
		cert := resp.TLS.PeerCertificates[0]
		daysLeft := time.Until(cert.NotAfter).Hours() / 24
		metrics["cert_days_left"] = daysLeft
		info["cert_issuer"] = cert.Issuer.CommonName
		info["cert_subject"] = cert.Subject.CommonName
		info["cert_not_after"] = cert.NotAfter.Format(time.RFC3339)
	}

	return Result{
		Status:  status,
		Latency: total,
		Error:   errMsg,
		Metrics: metrics,
		Info:    info,
	}
}

// jsonPathExtract traverses a JSON value using a dotted path like "a.b.0.c".
// It returns the value at that path as a string.
func jsonPathExtract(data []byte, path string) (string, error) {
	var root any
	if err := json.Unmarshal(data, &root); err != nil {
		return "", fmt.Errorf("invalid JSON: %w", err)
	}
	parts := strings.Split(path, ".")
	cur := root
	for _, part := range parts {
		switch node := cur.(type) {
		case map[string]any:
			v, ok := node[part]
			if !ok {
				return "", fmt.Errorf("key %q not found", part)
			}
			cur = v
		case []any:
			idx, err := strconv.Atoi(part)
			if err != nil || idx < 0 || idx >= len(node) {
				return "", fmt.Errorf("index %q out of range (len=%d)", part, len(node))
			}
			cur = node[idx]
		default:
			return "", fmt.Errorf("cannot traverse into %T at %q", cur, part)
		}
	}
	switch v := cur.(type) {
	case string:
		return v, nil
	case float64:
		s := strconv.FormatFloat(v, 'f', -1, 64)
		return s, nil
	case bool:
		return strconv.FormatBool(v), nil
	case nil:
		return "null", nil
	default:
		b, _ := json.Marshal(v)
		return string(b), nil
	}
}

// httpStatusMatch checks if the status code matches any of the expected patterns.
func httpStatusMatch(code int, expected []any) bool {
	for _, e := range expected {
		switch v := e.(type) {
		case float64:
			if code == int(v) {
				return true
			}
		case string:
			// e.g. "2xx", "3xx"
			if len(v) == 3 && v[1] == 'x' && v[2] == 'x' {
				digit := int(v[0] - '0')
				if code/100 == digit {
					return true
				}
			}
		}
	}
	return false
}
