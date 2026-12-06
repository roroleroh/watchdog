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
	"sort"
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

// consecutiveCounters tracks in-memory consecutive up/down counts per target.
// This avoids relying on the async DB writer for threshold decisions (bug 3c).
type consecutiveCounters struct {
	up   int
	down int
}

// ruleKey uniquely identifies a (rule, target) pair for per-rule state tracking.
type ruleKey struct {
	ruleID   int64
	targetID int64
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
	// counters tracks in-memory consecutive up/down counts per target (bug 3c)
	counters map[int64]*consecutiveCounters
	// conditionSince tracks when a rule condition first became true per (rule,target) (bug 5)
	conditionSince map[ruleKey]time.Time
	// conditionSamples tracks consecutive matching samples per (rule,target) (bug 5)
	conditionSamples map[ruleKey]int
}

// New creates a new Engine.
func New(s *store.DB, n notify.Notifier, log *slog.Logger, apiBase, dashURL string, bc EventBroadcaster) *Engine {
	return &Engine{
		store:            s,
		notifier:         n,
		log:              log,
		apiBase:          apiBase,
		dashURL:          dashURL,
		broadcast:        bc,
		stateHistory:     make(map[int64][]time.Time),
		counters:         make(map[int64]*consecutiveCounters),
		conditionSince:   make(map[ruleKey]time.Time),
		conditionSamples: make(map[ruleKey]int),
	}
}

// ProcessResult processes a single check result, updating state and firing incidents.
func (e *Engine) ProcessResult(ctx context.Context, r ResultWithTarget) error {
	t := r.Target

	// Convert result status to store status
	newStatus := store.Status(r.Result.Status)
	now := r.CheckedAt

	// Store the sample and metrics in a single transaction (stub 20)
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
	if err := e.store.InsertSampleAndMetrics(ctx, sample, r.Result.Metrics); err != nil {
		e.log.Error("insert sample+metrics", "target", t.Slug, "err", err)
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

	// Store last_result in a stable, API-friendly shape (snake_case, latency in ms).
	lastResult, _ := json.Marshal(lastResultView{
		Status:    statusName(newStatus),
		LatencyMs: float64(r.Result.Latency) / float64(time.Millisecond),
		Error:     r.Result.Error,
		Metrics:   r.Result.Metrics,
		Info:      r.Result.Info,
		CheckedAt: now,
	})
	t.LastResult = json.RawMessage(lastResult)
	t.LastCheckAt = &now

	// Update in-memory consecutive counters BEFORE applyThresholds (bug 3c)
	e.mu.Lock()
	ctr := e.counters[t.ID]
	if ctr == nil {
		ctr = &consecutiveCounters{}
		e.counters[t.ID] = ctr
	}
	switch newStatus {
	case store.StatusDown:
		ctr.down++
		ctr.up = 0
	case store.StatusUp:
		ctr.up++
		ctr.down = 0
	case store.StatusDegraded:
		// degraded doesn't count toward down OR up (bug 3b)
		// leave both counters unchanged — degraded → state degraded immediately
	}
	e.mu.Unlock()

	// Apply fail/recover thresholds (uses in-memory counters, not DB)
	prevState := t.State
	newState := e.applyThresholds(t, newStatus)

	// Flap detection
	if newState != prevState && prevState != store.StateUnknown && prevState != store.StatePaused {
		e.recordStateChange(t.ID, now)
		if e.isFlapping(t.ID, now) {
			newState = store.StateDegraded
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

	// Look up owner slug for notification titles
	ownerSlug := e.ownerSlug(ctx, t.OwnerID)

	// Manage "down" incident
	if err := e.manageDownIncident(ctx, t, newState, prevState, now, ownerSlug, r.Result); err != nil {
		e.log.Error("manage down incident", "target", t.Slug, "err", err)
	}

	// Evaluate rules
	if err := e.evaluateRules(ctx, t, r, now, ownerSlug); err != nil {
		e.log.Error("evaluate rules", "target", t.Slug, "err", err)
	}

	// Cert expiry check (built-in)
	if err := e.checkCertExpiry(ctx, t, r.Result.Metrics, now, ownerSlug); err != nil {
		e.log.Error("check cert expiry", "target", t.Slug, "err", err)
	}

	// Process child targets if checker returned any (stub 16)
	if len(r.Result.Children) > 0 {
		if err := e.processChildren(ctx, t, r.Result.Children, now); err != nil {
			e.log.Error("process children", "target", t.Slug, "err", err)
		}
	}

	return nil
}

// ownerSlug looks up the owner's slug for a given owner ID.
func (e *Engine) ownerSlug(ctx context.Context, ownerID int64) string {
	o, err := e.store.GetOwner(ctx, ownerID)
	if err != nil || o == nil {
		return ""
	}
	return o.Slug
}

// applyThresholds applies fail/recover thresholds using in-memory consecutive counters (bug 3).
// Degraded status → state degraded (never counts as down).
// Recovery works from any non-paused state (not just down/degraded).
func (e *Engine) applyThresholds(t *store.Target, status store.Status) store.TargetState {
	if t.State == store.StatePaused {
		return store.StatePaused
	}

	e.mu.Lock()
	ctr := e.counters[t.ID]
	if ctr == nil {
		ctr = &consecutiveCounters{}
		e.counters[t.ID] = ctr
	}
	down := ctr.down
	up := ctr.up
	e.mu.Unlock()

	currentState := t.State

	switch {
	case status == store.StatusDegraded:
		// Degraded result → state degraded immediately (bug 3b)
		return store.StateDegraded
	case down >= t.FailThreshold:
		return store.StateDown
	case up >= t.RecoverThreshold && currentState != store.StatePaused:
		// Recovery from any non-paused state (bug 3a)
		return store.StateUp
	case currentState == store.StateUnknown && status == store.StatusUp:
		// First good result for unknown → up. A first failure stays unknown
		// until fail_threshold is reached, so a single blip at startup doesn't page.
		return store.StateUp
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

func (e *Engine) manageDownIncident(ctx context.Context, t *store.Target, newState, prevState store.TargetState, now time.Time, ownerSlug string, result checks.Result) error {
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
		if result.Error != "" {
			msg = result.Error
		}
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

		// Notify if appropriate (bug 6): notify if not suppressed/maintenance AND target has critical tag
		if !e.isSuppressedOrMaintenance(ctx, t, inc, now) && t.HasTag("critical") {
			e.sendIncidentNotification(ctx, t, inc, ownerSlug, result.Metrics, now, false)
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
		if inc.Notified && !e.isSuppressedOrMaintenance(ctx, t, inc, now) {
			e.sendRecoveryNotification(ctx, t, inc, now)
		}
	}

	return nil
}

// isSuppressedOrMaintenance returns true if the incident should be suppressed (bug 6).
func (e *Engine) isSuppressedOrMaintenance(ctx context.Context, t *store.Target, inc *store.Incident, now time.Time) bool {
	if inc.SuppressedByTargetID != nil {
		return true
	}
	// Check maintenance windows
	windows, err := e.store.ActiveMaintenance(ctx, now)
	if err == nil {
		for _, w := range windows {
			if maintenanceMatchesTarget(w, t) {
				return true
			}
		}
	}
	return false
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

// sendIncidentNotification sends a new incident notification with proper content (bug 7).
func (e *Engine) sendIncidentNotification(ctx context.Context, t *store.Target, inc *store.Incident, ownerSlug string, metrics map[string]float64, now time.Time, isReminder bool) {
	if e.notifier == nil {
		return
	}

	ackURL := ""
	if inc.AckToken != nil {
		ackURL = e.apiBase + "/api/v1/incidents/" + strconv.FormatInt(inc.ID, 10) + "/ack?token=" + *inc.AckToken
	}

	// Build notification title and priority by kind/severity (bug 7)
	title, body, priority, tags := e.buildNotification(t, inc, ownerSlug, metrics, now, isReminder)

	n := notify.Notification{
		Title:      title,
		Body:       body,
		Priority:   priority,
		Tags:       tags,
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

// buildNotification constructs the notification title, body, priority and tags (bug 7).
func (e *Engine) buildNotification(t *store.Target, inc *store.Incident, ownerSlug string, metrics map[string]float64, now time.Time, isReminder bool) (title, body string, priority int, tags []string) {
	slugOwner := t.Slug
	if ownerSlug != "" {
		slugOwner = t.Slug + " (" + ownerSlug + ")"
	}

	switch inc.Kind {
	case "cert":
		daysLeft := 0.0
		if v, ok := metrics["cert_days_left"]; ok {
			daysLeft = v
		}
		title = fmt.Sprintf("CERT · %s expires in %.0fd", t.Slug, daysLeft)
		body = inc.Message
		priority = 4
		if inc.Severity == "critical" {
			priority = 5
		}
		tags = []string{"lock"}

	case "heartbeat_missed":
		if inc.Severity == "critical" {
			title = fmt.Sprintf("DOWN · %s", slugOwner)
			priority = 5
			tags = []string{"rotating_light"}
		} else {
			title = fmt.Sprintf("WARN · %s", t.Slug)
			priority = 4
			tags = []string{"warning"}
		}
		body = inc.Message

	default: // "down", "threshold"
		if inc.Severity == "warning" {
			title = fmt.Sprintf("WARN · %s", t.Slug)
			if ownerSlug != "" {
				title = fmt.Sprintf("WARN · %s (%s)", t.Slug, ownerSlug)
			}
			priority = 4
			tags = []string{"warning"}
		} else {
			title = fmt.Sprintf("DOWN · %s", slugOwner)
			priority = 5
			tags = []string{"rotating_light"}
		}
		body = inc.Message
	}

	// Add key metrics to body
	if len(metrics) > 0 {
		if v, ok := metrics["latency_ms"]; ok {
			body += fmt.Sprintf(" [latency=%.0fms]", v)
		}
		if v, ok := metrics["status_code"]; ok {
			body += fmt.Sprintf(" [status=%d]", int(v))
		}
	}

	// Reminders prefix with "STILL" and duration (bug 7)
	if isReminder {
		dur := now.Sub(inc.OpenedAt).Round(time.Minute)
		title = "STILL " + title + " (" + dur.String() + ")"
	}

	return title, body, priority, tags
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

func (e *Engine) checkCertExpiry(ctx context.Context, t *store.Target, metrics map[string]float64, now time.Time, ownerSlug string) error {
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
	msg := fmt.Sprintf("TLS certificate expires in %.0f days", daysLeft)
	newInc := &store.Incident{
		TargetID: t.ID, Kind: kind, Severity: severity,
		OpenedAt: now, Message: msg, AckToken: &ackTok,
	}
	if suppressedBy := e.findSuppressor(ctx, t); suppressedBy != nil {
		newInc.SuppressedByTargetID = &suppressedBy.ID
	}
	if err := e.store.CreateIncident(ctx, newInc); err != nil {
		return err
	}
	e.emitEvent(ctx, "incident_open", t.ID, map[string]any{
		"incident_id": newInc.ID, "kind": kind, "severity": severity,
	})
	// Cert incidents: notify if not suppressed/maintenance AND target has critical tag (bug 6)
	if !e.isSuppressedOrMaintenance(ctx, t, newInc, now) && t.HasTag("critical") {
		e.sendIncidentNotification(ctx, t, newInc, ownerSlug, metrics, now, false)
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
func (e *Engine) evaluateRules(ctx context.Context, t *store.Target, r ResultWithTarget, now time.Time, ownerSlug string) error {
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
		// A failed check's metrics (e.g. latency = the timeout) are not meaningful, and the
		// down incident already covers it. Only "absent" rules still apply.
		if r.Result.Status == checks.StatusDown && *rule.Op != "absent" {
			continue
		}
		if err := e.evaluateRule(ctx, rule, t, r, now, ownerSlug); err != nil {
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

func (e *Engine) evaluateRule(ctx context.Context, rule *store.Rule, t *store.Target, r ResultWithTarget, now time.Time, ownerSlug string) error {
	metric := *rule.Metric
	op := *rule.Op
	rk := ruleKey{ruleID: rule.ID, targetID: t.ID}

	var metricVal float64
	var metricPresent bool

	if op == "absent" {
		// metric is absent if it was not in the last result
		_, metricPresent = r.Result.Metrics[metric]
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

	// Apply "for" duration gate (bug 5): track condition_since, trigger only after for has elapsed
	if rule.ForDur != nil {
		dur, err := time.ParseDuration(*rule.ForDur)
		if err != nil {
			return fmt.Errorf("parse for duration %q: %w", *rule.ForDur, err)
		}
		e.mu.Lock()
		if triggered {
			if _, ok := e.conditionSince[rk]; !ok {
				e.conditionSince[rk] = now
			}
			since := e.conditionSince[rk]
			e.mu.Unlock()
			triggered = now.Sub(since) >= dur
		} else {
			delete(e.conditionSince, rk)
			e.mu.Unlock()
		}
	}

	// Apply "samples" count gate (bug 5): N consecutive matching results
	if rule.Samples != nil && *rule.Samples > 0 {
		e.mu.Lock()
		if triggered {
			e.conditionSamples[rk]++
			n := e.conditionSamples[rk]
			e.mu.Unlock()
			triggered = n >= *rule.Samples
		} else {
			e.conditionSamples[rk] = 0
			e.mu.Unlock()
		}
	}

	kindStr := "threshold"

	// Find or create incident — keyed by (target_id, rule_id), not just (target, kind) (bug 4)
	existingInc, err := e.store.GetOpenIncidentForRule(ctx, t.ID, rule.ID)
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

		// Routing (bug 6): notify if rule.notify=true OR target has "critical" tag, AND not suppressed/maintenance
		shouldNotify := false
		if rule.Notify == nil {
			shouldNotify = t.HasTag("critical")
		} else {
			shouldNotify = *rule.Notify
		}
		if shouldNotify && !e.isSuppressedOrMaintenance(ctx, t, inc, now) {
			e.sendIncidentNotification(ctx, t, inc, ownerSlug, r.Result.Metrics, now, false)
		}
	} else if existingInc != nil {
		// Condition cleared
		if err := e.store.CloseIncident(ctx, existingInc.ID, now); err != nil {
			return err
		}
		e.emitEvent(ctx, "incident_close", t.ID, map[string]any{
			"incident_id": existingInc.ID, "kind": kindStr,
		})
		if existingInc.Notified && !e.isSuppressedOrMaintenance(ctx, t, existingInc, now) {
			e.sendRecoveryNotification(ctx, t, existingInc, now)
		}
		// Reset condition tracking on clear
		e.mu.Lock()
		delete(e.conditionSince, rk)
		delete(e.conditionSamples, rk)
		e.mu.Unlock()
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
		ownerSlug := e.ownerSlug(ctx, target.OwnerID)
		if !e.isSuppressedOrMaintenance(ctx, target, inc, now) {
			// Routing: notify if rule.notify=true OR target has critical tag
			shouldNotify := target.HasTag("critical")
			if inc.RuleID != nil {
				rule, _ := e.store.GetRule(ctx, *inc.RuleID)
				if rule != nil && rule.Notify != nil {
					shouldNotify = *rule.Notify
				}
			}
			if shouldNotify {
				e.sendIncidentNotification(ctx, target, inc, ownerSlug, nil, now, true)
			}
		}
	}
	return nil
}

// ProcessHeartbeatMissed checks for missed heartbeats and opens incidents.
// It processes parents before children (sorted by depth) so components of a
// missing parent are suppressed (bug 8). Missing components are set to unknown
// (not down), per spec.
func (e *Engine) ProcessHeartbeatMissed(ctx context.Context) error {
	targets, err := e.store.ListTargets(ctx, store.TargetFilter{Enabled: boolPtr(true)})
	if err != nil {
		return err
	}

	// Sort by depth: targets with no parent first, then increasing depth (bug 8)
	targetMap := make(map[int64]*store.Target)
	for _, t := range targets {
		targetMap[t.ID] = t
	}
	sort.Slice(targets, func(i, j int) bool {
		return depthOf(targets[i], targetMap) < depthOf(targets[j], targetMap)
	})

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
				since := safeTime(t.LastCheckAt)
				msg := fmt.Sprintf("%s has not reported in %s", t.Name, now.Sub(*since).Round(time.Second))
				newInc := &store.Incident{
					TargetID: t.ID, Kind: "heartbeat_missed", Severity: "critical",
					OpenedAt: now, Message: msg, AckToken: &ackTok,
				}
				// Check parent suppression before creating
				if suppressedBy := e.findSuppressor(ctx, t); suppressedBy != nil {
					newInc.SuppressedByTargetID = &suppressedBy.ID
				}
				e.store.CreateIncident(ctx, newInc) //nolint:errcheck

				// Update target state: components → unknown (not down); parent heartbeats → down (bug 8)
				if t.Type == "heartbeat_component" {
					t.State = store.StateUnknown
				} else {
					t.State = store.StateDown
				}
				t.StateSince = &now
				e.store.UpdateTarget(ctx, t) //nolint:errcheck

				// Notify through suppression+maintenance path (bug 8, bug 6)
				ownerSlug := e.ownerSlug(ctx, t.OwnerID)
				if !e.isSuppressedOrMaintenance(ctx, t, newInc, now) && t.HasTag("critical") {
					e.sendIncidentNotification(ctx, t, newInc, ownerSlug, nil, now, false)
				}
			}
		} else {
			// Target is reporting — close any open heartbeat_missed incident
			inc, _ := e.store.GetOpenIncident(ctx, t.ID, "heartbeat_missed")
			if inc != nil {
				e.store.CloseIncident(ctx, inc.ID, now) //nolint:errcheck
				// Recovery notification if it was notified
				if inc.Notified {
					e.sendRecoveryNotification(ctx, t, inc, now)
				}
				// Reset state to up
				t.State = store.StateUp
				t.StateSince = &now
				e.store.UpdateTarget(ctx, t) //nolint:errcheck
			}
		}
	}
	return nil
}

// depthOf returns the depth of a target in the parent chain.
func depthOf(t *store.Target, m map[int64]*store.Target) int {
	depth := 0
	current := t
	for current.ParentID != nil {
		parent, ok := m[*current.ParentID]
		if !ok {
			break
		}
		depth++
		current = parent
	}
	return depth
}

// processChildren upserts child targets returned by a checker and runs ProcessResult on each (stub 16).
func (e *Engine) processChildren(ctx context.Context, parent *store.Target, children map[string]checks.ChildResult, now time.Time) error {
	// Collect all existing children of this parent
	existing, err := e.store.ListTargets(ctx, store.TargetFilter{ParentID: &parent.ID})
	if err != nil {
		return err
	}
	existingSlugMap := make(map[string]*store.Target)
	for _, t := range existing {
		existingSlugMap[t.Slug] = t
	}

	seenSlugs := make(map[string]bool)
	for slug, childResult := range children {
		seenSlugs[slug] = true
		childTarget, exists := existingSlugMap[slug]
		if !exists {
			// Auto-create child target
			childTarget = &store.Target{
				Slug:             slug,
				Name:             childResult.Name,
				OwnerID:          parent.OwnerID,
				Type:             parent.Type + "_server",
				ParentID:         &parent.ID,
				Tags:             parent.Tags,
				IntervalS:        parent.IntervalS,
				TimeoutS:         parent.TimeoutS,
				FailThreshold:    parent.FailThreshold,
				RecoverThreshold: parent.RecoverThreshold,
				Enabled:          true,
				State:            store.StateUnknown,
				Config:           json.RawMessage("{}"),
			}
			if childResult.Name == "" {
				childTarget.Name = slug
			}
			if err := e.store.CreateTarget(ctx, childTarget); err != nil {
				e.log.Error("create child target", "slug", slug, "err", err)
				continue
			}
		} else if childResult.Name != "" && childTarget.Name != childResult.Name {
			childTarget.Name = childResult.Name
			e.store.UpdateTarget(ctx, childTarget) //nolint:errcheck
		}

		// Run ProcessResult for the child
		childInfo := childResult.Info
		if childInfo == nil {
			childInfo = make(map[string]any)
		}
		rr := ResultWithTarget{
			Target: childTarget,
			Result: checks.Result{
				Status:  childResult.Status,
				Metrics: childResult.Metrics,
				Info:    childInfo,
			},
			CheckedAt: now,
		}
		if err := e.ProcessResult(ctx, rr); err != nil {
			e.log.Error("process child result", "slug", slug, "err", err)
		}
	}

	// Mark disappeared servers as paused (bug 16)
	for slug, childTarget := range existingSlugMap {
		if !seenSlugs[slug] && childTarget.State != store.StatePaused {
			childTarget.State = store.StatePaused
			t := now
			childTarget.StateSince = &t
			e.store.UpdateTarget(ctx, childTarget) //nolint:errcheck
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

// lastResultView is the JSON shape stored in targets.last_result and served by the API.
type lastResultView struct {
	Status    string             `json:"status"`
	LatencyMs float64            `json:"latency_ms"`
	Error     string             `json:"error,omitempty"`
	Metrics   map[string]float64 `json:"metrics,omitempty"`
	Info      map[string]any     `json:"info,omitempty"`
	CheckedAt time.Time          `json:"checked_at"`
}

func statusName(s store.Status) string {
	switch s {
	case store.StatusUp:
		return "up"
	case store.StatusDown:
		return "down"
	case store.StatusDegraded:
		return "degraded"
	}
	return "unknown"
}
