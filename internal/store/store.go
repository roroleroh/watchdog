// Package store manages the SQLite database: schema migrations, single-writer goroutine,
// retention/rollup jobs, and all query helpers.
package store

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite" // pure-Go SQLite driver
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// maxReadConns bounds how many queries can run at once.
const maxReadConns = 4

// DB wraps a SQLite database with a single-writer goroutine and helpers.
// Reads and writes use separate connections (WAL lets them run side by side), so a slow
// query or a background job never holds up heartbeats or the API.
type DB struct {
	db      *sql.DB // read-only pool
	wdb     *sql.DB // the single write connection
	writeCh chan writeOp
	wg      sync.WaitGroup
	closeMu sync.RWMutex
	closed  bool
	log     *slog.Logger
}

// ErrClosed is returned by Write after Close has been called.
var ErrClosed = errors.New("store: closed")

type writeOp struct {
	fn   func(*sql.Tx) error
	resp chan error
}

// Open opens (or creates) the database, runs migrations, and starts the writer.
func Open(ctx context.Context, path string, log *slog.Logger) (*DB, error) {
	dsn := path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)&_pragma=auto_vacuum(INCREMENTAL)"
	wdb, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	wdb.SetMaxOpenConns(1)
	wdb.SetConnMaxLifetime(0)

	if err := wdb.PingContext(ctx); err != nil {
		wdb.Close()
		return nil, fmt.Errorf("ping sqlite: %w", err)
	}

	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=query_only(ON)")
	if err != nil {
		wdb.Close()
		return nil, fmt.Errorf("open sqlite read pool: %w", err)
	}
	db.SetMaxOpenConns(maxReadConns)
	db.SetMaxIdleConns(maxReadConns)
	db.SetConnMaxLifetime(0)

	s := &DB{
		db:      db,
		wdb:     wdb,
		writeCh: make(chan writeOp, 512),
		log:     log,
	}

	if err := s.migrate(ctx); err != nil {
		db.Close()
		wdb.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}

	s.wg.Add(1)
	go s.writer(ctx)

	return s, nil
}

// Close flushes pending writes and closes the database.
func (s *DB) Close() error {
	s.closeMu.Lock()
	if s.closed {
		s.closeMu.Unlock()
		return nil
	}
	s.closed = true
	close(s.writeCh)
	s.closeMu.Unlock()
	s.wg.Wait()
	return errors.Join(s.db.Close(), s.wdb.Close())
}

// DB returns the underlying sql.DB (for read queries).
func (s *DB) DB() *sql.DB { return s.db }

// Write submits a transactional write to the single-writer goroutine.
func (s *DB) Write(ctx context.Context, fn func(*sql.Tx) error) error {
	resp := make(chan error, 1)
	// Hold the read lock while sending so Close can't close writeCh underneath us.
	s.closeMu.RLock()
	if s.closed {
		s.closeMu.RUnlock()
		return ErrClosed
	}
	select {
	case s.writeCh <- writeOp{fn: fn, resp: resp}:
	case <-ctx.Done():
		s.closeMu.RUnlock()
		return ctx.Err()
	}
	s.closeMu.RUnlock()
	select {
	case err := <-resp:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// writer is the single goroutine that handles all writes. It batches ops every 1 s or 500 rows.
func (s *DB) writer(ctx context.Context) {
	defer s.wg.Done()
	for {
		op, ok := <-s.writeCh
		if !ok {
			return
		}
		err := s.execTx(ctx, op.fn)
		op.resp <- err
	}
}

func (s *DB) execTx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.wdb.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	if err := fn(tx); err != nil {
		tx.Rollback() //nolint:errcheck
		return err
	}
	return tx.Commit()
}

// migrate runs all embedded SQL migrations in order.
func (s *DB) migrate(ctx context.Context) error {
	entries, err := migrationFS.ReadDir("migrations")
	if err != nil {
		return err
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name() < entries[j].Name()
	})

	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		data, err := migrationFS.ReadFile("migrations/" + e.Name())
		if err != nil {
			return err
		}
		if _, err := s.wdb.ExecContext(ctx, string(data)); err != nil {
			return fmt.Errorf("migration %s: %w", e.Name(), err)
		}
		s.log.Debug("migration applied", "file", e.Name())
	}
	return nil
}

// ---- Model types ----

// Status represents a check outcome.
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

// TargetState represents the state of a target.
type TargetState string

const (
	StateUnknown  TargetState = "unknown"
	StateUp       TargetState = "up"
	StateDegraded TargetState = "degraded"
	StateDown     TargetState = "down"
	StatePaused   TargetState = "paused"
)

// Owner represents a monitoring owner (internal or customer).
type Owner struct {
	ID        int64           `json:"id"`
	Slug      string          `json:"slug"`
	Name      string          `json:"name"`
	Kind      string          `json:"kind"`
	Meta      json.RawMessage `json:"meta,omitempty"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
}

// Target represents a monitored target.
type Target struct {
	ID               int64           `json:"id"`
	Slug             string          `json:"slug"`
	Name             string          `json:"name"`
	OwnerID          int64           `json:"owner_id"`
	Type             string          `json:"type"`
	ParentID         *int64          `json:"parent_id,omitempty"`
	Tags             []string        `json:"tags"`
	IntervalS        int             `json:"interval_s"`
	TimeoutS         int             `json:"timeout_s"`
	FailThreshold    int             `json:"fail_threshold"`
	RecoverThreshold int             `json:"recover_threshold"`
	Enabled          bool            `json:"enabled"`
	Config           json.RawMessage `json:"config"`
	State            TargetState     `json:"state"`
	StateSince       *time.Time      `json:"state_since,omitempty"`
	LastCheckAt      *time.Time      `json:"last_check_at,omitempty"`
	LastResult       json.RawMessage `json:"last_result,omitempty"`
	Info             json.RawMessage `json:"info,omitempty"`
	CreatedAt        time.Time       `json:"created_at"`
	UpdatedAt        time.Time       `json:"updated_at"`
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

// Sample is a single check result stored in the samples table.
type Sample struct {
	ID        int64     `json:"id"`
	TargetID  int64     `json:"target_id"`
	Ts        time.Time `json:"ts"`
	Status    Status    `json:"status"`
	LatencyMs *float64  `json:"latency_ms,omitempty"`
	Error     *string   `json:"error,omitempty"`
}

// Rule defines an alerting rule.
type Rule struct {
	ID        int64           `json:"id"`
	Name      string          `json:"name"`
	Selector  json.RawMessage `json:"selector"`
	Metric    *string         `json:"metric,omitempty"`
	Op        *string         `json:"op,omitempty"`
	Value     *float64        `json:"value,omitempty"`
	ForDur    *string         `json:"for,omitempty"`
	Samples   *int            `json:"samples,omitempty"`
	Severity  string          `json:"severity"`
	Notify    *bool           `json:"notify,omitempty"`
	Enabled   bool            `json:"enabled"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
}

// Incident represents an open or closed incident.
type Incident struct {
	ID                   int64      `json:"id"`
	TargetID             int64      `json:"target_id"`
	RuleID               *int64     `json:"rule_id,omitempty"`
	Kind                 string     `json:"kind"`
	Severity             string     `json:"severity"`
	OpenedAt             time.Time  `json:"opened_at"`
	ClosedAt             *time.Time `json:"closed_at,omitempty"`
	AckAt                *time.Time `json:"ack_at,omitempty"`
	AckBy                *string    `json:"ack_by,omitempty"`
	Message              string     `json:"message"`
	Notified             bool       `json:"notified"`
	SuppressedByTargetID *int64     `json:"suppressed_by_target_id,omitempty"`
	LastNotifiedAt       *time.Time `json:"last_notified_at,omitempty"`
	AckToken             *string    `json:"-"` // internal only
}

// Maintenance represents a maintenance window.
type Maintenance struct {
	ID        int64           `json:"id"`
	Selector  json.RawMessage `json:"selector"`
	StartsAt  time.Time       `json:"starts_at"`
	EndsAt    time.Time       `json:"ends_at"`
	Reason    *string         `json:"reason,omitempty"`
	CreatedAt time.Time       `json:"created_at"`
}

// APIKey represents an API authentication key.
type APIKey struct {
	ID         int64      `json:"id"`
	Name       string     `json:"name"`
	Hash       string     `json:"-"`
	Scope      string     `json:"scope"`
	TargetID   *int64     `json:"target_id,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
}

// Event is an audit/SSE event.
type Event struct {
	ID       int64           `json:"id"`
	Ts       time.Time       `json:"ts"`
	Kind     string          `json:"kind"`
	TargetID *int64          `json:"target_id,omitempty"`
	Payload  json.RawMessage `json:"payload"`
}

// ---- Query helpers ----

// GetOwner fetches an owner by ID.
func (s *DB) GetOwner(ctx context.Context, id int64) (*Owner, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, slug, name, kind, meta, created_at, updated_at FROM owners WHERE id=?`, id)
	return scanOwner(row)
}

// GetOwnerBySlug fetches an owner by slug.
func (s *DB) GetOwnerBySlug(ctx context.Context, slug string) (*Owner, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, slug, name, kind, meta, created_at, updated_at FROM owners WHERE slug=?`, slug)
	return scanOwner(row)
}

func scanOwner(row *sql.Row) (*Owner, error) {
	var o Owner
	var meta string
	var createdAt, updatedAt int64
	if err := row.Scan(&o.ID, &o.Slug, &o.Name, &o.Kind, &meta, &createdAt, &updatedAt); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	o.Meta = json.RawMessage(meta)
	o.CreatedAt = time.Unix(createdAt, 0).UTC()
	o.UpdatedAt = time.Unix(updatedAt, 0).UTC()
	return &o, nil
}

// ListOwners returns all owners.
func (s *DB) ListOwners(ctx context.Context) ([]*Owner, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, slug, name, kind, meta, created_at, updated_at FROM owners ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var owners []*Owner
	for rows.Next() {
		var o Owner
		var meta string
		var createdAt, updatedAt int64
		if err := rows.Scan(&o.ID, &o.Slug, &o.Name, &o.Kind, &meta, &createdAt, &updatedAt); err != nil {
			return nil, err
		}
		o.Meta = json.RawMessage(meta)
		o.CreatedAt = time.Unix(createdAt, 0).UTC()
		o.UpdatedAt = time.Unix(updatedAt, 0).UTC()
		owners = append(owners, &o)
	}
	return owners, rows.Err()
}

// CreateOwner inserts a new owner.
func (s *DB) CreateOwner(ctx context.Context, o *Owner) error {
	meta := "{}"
	if len(o.Meta) > 0 {
		meta = string(o.Meta)
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`INSERT INTO owners (slug, name, kind, meta) VALUES (?,?,?,?)`,
			o.Slug, o.Name, o.Kind, meta)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		o.ID = id
		return nil
	})
}

// UpdateOwner updates an existing owner.
func (s *DB) UpdateOwner(ctx context.Context, o *Owner) error {
	meta := "{}"
	if len(o.Meta) > 0 {
		meta = string(o.Meta)
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx,
			`UPDATE owners SET slug=?, name=?, kind=?, meta=?, updated_at=unixepoch() WHERE id=?`,
			o.Slug, o.Name, o.Kind, meta, o.ID)
		return err
	})
}

// DeleteOwner deletes an owner by ID.
func (s *DB) DeleteOwner(ctx context.Context, id int64) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM owners WHERE id=?`, id)
		return err
	})
}

// GetTarget fetches a target by ID.
func (s *DB) GetTarget(ctx context.Context, id int64) (*Target, error) {
	row := s.db.QueryRowContext(ctx, selectTarget+` WHERE t.id=?`, id)
	return scanTarget(row)
}

// GetTargetBySlug fetches a target by slug.
func (s *DB) GetTargetBySlug(ctx context.Context, slug string) (*Target, error) {
	row := s.db.QueryRowContext(ctx, selectTarget+` WHERE t.slug=?`, slug)
	return scanTarget(row)
}

const selectTarget = `SELECT t.id, t.slug, t.name, t.owner_id, t.type, t.parent_id,
    t.tags, t.interval_s, t.timeout_s, t.fail_threshold, t.recover_threshold, t.enabled,
    t.config, t.state, t.state_since, t.last_check_at, t.last_result, t.info,
    t.created_at, t.updated_at FROM targets t`

func scanTarget(row *sql.Row) (*Target, error) {
	var t Target
	var parentID sql.NullInt64
	var tags, cfg, info string
	var lastResult sql.NullString
	var stateSince, lastCheckAt, createdAt, updatedAt sql.NullInt64
	var enabled int
	if err := row.Scan(
		&t.ID, &t.Slug, &t.Name, &t.OwnerID, &t.Type, &parentID,
		&tags, &t.IntervalS, &t.TimeoutS, &t.FailThreshold, &t.RecoverThreshold, &enabled,
		&cfg, &t.State, &stateSince, &lastCheckAt, &lastResult, &info,
		&createdAt, &updatedAt,
	); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	t.Enabled = enabled != 0
	if parentID.Valid {
		v := parentID.Int64
		t.ParentID = &v
	}
	json.Unmarshal([]byte(tags), &t.Tags) //nolint:errcheck
	if t.Tags == nil {
		t.Tags = []string{}
	}
	t.Config = json.RawMessage(cfg)
	if lastResult.Valid && lastResult.String != "" && lastResult.String != "null" {
		t.LastResult = json.RawMessage(lastResult.String)
	}
	if info != "" {
		t.Info = json.RawMessage(info)
	}
	if stateSince.Valid {
		ts := time.Unix(stateSince.Int64, 0).UTC()
		t.StateSince = &ts
	}
	if lastCheckAt.Valid {
		ts := time.Unix(lastCheckAt.Int64, 0).UTC()
		t.LastCheckAt = &ts
	}
	if createdAt.Valid {
		t.CreatedAt = time.Unix(createdAt.Int64, 0).UTC()
	}
	if updatedAt.Valid {
		t.UpdatedAt = time.Unix(updatedAt.Int64, 0).UTC()
	}
	return &t, nil
}

// ListTargets returns targets with optional filters.
type TargetFilter struct {
	OwnerID  *int64
	Tag      *string
	Type     *string
	State    *string
	ParentID *int64 // -1 means "no parent" (top-level)
	Q        *string
	Enabled  *bool
	Limit    int
	Cursor   int64
}

func (s *DB) ListTargets(ctx context.Context, f TargetFilter) ([]*Target, error) {
	q := selectTarget + ` WHERE 1=1`
	var args []interface{}

	if f.OwnerID != nil {
		q += ` AND t.owner_id=?`
		args = append(args, *f.OwnerID)
	}
	if f.Tag != nil {
		q += ` AND json_each.value=? AND t.id IN (SELECT t2.id FROM targets t2, json_each(t2.tags))`
		// Use simpler tag match via LIKE
		q = selectTarget + ` WHERE 1=1`
		args = []interface{}{}
		if f.OwnerID != nil {
			q += ` AND t.owner_id=?`
			args = append(args, *f.OwnerID)
		}
		q += ` AND t.tags LIKE ?`
		args = append(args, `%"`+*f.Tag+`"%`)
	}
	if f.Type != nil {
		q += ` AND t.type=?`
		args = append(args, *f.Type)
	}
	if f.State != nil {
		q += ` AND t.state=?`
		args = append(args, *f.State)
	}
	if f.ParentID != nil {
		if *f.ParentID == -1 {
			q += ` AND t.parent_id IS NULL`
		} else {
			q += ` AND t.parent_id=?`
			args = append(args, *f.ParentID)
		}
	}
	if f.Enabled != nil {
		v := 0
		if *f.Enabled {
			v = 1
		}
		q += ` AND t.enabled=?`
		args = append(args, v)
	}
	if f.Q != nil {
		q += ` AND (t.name LIKE ? OR t.slug LIKE ?)`
		p := "%" + *f.Q + "%"
		args = append(args, p, p)
	}
	if f.Cursor > 0 {
		q += ` AND t.id > ?`
		args = append(args, f.Cursor)
	}
	q += ` ORDER BY t.id`
	if f.Limit > 0 {
		q += fmt.Sprintf(` LIMIT %d`, f.Limit)
	}

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanTargets(rows)
}

func scanTargets(rows *sql.Rows) ([]*Target, error) {
	var targets []*Target
	for rows.Next() {
		var t Target
		var parentID sql.NullInt64
		var tags, cfg, info string
		var lastResult sql.NullString
		var stateSince, lastCheckAt, createdAt, updatedAt sql.NullInt64
		var enabled int
		if err := rows.Scan(
			&t.ID, &t.Slug, &t.Name, &t.OwnerID, &t.Type, &parentID,
			&tags, &t.IntervalS, &t.TimeoutS, &t.FailThreshold, &t.RecoverThreshold, &enabled,
			&cfg, &t.State, &stateSince, &lastCheckAt, &lastResult, &info,
			&createdAt, &updatedAt,
		); err != nil {
			return nil, err
		}
		t.Enabled = enabled != 0
		if parentID.Valid {
			v := parentID.Int64
			t.ParentID = &v
		}
		json.Unmarshal([]byte(tags), &t.Tags) //nolint:errcheck
		if t.Tags == nil {
			t.Tags = []string{}
		}
		t.Config = json.RawMessage(cfg)
		if lastResult.Valid && lastResult.String != "" && lastResult.String != "null" {
			t.LastResult = json.RawMessage(lastResult.String)
		}
		if info != "" {
			t.Info = json.RawMessage(info)
		}
		if stateSince.Valid {
			ts := time.Unix(stateSince.Int64, 0).UTC()
			t.StateSince = &ts
		}
		if lastCheckAt.Valid {
			ts := time.Unix(lastCheckAt.Int64, 0).UTC()
			t.LastCheckAt = &ts
		}
		if createdAt.Valid {
			t.CreatedAt = time.Unix(createdAt.Int64, 0).UTC()
		}
		if updatedAt.Valid {
			t.UpdatedAt = time.Unix(updatedAt.Int64, 0).UTC()
		}
		targets = append(targets, &t)
	}
	return targets, rows.Err()
}

// CreateTarget inserts a new target.
func (s *DB) CreateTarget(ctx context.Context, t *Target) error {
	tags, _ := json.Marshal(t.Tags)
	cfg := "{}"
	if len(t.Config) > 0 {
		cfg = string(t.Config)
	}
	info := "{}"
	if len(t.Info) > 0 {
		info = string(t.Info)
	}
	enabled := 1
	if !t.Enabled {
		enabled = 0
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			INSERT INTO targets (slug, name, owner_id, type, parent_id, tags, interval_s, timeout_s,
			fail_threshold, recover_threshold, enabled, config, state, info)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			t.Slug, t.Name, t.OwnerID, t.Type, nullInt64(t.ParentID), string(tags),
			t.IntervalS, t.TimeoutS, t.FailThreshold, t.RecoverThreshold, enabled,
			cfg, string(t.State), info,
		)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		t.ID = id
		return nil
	})
}

// UpdateTarget updates a target's mutable fields.
func (s *DB) UpdateTarget(ctx context.Context, t *Target) error {
	tags, _ := json.Marshal(t.Tags)
	cfg := "{}"
	if len(t.Config) > 0 {
		cfg = string(t.Config)
	}
	info := "{}"
	if len(t.Info) > 0 {
		info = string(t.Info)
	}
	enabled := 1
	if !t.Enabled {
		enabled = 0
	}
	var lastResult *string
	if len(t.LastResult) > 0 {
		lr := string(t.LastResult)
		lastResult = &lr
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			UPDATE targets SET slug=?, name=?, owner_id=?, type=?, parent_id=?, tags=?,
			interval_s=?, timeout_s=?, fail_threshold=?, recover_threshold=?, enabled=?,
			config=?, state=?, state_since=?, last_check_at=?, last_result=?, info=?,
			updated_at=unixepoch()
			WHERE id=?`,
			t.Slug, t.Name, t.OwnerID, t.Type, nullInt64(t.ParentID), string(tags),
			t.IntervalS, t.TimeoutS, t.FailThreshold, t.RecoverThreshold, enabled,
			cfg, string(t.State), nullTime(t.StateSince), nullTime(t.LastCheckAt), lastResult, info,
			t.ID,
		)
		return err
	})
}

// DeleteTarget deletes a target and all associated data.
// DeleteTarget deletes a target and its whole subtree (auto-created children such as
// heartbeat components and Pterodactyl servers). Incidents of deleted targets are removed,
// ingest keys bound to them are revoked (never widened to unbound keys), and audit events
// are kept with target_id cleared.
func (s *DB) DeleteTarget(ctx context.Context, id int64) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `
			WITH RECURSIVE sub(id) AS (
				SELECT id FROM targets WHERE id = ?
				UNION ALL
				SELECT t.id FROM targets t JOIN sub ON t.parent_id = sub.id
			) SELECT id FROM sub`, id)
		if err != nil {
			return err
		}
		var ids []int64
		for rows.Next() {
			var v int64
			if err := rows.Scan(&v); err != nil {
				rows.Close()
				return err
			}
			ids = append(ids, v)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		// Children first so parent_id references never dangle.
		for i := len(ids) - 1; i >= 0; i-- {
			tid := ids[i]
			for _, q := range []string{
				`UPDATE incidents SET suppressed_by_target_id = NULL WHERE suppressed_by_target_id = ?`,
				`DELETE FROM incidents WHERE target_id = ?`,
				`UPDATE events SET target_id = NULL WHERE target_id = ?`,
				`DELETE FROM api_keys WHERE target_id = ?`,
				`DELETE FROM targets WHERE id = ?`,
			} {
				if _, err := tx.ExecContext(ctx, q, tid); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// InsertSample inserts a raw sample.
func (s *DB) InsertSample(ctx context.Context, sample *Sample) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`INSERT INTO samples (target_id, ts, status, latency_ms, error) VALUES (?,?,?,?,?)`,
			sample.TargetID, sample.Ts.Unix(), int(sample.Status), sample.LatencyMs, sample.Error)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		sample.ID = id
		return nil
	})
}

// InsertSampleAndMetrics inserts a sample and its associated metrics in a single transaction (stub 20).
func (s *DB) InsertSampleAndMetrics(ctx context.Context, sample *Sample, metrics map[string]float64) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`INSERT INTO samples (target_id, ts, status, latency_ms, error) VALUES (?,?,?,?,?)`,
			sample.TargetID, sample.Ts.Unix(), int(sample.Status), sample.LatencyMs, sample.Error)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		sample.ID = id

		for name, val := range metrics {
			var nameID int64
			err := tx.QueryRowContext(ctx, `SELECT id FROM metric_names WHERE name=?`, name).Scan(&nameID)
			if err == sql.ErrNoRows {
				res2, err2 := tx.ExecContext(ctx, `INSERT INTO metric_names (name) VALUES (?)`, name)
				if err2 != nil {
					return err2
				}
				nameID, _ = res2.LastInsertId()
			} else if err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx,
				`INSERT INTO metrics (target_id, ts, name_id, value) VALUES (?,?,?,?)`,
				sample.TargetID, sample.Ts.Unix(), nameID, val)
			if err != nil {
				return err
			}
		}
		return nil
	})
}

// InsertMetrics inserts a batch of raw metric values.
func (s *DB) InsertMetrics(ctx context.Context, targetID int64, ts time.Time, metrics map[string]float64) error {
	if len(metrics) == 0 {
		return nil
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		for name, val := range metrics {
			// Get or create metric name
			var nameID int64
			err := tx.QueryRowContext(ctx, `SELECT id FROM metric_names WHERE name=?`, name).Scan(&nameID)
			if err == sql.ErrNoRows {
				res, err2 := tx.ExecContext(ctx, `INSERT INTO metric_names (name) VALUES (?)`, name)
				if err2 != nil {
					return err2
				}
				nameID, _ = res.LastInsertId()
			} else if err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx,
				`INSERT INTO metrics (target_id, ts, name_id, value) VALUES (?,?,?,?)`,
				targetID, ts.Unix(), nameID, val)
			if err != nil {
				return err
			}
		}
		return nil
	})
}

// GetSamples retrieves raw samples for a target within a time range.
func (s *DB) GetSamples(ctx context.Context, targetID int64, from, to time.Time) ([]*Sample, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, target_id, ts, status, latency_ms, error FROM samples
         WHERE target_id=? AND ts>=? AND ts<=? ORDER BY ts`,
		targetID, from.Unix(), to.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var samples []*Sample
	for rows.Next() {
		var sm Sample
		var ts int64
		var latencyMs sql.NullFloat64
		var errStr sql.NullString
		var status int
		if err := rows.Scan(&sm.ID, &sm.TargetID, &ts, &status, &latencyMs, &errStr); err != nil {
			return nil, err
		}
		sm.Ts = time.Unix(ts, 0).UTC()
		sm.Status = Status(status)
		if latencyMs.Valid {
			v := latencyMs.Float64
			sm.LatencyMs = &v
		}
		if errStr.Valid {
			sm.Error = &errStr.String
		}
		samples = append(samples, &sm)
	}
	return samples, rows.Err()
}

// GetMetrics retrieves metrics for a target within a time range.
type MetricRow struct {
	Ts    time.Time `json:"ts"`
	Name  string    `json:"name"`
	Value float64   `json:"value"`
}

func (s *DB) GetMetrics(ctx context.Context, targetID int64, names []string, from, to time.Time) ([]*MetricRow, error) {
	q := `SELECT m.ts, mn.name, m.value FROM metrics m
          JOIN metric_names mn ON mn.id=m.name_id
          WHERE m.target_id=? AND m.ts>=? AND m.ts<=?`
	args := []interface{}{targetID, from.Unix(), to.Unix()}
	if len(names) > 0 {
		placeholders := strings.Repeat("?,", len(names))
		placeholders = placeholders[:len(placeholders)-1]
		q += ` AND mn.name IN (` + placeholders + `)`
		for _, n := range names {
			args = append(args, n)
		}
	}
	q += ` ORDER BY m.ts, mn.name`

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []*MetricRow
	for rows.Next() {
		var r MetricRow
		var ts int64
		if err := rows.Scan(&ts, &r.Name, &r.Value); err != nil {
			return nil, err
		}
		r.Ts = time.Unix(ts, 0).UTC()
		result = append(result, &r)
	}
	return result, rows.Err()
}

// GetRollups retrieves rollup data for a target.
type RollupRow struct {
	BucketTs time.Time `json:"bucket_ts"`
	Name     string    `json:"name"`
	Min      float64   `json:"min"`
	Max      float64   `json:"max"`
	Avg      float64   `json:"avg"`
	Count    int       `json:"count"`
}

func (s *DB) GetRollups5m(ctx context.Context, targetID int64, names []string, from, to time.Time) ([]*RollupRow, error) {
	return s.getRollups(ctx, "rollups_5m", targetID, names, from, to)
}

func (s *DB) GetRollups1h(ctx context.Context, targetID int64, names []string, from, to time.Time) ([]*RollupRow, error) {
	return s.getRollups(ctx, "rollups_1h", targetID, names, from, to)
}

func (s *DB) getRollups(ctx context.Context, table string, targetID int64, names []string, from, to time.Time) ([]*RollupRow, error) {
	q := `SELECT r.bucket_ts, mn.name, r.min, r.max, r.avg, r.count FROM ` + table + ` r
          JOIN metric_names mn ON mn.id=r.name_id
          WHERE r.target_id=? AND r.bucket_ts>=? AND r.bucket_ts<=? AND mn.name<>?`
	args := []interface{}{targetID, from.Unix(), to.Unix(), uptimeMetric}
	if len(names) > 0 {
		placeholders := strings.Repeat("?,", len(names))
		placeholders = placeholders[:len(placeholders)-1]
		q += ` AND mn.name IN (` + placeholders + `)`
		for _, n := range names {
			args = append(args, n)
		}
	}
	q += ` ORDER BY r.bucket_ts, mn.name`

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []*RollupRow
	for rows.Next() {
		var r RollupRow
		var ts int64
		if err := rows.Scan(&ts, &r.Name, &r.Min, &r.Max, &r.Avg, &r.Count); err != nil {
			return nil, err
		}
		r.BucketTs = time.Unix(ts, 0).UTC()
		result = append(result, &r)
	}
	return result, rows.Err()
}

// UptimeResult holds uptime stats for a window.
type UptimeResult struct {
	Window    string  `json:"window"`
	UptimePct float64 `json:"uptime_pct"`
	Total     int     `json:"total"`
	Up        int     `json:"up"`
}

// DailyUptime is one UTC day of uptime. UptimePct is null when there were no checks.
type DailyUptime struct {
	Day       string   `json:"day"` // YYYY-MM-DD (UTC)
	UptimePct *float64 `json:"uptime_pct"`
	Total     int      `json:"total"`
	Up        int      `json:"up"`
}

// upStatusSQL counts degraded as up: the service answered, just not within limits.
const upStatusSQL = `CASE WHEN status IN (1,2) THEN 1 ELSE 0 END`

// FormatWindow renders a duration the way the API accepts it ("24h", "7d").
func FormatWindow(d time.Duration) string {
	if d > 24*time.Hour && d%(24*time.Hour) == 0 {
		return strconv.Itoa(int(d/(24*time.Hour))) + "d"
	}
	if d%time.Hour == 0 {
		return strconv.Itoa(int(d/time.Hour)) + "h"
	}
	return d.String()
}

// GetUptime calculates uptime percentage for given windows. Raw samples are used where they
// exist; for windows longer than raw retention the hourly rollup counts are used when they
// cover more checks than the raw samples do.
func (s *DB) GetUptime(ctx context.Context, targetID int64, windows []time.Duration) ([]*UptimeResult, error) {
	now := time.Now().UTC()
	upID, err := s.lookupMetricName(ctx, uptimeMetric)
	if err != nil {
		return nil, err
	}
	results := make([]*UptimeResult, 0, len(windows))
	for _, w := range windows {
		from := now.Add(-w)
		var up, total int
		if err := s.db.QueryRowContext(ctx,
			`SELECT COALESCE(SUM(`+upStatusSQL+`),0), COUNT(*) FROM samples
             WHERE target_id=? AND ts>=? AND ts<=?`,
			targetID, from.Unix(), now.Unix(),
		).Scan(&up, &total); err != nil {
			return nil, err
		}
		if w > 6*24*time.Hour && upID != 0 {
			var rUp, rTotal int
			if err := s.db.QueryRowContext(ctx,
				`SELECT COALESCE(SUM(up_count),0), COALESCE(SUM(total_count),0) FROM rollups_1h
                 WHERE target_id=? AND name_id=? AND bucket_ts>=?`,
				targetID, upID, from.Unix()/3600*3600,
			).Scan(&rUp, &rTotal); err != nil {
				return nil, err
			}
			if rTotal > total {
				up, total = rUp, rTotal
			}
		}
		pct := 0.0
		if total > 0 {
			pct = float64(up) / float64(total) * 100
		}
		results = append(results, &UptimeResult{Window: FormatWindow(w), UptimePct: pct, Total: total, Up: up})
	}
	return results, nil
}

// GetDailyUptime returns one entry per UTC day for the last `days` days (oldest first).
// Each day uses whichever source (raw samples or hourly rollups) saw more checks.
func (s *DB) GetDailyUptime(ctx context.Context, targetID int64, days int) ([]*DailyUptime, error) {
	const day = 86400
	now := time.Now().UTC()
	startDay := now.Unix()/day - int64(days-1)
	type cnt struct{ up, total int }
	best := make(map[int64]cnt)

	collect := func(q string, args ...interface{}) error {
		rows, err := s.db.QueryContext(ctx, q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d int64
			var c cnt
			if err := rows.Scan(&d, &c.up, &c.total); err != nil {
				return err
			}
			if c.total > best[d].total {
				best[d] = c
			}
		}
		return rows.Err()
	}
	if err := collect(`SELECT ts/86400, SUM(`+upStatusSQL+`), COUNT(*) FROM samples
	                   WHERE target_id=? AND ts>=? GROUP BY ts/86400`, targetID, startDay*day); err != nil {
		return nil, err
	}
	upID, err := s.lookupMetricName(ctx, uptimeMetric)
	if err != nil {
		return nil, err
	}
	if upID != 0 {
		if err := collect(`SELECT bucket_ts/86400, SUM(up_count), SUM(total_count) FROM rollups_1h
		                   WHERE target_id=? AND name_id=? AND bucket_ts>=? GROUP BY bucket_ts/86400`,
			targetID, upID, startDay*day); err != nil {
			return nil, err
		}
	}

	out := make([]*DailyUptime, 0, days)
	for d := startDay; d < startDay+int64(days); d++ {
		c := best[d]
		e := &DailyUptime{Day: time.Unix(d*day, 0).UTC().Format("2006-01-02"), Total: c.total, Up: c.up}
		if c.total > 0 {
			pct := float64(c.up) / float64(c.total) * 100
			e.UptimePct = &pct
		}
		out = append(out, e)
	}
	return out, nil
}

// perTarget is a FROM clause reading table one target at a time. The big tables are indexed by
// (target_id, time) only, so filtering on time alone scans the whole table; this seeks straight
// to the matching range of each target instead.
func perTarget(table, cond string) string {
	return `(SELECT id AS tid FROM targets) t CROSS JOIN ` + table + ` ON target_id=t.tid AND ` + cond
}

// TargetStats is the per-target summary shown in overview tables.
type TargetStats struct {
	Uptime24h *float64 `json:"uptime_24h"`
	Uptime30d *float64 `json:"uptime_30d"`
	// Latency24h holds 24 hourly average latencies (ms) of non-down checks, oldest first;
	// null where there were none.
	Latency24h []*float64 `json:"latency_24h"`
}

func pctPtr(up, total int64) *float64 {
	if total == 0 {
		return nil
	}
	p := float64(up) / float64(total) * 100
	return &p
}

// GetTargetStats computes TargetStats for every target in a few grouped queries.
func (s *DB) GetTargetStats(ctx context.Context) (map[int64]*TargetStats, error) {
	now := time.Now().UTC()
	firstHour := now.Unix()/3600 - 23
	out := make(map[int64]*TargetStats)
	get := func(id int64) *TargetStats {
		st := out[id]
		if st == nil {
			st = &TargetStats{Latency24h: make([]*float64, 24)}
			out[id] = st
		}
		return st
	}

	// Last 24h: uptime and hourly latency, from raw samples.
	type cnt struct{ up, total int64 }
	day := make(map[int64]cnt)
	rows, err := s.db.QueryContext(ctx, `
		SELECT target_id, ts/3600, SUM(`+upStatusSQL+`), COUNT(*),
		       AVG(CASE WHEN status<>0 THEN latency_ms END)
		FROM `+perTarget("samples", "ts >= ?")+` GROUP BY target_id, ts/3600`, now.Add(-24*time.Hour).Unix())
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id, hour, up, total int64
		var lat sql.NullFloat64
		if err := rows.Scan(&id, &hour, &up, &total, &lat); err != nil {
			rows.Close()
			return nil, err
		}
		c := day[id]
		day[id] = cnt{c.up + up, c.total + total}
		if i := hour - firstHour; lat.Valid && i >= 0 && i < 24 {
			v := lat.Float64
			get(id).Latency24h[i] = &v
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for id, c := range day {
		get(id).Uptime24h = pctPtr(c.up, c.total)
	}

	// Last 30d: hourly rollups, which are at most a few minutes behind. Raw samples are only
	// read for targets that have no rollup yet; scanning them all is far too slow.
	month := make(map[int64]cnt)
	from30 := now.Add(-30 * 24 * time.Hour).Unix()
	collect := func(q string, args ...interface{}) error {
		rows, err := s.db.QueryContext(ctx, q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			var c cnt
			if err := rows.Scan(&id, &c.up, &c.total); err != nil {
				return err
			}
			month[id] = c
		}
		return rows.Err()
	}
	upID, err := s.lookupMetricName(ctx, uptimeMetric)
	if err != nil {
		return nil, err
	}
	fromHour := from30 / 3600 * 3600
	if err := collect(`SELECT target_id, SUM(up_count), SUM(total_count)
	                   FROM `+perTarget("rollups_1h", "name_id=? AND bucket_ts >= ?")+`
	                   GROUP BY target_id`, upID, fromHour); err != nil {
		return nil, err
	}
	if err := collect(`SELECT target_id, SUM(`+upStatusSQL+`), COUNT(*)
	                   FROM `+perTarget("samples", "ts >= ?")+`
	                   WHERE NOT EXISTS (SELECT 1 FROM rollups_1h r
	                                     WHERE r.target_id=t.tid AND r.name_id=? AND r.bucket_ts >= ?)
	                   GROUP BY target_id`, from30, upID, fromHour); err != nil {
		return nil, err
	}
	for id, c := range month {
		get(id).Uptime30d = pctPtr(c.up, c.total)
	}
	return out, nil
}

// ---- Incidents ----

// CreateIncident inserts a new incident.
func (s *DB) CreateIncident(ctx context.Context, inc *Incident) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			INSERT INTO incidents (target_id, rule_id, kind, severity, opened_at, message,
			notified, suppressed_by_target_id, ack_token)
			VALUES (?,?,?,?,?,?,?,?,?)`,
			inc.TargetID, inc.RuleID, inc.Kind, inc.Severity, inc.OpenedAt.Unix(),
			inc.Message, boolInt(inc.Notified), inc.SuppressedByTargetID, inc.AckToken,
		)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		inc.ID = id
		return nil
	})
}

// CloseIncident marks an incident as closed.
func (s *DB) CloseIncident(ctx context.Context, id int64, closedAt time.Time) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx,
			`UPDATE incidents SET closed_at=? WHERE id=?`, closedAt.Unix(), id)
		return err
	})
}

// AckIncident marks an incident as acknowledged.
func (s *DB) AckIncident(ctx context.Context, id int64, by string) error {
	now := time.Now().Unix()
	return s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx,
			`UPDATE incidents SET ack_at=?, ack_by=? WHERE id=?`, now, by, id)
		return err
	})
}

// AckIncidentByToken acknowledges an incident by its one-time ack token.
func (s *DB) AckIncidentByToken(ctx context.Context, token string) (*Incident, error) {
	var inc Incident
	var id int64
	err := s.db.QueryRowContext(ctx,
		`SELECT id, target_id FROM incidents WHERE ack_token=? AND ack_at IS NULL`, token).
		Scan(&id, &inc.TargetID)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	inc.ID = id
	return &inc, s.AckIncident(ctx, id, "token")
}

// UpdateIncidentNotified updates notification fields.
func (s *DB) UpdateIncidentNotified(ctx context.Context, id int64, notified bool, lastNotifiedAt time.Time) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx,
			`UPDATE incidents SET notified=?, last_notified_at=? WHERE id=?`,
			boolInt(notified), lastNotifiedAt.Unix(), id)
		return err
	})
}

// GetIncident fetches an incident by ID.
func (s *DB) GetIncident(ctx context.Context, id int64) (*Incident, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, target_id, rule_id, kind, severity, opened_at, closed_at, ack_at, ack_by,
		message, notified, suppressed_by_target_id, last_notified_at, ack_token
		FROM incidents WHERE id=?`, id)
	return scanIncident(row)
}

// GetOpenIncidentForRule finds the most recent open incident for a (target, rule) pair.
// This prevents multiple rules on one target from closing each other's incidents.
func (s *DB) GetOpenIncidentForRule(ctx context.Context, targetID, ruleID int64) (*Incident, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, target_id, rule_id, kind, severity, opened_at, closed_at, ack_at, ack_by,
		message, notified, suppressed_by_target_id, last_notified_at, ack_token
		FROM incidents
		WHERE target_id=? AND rule_id=? AND closed_at IS NULL
		ORDER BY opened_at DESC LIMIT 1`, targetID, ruleID)
	inc, err := scanIncident(row)
	if err != nil {
		return nil, err
	}
	return inc, nil
}

// GetOpenIncident finds the most recent open incident for a target+kind.
func (s *DB) GetOpenIncident(ctx context.Context, targetID int64, kind string) (*Incident, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, target_id, rule_id, kind, severity, opened_at, closed_at, ack_at, ack_by,
		message, notified, suppressed_by_target_id, last_notified_at, ack_token
		FROM incidents
		WHERE target_id=? AND kind=? AND closed_at IS NULL
		ORDER BY opened_at DESC LIMIT 1`, targetID, kind)
	inc, err := scanIncident(row)
	if err != nil {
		return nil, err
	}
	return inc, nil
}

func scanIncident(row *sql.Row) (*Incident, error) {
	var inc Incident
	var ruleID sql.NullInt64
	var closedAt, ackAt, lastNotifiedAt sql.NullInt64
	var ackBy sql.NullString
	var openedAt int64
	var notified int
	var suppressedBy sql.NullInt64
	var ackToken sql.NullString
	if err := row.Scan(
		&inc.ID, &inc.TargetID, &ruleID, &inc.Kind, &inc.Severity,
		&openedAt, &closedAt, &ackAt, &ackBy, &inc.Message,
		&notified, &suppressedBy, &lastNotifiedAt, &ackToken,
	); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	inc.OpenedAt = time.Unix(openedAt, 0).UTC()
	inc.Notified = notified != 0
	if ruleID.Valid {
		v := ruleID.Int64
		inc.RuleID = &v
	}
	if closedAt.Valid {
		ts := time.Unix(closedAt.Int64, 0).UTC()
		inc.ClosedAt = &ts
	}
	if ackAt.Valid {
		ts := time.Unix(ackAt.Int64, 0).UTC()
		inc.AckAt = &ts
	}
	if ackBy.Valid {
		inc.AckBy = &ackBy.String
	}
	if suppressedBy.Valid {
		v := suppressedBy.Int64
		inc.SuppressedByTargetID = &v
	}
	if lastNotifiedAt.Valid {
		ts := time.Unix(lastNotifiedAt.Int64, 0).UTC()
		inc.LastNotifiedAt = &ts
	}
	if ackToken.Valid {
		inc.AckToken = &ackToken.String
	}
	return &inc, nil
}

type IncidentFilter struct {
	Open     *bool
	TargetID *int64
	From     *time.Time
	To       *time.Time
	Limit    int
	Cursor   int64
}

// ListIncidents returns incidents with filters.
func (s *DB) ListIncidents(ctx context.Context, f IncidentFilter) ([]*Incident, error) {
	q := `SELECT id, target_id, rule_id, kind, severity, opened_at, closed_at, ack_at, ack_by,
		message, notified, suppressed_by_target_id, last_notified_at, ack_token
		FROM incidents WHERE 1=1`
	var args []interface{}
	if f.Open != nil {
		if *f.Open {
			q += ` AND closed_at IS NULL`
		} else {
			q += ` AND closed_at IS NOT NULL`
		}
	}
	if f.TargetID != nil {
		q += ` AND target_id=?`
		args = append(args, *f.TargetID)
	}
	if f.From != nil {
		q += ` AND opened_at>=?`
		args = append(args, f.From.Unix())
	}
	if f.To != nil {
		q += ` AND opened_at<=?`
		args = append(args, f.To.Unix())
	}
	if f.Cursor > 0 {
		q += ` AND id > ?`
		args = append(args, f.Cursor)
	}
	q += ` ORDER BY id DESC`
	if f.Limit > 0 {
		q += fmt.Sprintf(` LIMIT %d`, f.Limit)
	}

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var incidents []*Incident
	for rows.Next() {
		var inc Incident
		var ruleID sql.NullInt64
		var closedAt, ackAt, lastNotifiedAt sql.NullInt64
		var ackBy sql.NullString
		var openedAt int64
		var notified int
		var suppressedBy sql.NullInt64
		var ackToken sql.NullString
		if err := rows.Scan(
			&inc.ID, &inc.TargetID, &ruleID, &inc.Kind, &inc.Severity,
			&openedAt, &closedAt, &ackAt, &ackBy, &inc.Message,
			&notified, &suppressedBy, &lastNotifiedAt, &ackToken,
		); err != nil {
			return nil, err
		}
		inc.OpenedAt = time.Unix(openedAt, 0).UTC()
		inc.Notified = notified != 0
		if ruleID.Valid {
			v := ruleID.Int64
			inc.RuleID = &v
		}
		if closedAt.Valid {
			ts := time.Unix(closedAt.Int64, 0).UTC()
			inc.ClosedAt = &ts
		}
		if ackAt.Valid {
			ts := time.Unix(ackAt.Int64, 0).UTC()
			inc.AckAt = &ts
		}
		if ackBy.Valid {
			inc.AckBy = &ackBy.String
		}
		if suppressedBy.Valid {
			v := suppressedBy.Int64
			inc.SuppressedByTargetID = &v
		}
		if lastNotifiedAt.Valid {
			ts := time.Unix(lastNotifiedAt.Int64, 0).UTC()
			inc.LastNotifiedAt = &ts
		}
		if ackToken.Valid {
			inc.AckToken = &ackToken.String
		}
		incidents = append(incidents, &inc)
	}
	return incidents, rows.Err()
}

// ---- Rules ----

func (s *DB) CreateRule(ctx context.Context, r *Rule) error {
	sel := "{}"
	if len(r.Selector) > 0 {
		sel = string(r.Selector)
	}
	var notify *int
	if r.Notify != nil {
		v := 0
		if *r.Notify {
			v = 1
		}
		notify = &v
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			INSERT INTO rules (name, selector, metric, op, value, for_dur, samples, severity, notify, enabled)
			VALUES (?,?,?,?,?,?,?,?,?,?)`,
			r.Name, sel, r.Metric, r.Op, r.Value, r.ForDur, r.Samples, r.Severity, notify, boolInt(r.Enabled))
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		r.ID = id
		return nil
	})
}

func (s *DB) ListRules(ctx context.Context) ([]*Rule, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, selector, metric, op, value, for_dur, samples, severity, notify, enabled, created_at, updated_at
		FROM rules ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanRules(rows)
}

func (s *DB) GetRule(ctx context.Context, id int64) (*Rule, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, selector, metric, op, value, for_dur, samples, severity, notify, enabled, created_at, updated_at
		FROM rules WHERE id=?`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	rules, err := scanRules(rows)
	if err != nil || len(rules) == 0 {
		return nil, err
	}
	return rules[0], nil
}

func scanRules(rows *sql.Rows) ([]*Rule, error) {
	var rules []*Rule
	for rows.Next() {
		var r Rule
		var sel string
		var metric, op, forDur sql.NullString
		var value sql.NullFloat64
		var samples, notify sql.NullInt64
		var enabled int
		var createdAt, updatedAt int64
		if err := rows.Scan(
			&r.ID, &r.Name, &sel, &metric, &op, &value, &forDur, &samples,
			&r.Severity, &notify, &enabled, &createdAt, &updatedAt,
		); err != nil {
			return nil, err
		}
		r.Selector = json.RawMessage(sel)
		r.Enabled = enabled != 0
		if metric.Valid {
			r.Metric = &metric.String
		}
		if op.Valid {
			r.Op = &op.String
		}
		if value.Valid {
			r.Value = &value.Float64
		}
		if forDur.Valid {
			r.ForDur = &forDur.String
		}
		if samples.Valid {
			v := int(samples.Int64)
			r.Samples = &v
		}
		if notify.Valid {
			v := notify.Int64 != 0
			r.Notify = &v
		}
		r.CreatedAt = time.Unix(createdAt, 0).UTC()
		r.UpdatedAt = time.Unix(updatedAt, 0).UTC()
		rules = append(rules, &r)
	}
	return rules, rows.Err()
}

func (s *DB) UpdateRule(ctx context.Context, r *Rule) error {
	sel := "{}"
	if len(r.Selector) > 0 {
		sel = string(r.Selector)
	}
	var notify *int
	if r.Notify != nil {
		v := 0
		if *r.Notify {
			v = 1
		}
		notify = &v
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			UPDATE rules SET name=?, selector=?, metric=?, op=?, value=?, for_dur=?,
			samples=?, severity=?, notify=?, enabled=?, updated_at=unixepoch()
			WHERE id=?`,
			r.Name, sel, r.Metric, r.Op, r.Value, r.ForDur, r.Samples, r.Severity,
			notify, boolInt(r.Enabled), r.ID)
		return err
	})
}

func (s *DB) DeleteRule(ctx context.Context, id int64) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		// Keep incident history; just detach it from the deleted rule.
		if _, err := tx.ExecContext(ctx, `UPDATE incidents SET rule_id = NULL WHERE rule_id = ?`, id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM rules WHERE id=?`, id)
		return err
	})
}

// ---- Maintenance ----

func (s *DB) CreateMaintenance(ctx context.Context, m *Maintenance) error {
	sel := "{}"
	if len(m.Selector) > 0 {
		sel = string(m.Selector)
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`INSERT INTO maintenance (selector, starts_at, ends_at, reason) VALUES (?,?,?,?)`,
			sel, m.StartsAt.Unix(), m.EndsAt.Unix(), m.Reason)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		m.ID = id
		return nil
	})
}

func (s *DB) ListMaintenance(ctx context.Context) ([]*Maintenance, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, selector, starts_at, ends_at, reason, created_at FROM maintenance ORDER BY starts_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []*Maintenance
	for rows.Next() {
		var m Maintenance
		var sel string
		var startsAt, endsAt, createdAt int64
		var reason sql.NullString
		if err := rows.Scan(&m.ID, &sel, &startsAt, &endsAt, &reason, &createdAt); err != nil {
			return nil, err
		}
		m.Selector = json.RawMessage(sel)
		m.StartsAt = time.Unix(startsAt, 0).UTC()
		m.EndsAt = time.Unix(endsAt, 0).UTC()
		m.CreatedAt = time.Unix(createdAt, 0).UTC()
		if reason.Valid {
			m.Reason = &reason.String
		}
		items = append(items, &m)
	}
	return items, rows.Err()
}

func (s *DB) DeleteMaintenance(ctx context.Context, id int64) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM maintenance WHERE id=?`, id)
		return err
	})
}

// ActiveMaintenance returns maintenance windows currently active.
func (s *DB) ActiveMaintenance(ctx context.Context, now time.Time) ([]*Maintenance, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, selector, starts_at, ends_at, reason, created_at FROM maintenance
         WHERE starts_at<=? AND ends_at>=?`, now.Unix(), now.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []*Maintenance
	for rows.Next() {
		var m Maintenance
		var sel string
		var startsAt, endsAt, createdAt int64
		var reason sql.NullString
		if err := rows.Scan(&m.ID, &sel, &startsAt, &endsAt, &reason, &createdAt); err != nil {
			return nil, err
		}
		m.Selector = json.RawMessage(sel)
		m.StartsAt = time.Unix(startsAt, 0).UTC()
		m.EndsAt = time.Unix(endsAt, 0).UTC()
		m.CreatedAt = time.Unix(createdAt, 0).UTC()
		if reason.Valid {
			m.Reason = &reason.String
		}
		items = append(items, &m)
	}
	return items, rows.Err()
}

// ---- API Keys ----

func (s *DB) CreateAPIKey(ctx context.Context, k *APIKey) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`INSERT INTO api_keys (name, hash, scope, target_id) VALUES (?,?,?,?)`,
			k.Name, k.Hash, k.Scope, k.TargetID)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		k.ID = id
		return nil
	})
}

func (s *DB) GetAPIKeyByHash(ctx context.Context, hash string) (*APIKey, error) {
	var k APIKey
	var targetID sql.NullInt64
	var lastUsedAt sql.NullInt64
	var createdAt int64
	err := s.db.QueryRowContext(ctx,
		`SELECT id, name, hash, scope, target_id, created_at, last_used_at FROM api_keys WHERE hash=?`, hash).
		Scan(&k.ID, &k.Name, &k.Hash, &k.Scope, &targetID, &createdAt, &lastUsedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if targetID.Valid {
		v := targetID.Int64
		k.TargetID = &v
	}
	k.CreatedAt = time.Unix(createdAt, 0).UTC()
	if lastUsedAt.Valid {
		ts := time.Unix(lastUsedAt.Int64, 0).UTC()
		k.LastUsedAt = &ts
	}
	return &k, nil
}

func (s *DB) ListAPIKeys(ctx context.Context) ([]*APIKey, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, name, hash, scope, target_id, created_at, last_used_at FROM api_keys ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var keys []*APIKey
	for rows.Next() {
		var k APIKey
		var targetID sql.NullInt64
		var lastUsedAt sql.NullInt64
		var createdAt int64
		if err := rows.Scan(&k.ID, &k.Name, &k.Hash, &k.Scope, &targetID, &createdAt, &lastUsedAt); err != nil {
			return nil, err
		}
		if targetID.Valid {
			v := targetID.Int64
			k.TargetID = &v
		}
		k.CreatedAt = time.Unix(createdAt, 0).UTC()
		if lastUsedAt.Valid {
			ts := time.Unix(lastUsedAt.Int64, 0).UTC()
			k.LastUsedAt = &ts
		}
		keys = append(keys, &k)
	}
	return keys, rows.Err()
}

func (s *DB) DeleteAPIKey(ctx context.Context, id int64) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM api_keys WHERE id=?`, id)
		return err
	})
}

func (s *DB) TouchAPIKey(ctx context.Context, id int64) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE api_keys SET last_used_at=unixepoch() WHERE id=?`, id)
		return err
	})
}

// ---- Events ----

func (s *DB) InsertEvent(ctx context.Context, ev *Event) error {
	payload := "{}"
	if len(ev.Payload) > 0 {
		payload = string(ev.Payload)
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`INSERT INTO events (ts, kind, target_id, payload) VALUES (?,?,?,?)`,
			ev.Ts.Unix(), ev.Kind, ev.TargetID, payload)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		ev.ID = id
		return nil
	})
}

func (s *DB) ListEventsSince(ctx context.Context, since time.Time, limit int) ([]*Event, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, ts, kind, target_id, payload FROM events WHERE ts>=? ORDER BY id LIMIT ?`,
		since.Unix(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var events []*Event
	for rows.Next() {
		var ev Event
		var ts int64
		var targetID sql.NullInt64
		var payload string
		if err := rows.Scan(&ev.ID, &ts, &ev.Kind, &targetID, &payload); err != nil {
			return nil, err
		}
		ev.Ts = time.Unix(ts, 0).UTC()
		ev.Payload = json.RawMessage(payload)
		if targetID.Valid {
			v := targetID.Int64
			ev.TargetID = &v
		}
		events = append(events, &ev)
	}
	return events, rows.Err()
}

// ---- Retention & Rollup ----

func deleteOld(table, tsCol string) string {
	return `DELETE FROM ` + table + ` WHERE id IN (SELECT id FROM ` + perTarget(table, tsCol+` < ?`) + `)`
}

// RunRetention deletes old data beyond configured retention periods.
func (s *DB) RunRetention(ctx context.Context, rawDur, rollup5mDur, rollup1hDur time.Duration) error {
	now := time.Now().Unix()
	rawCutoff := now - int64(rawDur.Seconds())
	r5mCutoff := now - int64(rollup5mDur.Seconds())
	r1hCutoff := now - int64(rollup1hDur.Seconds())

	return s.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, deleteOld("samples", "ts"), rawCutoff); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, deleteOld("metrics", "ts"), rawCutoff); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, deleteOld("rollups_5m", "bucket_ts"), r5mCutoff); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, deleteOld("rollups_1h", "bucket_ts"), r1hCutoff); err != nil {
			return err
		}
		// Keep closed incidents for 1 year
		oneYearAgo := now - int64((365 * 24 * time.Hour).Seconds())
		if _, err := tx.ExecContext(ctx, `DELETE FROM incidents WHERE closed_at IS NOT NULL AND closed_at < ?`, oneYearAgo); err != nil {
			return err
		}
		// Delete old events (keep 30 days)
		eventCutoff := now - int64((30 * 24 * time.Hour).Seconds())
		if _, err := tx.ExecContext(ctx, `DELETE FROM events WHERE ts < ?`, eventCutoff); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `PRAGMA incremental_vacuum(1000)`)
		return err
	})
}

// uptimeMetric is a reserved metric name. Its rollup rows carry per-bucket up/total sample
// counts (min/max/avg are NULL) and it is hidden from metric queries.
const uptimeMetric = "_uptime"

// lookupMetricName returns the id for name, or 0 if it does not exist yet.
func (s *DB) lookupMetricName(ctx context.Context, name string) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT id FROM metric_names WHERE name=?`, name).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

func (s *DB) ensureMetricName(ctx context.Context, name string) (int64, error) {
	if id, err := s.lookupMetricName(ctx, name); err != nil || id != 0 {
		return id, err
	}
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO metric_names (name) VALUES (?)`, name)
		return err
	}); err != nil {
		return 0, err
	}
	return s.lookupMetricName(ctx, name)
}

// rollupResume returns the bucket to resume from: the newest bucket already written (it may
// have been partial), or 0 when the table is empty so everything still in the source is
// rolled up. Rollups recompute whole buckets and overwrite, so re-running is idempotent.
func (s *DB) rollupResume(ctx context.Context, table string) (int64, error) {
	var maxTs sql.NullInt64
	err := s.db.QueryRowContext(ctx,
		`SELECT MAX((SELECT MAX(bucket_ts) FROM `+table+` WHERE target_id=t.id)) FROM targets t`).Scan(&maxTs)
	return maxTs.Int64, err
}

type rollupKey struct{ target, name, bucket int64 }

type rollupAgg struct {
	min, max, sum float64 // sum = Σ avg*count (weighted)
	count         int64
	up, total     int64
	uptime        bool
}

func (a *rollupAgg) add(min, max, wsum float64, count int64) {
	if a.count == 0 || min < a.min {
		a.min = min
	}
	if a.count == 0 || max > a.max {
		a.max = max
	}
	a.sum += wsum
	a.count += count
}

func (s *DB) writeRollups(ctx context.Context, table string, aggs map[rollupKey]*rollupAgg) error {
	if len(aggs) == 0 {
		return nil
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		stmt, err := tx.PrepareContext(ctx, `
			INSERT INTO `+table+` (target_id, bucket_ts, name_id, min, max, avg, count, up_count, total_count)
			VALUES (?,?,?,?,?,?,?,?,?)
			ON CONFLICT(target_id, bucket_ts, name_id) DO UPDATE SET
			min=excluded.min, max=excluded.max, avg=excluded.avg, count=excluded.count,
			up_count=excluded.up_count, total_count=excluded.total_count`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for k, a := range aggs {
			var mn, mx, avg interface{}
			count := a.count
			if a.uptime {
				count = a.total
			} else {
				if a.count == 0 {
					continue
				}
				mn, mx, avg = a.min, a.max, a.sum/float64(a.count)
			}
			if _, err := stmt.ExecContext(ctx, k.target, k.bucket, k.name, mn, mx, avg, count, a.up, a.total); err != nil {
				return err
			}
		}
		return nil
	})
}

// RunRollup5m aggregates raw metrics and sample up/total counts into 5-minute buckets.
func (s *DB) RunRollup5m(ctx context.Context) error {
	const step = 300
	from, err := s.rollupResume(ctx, "rollups_5m")
	if err != nil {
		return err
	}
	upID, err := s.ensureMetricName(ctx, uptimeMetric)
	if err != nil {
		return err
	}
	aggs := make(map[rollupKey]*rollupAgg)

	rows, err := s.db.QueryContext(ctx,
		`SELECT target_id, name_id, ts, value FROM `+perTarget("metrics", "ts >= ?"), from)
	if err != nil {
		return err
	}
	for rows.Next() {
		var t, n, ts int64
		var v float64
		if err := rows.Scan(&t, &n, &ts, &v); err != nil {
			rows.Close()
			return err
		}
		k := rollupKey{t, n, ts / step * step}
		a := aggs[k]
		if a == nil {
			a = &rollupAgg{}
			aggs[k] = a
		}
		a.add(v, v, v, 1)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	rows, err = s.db.QueryContext(ctx,
		`SELECT target_id, ts/300*300, SUM(`+upStatusSQL+`), COUNT(*)
		 FROM `+perTarget("samples", "ts >= ?")+` GROUP BY target_id, ts/300`, from)
	if err != nil {
		return err
	}
	for rows.Next() {
		var t, b, up, total int64
		if err := rows.Scan(&t, &b, &up, &total); err != nil {
			rows.Close()
			return err
		}
		aggs[rollupKey{t, upID, b}] = &rollupAgg{up: up, total: total, uptime: true}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	return s.writeRollups(ctx, "rollups_5m", aggs)
}

// RunRollup1h aggregates 5-minute rollups into 1-hour buckets.
func (s *DB) RunRollup1h(ctx context.Context) error {
	const step = 3600
	from, err := s.rollupResume(ctx, "rollups_1h")
	if err != nil {
		return err
	}
	upID, err := s.lookupMetricName(ctx, uptimeMetric)
	if err != nil {
		return err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT target_id, name_id, bucket_ts, min, max, avg, count, up_count, total_count
		FROM `+perTarget("rollups_5m", "bucket_ts >= ?"), from)
	if err != nil {
		return err
	}
	defer rows.Close()
	aggs := make(map[rollupKey]*rollupAgg)
	for rows.Next() {
		var t, n, b int64
		var mn, mx, avg sql.NullFloat64
		var count sql.NullInt64
		var up, total int64
		if err := rows.Scan(&t, &n, &b, &mn, &mx, &avg, &count, &up, &total); err != nil {
			return err
		}
		k := rollupKey{t, n, b / step * step}
		a := aggs[k]
		if a == nil {
			a = &rollupAgg{uptime: upID != 0 && n == upID}
			aggs[k] = a
		}
		if a.uptime {
			a.up += up
			a.total += total
		} else if avg.Valid && count.Int64 > 0 {
			a.add(mn.Float64, mx.Float64, avg.Float64*float64(count.Int64), count.Int64)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	return s.writeRollups(ctx, "rollups_1h", aggs)
}

// DBStats returns a summary for the /health endpoint.
func (s *DB) DBStats() sql.DBStats {
	return s.db.Stats()
}

// ---- Summary ----

type SummaryResult struct {
	StateCounts   map[string]int          `json:"state_counts"`
	OpenIncidents int                     `json:"open_incidents"`
	ByOwner       map[string]OwnerSummary `json:"by_owner"`
}

type OwnerSummary struct {
	Total    int `json:"total"`
	Up       int `json:"up"`
	Down     int `json:"down"`
	Degraded int `json:"degraded"`
	Unknown  int `json:"unknown"`
}

func (s *DB) GetSummary(ctx context.Context) (*SummaryResult, error) {
	result := &SummaryResult{
		StateCounts: make(map[string]int),
		ByOwner:     make(map[string]OwnerSummary),
	}

	// State counts
	rows, err := s.db.QueryContext(ctx, `SELECT state, COUNT(*) FROM targets WHERE enabled=1 GROUP BY state`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var state string
		var count int
		if err := rows.Scan(&state, &count); err != nil {
			return nil, err
		}
		result.StateCounts[state] = count
	}
	rows.Close()

	// Open incidents count
	err = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM incidents WHERE closed_at IS NULL`).Scan(&result.OpenIncidents)
	if err != nil {
		return nil, err
	}

	// Per-owner stats
	rows2, err := s.db.QueryContext(ctx, `
		SELECT o.slug, t.state, COUNT(*) FROM targets t
		JOIN owners o ON o.id=t.owner_id
		WHERE t.enabled=1
		GROUP BY o.slug, t.state`)
	if err != nil {
		return nil, err
	}
	defer rows2.Close()
	for rows2.Next() {
		var slug, state string
		var count int
		if err := rows2.Scan(&slug, &state, &count); err != nil {
			return nil, err
		}
		s2 := result.ByOwner[slug]
		s2.Total += count
		switch state {
		case "up":
			s2.Up += count
		case "down":
			s2.Down += count
		case "degraded":
			s2.Degraded += count
		default:
			s2.Unknown += count
		}
		result.ByOwner[slug] = s2
	}

	return result, rows2.Err()
}

// TreeNode is a node in the owner → target → children tree.
type TreeNode struct {
	Owner   *Owner      `json:"owner"`
	Targets []*TreeItem `json:"targets"`
}

type TreeItem struct {
	Target   *Target      `json:"target"`
	Children []*TreeItem  `json:"children"`
	Stats    *TargetStats `json:"stats,omitempty"` // only with GET /tree?stats=1
}

func (s *DB) GetTree(ctx context.Context) ([]*TreeNode, error) {
	owners, err := s.ListOwners(ctx)
	if err != nil {
		return nil, err
	}

	allTargets, err := s.ListTargets(ctx, TargetFilter{})
	if err != nil {
		return nil, err
	}

	// Build target map and children map
	targetMap := make(map[int64]*Target)
	childMap := make(map[int64][]*Target)
	for _, t := range allTargets {
		targetMap[t.ID] = t
		if t.ParentID != nil {
			childMap[*t.ParentID] = append(childMap[*t.ParentID], t)
		}
	}

	var buildItem func(t *Target) *TreeItem
	buildItem = func(t *Target) *TreeItem {
		item := &TreeItem{Target: t, Children: []*TreeItem{}}
		for _, child := range childMap[t.ID] {
			item.Children = append(item.Children, buildItem(child))
		}
		return item
	}

	nodes := []*TreeNode{}
	for _, o := range owners {
		node := &TreeNode{Owner: o, Targets: []*TreeItem{}}
		for _, t := range allTargets {
			if t.OwnerID == o.ID && t.ParentID == nil {
				node.Targets = append(node.Targets, buildItem(t))
			}
		}
		nodes = append(nodes, node)
	}
	return nodes, nil
}

// ---- helpers ----

func nullInt64(v *int64) interface{} {
	if v == nil {
		return nil
	}
	return *v
}

func nullTime(v *time.Time) interface{} {
	if v == nil {
		return nil
	}
	return v.Unix()
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
