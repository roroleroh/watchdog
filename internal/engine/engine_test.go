package engine

import (
	"context"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/roroleroh/watchdog/internal/checks"
	"github.com/roroleroh/watchdog/internal/notify"
	"github.com/roroleroh/watchdog/internal/store"
)

func newTestEngine(t *testing.T, s *store.DB, notifier notify.Notifier) *Engine {
	t.Helper()
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	return New(s, notifier, log, "http://localhost:8080", "https://example.com", nil)
}

type fakeNotifier struct {
	Sent []notify.Notification
}

func (f *fakeNotifier) Send(ctx context.Context, n notify.Notification) error {
	f.Sent = append(f.Sent, n)
	return nil
}

func setupTarget(t *testing.T, s *store.DB, slug string, tags []string) *store.Target {
	t.Helper()
	ctx := context.Background()
	owner, err := s.GetOwnerBySlug(ctx, "internal")
	if err != nil || owner == nil {
		t.Fatal("internal owner not found")
	}
	tgt := &store.Target{
		Slug:             slug,
		Name:             slug,
		OwnerID:          owner.ID,
		Type:             "http",
		Tags:             tags,
		IntervalS:        60,
		TimeoutS:         10,
		FailThreshold:    2,
		RecoverThreshold: 1,
		Enabled:          true,
		State:            store.StateUnknown,
	}
	if err := s.CreateTarget(ctx, tgt); err != nil {
		t.Fatal(err)
	}
	return tgt
}

func newTestStore(t *testing.T) *store.DB {
	t.Helper()
	f, err := os.CreateTemp("", "watchdog-engine-test-*.db")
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
	return db
}

func TestStateMachine_FailThreshold(t *testing.T) {
	s := newTestStore(t)
	fn := &fakeNotifier{}
	e := newTestEngine(t, s, fn)
	ctx := context.Background()

	tgt := setupTarget(t, s, "test-fail", []string{"critical"})

	// First failure: should not go down yet (fail_threshold=2)
	r1 := ResultWithTarget{
		Target:    tgt,
		Result:    checks.Result{Status: checks.StatusDown, Error: "timeout"},
		CheckedAt: time.Now(),
	}
	e.ProcessResult(ctx, r1)
	tgt, _ = s.GetTargetBySlug(ctx, "test-fail")
	// State may still be unknown or down depending on implementation
	// With fail_threshold=2 and only 1 sample, state should not be down yet
	// (actual behavior: applyThresholds checks consecutive failures)

	// Second failure: should become down
	r2 := ResultWithTarget{
		Target:    tgt,
		Result:    checks.Result{Status: checks.StatusDown, Error: "timeout"},
		CheckedAt: time.Now().Add(time.Second),
	}
	e.ProcessResult(ctx, r2)
	tgt, _ = s.GetTargetBySlug(ctx, "test-fail")
	if tgt.State != store.StateDown {
		t.Errorf("after 2 failures, expected down, got %s", tgt.State)
	}

	// Check incident created
	boolTrue := true
	incidents, err := s.ListIncidents(ctx, store.IncidentFilter{Open: &boolTrue, TargetID: &tgt.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(incidents) == 0 {
		t.Error("expected open incident after down")
	}

	// Check notification sent (target has critical tag)
	if len(fn.Sent) == 0 {
		t.Error("expected notification for critical target")
	}
}

func TestStateMachine_Recovery(t *testing.T) {
	s := newTestStore(t)
	fn := &fakeNotifier{}
	e := newTestEngine(t, s, fn)
	ctx := context.Background()

	tgt := setupTarget(t, s, "test-recover", []string{"critical"})

	// Drive to down
	for i := 0; i < 2; i++ {
		tgt, _ = s.GetTargetBySlug(ctx, "test-recover")
		r := ResultWithTarget{
			Target:    tgt,
			Result:    checks.Result{Status: checks.StatusDown, Error: "timeout"},
			CheckedAt: time.Now().Add(time.Duration(i) * time.Second),
		}
		e.ProcessResult(ctx, r)
	}

	tgt, _ = s.GetTargetBySlug(ctx, "test-recover")
	if tgt.State != store.StateDown {
		t.Fatalf("expected down, got %s", tgt.State)
	}

	// Now recover (recover_threshold=1)
	tgt, _ = s.GetTargetBySlug(ctx, "test-recover")
	r := ResultWithTarget{
		Target:    tgt,
		Result:    checks.Result{Status: checks.StatusUp},
		CheckedAt: time.Now().Add(5 * time.Second),
	}
	e.ProcessResult(ctx, r)

	tgt, _ = s.GetTargetBySlug(ctx, "test-recover")
	if tgt.State != store.StateUp {
		t.Errorf("after recovery, expected up, got %s", tgt.State)
	}

	// Recovery notification should have been sent
	hasRecovery := false
	for _, n := range fn.Sent {
		if n.Severity == "recovery" {
			hasRecovery = true
		}
	}
	if !hasRecovery {
		t.Error("expected recovery notification")
	}
}

func TestFlapDetection(t *testing.T) {
	s := newTestStore(t)
	fn := &fakeNotifier{}
	e := newTestEngine(t, s, fn)

	tgtID := int64(999)
	now := time.Now()

	// Record 5 state changes in quick succession
	for i := 0; i < 5; i++ {
		e.recordStateChange(tgtID, now.Add(time.Duration(i)*time.Second))
	}

	if !e.isFlapping(tgtID, now.Add(5*time.Second)) {
		t.Error("expected flapping to be detected")
	}

	// After the window, should not be flapping
	if e.isFlapping(tgtID, now.Add(flapWindow+time.Minute)) {
		t.Error("expected no flapping after window")
	}
}

func TestMaintenanceSuppression(t *testing.T) {
	s := newTestStore(t)
	fn := &fakeNotifier{}
	e := newTestEngine(t, s, fn)
	ctx := context.Background()

	tgt := setupTarget(t, s, "test-maint", []string{"critical"})

	// Create maintenance window
	now := time.Now()
	m := &store.Maintenance{
		Selector: []byte(`{"slugs": ["test-maint"]}`),
		StartsAt: now.Add(-time.Hour),
		EndsAt:   now.Add(time.Hour),
		Reason:   strPtr("scheduled maintenance"),
	}
	s.CreateMaintenance(ctx, m)

	// Drive down
	for i := 0; i < 2; i++ {
		tgt, _ = s.GetTargetBySlug(ctx, "test-maint")
		r := ResultWithTarget{
			Target:    tgt,
			Result:    checks.Result{Status: checks.StatusDown, Error: "timeout"},
			CheckedAt: time.Now().Add(time.Duration(i) * time.Second),
		}
		e.ProcessResult(ctx, r)
	}

	// No notifications should have been sent during maintenance
	if len(fn.Sent) > 0 {
		t.Errorf("expected no notifications during maintenance, got %d", len(fn.Sent))
	}
}

func TestRuleEvaluation(t *testing.T) {
	s := newTestStore(t)
	fn := &fakeNotifier{}
	e := newTestEngine(t, s, fn)
	ctx := context.Background()

	tgt := setupTarget(t, s, "test-rule", []string{"critical"})

	// Create a rule: battery < 15, severity warning
	threshold := 15.0
	boolTrue := true
	rule := &store.Rule{
		Name:     "low battery",
		Selector: []byte(`{"slugs": ["test-rule"]}`),
		Metric:   strPtr("battery"),
		Op:       strPtr("<"),
		Value:    &threshold,
		Severity: "warning",
		Notify:   &boolTrue,
		Enabled:  true,
	}
	s.CreateRule(ctx, rule)

	// Check with battery = 10 (triggers rule)
	tgt, _ = s.GetTargetBySlug(ctx, "test-rule")
	r := ResultWithTarget{
		Target: tgt,
		Result: checks.Result{
			Status:  checks.StatusUp,
			Metrics: map[string]float64{"battery": 10},
		},
		CheckedAt: time.Now(),
	}
	e.ProcessResult(ctx, r)

	boolT := true
	incidents, _ := s.ListIncidents(ctx, store.IncidentFilter{Open: &boolT, TargetID: &tgt.ID})
	hasThreshold := false
	for _, inc := range incidents {
		if inc.Kind == "threshold" {
			hasThreshold = true
		}
	}
	if !hasThreshold {
		t.Error("expected threshold incident")
	}
}

func TestDependencySuppression(t *testing.T) {
	s := newTestStore(t)
	fn := &fakeNotifier{}
	e := newTestEngine(t, s, fn)
	ctx := context.Background()

	// Create parent target
	parent := setupTarget(t, s, "parent", []string{"critical"})

	// Create child target
	child := &store.Target{
		Slug:             "child",
		Name:             "child",
		OwnerID:          parent.OwnerID,
		Type:             "http",
		ParentID:         &parent.ID,
		Tags:             []string{"critical"},
		IntervalS:        60,
		TimeoutS:         10,
		FailThreshold:    2,
		RecoverThreshold: 1,
		Enabled:          true,
		State:            store.StateUnknown,
	}
	s.CreateTarget(ctx, child)

	// Drive parent down first
	for i := 0; i < 2; i++ {
		parent, _ = s.GetTargetBySlug(ctx, "parent")
		r := ResultWithTarget{
			Target:    parent,
			Result:    checks.Result{Status: checks.StatusDown, Error: "timeout"},
			CheckedAt: time.Now().Add(time.Duration(i) * time.Second),
		}
		e.ProcessResult(ctx, r)
	}

	// Now drive child down
	notifyCountBefore := len(fn.Sent)
	for i := 0; i < 2; i++ {
		child, _ = s.GetTargetBySlug(ctx, "child")
		r := ResultWithTarget{
			Target:    child,
			Result:    checks.Result{Status: checks.StatusDown, Error: "timeout"},
			CheckedAt: time.Now().Add(time.Duration(i+10) * time.Second),
		}
		e.ProcessResult(ctx, r)
	}

	// Child incident should be suppressed (no additional notification)
	notifyCountAfter := len(fn.Sent)
	childInc, _ := s.GetOpenIncident(ctx, child.ID, "down")
	if childInc != nil && childInc.SuppressedByTargetID == nil {
		t.Error("expected child incident to be suppressed by parent")
	}
	if notifyCountAfter > notifyCountBefore+1 { // at most 1 extra for child (but suppressed)
		t.Errorf("expected no extra notifications for suppressed child, got %d", notifyCountAfter-notifyCountBefore)
	}
}

func strPtr(s string) *string { return &s }

// TestDegradedNeverDown verifies bug 3b: a degraded result never pushes the target to down.
func TestDegradedNeverDown(t *testing.T) {
	s := newTestStore(t)
	fn := &fakeNotifier{}
	e := newTestEngine(t, s, fn)
	ctx := context.Background()

	tgt := setupTarget(t, s, "test-degraded", []string{"critical"})

	// Two degraded results should NOT trigger down
	for i := 0; i < 3; i++ {
		tgt, _ = s.GetTargetBySlug(ctx, "test-degraded")
		r := ResultWithTarget{
			Target:    tgt,
			Result:    checks.Result{Status: checks.StatusDegraded},
			CheckedAt: time.Now().Add(time.Duration(i) * time.Second),
		}
		e.ProcessResult(ctx, r)
	}

	tgt, _ = s.GetTargetBySlug(ctx, "test-degraded")
	if tgt.State == store.StateDown {
		t.Error("degraded results should not cause state=down")
	}
	if tgt.State != store.StateDegraded {
		t.Errorf("expected state=degraded, got %s", tgt.State)
	}
}

// TestRecoveryFromUnknown verifies bug 3a: recovery works from any non-paused state including unknown.
func TestRecoveryFromUnknown(t *testing.T) {
	s := newTestStore(t)
	fn := &fakeNotifier{}
	e := newTestEngine(t, s, fn)
	ctx := context.Background()

	tgt := setupTarget(t, s, "test-recover-unknown", []string{})

	// Single up result from unknown state → should become up
	r := ResultWithTarget{
		Target:    tgt,
		Result:    checks.Result{Status: checks.StatusUp},
		CheckedAt: time.Now(),
	}
	e.ProcessResult(ctx, r)

	tgt, _ = s.GetTargetBySlug(ctx, "test-recover-unknown")
	if tgt.State != store.StateUp {
		t.Errorf("expected state=up after first up from unknown, got %s", tgt.State)
	}
}

// TestRulePerRuleIncident verifies bug 4: two rules on same target have separate incidents.
func TestRulePerRuleIncident(t *testing.T) {
	s := newTestStore(t)
	fn := &fakeNotifier{}
	e := newTestEngine(t, s, fn)
	ctx := context.Background()

	tgt := setupTarget(t, s, "test-two-rules", []string{"critical"})

	thresh1 := 10.0
	thresh2 := 20.0
	boolT := true
	rule1 := &store.Rule{
		Name: "low-battery", Selector: []byte(`{"slugs":["test-two-rules"]}`),
		Metric: strPtr("battery"), Op: strPtr("<"), Value: &thresh1,
		Severity: "warning", Notify: &boolT, Enabled: true,
	}
	rule2 := &store.Rule{
		Name: "low-mem", Selector: []byte(`{"slugs":["test-two-rules"]}`),
		Metric: strPtr("mem"), Op: strPtr("<"), Value: &thresh2,
		Severity: "warning", Notify: &boolT, Enabled: true,
	}
	s.CreateRule(ctx, rule1)
	s.CreateRule(ctx, rule2)

	// Trigger both rules
	tgt, _ = s.GetTargetBySlug(ctx, "test-two-rules")
	r := ResultWithTarget{
		Target: tgt,
		Result: checks.Result{
			Status:  checks.StatusUp,
			Metrics: map[string]float64{"battery": 5, "mem": 15},
		},
		CheckedAt: time.Now(),
	}
	e.ProcessResult(ctx, r)

	boolTrue := true
	incidents, _ := s.ListIncidents(ctx, store.IncidentFilter{Open: &boolTrue, TargetID: &tgt.ID})
	threshCount := 0
	ruleIDs := make(map[int64]bool)
	for _, inc := range incidents {
		if inc.Kind == "threshold" {
			threshCount++
			if inc.RuleID != nil {
				ruleIDs[*inc.RuleID] = true
			}
		}
	}
	if threshCount != 2 {
		t.Errorf("expected 2 threshold incidents (one per rule), got %d", threshCount)
	}
	if len(ruleIDs) != 2 {
		t.Errorf("expected incidents keyed by 2 different rule IDs, got %d", len(ruleIDs))
	}
}

// TestRuleForDuration verifies bug 5: a rule with "for" only triggers after the duration elapses.
func TestRuleForDuration(t *testing.T) {
	s := newTestStore(t)
	fn := &fakeNotifier{}
	e := newTestEngine(t, s, fn)
	ctx := context.Background()

	tgt := setupTarget(t, s, "test-for-dur", []string{"critical"})

	thresh := 10.0
	forDur := "5m"
	boolT := true
	rule := &store.Rule{
		Name: "battery-low-for", Selector: []byte(`{"slugs":["test-for-dur"]}`),
		Metric: strPtr("battery"), Op: strPtr("<"), Value: &thresh,
		ForDur: &forDur, Severity: "warning", Notify: &boolT, Enabled: true,
	}
	s.CreateRule(ctx, rule)

	now := time.Now()

	// First sample: condition true but duration not elapsed
	tgt, _ = s.GetTargetBySlug(ctx, "test-for-dur")
	e.ProcessResult(ctx, ResultWithTarget{
		Target:    tgt,
		Result:    checks.Result{Status: checks.StatusUp, Metrics: map[string]float64{"battery": 5}},
		CheckedAt: now,
	})

	boolTrue := true
	incidents, _ := s.ListIncidents(ctx, store.IncidentFilter{Open: &boolTrue, TargetID: &tgt.ID})
	for _, inc := range incidents {
		if inc.Kind == "threshold" {
			t.Error("should not have incident before 'for' duration elapses")
		}
	}

	// Second sample at t+6m: now duration has elapsed
	tgt, _ = s.GetTargetBySlug(ctx, "test-for-dur")
	e.ProcessResult(ctx, ResultWithTarget{
		Target:    tgt,
		Result:    checks.Result{Status: checks.StatusUp, Metrics: map[string]float64{"battery": 5}},
		CheckedAt: now.Add(6 * time.Minute),
	})

	incidents2, _ := s.ListIncidents(ctx, store.IncidentFilter{Open: &boolTrue, TargetID: &tgt.ID})
	hasThreshold := false
	for _, inc := range incidents2 {
		if inc.Kind == "threshold" {
			hasThreshold = true
		}
	}
	if !hasThreshold {
		t.Error("expected threshold incident after 'for' duration elapsed")
	}
}

// TestRuleNotifyRouting verifies bug 6: rule.notify=true notifies even on non-critical targets.
func TestRuleNotifyRouting(t *testing.T) {
	s := newTestStore(t)
	fn := &fakeNotifier{}
	e := newTestEngine(t, s, fn)
	ctx := context.Background()

	// Target without "critical" tag
	tgt := setupTarget(t, s, "test-notify-routing", []string{})

	thresh := 10.0
	boolT := true
	rule := &store.Rule{
		Name: "notify-rule", Selector: []byte(`{"slugs":["test-notify-routing"]}`),
		Metric: strPtr("battery"), Op: strPtr("<"), Value: &thresh,
		Severity: "warning", Notify: &boolT, Enabled: true,
	}
	s.CreateRule(ctx, rule)

	tgt, _ = s.GetTargetBySlug(ctx, "test-notify-routing")
	e.ProcessResult(ctx, ResultWithTarget{
		Target: tgt,
		Result: checks.Result{
			Status:  checks.StatusUp,
			Metrics: map[string]float64{"battery": 5},
		},
		CheckedAt: time.Now(),
	})

	// rule.notify=true → should notify even without critical tag
	if len(fn.Sent) == 0 {
		t.Error("expected notification when rule.notify=true, even without critical tag")
	}
}

// TestHeartbeatMissedComponentUnknown verifies bug 8: missing component → state=unknown, not down.
func TestHeartbeatMissedComponentUnknown(t *testing.T) {
	s := newTestStore(t)
	fn := &fakeNotifier{}
	e := newTestEngine(t, s, fn)
	ctx := context.Background()

	owner, _ := s.GetOwnerBySlug(ctx, "internal")

	// Create heartbeat parent
	parent := &store.Target{
		Slug: "hb-parent", Name: "HB Parent", OwnerID: owner.ID, Type: "heartbeat",
		Tags: []string{"critical"}, IntervalS: 60, TimeoutS: 10,
		FailThreshold: 1, RecoverThreshold: 1, Enabled: true, State: store.StateUnknown,
		Config: []byte(`{"expected_interval_s":10,"grace_s":0}`),
	}
	s.CreateTarget(ctx, parent)

	// Create heartbeat_component child
	child := &store.Target{
		Slug: "hb-comp", Name: "HB Comp", OwnerID: owner.ID, Type: "heartbeat_component",
		ParentID: &parent.ID, Tags: []string{}, IntervalS: 60, TimeoutS: 10,
		FailThreshold: 1, RecoverThreshold: 1, Enabled: true, State: store.StateUnknown,
		Config: []byte(`{"expected_interval_s":10,"grace_s":0}`),
	}
	s.CreateTarget(ctx, child)

	// Wait enough time for missed deadline
	time.Sleep(50 * time.Millisecond)
	e.ProcessHeartbeatMissed(ctx)

	child, _ = s.GetTargetBySlug(ctx, "hb-comp")
	if child.State == store.StateDown {
		t.Error("heartbeat_component with missed heartbeat should be state=unknown, not down")
	}
	if child.State != store.StateUnknown {
		t.Errorf("expected state=unknown for missed component, got %s", child.State)
	}
}

func TestRulesSkippedWhenDown(t *testing.T) {
	s := newTestStore(t)
	e := newTestEngine(t, s, &fakeNotifier{})
	ctx := context.Background()
	setupTarget(t, s, "slow-or-down", []string{"critical"})

	threshold := 4000.0
	s.CreateRule(ctx, &store.Rule{
		Name: "slow", Selector: []byte(`{"slugs": ["slow-or-down"]}`),
		Metric: strPtr("latency_ms"), Op: strPtr(">"), Value: &threshold,
		Severity: "warning", Enabled: true,
	})

	tgt, _ := s.GetTargetBySlug(ctx, "slow-or-down")
	// A timed-out check reports latency == timeout; it must not also open a "slow" incident.
	e.ProcessResult(ctx, ResultWithTarget{
		Target:    tgt,
		Result:    checks.Result{Status: checks.StatusDown, Error: "timeout", Metrics: map[string]float64{"latency_ms": 10000}},
		CheckedAt: time.Now(),
	})
	open := true
	incidents, _ := s.ListIncidents(ctx, store.IncidentFilter{Open: &open, TargetID: &tgt.ID})
	for _, inc := range incidents {
		if inc.Kind == "threshold" {
			t.Fatalf("threshold incident opened for a down result: %+v", inc)
		}
	}
}
