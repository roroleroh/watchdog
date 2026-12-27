package store

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"
)

func newTestDB(t *testing.T) *DB {
	t.Helper()
	f, err := os.CreateTemp("", "watchdog-test-*.db")
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	t.Cleanup(func() { os.Remove(f.Name()) })

	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	db, err := Open(context.Background(), f.Name(), log)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestOwnerCRUD(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()

	// Create
	o := &Owner{Slug: "acme", Name: "Acme Corp", Kind: "customer"}
	if err := db.CreateOwner(ctx, o); err != nil {
		t.Fatal(err)
	}
	if o.ID == 0 {
		t.Error("expected non-zero ID after create")
	}

	// Get
	got, err := db.GetOwnerBySlug(ctx, "acme")
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.Name != "Acme Corp" {
		t.Errorf("unexpected owner: %+v", got)
	}

	// List
	all, err := db.ListOwners(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ow := range all {
		if ow.Slug == "acme" {
			found = true
		}
	}
	if !found {
		t.Error("acme not in list")
	}

	// Update
	o.Name = "Acme Updated"
	if err := db.UpdateOwner(ctx, o); err != nil {
		t.Fatal(err)
	}
	got2, _ := db.GetOwner(ctx, o.ID)
	if got2.Name != "Acme Updated" {
		t.Errorf("update: got %q", got2.Name)
	}

	// Delete
	if err := db.DeleteOwner(ctx, o.ID); err != nil {
		t.Fatal(err)
	}
	got3, err := db.GetOwnerBySlug(ctx, "acme")
	if err != nil {
		t.Fatal(err)
	}
	if got3 != nil {
		t.Error("expected nil after delete")
	}
}

func TestTargetCRUD(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()

	// Get the seeded internal owner
	owner, err := db.GetOwnerBySlug(ctx, "internal")
	if err != nil || owner == nil {
		t.Fatal("internal owner not seeded")
	}

	target := &Target{
		Slug:             "test-http",
		Name:             "Test HTTP",
		OwnerID:          owner.ID,
		Type:             "http",
		Tags:             []string{"critical", "env:prod"},
		IntervalS:        60,
		TimeoutS:         10,
		FailThreshold:    2,
		RecoverThreshold: 1,
		Enabled:          true,
		State:            StateUnknown,
	}
	if err := db.CreateTarget(ctx, target); err != nil {
		t.Fatal(err)
	}

	// Get by slug
	got, err := db.GetTargetBySlug(ctx, "test-http")
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.Type != "http" {
		t.Fatalf("unexpected target: %+v", got)
	}
	if !got.HasTag("critical") {
		t.Error("missing critical tag")
	}

	// Update state
	got.State = StateUp
	now := time.Now().UTC()
	got.StateSince = &now
	if err := db.UpdateTarget(ctx, got); err != nil {
		t.Fatal(err)
	}

	got2, _ := db.GetTarget(ctx, got.ID)
	if got2.State != StateUp {
		t.Errorf("state: got %q", got2.State)
	}

	// Delete
	if err := db.DeleteTarget(ctx, got.ID); err != nil {
		t.Fatal(err)
	}
	got3, _ := db.GetTarget(ctx, got.ID)
	if got3 != nil {
		t.Error("expected nil after delete")
	}
}

func TestSamplesAndMetrics(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()

	owner, _ := db.GetOwnerBySlug(ctx, "internal")
	target := &Target{
		Slug: "t1", Name: "T1", OwnerID: owner.ID, Type: "http",
		Tags: []string{}, IntervalS: 60, TimeoutS: 10,
		FailThreshold: 2, RecoverThreshold: 1, Enabled: true, State: StateUnknown,
	}
	db.CreateTarget(ctx, target)

	now := time.Now().UTC()
	lat := 123.4
	sample := &Sample{TargetID: target.ID, Ts: now, Status: StatusUp, LatencyMs: &lat}
	if err := db.InsertSample(ctx, sample); err != nil {
		t.Fatal(err)
	}

	metrics := map[string]float64{"latency_ms": 123.4, "dns_ms": 5.0}
	if err := db.InsertMetrics(ctx, target.ID, now, metrics); err != nil {
		t.Fatal(err)
	}

	// Query samples
	samples, err := db.GetSamples(ctx, target.ID, now.Add(-time.Minute), now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(samples) != 1 {
		t.Errorf("expected 1 sample, got %d", len(samples))
	}

	// Query metrics
	mrows, err := db.GetMetrics(ctx, target.ID, nil, now.Add(-time.Minute), now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(mrows) != 2 {
		t.Errorf("expected 2 metric rows, got %d", len(mrows))
	}
}

func TestIncidentCRUD(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()

	owner, _ := db.GetOwnerBySlug(ctx, "internal")
	target := &Target{
		Slug: "t2", Name: "T2", OwnerID: owner.ID, Type: "http",
		Tags: []string{}, IntervalS: 60, TimeoutS: 10,
		FailThreshold: 2, RecoverThreshold: 1, Enabled: true, State: StateDown,
	}
	db.CreateTarget(ctx, target)

	ackTok := "tok123"
	inc := &Incident{
		TargetID: target.ID, Kind: "down", Severity: "critical",
		OpenedAt: time.Now().UTC(), Message: "host is down",
		AckToken: &ackTok,
	}
	if err := db.CreateIncident(ctx, inc); err != nil {
		t.Fatal(err)
	}
	if inc.ID == 0 {
		t.Error("expected non-zero incident ID")
	}

	// Get open incident
	got, err := db.GetOpenIncident(ctx, target.ID, "down")
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.Message != "host is down" {
		t.Fatalf("unexpected incident: %+v", got)
	}

	// Close incident
	if err := db.CloseIncident(ctx, inc.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	got2, _ := db.GetIncident(ctx, inc.ID)
	if got2.ClosedAt == nil {
		t.Error("expected closed_at to be set")
	}

	// Ack by token
	inc2 := &Incident{
		TargetID: target.ID, Kind: "down", Severity: "critical",
		OpenedAt: time.Now().UTC(), Message: "host down again",
		AckToken: strPtr("tok456"),
	}
	db.CreateIncident(ctx, inc2)
	acked, err := db.AckIncidentByToken(ctx, "tok456")
	if err != nil {
		t.Fatal(err)
	}
	if acked == nil {
		t.Error("expected acked incident")
	}
}

func TestAPIKeyCRUD(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()

	k := &APIKey{Name: "test-key", Hash: "deadbeef", Scope: "admin"}
	if err := db.CreateAPIKey(ctx, k); err != nil {
		t.Fatal(err)
	}

	got, err := db.GetAPIKeyByHash(ctx, "deadbeef")
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.Name != "test-key" {
		t.Fatalf("unexpected key: %+v", got)
	}
	if got.Scope != "admin" {
		t.Errorf("scope: got %q", got.Scope)
	}
}

func TestSummary(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()

	owner, _ := db.GetOwnerBySlug(ctx, "internal")
	for i, state := range []TargetState{StateUp, StateUp, StateDown, StateUnknown} {
		target := &Target{
			Slug: fmt.Sprintf("t%d", i), Name: fmt.Sprintf("T%d", i),
			OwnerID: owner.ID, Type: "http",
			Tags: []string{}, IntervalS: 60, TimeoutS: 10,
			FailThreshold: 2, RecoverThreshold: 1, Enabled: true, State: state,
		}
		if err := db.CreateTarget(ctx, target); err != nil {
			t.Fatal(err)
		}
	}

	sum, err := db.GetSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if sum.StateCounts["up"] != 2 {
		t.Errorf("up: got %d, want 2", sum.StateCounts["up"])
	}
	if sum.StateCounts["down"] != 1 {
		t.Errorf("down: got %d, want 1", sum.StateCounts["down"])
	}
}

func strPtr(s string) *string { return &s }

// TestGetOpenIncidentForRule verifies bug 4: rule incidents are keyed by (target, rule_id).
func TestGetOpenIncidentForRule(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()

	owner, _ := db.GetOwnerBySlug(ctx, "internal")
	target := &Target{
		Slug: "rule-test", Name: "Rule Test", OwnerID: owner.ID, Type: "http",
		Tags: []string{}, IntervalS: 60, TimeoutS: 10,
		FailThreshold: 2, RecoverThreshold: 1, Enabled: true, State: StateUnknown,
	}
	if err := db.CreateTarget(ctx, target); err != nil {
		t.Fatal(err)
	}

	// Create rules so FK constraint is satisfied
	rule1 := &Rule{Name: "rule1", Selector: []byte("{}"), Metric: strPtr("battery"), Op: strPtr("<"),
		Value: float64Ptr(10), Severity: "warning", Enabled: true}
	rule2 := &Rule{Name: "rule2", Selector: []byte("{}"), Metric: strPtr("mem"), Op: strPtr("<"),
		Value: float64Ptr(20), Severity: "warning", Enabled: true}
	if err := db.CreateRule(ctx, rule1); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateRule(ctx, rule2); err != nil {
		t.Fatal(err)
	}

	inc1 := &Incident{
		TargetID: target.ID, RuleID: &rule1.ID,
		Kind: "threshold", Severity: "warning",
		OpenedAt: time.Now(), Message: "rule1 triggered",
	}
	if err := db.CreateIncident(ctx, inc1); err != nil {
		t.Fatal(err)
	}

	inc2 := &Incident{
		TargetID: target.ID, RuleID: &rule2.ID,
		Kind: "threshold", Severity: "warning",
		OpenedAt: time.Now(), Message: "rule2 triggered",
	}
	if err := db.CreateIncident(ctx, inc2); err != nil {
		t.Fatal(err)
	}

	// GetOpenIncidentForRule should return the incident for the specific rule
	found1, err := db.GetOpenIncidentForRule(ctx, target.ID, rule1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if found1 == nil {
		t.Fatal("expected incident for rule1, got nil")
	}
	if found1.Message != "rule1 triggered" {
		t.Errorf("expected rule1 incident, got %q", found1.Message)
	}

	found2, err := db.GetOpenIncidentForRule(ctx, target.ID, rule2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if found2 == nil {
		t.Fatal("expected incident for rule2, got nil")
	}
	if found2.Message != "rule2 triggered" {
		t.Errorf("expected rule2 incident, got %q", found2.Message)
	}

	// Close rule1 incident - GetOpenIncidentForRule should return nil for rule1
	if err := db.CloseIncident(ctx, inc1.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	found1After, err := db.GetOpenIncidentForRule(ctx, target.ID, rule1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if found1After != nil {
		t.Error("expected nil after closing rule1 incident")
	}

	// rule2 should still be open
	found2After, err := db.GetOpenIncidentForRule(ctx, target.ID, rule2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if found2After == nil {
		t.Error("rule2 incident should still be open")
	}
}

func float64Ptr(f float64) *float64 { return &f }

// TestInsertSampleAndMetrics verifies stub 20: sample and metrics in one transaction.
func TestInsertSampleAndMetrics(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()

	owner, _ := db.GetOwnerBySlug(ctx, "internal")
	target := &Target{
		Slug: "batch-test", Name: "Batch Test", OwnerID: owner.ID, Type: "http",
		Tags: []string{}, IntervalS: 60, TimeoutS: 10,
		FailThreshold: 2, RecoverThreshold: 1, Enabled: true, State: StateUnknown,
	}
	db.CreateTarget(ctx, target)

	now := time.Now().UTC()
	sample := &Sample{TargetID: target.ID, Ts: now, Status: StatusUp}
	metrics := map[string]float64{"latency_ms": 123.4, "battery": 85.0}

	if err := db.InsertSampleAndMetrics(ctx, sample, metrics); err != nil {
		t.Fatalf("InsertSampleAndMetrics: %v", err)
	}
	if sample.ID == 0 {
		t.Error("expected non-zero sample ID after insert")
	}

	// Verify metrics were stored
	rows, err := db.GetMetrics(ctx, target.ID, nil, now.Add(-time.Second), now.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	found := make(map[string]float64)
	for _, r := range rows {
		found[r.Name] = r.Value
	}
	if found["latency_ms"] != 123.4 {
		t.Errorf("latency_ms: got %v, want 123.4", found["latency_ms"])
	}
	if found["battery"] != 85.0 {
		t.Errorf("battery: got %v, want 85.0", found["battery"])
	}
}

func TestDeleteTargetCascades(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	owner, _ := db.GetOwnerBySlug(ctx, "internal")
	mk := func(slug string, parent *int64) *Target {
		tg := &Target{
			Slug: slug, Name: slug, OwnerID: owner.ID, Type: "heartbeat", ParentID: parent,
			Tags: []string{}, IntervalS: 60, TimeoutS: 10,
			FailThreshold: 2, RecoverThreshold: 1, Enabled: true, State: StateDown,
		}
		if err := db.CreateTarget(ctx, tg); err != nil {
			t.Fatal(err)
		}
		return tg
	}
	tablet := mk("tablet", nil)
	printer := mk("printer", &tablet.ID)
	other := mk("other", nil)

	for _, tid := range []int64{tablet.ID, printer.ID} {
		if err := db.CreateIncident(ctx, &Incident{TargetID: tid, Kind: "down", Severity: "critical", OpenedAt: time.Now().UTC(), Message: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	// An incident on another target suppressed by the tablet must survive with the reference cleared.
	sup := &Incident{TargetID: other.ID, Kind: "down", Severity: "critical", OpenedAt: time.Now().UTC(), Message: "y", SuppressedByTargetID: &tablet.ID}
	if err := db.CreateIncident(ctx, sup); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateAPIKey(ctx, &APIKey{Name: "tablet-key", Hash: "h1", Scope: "ingest", TargetID: &tablet.ID}); err != nil {
		t.Fatal(err)
	}
	if err := db.InsertEvent(ctx, &Event{Ts: time.Now().UTC(), Kind: "state_change", TargetID: &tablet.ID}); err != nil {
		t.Fatal(err)
	}

	if err := db.DeleteTarget(ctx, tablet.ID); err != nil {
		t.Fatalf("DeleteTarget: %v", err)
	}
	for _, id := range []int64{tablet.ID, printer.ID} {
		if got, _ := db.GetTarget(ctx, id); got != nil {
			t.Errorf("target %d still exists", id)
		}
	}
	if k, _ := db.GetAPIKeyByHash(ctx, "h1"); k != nil {
		t.Error("ingest key bound to deleted target must be revoked")
	}
	got, err := db.GetIncident(ctx, sup.ID)
	if err != nil || got == nil {
		t.Fatalf("suppressed incident on other target was lost: %v", err)
	}
	if got.SuppressedByTargetID != nil {
		t.Error("suppressed_by_target_id should be cleared")
	}
}

// TestRollupsIdempotentWithUptime checks that re-running rollups does not double-count and
// that up/total counts flow into uptime windows and the daily series.
func TestRollupsIdempotentWithUptime(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	owner, _ := db.GetOwnerBySlug(ctx, "internal")
	target := &Target{
		Slug: "rollup-test", Name: "Rollup Test", OwnerID: owner.ID, Type: "http",
		Tags: []string{}, IntervalS: 60, TimeoutS: 10,
		FailThreshold: 2, RecoverThreshold: 1, Enabled: true, State: StateUnknown,
	}
	if err := db.CreateTarget(ctx, target); err != nil {
		t.Fatal(err)
	}

	// 10 samples, one per minute, 3 hours ago: 8 up, 1 degraded (counts as up), 1 down.
	base := time.Now().UTC().Add(-3 * time.Hour).Truncate(time.Hour)
	for i := 0; i < 10; i++ {
		st := StatusUp
		switch i {
		case 3:
			st = StatusDegraded
		case 7:
			st = StatusDown
		}
		s := &Sample{TargetID: target.ID, Ts: base.Add(time.Duration(i) * time.Minute), Status: st}
		if err := db.InsertSampleAndMetrics(ctx, s, map[string]float64{"latency_ms": float64(10 * (i + 1))}); err != nil {
			t.Fatal(err)
		}
	}

	for run := 0; run < 3; run++ {
		if err := db.RunRollup5m(ctx); err != nil {
			t.Fatal(err)
		}
		if err := db.RunRollup1h(ctx); err != nil {
			t.Fatal(err)
		}
	}

	rows, err := db.GetRollups1h(ctx, target.ID, nil, base.Add(-time.Hour), base.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Name != "latency_ms" {
		t.Fatalf("want one latency_ms 1h row (no _uptime leak), got %+v", rows)
	}
	if r := rows[0]; r.Count != 10 || r.Min != 10 || r.Max != 100 || r.Avg != 55 {
		t.Errorf("1h rollup after 3 runs: count=%d min=%v max=%v avg=%v, want 10/10/100/55", r.Count, r.Min, r.Max, r.Avg)
	}

	// Drop the raw samples so the 30d window must come from the rollup counts.
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM samples WHERE target_id=?`, target.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	up, err := db.GetUptime(ctx, target.ID, []time.Duration{24 * time.Hour, 30 * 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if up[0].Window != "24h" || up[1].Window != "30d" {
		t.Errorf("window labels: %q %q", up[0].Window, up[1].Window)
	}
	if up[1].Total != 10 || up[1].Up != 9 {
		t.Errorf("30d uptime from rollups: up=%d total=%d, want 9/10", up[1].Up, up[1].Total)
	}

	daily, err := db.GetDailyUptime(ctx, target.ID, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(daily) != 3 {
		t.Fatalf("want 3 days, got %d", len(daily))
	}
	var seen int
	for _, d := range daily {
		seen += d.Total
	}
	if seen != 10 {
		t.Errorf("daily totals sum to %d, want 10", seen)
	}
}

func TestGetTargetStats(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	owner, _ := db.GetOwnerBySlug(ctx, "internal")
	target := &Target{
		Slug: "stats-test", Name: "Stats Test", OwnerID: owner.ID, Type: "http",
		Tags: []string{}, IntervalS: 60, TimeoutS: 10,
		FailThreshold: 2, RecoverThreshold: 1, Enabled: true, State: StateUnknown,
	}
	if err := db.CreateTarget(ctx, target); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	add := func(ago time.Duration, st Status, lat float64) {
		s := &Sample{TargetID: target.ID, Ts: now.Add(-ago), Status: st, LatencyMs: &lat}
		if err := db.InsertSample(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	add(time.Minute, StatusUp, 100)
	add(2*time.Minute, StatusUp, 200)
	add(3*time.Minute, StatusDown, 10000) // down latency must not pollute the series
	add(3*24*time.Hour, StatusDown, 0)    // outside 24h, inside 30d

	stats, err := db.GetTargetStats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	st := stats[target.ID]
	if st == nil || st.Uptime24h == nil || st.Uptime30d == nil {
		t.Fatalf("missing stats: %+v", st)
	}
	if got := *st.Uptime24h; got < 66.6 || got > 66.7 {
		t.Errorf("uptime_24h = %v, want 66.67", got)
	}
	if got := *st.Uptime30d; got != 50 {
		t.Errorf("uptime_30d = %v, want 50", got)
	}
	if len(st.Latency24h) != 24 {
		t.Fatalf("latency_24h len %d", len(st.Latency24h))
	}
	last := st.Latency24h[23]
	if last == nil {
		// samples may straddle an hour boundary
		last = st.Latency24h[22]
	}
	if last == nil || *last > 200 {
		t.Errorf("latest hourly latency = %v, want <= 200 (down sample excluded)", last)
	}
}

// A slow read must not hold up other reads or writes: heartbeats used to time out while the
// rollup job was scanning, which raised false "has not reported" alerts.
func TestSlowReadDoesNotBlock(t *testing.T) {
	db := newTestDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	rows, err := db.DB().QueryContext(ctx, `SELECT id FROM owners`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if !rows.Next() { // keep the read open
		t.Fatal("expected a row")
	}

	if _, err := db.GetAPIKeyByHash(ctx, "x"); err != nil {
		t.Fatalf("read blocked: %v", err)
	}
	if err := db.CreateOwner(ctx, &Owner{Slug: "o", Name: "o", Kind: "customer"}); err != nil {
		t.Fatalf("write blocked: %v", err)
	}
	if o, err := db.GetOwnerBySlug(ctx, "o"); err != nil || o == nil {
		t.Fatalf("write not visible to readers: %v %v", o, err)
	}
}

// Periodic jobs and the dashboard overview must never scan a whole history table.
func TestHistoryQueriesUseIndex(t *testing.T) {
	db := newTestDB(t)
	for _, q := range []string{
		`SELECT * FROM ` + perTarget("samples", "ts >= 1"),
		`SELECT * FROM ` + perTarget("metrics", "ts >= 1"),
		`SELECT * FROM ` + perTarget("rollups_5m", "bucket_ts >= 1"),
		`SELECT * FROM ` + perTarget("rollups_1h", "name_id=1 AND bucket_ts >= 1"),
		deleteOld("samples", "ts"),
		deleteOld("metrics", "ts"),
		deleteOld("rollups_5m", "bucket_ts"),
		deleteOld("rollups_1h", "bucket_ts"),
	} {
		rows, err := db.DB().Query(`EXPLAIN QUERY PLAN ` + strings.ReplaceAll(q, "?", "1"))
		if err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		for rows.Next() {
			var id, parent, x int
			var detail string
			if err := rows.Scan(&id, &parent, &x, &detail); err != nil {
				t.Fatal(err)
			}
			for _, table := range []string{"samples", "metrics", "rollups_5m", "rollups_1h"} {
				if strings.HasPrefix(detail, "SCAN "+table) {
					t.Errorf("full scan: %s\n  %s", q, detail)
				}
			}
		}
		rows.Close()
	}
}

func TestRetentionKeepsRecent(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	tgt := &Target{Slug: "a", Name: "a", OwnerID: 1, Type: "http", Enabled: true, State: StateUnknown}
	if err := db.CreateTarget(ctx, tgt); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, ts := range []time.Time{now.Add(-48 * time.Hour), now} {
		if err := db.InsertSampleAndMetrics(ctx, &Sample{TargetID: tgt.ID, Ts: ts, Status: StatusUp}, map[string]float64{"m": 1}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.RunRetention(ctx, 24*time.Hour, 24*time.Hour, 24*time.Hour); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"samples", "metrics"} {
		var n int
		if err := db.DB().QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil || n != 1 {
			t.Errorf("%s: %d rows left (err %v), want 1", table, n, err)
		}
	}
}
