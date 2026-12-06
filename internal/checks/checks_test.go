package checks

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestHTTPChecker_Up(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		fmt.Fprint(w, "hello world")
	}))
	defer srv.Close()

	cfg, _ := json.Marshal(HTTPConfig{URL: srv.URL, Method: "GET"})
	target := Target{ID: 1, Type: "http", Config: cfg, TimeoutS: 5}

	c := NewHTTPChecker()
	res := c.Check(context.Background(), target)

	if res.Status != StatusUp {
		t.Errorf("expected up, got %s: %s", res.Status, res.Error)
	}
	if res.Metrics["status_code"] != 200 {
		t.Errorf("expected status_code 200, got %v", res.Metrics["status_code"])
	}
}

func TestHTTPChecker_Down_WrongStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(503)
	}))
	defer srv.Close()

	expectStatus := []any{float64(200)}
	cfg, _ := json.Marshal(map[string]any{"url": srv.URL, "expect_status": expectStatus})
	target := Target{ID: 1, Type: "http", Config: cfg, TimeoutS: 5}

	c := NewHTTPChecker()
	res := c.Check(context.Background(), target)

	if res.Status != StatusDown {
		t.Errorf("expected down, got %s", res.Status)
	}
}

func TestHTTPChecker_Keyword(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "status: ok")
	}))
	defer srv.Close()

	cfg, _ := json.Marshal(map[string]any{"url": srv.URL, "keyword": "status: ok"})
	target := Target{ID: 1, Type: "http", Config: cfg, TimeoutS: 5}
	c := NewHTTPChecker()
	res := c.Check(context.Background(), target)
	if res.Status != StatusUp {
		t.Errorf("keyword present but got %s: %s", res.Status, res.Error)
	}

	cfg2, _ := json.Marshal(map[string]any{"url": srv.URL, "keyword": "not_present"})
	target2 := Target{ID: 1, Type: "http", Config: cfg2, TimeoutS: 5}
	res2 := c.Check(context.Background(), target2)
	if res2.Status != StatusDown {
		t.Errorf("keyword absent but got %s", res2.Status)
	}
}

func TestHTTPChecker_DegradedLatency(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(10 * time.Millisecond)
		w.WriteHeader(200)
	}))
	defer srv.Close()

	cfg, _ := json.Marshal(map[string]any{"url": srv.URL, "degraded_latency_ms": 1})
	target := Target{ID: 1, Type: "http", Config: cfg, TimeoutS: 5}
	c := NewHTTPChecker()
	res := c.Check(context.Background(), target)
	if res.Status != StatusDegraded {
		t.Errorf("expected degraded, got %s", res.Status)
	}
}

func TestTCPChecker_Up(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			conn.Close()
		}
	}()

	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	var port int
	fmt.Sscan(portStr, &port)

	cfg, _ := json.Marshal(TCPConfig{Host: host, Port: port})
	target := Target{ID: 1, Type: "tcp", Config: cfg, TimeoutS: 5}

	c := NewTCPChecker()
	res := c.Check(context.Background(), target)
	if res.Status != StatusUp {
		t.Errorf("expected up, got %s: %s", res.Status, res.Error)
	}
}

func TestTCPChecker_Down(t *testing.T) {
	cfg, _ := json.Marshal(TCPConfig{Host: "127.0.0.1", Port: 1})
	target := Target{ID: 1, Type: "tcp", Config: cfg, TimeoutS: 2}
	c := NewTCPChecker()
	res := c.Check(context.Background(), target)
	if res.Status != StatusDown {
		t.Errorf("expected down, got %s", res.Status)
	}
}

func TestDNSChecker_Up(t *testing.T) {
	cfg, _ := json.Marshal(DNSConfig{Name: "localhost", RecordType: "A"})
	target := Target{ID: 1, Type: "dns", Config: cfg, TimeoutS: 5}
	c := NewDNSChecker()
	res := c.Check(context.Background(), target)
	if res.Status == StatusDown {
		t.Errorf("unexpected down: %s", res.Error)
	}
}

func TestDNSChecker_ExpectFail(t *testing.T) {
	cfg, _ := json.Marshal(DNSConfig{
		Name: "localhost", RecordType: "A",
		Expect: []string{"999.999.999.999"},
	})
	target := Target{ID: 1, Type: "dns", Config: cfg, TimeoutS: 5}
	c := NewDNSChecker()
	res := c.Check(context.Background(), target)
	if res.Status != StatusDown {
		t.Errorf("expected down when expect mismatch, got %s", res.Status)
	}
}

func TestHeartbeatChecker_Schema(t *testing.T) {
	c := NewHeartbeatChecker()
	if c.Type() != "heartbeat" {
		t.Error("wrong type")
	}
	if err := c.Validate(json.RawMessage(`{"expected_interval_s": 60}`)); err != nil {
		t.Error(err)
	}
	if err := c.Validate(json.RawMessage(`{"expected_interval_s": 0}`)); err == nil {
		t.Error("expected validation error for interval=0")
	}
}

func TestRegistry(t *testing.T) {
	r := NewRegistry()
	types := r.Types()
	expected := []string{"http", "tcp", "ping", "tls", "dns", "mysql", "pterodactyl", "heartbeat"}
	for _, want := range expected {
		found := false
		for _, got := range types {
			if got == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("type %q not in registry", want)
		}
	}

	schemas := r.Schemas()
	for _, want := range expected {
		if _, ok := schemas[want]; !ok {
			t.Errorf("schema missing for %q", want)
		}
	}
}
