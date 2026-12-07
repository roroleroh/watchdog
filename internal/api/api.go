// Package api implements the REST + SSE API server.
package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/roroleroh/watchdog/internal/checks"
	"github.com/roroleroh/watchdog/internal/config"
	"github.com/roroleroh/watchdog/internal/engine"
	"github.com/roroleroh/watchdog/internal/store"
)

// ingestRateLimiter is a per-key token bucket for rate limiting ingest (bug 2).
// 1 req/2s with burst of 5.
type ingestRateLimiter struct {
	mu     sync.Mutex
	tokens map[int64]float64
	last   map[int64]time.Time
}

const (
	ingestRatePerSec = 0.5 // 1 req/2s
	ingestBurst      = 5.0
)

func newIngestRateLimiter() *ingestRateLimiter {
	return &ingestRateLimiter{
		tokens: make(map[int64]float64),
		last:   make(map[int64]time.Time),
	}
}

// allow returns true if the key is allowed to make a request.
func (r *ingestRateLimiter) allow(keyID int64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	last, ok := r.last[keyID]
	tokens := r.tokens[keyID]
	if !ok {
		tokens = ingestBurst
	} else {
		elapsed := now.Sub(last).Seconds()
		tokens = min64(tokens+elapsed*ingestRatePerSec, ingestBurst)
	}
	r.last[keyID] = now
	if tokens < 1.0 {
		r.tokens[keyID] = tokens
		return false
	}
	r.tokens[keyID] = tokens - 1.0
	return true
}

func min64(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

var version = "dev"

// SetVersion sets the application version for the /health endpoint.
func SetVersion(v string) { version = v }

// SchedulerI is the subset of scheduler methods needed by the API.
type SchedulerI interface {
	AddOrUpdate(t *store.Target)
	Remove(targetID int64)
	ScheduleNow(targetID int64)
}

// EngineI is the subset of engine methods needed by the API.
type EngineI interface {
	ProcessResult(ctx context.Context, r engine.ResultWithTarget) error
}

// Server is the HTTP API server.
type Server struct {
	store     *store.DB
	cfg       *config.Config
	reg       *checks.Registry
	sched     SchedulerI
	eng       EngineI
	log       *slog.Logger
	startTime time.Time
	mux       *http.ServeMux

	sseHub    *SSEHub
	ingestRLi *ingestRateLimiter
}

// New creates a new API Server and registers all routes.
func New(s *store.DB, cfg *config.Config, reg *checks.Registry, sched SchedulerI, eng EngineI, log *slog.Logger) *Server {
	srv := &Server{
		store:     s,
		cfg:       cfg,
		reg:       reg,
		sched:     sched,
		eng:       eng,
		log:       log,
		startTime: time.Now(),
		mux:       http.NewServeMux(),
		sseHub:    NewSSEHub(),
		ingestRLi: newIngestRateLimiter(),
	}
	srv.registerRoutes()
	return srv
}

// ServeHTTP implements http.Handler.
// OPTIONS preflights are handled here before any auth check (bug 9).
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "OPTIONS" {
		s.setCORSHeaders(w, r)
		w.Header().Set("Access-Control-Max-Age", "86400")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	s.mux.ServeHTTP(w, r)
}

// SSEHub is the broadcaster
func (s *Server) Broadcast(ev *store.Event) {
	s.sseHub.Broadcast(ev)
}

func (s *Server) registerRoutes() {
	mux := s.mux

	// No auth
	mux.HandleFunc("GET /health", s.handleHealth)
	mux.HandleFunc("GET /metrics", s.handleMetricsPrometheus)

	// API v1 — auth required
	mux.HandleFunc("GET /api/v1/check-types", s.auth("read", s.handleCheckTypes))

	// Owners
	mux.HandleFunc("GET /api/v1/owners", s.auth("read", s.handleListOwners))
	mux.HandleFunc("POST /api/v1/owners", s.auth("admin", s.handleCreateOwner))
	mux.HandleFunc("GET /api/v1/owners/{id}", s.auth("read", s.handleGetOwner))
	mux.HandleFunc("PATCH /api/v1/owners/{id}", s.auth("admin", s.handlePatchOwner))
	mux.HandleFunc("DELETE /api/v1/owners/{id}", s.auth("admin", s.handleDeleteOwner))

	// Targets
	mux.HandleFunc("GET /api/v1/targets", s.auth("read", s.handleListTargets))
	mux.HandleFunc("POST /api/v1/targets", s.auth("admin", s.handleCreateTarget))
	mux.HandleFunc("GET /api/v1/targets/{id}", s.auth("read", s.handleGetTarget))
	mux.HandleFunc("PATCH /api/v1/targets/{id}", s.auth("admin", s.handlePatchTarget))
	mux.HandleFunc("DELETE /api/v1/targets/{id}", s.auth("admin", s.handleDeleteTarget))
	mux.HandleFunc("POST /api/v1/targets/{id}/check-now", s.auth("admin", s.handleCheckNow))
	mux.HandleFunc("POST /api/v1/targets/{id}/pause", s.auth("admin", s.handlePauseTarget))
	mux.HandleFunc("POST /api/v1/targets/{id}/resume", s.auth("admin", s.handleResumeTarget))

	// Samples & Metrics
	mux.HandleFunc("GET /api/v1/targets/{id}/samples", s.auth("read", s.handleGetSamples))
	mux.HandleFunc("GET /api/v1/targets/{id}/metrics", s.auth("read", s.handleGetTargetMetrics))
	mux.HandleFunc("GET /api/v1/targets/{id}/uptime", s.auth("read", s.handleGetUptime))

	// Summary & Tree
	mux.HandleFunc("GET /api/v1/summary", s.auth("read", s.handleSummary))
	mux.HandleFunc("GET /api/v1/tree", s.auth("read", s.handleTree))

	// Rules
	mux.HandleFunc("GET /api/v1/rules", s.auth("read", s.handleListRules))
	mux.HandleFunc("POST /api/v1/rules", s.auth("admin", s.handleCreateRule))
	mux.HandleFunc("GET /api/v1/rules/{id}", s.auth("read", s.handleGetRule))
	mux.HandleFunc("PATCH /api/v1/rules/{id}", s.auth("admin", s.handlePatchRule))
	mux.HandleFunc("DELETE /api/v1/rules/{id}", s.auth("admin", s.handleDeleteRule))
	mux.HandleFunc("POST /api/v1/rules/test", s.auth("admin", s.handleTestRule))

	// Incidents
	mux.HandleFunc("GET /api/v1/incidents", s.auth("read", s.handleListIncidents))
	mux.HandleFunc("GET /api/v1/incidents/{id}", s.auth("read", s.handleGetIncident))
	mux.HandleFunc("POST /api/v1/incidents/{id}/ack", s.handleAckIncident) // also accepts token param

	// Maintenance
	mux.HandleFunc("GET /api/v1/maintenance", s.auth("read", s.handleListMaintenance))
	mux.HandleFunc("POST /api/v1/maintenance", s.auth("admin", s.handleCreateMaintenance))
	mux.HandleFunc("DELETE /api/v1/maintenance/{id}", s.auth("admin", s.handleDeleteMaintenance))

	// API Keys
	mux.HandleFunc("GET /api/v1/api-keys", s.auth("admin", s.handleListAPIKeys))
	mux.HandleFunc("POST /api/v1/api-keys", s.auth("admin", s.handleCreateAPIKey))
	mux.HandleFunc("DELETE /api/v1/api-keys/{id}", s.auth("admin", s.handleDeleteAPIKey))

	// SSE
	mux.HandleFunc("GET /api/v1/events/stream", s.auth("read", s.handleSSE))

	// Import/Export
	mux.HandleFunc("POST /api/v1/import", s.auth("admin", s.handleImport))
	mux.HandleFunc("GET /api/v1/export", s.auth("read", s.handleExport))

	// Ingest
	mux.HandleFunc("POST /api/v1/ingest/{slug}", s.handleIngest)
	mux.HandleFunc("GET /api/v1/ingest/{slug}", s.handleIngestGet)
}

// ---- Auth middleware ----

func (s *Server) auth(requiredScope string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key, err := s.authenticate(r)
		if err != nil {
			s.writeError(w, http.StatusUnauthorized, "unauthorized", err.Error())
			return
		}
		if !scopeAllows(key.Scope, requiredScope) {
			s.writeError(w, http.StatusForbidden, "forbidden", "insufficient scope")
			return
		}
		// CORS headers for authenticated requests
		s.setCORSHeaders(w, r)
		ctx := context.WithValue(r.Context(), ctxKeyAPIKey{}, key)
		next(w, r.WithContext(ctx))
	}
}

type ctxKeyAPIKey struct{}

func (s *Server) authenticate(r *http.Request) (*store.APIKey, error) {
	// Only accept Authorization: Bearer header (bug 10: ?token= is restricted to specific endpoints)
	auth := r.Header.Get("Authorization")
	rawKey := ""
	if strings.HasPrefix(auth, "Bearer ") {
		rawKey = strings.TrimPrefix(auth, "Bearer ")
	}
	if rawKey == "" {
		return nil, fmt.Errorf("missing API key")
	}

	hash := hashKey(rawKey)
	key, err := s.store.GetAPIKeyByHash(r.Context(), hash)
	if err != nil {
		return nil, err
	}
	if key == nil {
		return nil, fmt.Errorf("invalid API key")
	}
	// Touch last_used_at asynchronously
	go s.store.TouchAPIKey(context.Background(), key.ID) //nolint:errcheck
	return key, nil
}

// authenticateToken accepts a raw token from the Authorization header OR the ?token= query param.
// This is intentionally only used on endpoints where token-in-URL is safe (ack, ingest GET).
func (s *Server) authenticateToken(r *http.Request) (*store.APIKey, error) {
	auth := r.Header.Get("Authorization")
	rawKey := ""
	if strings.HasPrefix(auth, "Bearer ") {
		rawKey = strings.TrimPrefix(auth, "Bearer ")
	} else if q := r.URL.Query().Get("token"); q != "" {
		rawKey = q
	}
	if rawKey == "" {
		return nil, fmt.Errorf("missing API key")
	}

	hash := hashKey(rawKey)
	key, err := s.store.GetAPIKeyByHash(r.Context(), hash)
	if err != nil {
		return nil, err
	}
	if key == nil {
		return nil, fmt.Errorf("invalid API key")
	}
	go s.store.TouchAPIKey(context.Background(), key.ID) //nolint:errcheck
	return key, nil
}

func scopeAllows(have, need string) bool {
	switch have {
	case "admin":
		return true
	case "read":
		return need == "read"
	case "ingest":
		return need == "ingest"
	}
	return false
}

func hashKey(raw string) string {
	h := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(h[:])
}

func (s *Server) setCORSHeaders(w http.ResponseWriter, r *http.Request) {
	origin := r.Header.Get("Origin")
	for _, allowed := range s.cfg.CORSOrigins {
		if origin == allowed {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PATCH, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
			break
		}
	}
}

// ---- JSON helpers ----

func (s *Server) writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v) //nolint:errcheck
}

func (s *Server) writeError(w http.ResponseWriter, status int, code, message string) {
	s.writeJSON(w, status, map[string]interface{}{
		"error": map[string]string{"code": code, "message": message},
	})
}

func (s *Server) readJSON(r *http.Request, v interface{}) error {
	r.Body = http.MaxBytesReader(nil, r.Body, 1<<20) // 1 MB
	return json.NewDecoder(r.Body).Decode(v)
}

// ---- /health ----

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	uptime := time.Since(s.startTime).Seconds()
	stats := s.store.DBStats()
	s.writeJSON(w, http.StatusOK, map[string]interface{}{
		"status":   "ok",
		"version":  version,
		"uptime_s": uptime,
		"db_ok":    stats.OpenConnections >= 0,
	})
}

// ---- /metrics (Prometheus, localhost only) ----

func (s *Server) handleMetricsPrometheus(w http.ResponseWriter, r *http.Request) {
	// Restrict to localhost
	host := r.RemoteAddr
	if idx := strings.LastIndex(host, ":"); idx != -1 {
		host = host[:idx]
	}
	addr, err := netip.ParseAddr(strings.Trim(host, "[]"))
	if err != nil || !addr.IsLoopback() {
		s.writeError(w, http.StatusForbidden, "forbidden", "metrics only available on localhost")
		return
	}

	stats := s.store.DBStats()
	uptime := time.Since(s.startTime).Seconds()
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")
	fmt.Fprintf(w, "# HELP watchdog_uptime_seconds Uptime in seconds\n")
	fmt.Fprintf(w, "# TYPE watchdog_uptime_seconds gauge\n")
	fmt.Fprintf(w, "watchdog_uptime_seconds %.2f\n", uptime)
	fmt.Fprintf(w, "# HELP watchdog_db_open_connections Open DB connections\n")
	fmt.Fprintf(w, "# TYPE watchdog_db_open_connections gauge\n")
	fmt.Fprintf(w, "watchdog_db_open_connections %d\n", stats.OpenConnections)
}

// ---- check-types ----

func (s *Server) handleCheckTypes(w http.ResponseWriter, r *http.Request) {
	schemas := s.reg.Schemas()
	s.writeJSON(w, http.StatusOK, schemas)
}

// ---- Owners ----

func (s *Server) handleListOwners(w http.ResponseWriter, r *http.Request) {
	owners, err := s.store.ListOwners(r.Context())
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]interface{}{"data": owners})
}

func (s *Server) handleCreateOwner(w http.ResponseWriter, r *http.Request) {
	var body map[string]json.RawMessage
	if err := s.readJSON(r, &body); err != nil {
		s.writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	o := &store.Owner{}
	if v, ok := body["slug"]; ok {
		json.Unmarshal(v, &o.Slug)
	}
	if v, ok := body["name"]; ok {
		json.Unmarshal(v, &o.Name)
	}
	if v, ok := body["kind"]; ok {
		json.Unmarshal(v, &o.Kind)
	}
	if v, ok := body["meta"]; ok {
		o.Meta = v
	}
	if o.Slug == "" || o.Name == "" || o.Kind == "" {
		s.writeError(w, http.StatusBadRequest, "bad_request", "slug, name, kind are required")
		return
	}
	if err := s.store.CreateOwner(r.Context(), o); err != nil {
		s.writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	s.writeJSON(w, http.StatusCreated, o)
}

func (s *Server) handleGetOwner(w http.ResponseWriter, r *http.Request) {
	idOrSlug := r.PathValue("id")
	var o *store.Owner
	var err error
	if id, parseErr := strconv.ParseInt(idOrSlug, 10, 64); parseErr == nil {
		o, err = s.store.GetOwner(r.Context(), id)
	} else {
		o, err = s.store.GetOwnerBySlug(r.Context(), idOrSlug)
	}
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	if o == nil {
		s.writeError(w, http.StatusNotFound, "not_found", "owner not found")
		return
	}
	s.writeJSON(w, http.StatusOK, o)
}

func (s *Server) handlePatchOwner(w http.ResponseWriter, r *http.Request) {
	idOrSlug := r.PathValue("id")
	var o *store.Owner
	var err error
	if id, parseErr := strconv.ParseInt(idOrSlug, 10, 64); parseErr == nil {
		o, err = s.store.GetOwner(r.Context(), id)
	} else {
		o, err = s.store.GetOwnerBySlug(r.Context(), idOrSlug)
	}
	if err != nil || o == nil {
		s.writeError(w, http.StatusNotFound, "not_found", "owner not found")
		return
	}

	var patch map[string]json.RawMessage
	if err := s.readJSON(r, &patch); err != nil {
		s.writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if v, ok := patch["name"]; ok {
		json.Unmarshal(v, &o.Name)
	}
	if v, ok := patch["slug"]; ok {
		json.Unmarshal(v, &o.Slug)
	}
	if v, ok := patch["kind"]; ok {
		json.Unmarshal(v, &o.Kind)
	}
	if v, ok := patch["meta"]; ok {
		// JSON merge
		o.Meta = jsonMerge(o.Meta, v)
	}
	if err := s.store.UpdateOwner(r.Context(), o); err != nil {
		s.writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	s.writeJSON(w, http.StatusOK, o)
}

func (s *Server) handleDeleteOwner(w http.ResponseWriter, r *http.Request) {
	idOrSlug := r.PathValue("id")
	var ownerID int64
	if id, parseErr := strconv.ParseInt(idOrSlug, 10, 64); parseErr == nil {
		ownerID = id
	} else {
		o, err := s.store.GetOwnerBySlug(r.Context(), idOrSlug)
		if err != nil || o == nil {
			s.writeError(w, http.StatusNotFound, "not_found", "owner not found")
			return
		}
		ownerID = o.ID
	}
	if err := s.store.DeleteOwner(r.Context(), ownerID); err != nil {
		s.writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- Targets ----

func (s *Server) handleListTargets(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := store.TargetFilter{}
	if v := q.Get("owner"); v != "" {
		owner, _ := s.store.GetOwnerBySlug(r.Context(), v)
		if owner != nil {
			f.OwnerID = &owner.ID
		}
	}
	if v := q.Get("tag"); v != "" {
		f.Tag = &v
	}
	if v := q.Get("type"); v != "" {
		f.Type = &v
	}
	if v := q.Get("state"); v != "" {
		f.State = &v
	}
	if v := q.Get("parent"); v != "" {
		if id, err := strconv.ParseInt(v, 10, 64); err == nil {
			f.ParentID = &id
		}
	}
	if v := q.Get("q"); v != "" {
		f.Q = &v
	}
	if v := q.Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			f.Limit = n
		}
	}
	if v := q.Get("cursor"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			f.Cursor = n
		}
	}

	targets, err := s.store.ListTargets(r.Context(), f)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]interface{}{"data": targets})
}

func (s *Server) handleCreateTarget(w http.ResponseWriter, r *http.Request) {
	var body map[string]json.RawMessage
	if err := s.readJSON(r, &body); err != nil {
		s.writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}

	t := &store.Target{
		State:            store.StateUnknown,
		Enabled:          true,
		FailThreshold:    s.cfg.Defaults.FailThreshold,
		RecoverThreshold: s.cfg.Defaults.RecoverThreshold,
		IntervalS:        int(s.cfg.Defaults.Interval.Seconds()),
		TimeoutS:         int(s.cfg.Defaults.Timeout.Seconds()),
	}

	if v, ok := body["slug"]; ok {
		json.Unmarshal(v, &t.Slug)
	}
	if v, ok := body["name"]; ok {
		json.Unmarshal(v, &t.Name)
	}
	if v, ok := body["owner_id"]; ok {
		json.Unmarshal(v, &t.OwnerID)
	}
	if v, ok := body["type"]; ok {
		json.Unmarshal(v, &t.Type)
	}
	if v, ok := body["parent_id"]; ok {
		var pid int64
		if json.Unmarshal(v, &pid) == nil {
			t.ParentID = &pid
		}
	}
	if v, ok := body["tags"]; ok {
		json.Unmarshal(v, &t.Tags)
	}
	if v, ok := body["interval_s"]; ok {
		json.Unmarshal(v, &t.IntervalS)
	}
	if v, ok := body["timeout_s"]; ok {
		json.Unmarshal(v, &t.TimeoutS)
	}
	if v, ok := body["fail_threshold"]; ok {
		json.Unmarshal(v, &t.FailThreshold)
	}
	if v, ok := body["recover_threshold"]; ok {
		json.Unmarshal(v, &t.RecoverThreshold)
	}
	if v, ok := body["enabled"]; ok {
		json.Unmarshal(v, &t.Enabled)
	}
	if v, ok := body["config"]; ok {
		t.Config = v
	}

	if t.Tags == nil {
		t.Tags = []string{}
	}
	if t.Config == nil {
		t.Config = json.RawMessage("{}")
	}

	if t.Slug == "" || t.Name == "" || t.Type == "" {
		s.writeError(w, http.StatusBadRequest, "bad_request", "slug, name, type are required")
		return
	}

	// Validate config for the check type
	if err := s.reg.Validate(t.Type, t.Config); err != nil {
		s.writeError(w, http.StatusBadRequest, "invalid_config", err.Error())
		return
	}

	if err := s.store.CreateTarget(r.Context(), t); err != nil {
		s.writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}

	if s.sched != nil {
		s.sched.AddOrUpdate(t)
	}

	s.writeJSON(w, http.StatusCreated, t)
}

func (s *Server) handleGetTarget(w http.ResponseWriter, r *http.Request) {
	t, err := s.getTargetByIDOrSlug(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	if t == nil {
		s.writeError(w, http.StatusNotFound, "not_found", "target not found")
		return
	}
	s.writeJSON(w, http.StatusOK, t)
}

func (s *Server) handlePatchTarget(w http.ResponseWriter, r *http.Request) {
	t, err := s.getTargetByIDOrSlug(r.Context(), r.PathValue("id"))
	if err != nil || t == nil {
		s.writeError(w, http.StatusNotFound, "not_found", "target not found")
		return
	}

	var patch map[string]json.RawMessage
	if err := s.readJSON(r, &patch); err != nil {
		s.writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}

	if v, ok := patch["name"]; ok {
		json.Unmarshal(v, &t.Name)
	}
	if v, ok := patch["slug"]; ok {
		json.Unmarshal(v, &t.Slug)
	}
	if v, ok := patch["tags"]; ok {
		json.Unmarshal(v, &t.Tags)
	}
	if v, ok := patch["owner_id"]; ok {
		var oid int64
		if err := json.Unmarshal(v, &oid); err != nil {
			s.writeError(w, http.StatusBadRequest, "bad_request", "owner_id must be an integer")
			return
		}
		if o, err := s.store.GetOwner(r.Context(), oid); err != nil || o == nil {
			s.writeError(w, http.StatusBadRequest, "bad_request", "owner not found")
			return
		}
		t.OwnerID = oid
	}
	if v, ok := patch["interval_s"]; ok {
		json.Unmarshal(v, &t.IntervalS)
	}
	if v, ok := patch["timeout_s"]; ok {
		json.Unmarshal(v, &t.TimeoutS)
	}
	if v, ok := patch["fail_threshold"]; ok {
		json.Unmarshal(v, &t.FailThreshold)
	}
	if v, ok := patch["recover_threshold"]; ok {
		json.Unmarshal(v, &t.RecoverThreshold)
	}
	wasEnabled := t.Enabled
	if v, ok := patch["enabled"]; ok {
		json.Unmarshal(v, &t.Enabled)
	}
	now := time.Now().UTC()
	if wasEnabled && !t.Enabled {
		// Pausing: the target is no longer checked, so its open incidents are closed and
		// it shows as paused instead of keeping its last (possibly down) state.
		t.State, t.StateSince = store.StatePaused, &now
		open := true
		incs, err := s.store.ListIncidents(r.Context(), store.IncidentFilter{Open: &open, TargetID: &t.ID, Limit: 1000})
		if err != nil {
			s.writeError(w, http.StatusInternalServerError, "db_error", err.Error())
			return
		}
		for _, inc := range incs {
			if err := s.store.CloseIncident(r.Context(), inc.ID, now); err != nil {
				s.writeError(w, http.StatusInternalServerError, "db_error", err.Error())
				return
			}
		}
	} else if !wasEnabled && t.Enabled && t.State == store.StatePaused {
		t.State, t.StateSince = store.StateUnknown, &now
	}
	if v, ok := patch["config"]; ok {
		t.Config = jsonMerge(t.Config, v)
	}

	if err := s.store.UpdateTarget(r.Context(), t); err != nil {
		s.writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	if s.sched != nil {
		s.sched.AddOrUpdate(t)
	}
	s.writeJSON(w, http.StatusOK, t)
}

func (s *Server) handleDeleteTarget(w http.ResponseWriter, r *http.Request) {
	t, err := s.getTargetByIDOrSlug(r.Context(), r.PathValue("id"))
	if err != nil || t == nil {
		s.writeError(w, http.StatusNotFound, "not_found", "target not found")
		return
	}
	if err := s.store.DeleteTarget(r.Context(), t.ID); err != nil {
		s.writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	if s.sched != nil {
		s.sched.Remove(t.ID)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleCheckNow(w http.ResponseWriter, r *http.Request) {
	t, err := s.getTargetByIDOrSlug(r.Context(), r.PathValue("id"))
	if err != nil || t == nil {
		s.writeError(w, http.StatusNotFound, "not_found", "target not found")
		return
	}
	if s.sched != nil {
		s.sched.ScheduleNow(t.ID)
	}
	s.writeJSON(w, http.StatusAccepted, map[string]string{"status": "scheduled"})
}

func (s *Server) handlePauseTarget(w http.ResponseWriter, r *http.Request) {
	t, err := s.getTargetByIDOrSlug(r.Context(), r.PathValue("id"))
	if err != nil || t == nil {
		s.writeError(w, http.StatusNotFound, "not_found", "target not found")
		return
	}
	t.State = store.StatePaused
	now := time.Now().UTC()
	t.StateSince = &now
	if err := s.store.UpdateTarget(r.Context(), t); err != nil {
		s.writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	if s.sched != nil {
		s.sched.Remove(t.ID)
	}
	s.writeJSON(w, http.StatusOK, t)
}

func (s *Server) handleResumeTarget(w http.ResponseWriter, r *http.Request) {
	t, err := s.getTargetByIDOrSlug(r.Context(), r.PathValue("id"))
	if err != nil || t == nil {
		s.writeError(w, http.StatusNotFound, "not_found", "target not found")
		return
	}
	t.State = store.StateUnknown
	now := time.Now().UTC()
	t.StateSince = &now
	if err := s.store.UpdateTarget(r.Context(), t); err != nil {
		s.writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	if s.sched != nil {
		s.sched.AddOrUpdate(t)
	}
	s.writeJSON(w, http.StatusOK, t)
}

// ---- Samples & Metrics ----

func (s *Server) handleGetSamples(w http.ResponseWriter, r *http.Request) {
	t, err := s.getTargetByIDOrSlug(r.Context(), r.PathValue("id"))
	if err != nil || t == nil {
		s.writeError(w, http.StatusNotFound, "not_found", "target not found")
		return
	}
	from, to := parseTimeRange(r)
	samples, err := s.store.GetSamples(r.Context(), t.ID, from, to)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]interface{}{"data": samples})
}

func (s *Server) handleGetTargetMetrics(w http.ResponseWriter, r *http.Request) {
	t, err := s.getTargetByIDOrSlug(r.Context(), r.PathValue("id"))
	if err != nil || t == nil {
		s.writeError(w, http.StatusNotFound, "not_found", "target not found")
		return
	}
	from, to := parseTimeRange(r)

	var names []string
	if n := r.URL.Query().Get("names"); n != "" {
		names = strings.Split(n, ",")
	}

	step := r.URL.Query().Get("step")
	dur := to.Sub(from)

	var result interface{}
	switch {
	case step == "1h" || (step == "auto" && dur > 48*time.Hour):
		rows, err := s.store.GetRollups1h(r.Context(), t.ID, names, from, to)
		if err != nil {
			s.writeError(w, http.StatusInternalServerError, "db_error", err.Error())
			return
		}
		result = rows
	case step == "5m" || (step == "auto" && dur > 2*time.Hour):
		rows, err := s.store.GetRollups5m(r.Context(), t.ID, names, from, to)
		if err != nil {
			s.writeError(w, http.StatusInternalServerError, "db_error", err.Error())
			return
		}
		result = rows
	default:
		rows, err := s.store.GetMetrics(r.Context(), t.ID, names, from, to)
		if err != nil {
			s.writeError(w, http.StatusInternalServerError, "db_error", err.Error())
			return
		}
		result = rows
	}

	s.writeJSON(w, http.StatusOK, map[string]interface{}{"data": result})
}

func (s *Server) handleGetUptime(w http.ResponseWriter, r *http.Request) {
	t, err := s.getTargetByIDOrSlug(r.Context(), r.PathValue("id"))
	if err != nil || t == nil {
		s.writeError(w, http.StatusNotFound, "not_found", "target not found")
		return
	}

	windowsStr := r.URL.Query().Get("windows")
	if windowsStr == "" {
		windowsStr = "24h,7d,30d,90d"
	}

	var windows []time.Duration
	for _, w2 := range strings.Split(windowsStr, ",") {
		d, err := parseWindowDuration(w2)
		if err != nil {
			continue
		}
		windows = append(windows, d)
	}
	if len(windows) == 0 {
		windows = []time.Duration{24 * time.Hour, 7 * 24 * time.Hour, 30 * 24 * time.Hour, 90 * 24 * time.Hour}
	}

	results, err := s.store.GetUptime(r.Context(), t.ID, windows)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	resp := map[string]interface{}{"data": results}

	// ?daily=N adds one entry per UTC day for the last N days (1..366), oldest first.
	if v := r.URL.Query().Get("daily"); v != "" {
		days, err := strconv.Atoi(v)
		if err != nil || days < 1 || days > 366 {
			s.writeError(w, http.StatusBadRequest, "bad_request", "daily must be 1..366")
			return
		}
		daily, err := s.store.GetDailyUptime(r.Context(), t.ID, days)
		if err != nil {
			s.writeError(w, http.StatusInternalServerError, "db_error", err.Error())
			return
		}
		resp["daily"] = daily
	}
	s.writeJSON(w, http.StatusOK, resp)
}

// ---- Summary & Tree ----

func (s *Server) handleSummary(w http.ResponseWriter, r *http.Request) {
	sum, err := s.store.GetSummary(r.Context())
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	s.writeJSON(w, http.StatusOK, sum)
}

func (s *Server) handleTree(w http.ResponseWriter, r *http.Request) {
	tree, err := s.store.GetTree(r.Context())
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	// ?stats=1 attaches uptime 24h/30d and an hourly 24h latency series to every node.
	if r.URL.Query().Get("stats") == "1" {
		stats, err := s.store.GetTargetStats(r.Context())
		if err != nil {
			s.writeError(w, http.StatusInternalServerError, "db_error", err.Error())
			return
		}
		var attach func(items []*store.TreeItem)
		attach = func(items []*store.TreeItem) {
			for _, it := range items {
				if st := stats[it.Target.ID]; st != nil {
					it.Stats = st
				} else {
					it.Stats = &store.TargetStats{Latency24h: make([]*float64, 24)}
				}
				attach(it.Children)
			}
		}
		for _, n := range tree {
			attach(n.Targets)
		}
	}
	s.writeJSON(w, http.StatusOK, map[string]interface{}{"data": tree})
}

// ---- Rules ----

func (s *Server) handleListRules(w http.ResponseWriter, r *http.Request) {
	rules, err := s.store.ListRules(r.Context())
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]interface{}{"data": rules})
}

func (s *Server) handleCreateRule(w http.ResponseWriter, r *http.Request) {
	var body map[string]json.RawMessage
	if err := s.readJSON(r, &body); err != nil {
		s.writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	rule := &store.Rule{Severity: "warning", Enabled: true}
	if v, ok := body["name"]; ok {
		json.Unmarshal(v, &rule.Name)
	}
	if v, ok := body["selector"]; ok {
		rule.Selector = v
	}
	if v, ok := body["metric"]; ok {
		var m string
		json.Unmarshal(v, &m)
		rule.Metric = &m
	}
	if v, ok := body["op"]; ok {
		var op string
		json.Unmarshal(v, &op)
		rule.Op = &op
	}
	if v, ok := body["value"]; ok {
		var val float64
		json.Unmarshal(v, &val)
		rule.Value = &val
	}
	if v, ok := body["for"]; ok {
		var d string
		json.Unmarshal(v, &d)
		rule.ForDur = &d
	}
	if v, ok := body["samples"]; ok {
		var n int
		json.Unmarshal(v, &n)
		rule.Samples = &n
	}
	if v, ok := body["severity"]; ok {
		json.Unmarshal(v, &rule.Severity)
	}
	if v, ok := body["notify"]; ok {
		var b bool
		if json.Unmarshal(v, &b) == nil {
			rule.Notify = &b
		}
	}
	if v, ok := body["enabled"]; ok {
		json.Unmarshal(v, &rule.Enabled)
	}
	if rule.Name == "" {
		s.writeError(w, http.StatusBadRequest, "bad_request", "name is required")
		return
	}
	if err := s.store.CreateRule(r.Context(), rule); err != nil {
		s.writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	s.writeJSON(w, http.StatusCreated, rule)
}

func (s *Server) handleGetRule(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	rule, err := s.store.GetRule(r.Context(), id)
	if err != nil || rule == nil {
		s.writeError(w, http.StatusNotFound, "not_found", "rule not found")
		return
	}
	s.writeJSON(w, http.StatusOK, rule)
}

func (s *Server) handlePatchRule(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	rule, err := s.store.GetRule(r.Context(), id)
	if err != nil || rule == nil {
		s.writeError(w, http.StatusNotFound, "not_found", "rule not found")
		return
	}
	var patch map[string]json.RawMessage
	if err := s.readJSON(r, &patch); err != nil {
		s.writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if v, ok := patch["name"]; ok {
		json.Unmarshal(v, &rule.Name)
	}
	if v, ok := patch["enabled"]; ok {
		json.Unmarshal(v, &rule.Enabled)
	}
	if v, ok := patch["severity"]; ok {
		json.Unmarshal(v, &rule.Severity)
	}
	if err := s.store.UpdateRule(r.Context(), rule); err != nil {
		s.writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	s.writeJSON(w, http.StatusOK, rule)
}

func (s *Server) handleDeleteRule(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	if err := s.store.DeleteRule(r.Context(), id); err != nil {
		s.writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleTestRule(w http.ResponseWriter, r *http.Request) {
	// Real dry-run rule evaluation against recent stored metrics (stub 19)
	var body map[string]json.RawMessage
	if err := s.readJSON(r, &body); err != nil {
		s.writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}

	rule := &store.Rule{Severity: "warning", Enabled: true}
	if v, ok := body["metric"]; ok {
		var m string
		if json.Unmarshal(v, &m) == nil {
			rule.Metric = &m
		}
	}
	if v, ok := body["op"]; ok {
		var op string
		if json.Unmarshal(v, &op) == nil {
			rule.Op = &op
		}
	}
	if v, ok := body["value"]; ok {
		var val float64
		if json.Unmarshal(v, &val) == nil {
			rule.Value = &val
		}
	}
	if rule.Metric == nil || rule.Op == nil {
		s.writeError(w, http.StatusBadRequest, "bad_request", "metric and op are required")
		return
	}

	windowStr := r.URL.Query().Get("window")
	if windowStr == "" {
		windowStr = "24h"
	}
	window, err := parseWindowDuration(windowStr)
	if err != nil {
		window = 24 * time.Hour
	}
	now := time.Now().UTC()
	from := now.Add(-window)

	targets, err := s.store.ListTargets(r.Context(), store.TargetFilter{})
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}

	type matchResult struct {
		TargetID       int64      `json:"target_id"`
		TargetSlug     string     `json:"target_slug"`
		WouldTrigger   bool       `json:"would_trigger"`
		FirstTriggerAt *time.Time `json:"first_trigger_at,omitempty"`
		CurrentValue   *float64   `json:"current_value,omitempty"`
	}

	var results []matchResult
	for _, t := range targets {
		rows, err := s.store.GetMetrics(r.Context(), t.ID, []string{*rule.Metric}, from, now)
		if err != nil || len(rows) == 0 {
			continue
		}
		var firstTrigger *time.Time
		var latestVal *float64
		for _, row := range rows {
			v := row.Value
			latestVal = &v
			if evalRuleOp(*rule.Op, row.Value, rule.Value) {
				if firstTrigger == nil {
					firstTrigger = &row.Ts
				}
			}
		}
		results = append(results, matchResult{
			TargetID:       t.ID,
			TargetSlug:     t.Slug,
			WouldTrigger:   firstTrigger != nil,
			FirstTriggerAt: firstTrigger,
			CurrentValue:   latestVal,
		})
	}
	if results == nil {
		results = []matchResult{}
	}
	s.writeJSON(w, http.StatusOK, map[string]interface{}{"matched": results})
}

func evalRuleOp(op string, val float64, threshold *float64) bool {
	if threshold == nil {
		return false
	}
	switch op {
	case "<":
		return val < *threshold
	case "<=":
		return val <= *threshold
	case ">":
		return val > *threshold
	case ">=":
		return val >= *threshold
	case "==":
		return val == *threshold
	case "!=":
		return val != *threshold
	case "absent":
		return false
	}
	return false
}

// ---- Incidents ----

func (s *Server) handleListIncidents(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := store.IncidentFilter{}
	if v := q.Get("open"); v != "" {
		b := v == "true"
		f.Open = &b
	}
	if v := q.Get("target"); v != "" {
		t, _ := s.getTargetByIDOrSlug(r.Context(), v)
		if t != nil {
			f.TargetID = &t.ID
		}
	}
	if v := q.Get("from"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			f.From = &t
		}
	}
	if v := q.Get("to"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			f.To = &t
		}
	}
	if v := q.Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			f.Limit = n
		}
	}

	incidents, err := s.store.ListIncidents(r.Context(), f)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]interface{}{"data": incidents})
}

func (s *Server) handleGetIncident(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	inc, err := s.store.GetIncident(r.Context(), id)
	if err != nil || inc == nil {
		s.writeError(w, http.StatusNotFound, "not_found", "incident not found")
		return
	}
	s.writeJSON(w, http.StatusOK, inc)
}

func (s *Server) handleAckIncident(w http.ResponseWriter, r *http.Request) {
	// Support ?token= query param for one-time ack URLs (bug 10: allowed here)
	token := r.URL.Query().Get("token")
	if token != "" {
		inc, err := s.store.AckIncidentByToken(r.Context(), token)
		if err != nil {
			s.writeError(w, http.StatusInternalServerError, "db_error", err.Error())
			return
		}
		if inc == nil {
			s.writeError(w, http.StatusNotFound, "not_found", "incident not found or already acked")
			return
		}
		s.writeJSON(w, http.StatusOK, map[string]string{"status": "acked"})
		return
	}

	// Authenticated ack via Bearer header only
	key, err := s.authenticate(r)
	if err != nil {
		s.writeError(w, http.StatusUnauthorized, "unauthorized", err.Error())
		return
	}
	if !scopeAllows(key.Scope, "read") {
		s.writeError(w, http.StatusForbidden, "forbidden", "insufficient scope")
		return
	}

	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	if err := s.store.AckIncident(r.Context(), id, key.Name); err != nil {
		s.writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]string{"status": "acked"})
}

// ---- Maintenance ----

func (s *Server) handleListMaintenance(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ListMaintenance(r.Context())
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]interface{}{"data": items})
}

func (s *Server) handleCreateMaintenance(w http.ResponseWriter, r *http.Request) {
	var body map[string]json.RawMessage
	if err := s.readJSON(r, &body); err != nil {
		s.writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	m := &store.Maintenance{}
	if v, ok := body["selector"]; ok {
		m.Selector = v
	}
	if v, ok := body["starts_at"]; ok {
		var t time.Time
		json.Unmarshal(v, &t)
		m.StartsAt = t
	}
	if v, ok := body["ends_at"]; ok {
		var t time.Time
		json.Unmarshal(v, &t)
		m.EndsAt = t
	}
	if v, ok := body["reason"]; ok {
		var reason string
		json.Unmarshal(v, &reason)
		m.Reason = &reason
	}
	if err := s.store.CreateMaintenance(r.Context(), m); err != nil {
		s.writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	s.writeJSON(w, http.StatusCreated, m)
}

func (s *Server) handleDeleteMaintenance(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	if err := s.store.DeleteMaintenance(r.Context(), id); err != nil {
		s.writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- API Keys ----

func (s *Server) handleListAPIKeys(w http.ResponseWriter, r *http.Request) {
	keys, err := s.store.ListAPIKeys(r.Context())
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	// Hide hashes
	for _, k := range keys {
		k.Hash = ""
	}
	s.writeJSON(w, http.StatusOK, map[string]interface{}{"data": keys})
}

func (s *Server) handleCreateAPIKey(w http.ResponseWriter, r *http.Request) {
	var body map[string]json.RawMessage
	if err := s.readJSON(r, &body); err != nil {
		s.writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	k := &store.APIKey{Scope: "read"}
	if v, ok := body["name"]; ok {
		json.Unmarshal(v, &k.Name)
	}
	if v, ok := body["scope"]; ok {
		json.Unmarshal(v, &k.Scope)
	}
	if v, ok := body["target_id"]; ok {
		var tid int64
		if json.Unmarshal(v, &tid) == nil {
			k.TargetID = &tid
		}
	}
	if k.Name == "" {
		s.writeError(w, http.StatusBadRequest, "bad_request", "name is required")
		return
	}

	rawKey, err := generateKey()
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	k.Hash = hashKey(rawKey)

	if err := s.store.CreateAPIKey(r.Context(), k); err != nil {
		s.writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}

	// Return the raw key once
	s.writeJSON(w, http.StatusCreated, map[string]interface{}{
		"id":    k.ID,
		"name":  k.Name,
		"scope": k.Scope,
		"key":   rawKey, // shown only once
	})
}

func (s *Server) handleDeleteAPIKey(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	if err := s.store.DeleteAPIKey(r.Context(), id); err != nil {
		s.writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- SSE ----

// SSEHub manages SSE connections.
type SSEHub struct {
	mu      sync.RWMutex
	clients map[chan *store.Event]struct{}
}

// NewSSEHub creates a new SSE hub.
func NewSSEHub() *SSEHub {
	return &SSEHub{clients: make(map[chan *store.Event]struct{})}
}

// Broadcast sends an event to all connected clients.
func (h *SSEHub) Broadcast(ev *store.Event) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for ch := range h.clients {
		select {
		case ch <- ev:
		default: // drop if client is slow
		}
	}
}

func (s *Server) handleSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		s.writeError(w, http.StatusInternalServerError, "not_supported", "streaming not supported")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch := make(chan *store.Event, 64)
	s.sseHub.mu.Lock()
	s.sseHub.clients[ch] = struct{}{}
	s.sseHub.mu.Unlock()
	defer func() {
		s.sseHub.mu.Lock()
		delete(s.sseHub.clients, ch)
		s.sseHub.mu.Unlock()
	}()

	includeSamples := r.URL.Query().Get("samples") == "1"

	// The server's WriteTimeout would cut the stream after a minute; lift it for this handler.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})

	// Send headers now (clients treat the stream as open only once they arrive) and keep
	// proxies from timing out an idle stream.
	fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()
	keepalive := time.NewTicker(25 * time.Second)
	defer keepalive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepalive.C:
			fmt.Fprint(w, ": keepalive\n\n")
			flusher.Flush()
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if !includeSamples && ev.Kind == "sample" {
				continue
			}
			data, _ := json.Marshal(ev)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Kind, data)
			flusher.Flush()
		}
	}
}

// ---- Ingest ----

type IngestBody struct {
	Status     string                     `json:"status"`
	Metrics    map[string]float64         `json:"metrics"`
	Info       map[string]any             `json:"info"`
	Components map[string]IngestComponent `json:"components"`
}

func (s *Server) handleIngestGet(w http.ResponseWriter, r *http.Request) {
	// Simple ping for dumb devices: GET /api/v1/ingest/{slug}?token=... (bug 10: token allowed here)
	slug := r.PathValue("slug")

	key, err := s.authenticateToken(r) // allows ?token= (bug 10)
	if err != nil || key == nil || key.Scope != "ingest" {
		s.writeError(w, http.StatusUnauthorized, "unauthorized", "invalid or missing ingest token")
		return
	}

	// Rate limit (bug 2)
	if !s.ingestRLi.allow(key.ID) {
		s.writeError(w, http.StatusTooManyRequests, "rate_limited", "too many requests, try again in 2s")
		return
	}

	t, err := s.store.GetTargetBySlug(r.Context(), slug)
	if err != nil || t == nil {
		s.writeError(w, http.StatusNotFound, "not_found", "target not found")
		return
	}

	// Security: target must be type heartbeat (bug 2)
	if t.Type != "heartbeat" {
		s.writeError(w, http.StatusConflict, "type_mismatch", "target is not a heartbeat type")
		return
	}

	// Optionally bind key to target (bug 2)
	if key.TargetID != nil && *key.TargetID != t.ID {
		s.writeError(w, http.StatusForbidden, "forbidden", "key not bound to this target")
		return
	}

	// Route through engine.ProcessResult (bug 1)
	if s.eng != nil {
		now := time.Now().UTC()
		rr := engine.ResultWithTarget{
			Target: t,
			Result: checks.Result{
				Status: checks.StatusUp,
			},
			CheckedAt: now,
		}
		if err := s.eng.ProcessResult(r.Context(), rr); err != nil {
			s.log.Error("ingest GET process result", "slug", slug, "err", err)
		}
	} else {
		now := time.Now().UTC()
		sample := &store.Sample{TargetID: t.ID, Ts: now, Status: store.StatusUp}
		s.store.InsertSample(r.Context(), sample) //nolint:errcheck
		t.LastCheckAt = &now
		s.store.UpdateTarget(r.Context(), t) //nolint:errcheck
	}

	s.writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// IngestComponent holds per-component status from an ingest POST.
type IngestComponent struct {
	Name    string             `json:"name"`
	Status  string             `json:"status"`
	Metrics map[string]float64 `json:"metrics"`
	Info    map[string]any     `json:"info"`
}

func (s *Server) handleIngest(w http.ResponseWriter, r *http.Request) {
	// Body size cap
	r.Body = http.MaxBytesReader(nil, r.Body, 64<<10) // 64 KB

	slug := r.PathValue("slug")

	// Bearer-only auth for POST ingest (no ?token=, bug 10)
	key, err := s.authenticate(r)
	if err != nil || key == nil || key.Scope != "ingest" {
		s.writeError(w, http.StatusUnauthorized, "unauthorized", "invalid or missing ingest token")
		return
	}

	// Rate limit per key (bug 2)
	if !s.ingestRLi.allow(key.ID) {
		s.writeError(w, http.StatusTooManyRequests, "rate_limited", "too many requests, try again in 2s")
		return
	}

	t, err := s.store.GetTargetBySlug(r.Context(), slug)
	if err != nil || t == nil {
		s.writeError(w, http.StatusNotFound, "not_found", "target not found")
		return
	}

	// Security: reported target must be type heartbeat (bug 2)
	if t.Type != "heartbeat" {
		s.writeError(w, http.StatusConflict, "type_mismatch", "target is not a heartbeat type")
		return
	}

	// Optionally bind key to target
	if key.TargetID != nil && *key.TargetID != t.ID {
		s.writeError(w, http.StatusForbidden, "forbidden", "key not bound to this target")
		return
	}

	var body IngestBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil && err.Error() != "EOF" {
		s.writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}

	now := time.Now().UTC()

	// Convert status string to checks.Status
	ingestStatus := ingestStatusFromString(body.Status)

	// Route the main target result through the engine (bug 1)
	if s.eng != nil {
		rr := engine.ResultWithTarget{
			Target: t,
			Result: checks.Result{
				Status:  ingestStatus,
				Metrics: body.Metrics,
				Info:    body.Info,
			},
			CheckedAt: now,
		}
		if err := s.eng.ProcessResult(r.Context(), rr); err != nil {
			s.log.Error("ingest process result", "slug", slug, "err", err)
		}
	} else {
		// fallback when engine not wired (tests)
		sample := &store.Sample{TargetID: t.ID, Ts: now, Status: store.Status(ingestStatus)}
		s.store.InsertSample(r.Context(), sample) //nolint:errcheck
		if len(body.Metrics) > 0 {
			s.store.InsertMetrics(r.Context(), t.ID, now, body.Metrics) //nolint:errcheck
		}
		t.LastCheckAt = &now
		s.store.UpdateTarget(r.Context(), t) //nolint:errcheck
	}

	// Handle components (bug 2: validate parent + type)
	for compSlug, comp := range body.Components {
		compTarget, _ := s.store.GetTargetBySlug(r.Context(), compSlug)
		if compTarget == nil {
			// Auto-create as heartbeat_component with parent = this target
			name := comp.Name
			if name == "" {
				name = compSlug
			}
			compTarget = &store.Target{
				Slug:             compSlug,
				Name:             name,
				OwnerID:          t.OwnerID,
				Type:             "heartbeat_component",
				ParentID:         &t.ID,
				Tags:             t.Tags,
				IntervalS:        t.IntervalS,
				TimeoutS:         t.TimeoutS,
				FailThreshold:    t.FailThreshold,
				RecoverThreshold: t.RecoverThreshold,
				Enabled:          true,
				State:            store.StateUnknown,
				Config:           json.RawMessage("{}"),
			}
			if err := s.store.CreateTarget(r.Context(), compTarget); err != nil {
				s.log.Error("auto-create component", "slug", compSlug, "err", err)
				continue
			}
		} else {
			// Security: existing slug must be heartbeat_component with matching parent (bug 2)
			if compTarget.Type != "heartbeat_component" {
				s.writeError(w, http.StatusConflict, "type_conflict",
					fmt.Sprintf("component %q exists but is not type heartbeat_component", compSlug))
				return
			}
			if compTarget.ParentID == nil || *compTarget.ParentID != t.ID {
				s.writeError(w, http.StatusConflict, "parent_conflict",
					fmt.Sprintf("component %q exists but has a different parent", compSlug))
				return
			}
			// Update name if provided
			if comp.Name != "" && compTarget.Name != comp.Name {
				compTarget.Name = comp.Name
			}
		}

		compStatus := ingestStatusFromString(comp.Status)

		// Route component through engine (bug 1)
		if s.eng != nil {
			rr := engine.ResultWithTarget{
				Target: compTarget,
				Result: checks.Result{
					Status:  compStatus,
					Metrics: comp.Metrics,
					Info:    comp.Info,
				},
				CheckedAt: now,
			}
			if err := s.eng.ProcessResult(r.Context(), rr); err != nil {
				s.log.Error("ingest component process result", "slug", compSlug, "err", err)
			}
		} else {
			compSample := &store.Sample{TargetID: compTarget.ID, Ts: now, Status: store.Status(compStatus)}
			s.store.InsertSample(r.Context(), compSample) //nolint:errcheck
			if len(comp.Metrics) > 0 {
				s.store.InsertMetrics(r.Context(), compTarget.ID, now, comp.Metrics) //nolint:errcheck
			}
			compTarget.LastCheckAt = &now
			s.store.UpdateTarget(r.Context(), compTarget) //nolint:errcheck
		}
	}

	s.writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func ingestStatusFromString(s string) checks.Status {
	switch strings.ToLower(s) {
	case "down":
		return checks.StatusDown
	case "degraded":
		return checks.StatusDegraded
	default:
		return checks.StatusUp
	}
}

// ---- Import/Export ----

type exportData struct {
	Owners      []*store.Owner       `json:"owners"`
	Targets     []*store.Target      `json:"targets"`
	Rules       []*store.Rule        `json:"rules"`
	Maintenance []*store.Maintenance `json:"maintenance"`
}

func (s *Server) handleExport(w http.ResponseWriter, r *http.Request) {
	owners, _ := s.store.ListOwners(r.Context())
	targets, _ := s.store.ListTargets(r.Context(), store.TargetFilter{})
	rules, _ := s.store.ListRules(r.Context())
	maint, _ := s.store.ListMaintenance(r.Context())
	s.writeJSON(w, http.StatusOK, exportData{
		Owners: owners, Targets: targets, Rules: rules, Maintenance: maint,
	})
}

func (s *Server) handleImport(w http.ResponseWriter, r *http.Request) {
	var data exportData
	if err := s.readJSON(r, &data); err != nil {
		s.writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	imported := 0
	for _, o := range data.Owners {
		o.ID = 0
		if err := s.store.CreateOwner(r.Context(), o); err != nil {
			s.log.Warn("import owner", "slug", o.Slug, "err", err)
		} else {
			imported++
		}
	}
	for _, t := range data.Targets {
		t.ID = 0
		if err := s.store.CreateTarget(r.Context(), t); err != nil {
			s.log.Warn("import target", "slug", t.Slug, "err", err)
		} else {
			imported++
			s.sched.AddOrUpdate(t)
		}
	}
	s.writeJSON(w, http.StatusOK, map[string]int{"imported": imported})
}

// ---- Helpers ----

func (s *Server) getTargetByIDOrSlug(ctx context.Context, idOrSlug string) (*store.Target, error) {
	if id, err := strconv.ParseInt(idOrSlug, 10, 64); err == nil {
		return s.store.GetTarget(ctx, id)
	}
	return s.store.GetTargetBySlug(ctx, idOrSlug)
}

func parseIDOrSlug(s string) (int64, error) {
	if id, err := strconv.ParseInt(s, 10, 64); err == nil {
		return id, nil
	}
	return -1, fmt.Errorf("not a numeric ID")
}

func parseTimeRange(r *http.Request) (from, to time.Time) {
	now := time.Now().UTC()
	to = now
	from = now.Add(-24 * time.Hour)
	q := r.URL.Query()
	if v := q.Get("from"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			from = t
		}
	}
	if v := q.Get("to"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			to = t
		}
	}
	return
}

func parseWindowDuration(s string) (time.Duration, error) {
	// Support "24h", "7d", "30d", "90d"
	if strings.HasSuffix(s, "d") {
		n, err := strconv.Atoi(strings.TrimSuffix(s, "d"))
		if err != nil {
			return 0, err
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	return time.ParseDuration(s)
}

func generateKey() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func jsonMerge(base, patch json.RawMessage) json.RawMessage {
	if len(base) == 0 || string(base) == "null" {
		return patch
	}
	if len(patch) == 0 || string(patch) == "null" {
		return base
	}
	var bm, pm map[string]json.RawMessage
	if err := json.Unmarshal(base, &bm); err != nil {
		return patch
	}
	if err := json.Unmarshal(patch, &pm); err != nil {
		return base
	}
	for k, v := range pm {
		bm[k] = v
	}
	result, _ := json.Marshal(bm)
	return result
}
