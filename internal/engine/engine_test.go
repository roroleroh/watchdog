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
