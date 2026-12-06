// Package engine implements the state machine, rules evaluation, incident management,
// suppression, and notification routing.
package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/roroleroh/watchdog/internal/checks"
	"github.com/roroleroh/watchdog/internal/notify"
	"github.com/roroleroh/watchdog/internal/store"
)

const (
	flapWindow    = 15 * time.Minute
	flapThreshold = 5 // state changes in flapWindow → degraded/flapping
)

// ResultWithTarget pairs a check result with its target.
type ResultWithTarget struct {
	Target    *store.Target
	Result    checks.Result
	CheckedAt time.Time
}

// EventBroadcaster allows the engine to push SSE events.
type EventBroadcaster interface {
	Broadcast(ev *store.Event)
}

// Engine processes check results, drives the state machine, evaluates rules,
// manages incidents, and routes notifications.
type Engine struct {
	store     *store.DB
	notifier  notify.Notifier
	log       *slog.Logger
	apiBase   string
	dashURL   string
	broadcast EventBroadcaster

	mu sync.Mutex
	// stateHistory tracks recent state transitions per target for flap detection
	stateHistory map[int64][]time.Time
}

// New creates a new Engine.
func New(s *store.DB, n notify.Notifier, log *slog.Logger, apiBase, dashURL string, bc EventBroadcaster) *Engine {
	return &Engine{
		store:        s,
		notifier:     n,
		log:          log,
		apiBase:      apiBase,
		dashURL:      dashURL,
		broadcast:    bc,
		stateHistory: make(map[int64][]time.Time),
	}
}

// ProcessResult processes a single check result, updating state and firing incidents.
func (e *Engine) ProcessResult(ctx context.Context, r ResultWithTarget) error {
	t := r.Target

	// Convert result status to store status
	newStatus := store.Status(r.Result.Status)
	now := r.CheckedAt

	// Store the sample
	var latMs *float64
	if r.Result.Latency > 0 {
		v := float64(r.Result.Latency.Milliseconds())
		latMs = &v
	}
	var errStr *string
	if r.Result.Error != "" {
		errStr = &r.Result.Error
	}
	sample := &store.Sample{
		TargetID:  t.ID,
		Ts:        now,
		Status:    newStatus,
		LatencyMs: latMs,
		Error:     errStr,
	}
	if err := e.store.InsertSample(ctx, sample); err != nil {
		e.log.Error("insert sample", "target", t.Slug, "err", err)
	}

	// Store metrics
	if len(r.Result.Metrics) > 0 {
		if err := e.store.InsertMetrics(ctx, t.ID, now, r.Result.Metrics); err != nil {
			e.log.Error("insert metrics", "target", t.Slug, "err", err)
		}
	}

	// Ensure Info map is initialized
	if r.Result.Info == nil {
		r.Result.Info = make(map[string]any)
	}

	// Update info on target if any non-numeric facts
	if len(r.Result.Info) > 0 {
		infoJSON, _ := json.Marshal(r.Result.Info)
		t.Info = json.RawMessage(infoJSON)
	}

	// Store last_result
	lastResult, _ := json.Marshal(r.Result)
	t.LastResult = json.RawMessage(lastResult)
	t.LastCheckAt = &now

	// Apply fail/recover thresholds
	prevState := t.State
	newState := e.applyThresholds(ctx, t, newStatus, now)

	// Flap detection
	if newState != prevState && prevState != store.StateUnknown && prevState != store.StatePaused {
		e.recordStateChange(t.ID, now)
		if e.isFlapping(t.ID, now) {
			newState = store.StateDegraded
			// Mark flapping in the result info
			r.Result.Info["flapping"] = true
		}
	}

	if newState != prevState {
		t.State = newState
		t.StateSince = &now
	}

	if err := e.store.UpdateTarget(ctx, t); err != nil {
		e.log.Error("update target", "target", t.Slug, "err", err)
	}

	// Emit state_change event
	if newState != prevState {
		e.emitEvent(ctx, "state_change", t.ID, map[string]any{
			"from": string(prevState),
			"to":   string(newState),
			"ts":   now.Unix(),
		})
	}

	// Manage "down" incident
	if err := e.manageDownIncident(ctx, t, newState, prevState, now); err != nil {
		e.log.Error("manage down incident", "target", t.Slug, "err", err)
	}

	// Evaluate rules
	if err := e.evaluateRules(ctx, t, r, now); err != nil {
		e.log.Error("evaluate rules", "target", t.Slug, "err", err)
	}

	// Cert expiry check (built-in)
	if err := e.checkCertExpiry(ctx, t, r.Result.Metrics, now); err != nil {
		e.log.Error("check cert expiry", "target", t.Slug, "err", err)
	}

	return nil
}

// applyThresholds applies fail/recover thresholds to determine the new state.
// It reads recent samples to count consecutive failures or successes.
func (e *Engine) applyThresholds(ctx context.Context, t *store.Target, status store.Status, now time.Time) store.TargetState {
	if t.State == store.StatePaused {
		return store.StatePaused
	}

	// Get last N samples to count consecutive results
	maxN := t.FailThreshold
	if t.RecoverThreshold > maxN {
		maxN = t.RecoverThreshold
	}
	maxN++ // include current

	samples, err := e.store.GetSamples(ctx, t.ID,
		now.Add(-time.Duration(maxN*t.IntervalS*2)*time.Second), now)
	if err != nil || len(samples) == 0 {
		return statusToState(status)
	}

	// Count consecutive from the end
	consecutiveDown := 0
	consecutiveUp := 0
	for i := len(samples) - 1; i >= 0; i-- {
		s := samples[i]
		if s.Status == store.StatusDown || s.Status == store.StatusDegraded {
			if consecutiveUp > 0 {
				break
			}
			consecutiveDown++
		} else if s.Status == store.StatusUp {
			if consecutiveDown > 0 {
				break
			}
			consecutiveUp++
		}
	}

	currentState := t.State
	switch {
	case consecutiveDown >= t.FailThreshold:
		return store.StateDown
	case consecutiveUp >= t.RecoverThreshold && (currentState == store.StateDown || currentState == store.StateDegraded):
		return store.StateUp
	case status == store.StatusDegraded:
		return store.StateDegraded
	default:
		return currentState
	}
}

func statusToState(s store.Status) store.TargetState {
	switch s {
	case store.StatusUp:
		return store.StateUp
	case store.StatusDown:
		return store.StateDown
	case store.StatusDegraded:
		return store.StateDegraded
	default:
		return store.StateUnknown
	}
}

func (e *Engine) recordStateChange(targetID int64, ts time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	hist := e.stateHistory[targetID]
	hist = append(hist, ts)
	// Trim old entries
	cutoff := ts.Add(-flapWindow)
	start := 0
	for start < len(hist) && hist[start].Before(cutoff) {
		start++
	}
	e.stateHistory[targetID] = hist[start:]
}

func (e *Engine) isFlapping(targetID int64, ts time.Time) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	hist := e.stateHistory[targetID]
	cutoff := ts.Add(-flapWindow)
	count := 0
	for _, t := range hist {
		if !t.Before(cutoff) {
			count++
		}
	}
	return count >= flapThreshold
}

func (e *Engine) manageDownIncident(ctx context.Context, t *store.Target, newState, prevState store.TargetState, now time.Time) error {
	isDown := newState == store.StateDown
	wasDown := prevState == store.StateDown

	if isDown && !wasDown {
		// Open a new incident
		inc, err := e.store.GetOpenIncident(ctx, t.ID, "down")
		if err != nil {
			return err
		}
		if inc != nil {
			return nil // already open
		}

		ackTok, _ := randomToken()
		msg := fmt.Sprintf("%s is down", t.Name)
		inc = &store.Incident{
			TargetID: t.ID, Kind: "down", Severity: "critical",
			OpenedAt: now, Message: msg, AckToken: &ackTok,
		}

		// Dependency suppression
		if suppressedBy := e.findSuppressor(ctx, t); suppressedBy != nil {
			inc.SuppressedByTargetID = &suppressedBy.ID
		}

		if err := e.store.CreateIncident(ctx, inc); err != nil {
			return err
		}

		e.emitEvent(ctx, "incident_open", t.ID, map[string]any{
			"incident_id": inc.ID, "kind": "down", "severity": "critical",
		})

		// Notify if appropriate
		if e.shouldNotify(ctx, t, inc, now) {
			e.sendIncidentNotification(ctx, t, inc, "down", now)
		}
	} else if !isDown && wasDown {
		// Close the open incident
		inc, err := e.store.GetOpenIncident(ctx, t.ID, "down")
		if err != nil || inc == nil {
			return err
		}
		if err := e.store.CloseIncident(ctx, inc.ID, now); err != nil {
			return err
		}
		e.emitEvent(ctx, "incident_close", t.ID, map[string]any{
			"incident_id": inc.ID, "kind": "down",
		})

		// Recovery notification
		if inc.Notified {
			e.sendRecoveryNotification(ctx, t, inc, now)
		}
	}

	return nil
}

// findSuppressor checks if any ancestor target is down.
func (e *Engine) findSuppressor(ctx context.Context, t *store.Target) *store.Target {
	parentID := t.ParentID
	for parentID != nil {
		parent, err := e.store.GetTarget(ctx, *parentID)
		if err != nil || parent == nil {
			return nil
		}
		if parent.State == store.StateDown {
			return parent
		}
		// Check if parent has open heartbeat_missed incident
		inc, _ := e.store.GetOpenIncident(ctx, parent.ID, "heartbeat_missed")
		if inc != nil {
			return parent
		}
		parentID = parent.ParentID
	}
	return nil
}

func (e *Engine) shouldNotify(ctx context.Context, t *store.Target, inc *store.Incident, now time.Time) bool {
	if inc.SuppressedByTargetID != nil {
		return false
	}
	// Check maintenance windows
	windows, err := e.store.ActiveMaintenance(ctx, now)
	if err == nil {
		for _, w := range windows {
			if maintenanceMatchesTarget(w, t) {
				return false
			}
		}
	}
	// notify if target has critical tag
	return t.HasTag("critical")
}

func (e *Engine) sendIncidentNotification(ctx context.Context, t *store.Target, inc *store.Incident, kind string, now time.Time) {
	if e.notifier == nil {
		return
	}

	ackURL := ""
	if inc.AckToken != nil {
		ackURL = e.apiBase + "/api/v1/incidents/" + strconv.FormatInt(inc.ID, 10) + "/ack?token=" + *inc.AckToken
	}

	title := fmt.Sprintf("DOWN · %s", t.Slug)
	body := inc.Message
	if inc.SuppressedByTargetID != nil {
		return // suppressed
	}

	n := notify.Notification{
		Title:      title,
		Body:       body,
		Priority:   5,
		Tags:       []string{"rotating_light"},
		ClickURL:   e.dashURL + "/targets/" + t.Slug,
		AckURL:     ackURL,
		IncidentID: inc.ID,
		Severity:   inc.Severity,
	}

	if err := e.notifier.Send(ctx, n); err != nil {
		e.log.Error("send notification", "incident", inc.ID, "err", err)
		e.emitEvent(ctx, "notify_error", &t.ID, map[string]any{"incident_id": inc.ID, "err": err.Error()})
		return
	}

	e.store.UpdateIncidentNotified(ctx, inc.ID, true, now) //nolint:errcheck
	inc.Notified = true
	inc.LastNotifiedAt = &now
}

func (e *Engine) sendRecoveryNotification(ctx context.Context, t *store.Target, inc *store.Incident, now time.Time) {
	if e.notifier == nil {
		return
	}

	dur := now.Sub(inc.OpenedAt).Round(time.Second)
	title := fmt.Sprintf("RECOVERY · %s", t.Slug)
	body := fmt.Sprintf("%s recovered after %s", t.Name, dur)

	n := notify.Notification{
		Title:      title,
		Body:       body,
		Priority:   3,
		Tags:       []string{"white_check_mark"},
		ClickURL:   e.dashURL + "/targets/" + t.Slug,
		IncidentID: inc.ID,
		Severity:   "recovery",
	}

	if err := e.notifier.Send(ctx, n); err != nil {
		e.log.Error("send recovery notification", "incident", inc.ID, "err", err)
	}
}

func (e *Engine) checkCertExpiry(ctx context.Context, t *store.Target, metrics map[string]float64, now time.Time) error {
	daysLeft, ok := metrics["cert_days_left"]
	if !ok {
		return nil
	}

	var severity string
	var kind = "cert"
	switch {
	case daysLeft <= 3:
		severity = "critical"
	case daysLeft <= 14:
		severity = "warning"
	default:
		// Close any open cert incident
		inc, err := e.store.GetOpenIncident(ctx, t.ID, kind)
		if err != nil || inc == nil {
			return err
		}
		if err := e.store.CloseIncident(ctx, inc.ID, now); err != nil {
			return err
		}
		if inc.Notified {
			e.sendRecoveryNotification(ctx, t, inc, now)
		}
		return nil
	}

	// Check if incident already open
	inc, err := e.store.GetOpenIncident(ctx, t.ID, kind)
	if err != nil {
		return err
	}
	if inc != nil && inc.Severity == severity {
		return nil // already open with same severity
	}
	if inc != nil {
		e.store.CloseIncident(ctx, inc.ID, now) //nolint:errcheck
	}

	ackTok, _ := randomToken()
	msg := fmt.Sprintf("TLS certificate expires in %.0f days (%.0f days)", daysLeft, daysLeft)
	newInc := &store.Incident{
		TargetID: t.ID, Kind: kind, Severity: severity,
		OpenedAt: now, Message: msg, AckToken: &ackTok,
	}
	if err := e.store.CreateIncident(ctx, newInc); err != nil {
		return err
	}
	e.emitEvent(ctx, "incident_open", t.ID, map[string]any{
		"incident_id": newInc.ID, "kind": kind, "severity": severity,
	})
	if t.HasTag("critical") {
		e.sendIncidentNotification(ctx, t, newInc, kind, now)
	}
	return nil
}

// RuleSelector defines which targets a rule applies to.
type RuleSelector struct {
	TargetIDs []int64  `json:"target_ids"`
	Slugs     []string `json:"slugs"`
	TagsAll   []string `json:"tags_all"`
	Types     []string `json:"types"`
	Owners    []string `json:"owners"`
}

// evaluateRules evaluates all enabled rules against the current target's result.
func (e *Engine) evaluateRules(ctx context.Context, t *store.Target, r ResultWithTarget, now time.Time) error {
	rules, err := e.store.ListRules(ctx)
	if err != nil {
		return err
	}

	owners, _ := e.store.ListOwners(ctx)
	ownerSlugMap := make(map[int64]string)
	for _, o := range owners {
		ownerSlugMap[o.ID] = o.Slug
	}

	for _, rule := range rules {
		if !rule.Enabled {
			continue
		}
		if !e.ruleMatchesTarget(rule, t, ownerSlugMap) {
			continue
		}
		if rule.Metric == nil || rule.Op == nil {
			continue
		}
		if err := e.evaluateRule(ctx, rule, t, r, now); err != nil {
			e.log.Error("evaluate rule", "rule", rule.ID, "target", t.Slug, "err", err)
		}
	}
	return nil
}

func (e *Engine) ruleMatchesTarget(rule *store.Rule, t *store.Target, ownerSlugs map[int64]string) bool {
	var sel RuleSelector
	if len(rule.Selector) > 0 {
		json.Unmarshal(rule.Selector, &sel) //nolint:errcheck
	}

	// If no selectors, matches all
	if len(sel.TargetIDs) == 0 && len(sel.Slugs) == 0 && len(sel.TagsAll) == 0 &&
		len(sel.Types) == 0 && len(sel.Owners) == 0 {
		return true
	}

	for _, id := range sel.TargetIDs {
		if id == t.ID {
			return true
		}
	}
	for _, slug := range sel.Slugs {
		if slug == t.Slug {
			return true
		}
	}
	if len(sel.TagsAll) > 0 {
		allMatch := true
		for _, tag := range sel.TagsAll {
			if !t.HasTag(tag) {
				allMatch = false
				break
			}
		}
		if allMatch {
			return true
		}
	}
	for _, typ := range sel.Types {
		if typ == t.Type {
			return true
		}
	}
	ownerSlug := ownerSlugs[t.OwnerID]
	for _, owner := range sel.Owners {
		if owner == ownerSlug {
			return true
		}
	}
	return false
}

func (e *Engine) evaluateRule(ctx context.Context, rule *store.Rule, t *store.Target, r ResultWithTarget, now time.Time) error {
	metric := *rule.Metric
	op := *rule.Op

	var metricVal float64
	var metricPresent bool

	if op == "absent" {
		// Check if metric has been absent for the duration
		if rule.ForDur != nil {
			dur, err := time.ParseDuration(*rule.ForDur)
			if err != nil {
				return err
			}
			rows, err := e.store.GetMetrics(ctx, t.ID, []string{metric}, now.Add(-dur), now)
			if err != nil {
				return err
			}
			metricPresent = len(rows) > 0
		}
	} else {
		metricVal, metricPresent = r.Result.Metrics[metric]
		if !metricPresent {
			return nil // metric not in result, skip
		}
	}

	// Evaluate condition
	triggered := false
	switch op {
	case "<":
		triggered = metricPresent && rule.Value != nil && metricVal < *rule.Value
	case "<=":
		triggered = metricPresent && rule.Value != nil && metricVal <= *rule.Value
	case ">":
		triggered = metricPresent && rule.Value != nil && metricVal > *rule.Value
	case ">=":
		triggered = metricPresent && rule.Value != nil && metricVal >= *rule.Value
	case "==":
		triggered = metricPresent && rule.Value != nil && metricVal == *rule.Value
	case "!=":
		triggered = metricPresent && rule.Value != nil && metricVal != *rule.Value
	case "absent":
		triggered = !metricPresent
	}

	// Check "for" duration or samples threshold
	if triggered && rule.ForDur != nil {
		dur, err := time.ParseDuration(*rule.ForDur)
		if err != nil {
			return err
		}
		// Check if condition has held for the duration
		rows, err := e.store.GetMetrics(ctx, t.ID, []string{metric}, now.Add(-dur), now)
		if err != nil {
			return err
		}
		allTriggered := true
		for _, row := range rows {
			if !evalOp(op, row.Value, rule.Value) {
				allTriggered = false
				break
			}
		}
		triggered = allTriggered && len(rows) > 0
	}

	kindStr := "threshold"

	// Find or create incident
	existingInc, err := e.store.GetOpenIncident(ctx, t.ID, kindStr)
	if err != nil {
		return err
	}

	if triggered {
		if existingInc != nil {
			return nil // already open
		}
		ackTok, _ := randomToken()
		msg := fmt.Sprintf("rule %q: %s %s %.2f (current: %.2f)", rule.Name, metric, op, safeDeref(rule.Value), metricVal)
		inc := &store.Incident{
			TargetID: t.ID, RuleID: &rule.ID, Kind: kindStr, Severity: rule.Severity,
			OpenedAt: now, Message: msg, AckToken: &ackTok,
		}
		if suppressedBy := e.findSuppressor(ctx, t); suppressedBy != nil {
			inc.SuppressedByTargetID = &suppressedBy.ID
		}
		if err := e.store.CreateIncident(ctx, inc); err != nil {
			return err
		}
		e.emitEvent(ctx, "incident_open", t.ID, map[string]any{
			"incident_id": inc.ID, "kind": kindStr, "rule_id": rule.ID,
		})

		// Notify routing: target critical tag OR rule.notify == true, AND rule.notify != false
		shouldNotify := false
		if rule.Notify == nil {
			shouldNotify = t.HasTag("critical")
		} else {
			shouldNotify = *rule.Notify
		}
		if shouldNotify && e.shouldNotify(ctx, t, inc, now) {
			e.sendIncidentNotification(ctx, t, inc, kindStr, now)
		}
	} else if existingInc != nil {
		// Condition cleared
		if err := e.store.CloseIncident(ctx, existingInc.ID, now); err != nil {
			return err
		}
		e.emitEvent(ctx, "incident_close", t.ID, map[string]any{
			"incident_id": existingInc.ID, "kind": kindStr,
		})
		if existingInc.Notified {
			e.sendRecoveryNotification(ctx, t, existingInc, now)
		}
	}

	return nil
}

// SendReminders sends reminder notifications for open incidents that haven't been acked
// and are past the reminder_every interval.
func (e *Engine) SendReminders(ctx context.Context, reminderEvery time.Duration) error {
	t := true
	incidents, err := e.store.ListIncidents(ctx, store.IncidentFilter{Open: &t})
	if err != nil {
		return err
	}

	now := time.Now().UTC()
	for _, inc := range incidents {
		if inc.AckAt != nil {
			continue // acked, no reminders
		}
		if inc.SuppressedByTargetID != nil {
			continue
		}
		if !inc.Notified {
			continue
		}
		lastNotified := inc.OpenedAt
		if inc.LastNotifiedAt != nil {
			lastNotified = *inc.LastNotifiedAt
		}
		if now.Sub(lastNotified) < reminderEvery {
			continue
		}

		target, err := e.store.GetTarget(ctx, inc.TargetID)
		if err != nil || target == nil {
			continue
		}
		if !e.shouldNotify(ctx, target, inc, now) {
			continue
		}
		e.sendIncidentNotification(ctx, target, inc, "reminder", now)
	}
	return nil
}

// ProcessHeartbeatMissed checks for missed heartbeats and opens incidents.
func (e *Engine) ProcessHeartbeatMissed(ctx context.Context) error {
	targets, err := e.store.ListTargets(ctx, store.TargetFilter{Enabled: boolPtr(true)})
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	for _, t := range targets {
		if t.Type != "heartbeat" && t.Type != "heartbeat_component" {
			continue
		}
		if t.State == store.StatePaused {
			continue
		}

		var cfg struct {
			ExpectedIntervalS int `json:"expected_interval_s"`
			GraceS            int `json:"grace_s"`
		}
		cfg.GraceS = 60
		json.Unmarshal(t.Config, &cfg) //nolint:errcheck

		if cfg.ExpectedIntervalS <= 0 {
			continue
		}
		deadline := time.Duration(cfg.ExpectedIntervalS+cfg.GraceS) * time.Second

		if t.LastCheckAt == nil || now.Sub(*t.LastCheckAt) > deadline {
			// Open or update missed heartbeat incident
			inc, _ := e.store.GetOpenIncident(ctx, t.ID, "heartbeat_missed")
			if inc == nil {
				ackTok, _ := randomToken()
				msg := fmt.Sprintf("%s has not reported in %s", t.Name, now.Sub(*safeTime(t.LastCheckAt)).Round(time.Second))
				newInc := &store.Incident{
					TargetID: t.ID, Kind: "heartbeat_missed", Severity: "critical",
					OpenedAt: now, Message: msg, AckToken: &ackTok,
				}
				if suppressedBy := e.findSuppressor(ctx, t); suppressedBy != nil {
					newInc.SuppressedByTargetID = &suppressedBy.ID
				}
				e.store.CreateIncident(ctx, newInc) //nolint:errcheck
				if newInc.SuppressedByTargetID == nil && t.HasTag("critical") {
					e.sendIncidentNotification(ctx, t, newInc, "heartbeat_missed", now)
				}

				// Update target state
				t.State = store.StateDown
				t.StateSince = &now
				e.store.UpdateTarget(ctx, t) //nolint:errcheck
			}
		}
	}
	return nil
}

func (e *Engine) emitEvent(ctx context.Context, kind string, targetIDOrPtr interface{}, payload map[string]any) {
	payloadJSON, _ := json.Marshal(payload)
	ev := &store.Event{
		Ts:      time.Now().UTC(),
		Kind:    kind,
		Payload: json.RawMessage(payloadJSON),
	}
	switch v := targetIDOrPtr.(type) {
	case int64:
		ev.TargetID = &v
	case *int64:
		ev.TargetID = v
	}
	if err := e.store.InsertEvent(ctx, ev); err != nil {
		e.log.Error("insert event", "kind", kind, "err", err)
	}
	if e.broadcast != nil {
		e.broadcast.Broadcast(ev)
	}
}

func maintenanceMatchesTarget(m *store.Maintenance, t *store.Target) bool {
	var sel struct {
		TargetIDs []int64  `json:"target_ids"`
		Slugs     []string `json:"slugs"`
		TagsAll   []string `json:"tags_all"`
		Types     []string `json:"types"`
	}
	if len(m.Selector) == 0 {
		return false
	}
	if err := json.Unmarshal(m.Selector, &sel); err != nil {
		return false
	}
	// If no selectors, match all
	if len(sel.TargetIDs) == 0 && len(sel.Slugs) == 0 && len(sel.TagsAll) == 0 && len(sel.Types) == 0 {
		return true
	}
	for _, id := range sel.TargetIDs {
		if id == t.ID {
			return true
		}
	}
	for _, slug := range sel.Slugs {
		if slug == t.Slug {
			return true
		}
	}
	for _, typ := range sel.Types {
		if typ == t.Type {
			return true
		}
	}
	if len(sel.TagsAll) > 0 {
		all := true
		for _, tag := range sel.TagsAll {
			if !t.HasTag(tag) {
				all = false
				break
			}
		}
		if all {
			return true
		}
	}
	return false
}

func evalOp(op string, val float64, threshold *float64) bool {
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
	}
	return false
}

func randomToken() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func safeDeref(f *float64) float64 {
	if f == nil {
		return 0
	}
	return *f
}

func safeTime(t *time.Time) *time.Time {
	if t == nil {
		epoch := time.Unix(0, 0)
		return &epoch
	}
	return t
}

func boolPtr(b bool) *bool { return &b }
