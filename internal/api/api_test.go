package api

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/roroleroh/watchdog/internal/checks"
	"github.com/roroleroh/watchdog/internal/config"
	"github.com/roroleroh/watchdog/internal/store"
)

type noopScheduler struct{}

func (n *noopScheduler) AddOrUpdate(t *store.Target) {}
func (n *noopScheduler) Remove(id int64)             {}
func (n *noopScheduler) ScheduleNow(id int64)        {}

func newTestServer(t *testing.T) (*Server, string) {
	t.Helper()

	f, err := os.CreateTemp("", "watchdog-api-test-*.db")
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	t.Cleanup(func() { os.Remove(f.Name()) })

	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	db, err := store.Open(context.Background(), f.Name(), log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	cfg := config.DefaultConfig()
	cfg.CORSOrigins = []string{"https://example.com"}
	reg := checks.NewRegistry()
	srv := New(db, cfg, reg, &noopScheduler{}, nil, log)

	// Create an admin API key
	rawKey := "test-admin-key-00000000000000000000000000"
	hash := hashKey(rawKey)
	k := &store.APIKey{Name: "test-admin", Hash: hash, Scope: "admin"}
	if err := db.CreateAPIKey(context.Background(), k); err != nil {
		t.Fatal(err)
	}

	return srv, rawKey
}

func doRequest(t *testing.T, srv *Server, method, path, apiKey string, body interface{}) *httptest.ResponseRecorder {
	t.Helper()
	var reqBody bytes.Buffer
	if body != nil {
		json.NewEncoder(&reqBody).Encode(body)
	}
	req := httptest.NewRequest(method, path, &reqBody)
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	return w
}

func TestHealth(t *testing.T) {
	srv, _ := newTestServer(t)
	w := doRequest(t, srv, "GET", "/health", "", nil)
	if w.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", w.Code)
	}
	var resp map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &resp)
	if resp["status"] != "ok" {
		t.Errorf("expected status ok, got %v", resp["status"])
	}
}

func TestCheckTypes(t *testing.T) {
	srv, key := newTestServer(t)
	w := doRequest(t, srv, "GET", "/api/v1/check-types", key, nil)
	if w.Code != http.StatusOK {
		t.Errorf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
}

func TestOwnerCRUD(t *testing.T) {
	srv, key := newTestServer(t)

	// Create
	w := doRequest(t, srv, "POST", "/api/v1/owners", key, map[string]string{
		"slug": "acme", "name": "Acme Corp", "kind": "customer",
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create owner: got %d: %s", w.Code, w.Body.String())
	}
	var owner store.Owner
	json.Unmarshal(w.Body.Bytes(), &owner)
	if owner.ID == 0 {
		t.Error("expected non-zero ID")
	}

	// List
	w2 := doRequest(t, srv, "GET", "/api/v1/owners", key, nil)
	if w2.Code != http.StatusOK {
		t.Errorf("list owners: got %d", w2.Code)
	}

	// Get
	w3 := doRequest(t, srv, "GET", "/api/v1/owners/acme", key, nil)
	if w3.Code != http.StatusOK {
		t.Errorf("get owner by slug: got %d", w3.Code)
	}

	// Patch
	w4 := doRequest(t, srv, "PATCH", "/api/v1/owners/acme", key, map[string]string{"name": "Acme Updated"})
	if w4.Code != http.StatusOK {
		t.Errorf("patch owner: got %d: %s", w4.Code, w4.Body.String())
	}
}

func TestTargetCRUD(t *testing.T) {
	srv, key := newTestServer(t)

	// Get internal owner ID
	w := doRequest(t, srv, "GET", "/api/v1/owners/internal", key, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("get internal owner: %d", w.Code)
	}
	var owner store.Owner
	json.Unmarshal(w.Body.Bytes(), &owner)

	// Create target
	w2 := doRequest(t, srv, "POST", "/api/v1/targets", key, map[string]interface{}{
		"slug":     "test-site",
		"name":     "Test Site",
		"owner_id": owner.ID,
		"type":     "http",
		"config":   map[string]string{"url": "https://example.com"},
		"tags":     []string{"critical"},
	})
	if w2.Code != http.StatusCreated {
		t.Fatalf("create target: got %d: %s", w2.Code, w2.Body.String())
	}
	var target store.Target
	json.Unmarshal(w2.Body.Bytes(), &target)

	// List
	w3 := doRequest(t, srv, "GET", "/api/v1/targets", key, nil)
	if w3.Code != http.StatusOK {
		t.Errorf("list targets: got %d", w3.Code)
	}

	// Get by slug
	w4 := doRequest(t, srv, "GET", "/api/v1/targets/test-site", key, nil)
	if w4.Code != http.StatusOK {
		t.Errorf("get target: got %d", w4.Code)
	}

	// Patch
	w5 := doRequest(t, srv, "PATCH", "/api/v1/targets/test-site", key, map[string]interface{}{
		"name": "Test Site Updated",
	})
	if w5.Code != http.StatusOK {
		t.Errorf("patch target: got %d: %s", w5.Code, w5.Body.String())
	}

	// Delete
	w6 := doRequest(t, srv, "DELETE", "/api/v1/targets/test-site", key, nil)
	if w6.Code != http.StatusNoContent {
		t.Errorf("delete target: got %d", w6.Code)
	}
}

func TestAuthScopes(t *testing.T) {
	srv, adminKey := newTestServer(t)

	// Create a read key
	w := doRequest(t, srv, "POST", "/api/v1/api-keys", adminKey, map[string]string{
		"name": "read-key", "scope": "read",
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create read key: %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &resp)
	readKey := resp["key"].(string)

	// Read key can GET
	w2 := doRequest(t, srv, "GET", "/api/v1/owners", readKey, nil)
	if w2.Code != http.StatusOK {
		t.Errorf("read key GET: expected 200, got %d", w2.Code)
	}

	// Read key cannot POST
	w3 := doRequest(t, srv, "POST", "/api/v1/owners", readKey, map[string]string{
		"slug": "x", "name": "x", "kind": "customer",
	})
	if w3.Code != http.StatusForbidden {
		t.Errorf("read key POST: expected 403, got %d", w3.Code)
	}
}

func TestIngestEndpoint(t *testing.T) {
	srv, adminKey := newTestServer(t)

	// Get internal owner
	w := doRequest(t, srv, "GET", "/api/v1/owners/internal", adminKey, nil)
	var owner store.Owner
	json.Unmarshal(w.Body.Bytes(), &owner)

	// Create heartbeat target
	w2 := doRequest(t, srv, "POST", "/api/v1/targets", adminKey, map[string]interface{}{
		"slug":     "tablet-1",
		"name":     "Tablet 1",
		"owner_id": owner.ID,
		"type":     "heartbeat",
		"config":   map[string]int{"expected_interval_s": 60, "grace_s": 30},
	})
	if w2.Code != http.StatusCreated {
		t.Fatalf("create heartbeat target: %d: %s", w2.Code, w2.Body.String())
	}

	// Create ingest key
	w3 := doRequest(t, srv, "POST", "/api/v1/api-keys", adminKey, map[string]string{
		"name": "ingest-key", "scope": "ingest",
	})
	var kResp map[string]interface{}
	json.Unmarshal(w3.Body.Bytes(), &kResp)
	ingestKey := kResp["key"].(string)

	// Ingest a heartbeat
	w4 := doRequest(t, srv, "POST", "/api/v1/ingest/tablet-1", ingestKey, map[string]interface{}{
		"status":  "up",
		"metrics": map[string]float64{"battery": 85},
	})
	if w4.Code != http.StatusOK {
		t.Errorf("ingest: expected 200, got %d: %s", w4.Code, w4.Body.String())
	}

	// Ingest with components
	w5 := doRequest(t, srv, "POST", "/api/v1/ingest/tablet-1", ingestKey, map[string]interface{}{
		"status": "up",
		"components": map[string]interface{}{
			"printer-kitchen": map[string]interface{}{
				"status":  "down",
				"metrics": map[string]float64{"paper": 0},
			},
		},
	})
	if w5.Code != http.StatusOK {
		t.Errorf("ingest with components: expected 200, got %d: %s", w5.Code, w5.Body.String())
	}
}

func TestSummary(t *testing.T) {
	srv, key := newTestServer(t)
	w := doRequest(t, srv, "GET", "/api/v1/summary", key, nil)
	if w.Code != http.StatusOK {
		t.Errorf("summary: expected 200, got %d", w.Code)
	}
}

func TestTree(t *testing.T) {
	srv, key := newTestServer(t)
	w := doRequest(t, srv, "GET", "/api/v1/tree", key, nil)
	if w.Code != http.StatusOK {
		t.Errorf("tree: expected 200, got %d", w.Code)
	}
}

// TestCORSPreflight verifies bug 9: OPTIONS returns 204 without auth.
func TestCORSPreflight(t *testing.T) {
	srv, _ := newTestServer(t)
	req := httptest.NewRequest("OPTIONS", "/api/v1/owners", nil)
	req.Header.Set("Origin", "https://example.com")
	req.Header.Set("Access-Control-Request-Method", "POST")
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusNoContent {
		t.Errorf("CORS preflight: expected 204, got %d", w.Code)
	}
}

// TestTokenQueryParamRestricted verifies bug 10: ?token= is rejected on regular endpoints.
func TestTokenQueryParamRestricted(t *testing.T) {
	srv, adminKey := newTestServer(t)

	// Create an ingest key
	w := doRequest(t, srv, "POST", "/api/v1/api-keys", adminKey, map[string]string{
		"name": "ingest-test", "scope": "ingest",
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create ingest key: %d", w.Code)
	}
	var resp map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &resp)
	ingestKey := resp["key"].(string)

	// Using ?token= on a regular endpoint should fail (401) because token param is not accepted
	req := httptest.NewRequest("GET", "/api/v1/owners?token="+ingestKey, nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("?token= on /owners: expected 401 (token param not accepted), got %d", rec.Code)
	}
}

// TestIngestSecurityTypeCheck verifies bug 2: ingest rejects non-heartbeat targets.
func TestIngestSecurityTypeCheck(t *testing.T) {
	srv, adminKey := newTestServer(t)

	// Get internal owner
	w := doRequest(t, srv, "GET", "/api/v1/owners/internal", adminKey, nil)
	var owner store.Owner
	json.Unmarshal(w.Body.Bytes(), &owner)

	// Create an HTTP target (not heartbeat)
	w2 := doRequest(t, srv, "POST", "/api/v1/targets", adminKey, map[string]interface{}{
		"slug":     "http-site",
		"name":     "HTTP Site",
		"owner_id": owner.ID,
		"type":     "http",
		"config":   map[string]string{"url": "https://example.com"},
	})
	if w2.Code != http.StatusCreated {
		t.Fatalf("create http target: %d", w2.Code)
	}

	// Create ingest key
	w3 := doRequest(t, srv, "POST", "/api/v1/api-keys", adminKey, map[string]string{
		"name": "ingest-sec", "scope": "ingest",
	})
	var kResp map[string]interface{}
	json.Unmarshal(w3.Body.Bytes(), &kResp)
	ingestKey := kResp["key"].(string)

	// Try to ingest to the HTTP target (should be rejected with 409)
	w4 := doRequest(t, srv, "POST", "/api/v1/ingest/http-site", ingestKey, map[string]interface{}{
		"status": "up",
	})
	if w4.Code != http.StatusConflict {
		t.Errorf("ingest to non-heartbeat target: expected 409, got %d: %s", w4.Code, w4.Body.String())
	}
}

// TestIngestComponentParentValidation verifies bug 2: component with wrong parent is rejected.
func TestIngestComponentParentValidation(t *testing.T) {
	srv, adminKey := newTestServer(t)

	// Get internal owner
	w := doRequest(t, srv, "GET", "/api/v1/owners/internal", adminKey, nil)
	var owner store.Owner
	json.Unmarshal(w.Body.Bytes(), &owner)

	// Create two heartbeat targets
	for _, slug := range []string{"hb-a", "hb-b"} {
		doRequest(t, srv, "POST", "/api/v1/targets", adminKey, map[string]interface{}{
			"slug":     slug,
			"name":     slug,
			"owner_id": owner.ID,
			"type":     "heartbeat",
			"config":   map[string]int{"expected_interval_s": 60, "grace_s": 30},
		})
	}

	// Create ingest key
	w3 := doRequest(t, srv, "POST", "/api/v1/api-keys", adminKey, map[string]string{
		"name": "ingest-comp-test", "scope": "ingest",
	})
	var kResp map[string]interface{}
	json.Unmarshal(w3.Body.Bytes(), &kResp)
	ingestKey := kResp["key"].(string)

	// Ingest to hb-a and create component "comp-x" under it
	w4 := doRequest(t, srv, "POST", "/api/v1/ingest/hb-a", ingestKey, map[string]interface{}{
		"status": "up",
		"components": map[string]interface{}{
			"comp-x": map[string]interface{}{"status": "up"},
		},
	})
	if w4.Code != http.StatusOK {
		t.Fatalf("first ingest: got %d: %s", w4.Code, w4.Body.String())
	}

	// Try to ingest same component "comp-x" under hb-b (different parent) → 409
	w5 := doRequest(t, srv, "POST", "/api/v1/ingest/hb-b", ingestKey, map[string]interface{}{
		"status": "up",
		"components": map[string]interface{}{
			"comp-x": map[string]interface{}{"status": "up"},
		},
	})
	if w5.Code != http.StatusConflict {
		t.Errorf("component with wrong parent: expected 409, got %d: %s", w5.Code, w5.Body.String())
	}
}

// TestIngestRateLimit verifies bug 2: ingest rate limiting returns 429 after burst.
func TestIngestRateLimit(t *testing.T) {
	srv, adminKey := newTestServer(t)

	// Get internal owner
	w := doRequest(t, srv, "GET", "/api/v1/owners/internal", adminKey, nil)
	var owner store.Owner
	json.Unmarshal(w.Body.Bytes(), &owner)

	// Create heartbeat target
	doRequest(t, srv, "POST", "/api/v1/targets", adminKey, map[string]interface{}{
		"slug":     "hb-rl",
		"name":     "HB Rate Limit",
		"owner_id": owner.ID,
		"type":     "heartbeat",
		"config":   map[string]int{"expected_interval_s": 60, "grace_s": 30},
	})

	// Create ingest key
	w3 := doRequest(t, srv, "POST", "/api/v1/api-keys", adminKey, map[string]string{
		"name": "ingest-rl", "scope": "ingest",
	})
	var kResp map[string]interface{}
	json.Unmarshal(w3.Body.Bytes(), &kResp)
	ingestKey := kResp["key"].(string)

	// Exhaust the burst (5) + 1 more should be rate limited
	var last429 bool
	for i := 0; i < 7; i++ {
		resp := doRequest(t, srv, "POST", "/api/v1/ingest/hb-rl", ingestKey, map[string]interface{}{"status": "up"})
		if resp.Code == http.StatusTooManyRequests {
			last429 = true
			break
		}
	}
	if !last429 {
		t.Error("expected at least one 429 after exhausting burst of 5")
	}
}
