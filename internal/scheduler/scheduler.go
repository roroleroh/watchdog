// Package scheduler implements a heap-based scheduler with a bounded worker pool and jitter.
package scheduler

import (
	"container/heap"
	"context"
	"log/slog"
	"math/rand"
	"sync"
	"time"

	"github.com/roroleroh/watchdog/internal/checks"
	"github.com/roroleroh/watchdog/internal/store"
)

// Job represents a scheduled check task.
type Job struct {
	Target  *store.Target
	NextRun time.Time
	index   int  // heap index; -1 while the job is popped (queued for or running in a worker)
	removed bool // set when the target is removed/paused while the job is in flight
}

// jobHeap implements heap.Interface for Job.
type jobHeap []*Job

func (h jobHeap) Len() int           { return len(h) }
func (h jobHeap) Less(i, j int) bool { return h[i].NextRun.Before(h[j].NextRun) }
func (h jobHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].index = i
	h[j].index = j
}
func (h *jobHeap) Push(x interface{}) {
	n := len(*h)
	j := x.(*Job)
	j.index = n
	*h = append(*h, j)
}
func (h *jobHeap) Pop() interface{} {
	old := *h
	n := len(old)
	j := old[n-1]
	old[n-1] = nil
	j.index = -1
	*h = old[:n-1]
	return j
}

// CheckRunner is called for each scheduled check.
type CheckRunner func(ctx context.Context, t *store.Target) checks.Result

// ResultHandler processes check results.
type ResultHandler func(ctx context.Context, t *store.Target, r checks.Result, checkedAt time.Time)

// Scheduler runs targets on their configured intervals with jitter.
type Scheduler struct {
	store    *store.DB
	registry *checks.Registry
	workers  int
	onResult ResultHandler
	log      *slog.Logger

	mu     sync.Mutex
	jobs   jobHeap
	jobMap map[int64]*Job // target ID → job

	workCh chan *Job
}

// New creates a new Scheduler.
func New(s *store.DB, reg *checks.Registry, workers int, onResult ResultHandler, log *slog.Logger) *Scheduler {
	sc := &Scheduler{
		store:    s,
		registry: reg,
		workers:  workers,
		onResult: onResult,
		log:      log,
		jobMap:   make(map[int64]*Job),
		workCh:   make(chan *Job, workers*2),
	}
	heap.Init(&sc.jobs)
	return sc
}

// Run starts the scheduler loop until ctx is cancelled.
func (sc *Scheduler) Run(ctx context.Context) {
	// Start worker pool
	var wg sync.WaitGroup
	for i := 0; i < sc.workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sc.worker(ctx)
		}()
	}

	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			close(sc.workCh)
			wg.Wait()
			return
		case <-ticker.C:
			sc.tick(ctx)
		}
	}
}

// AddOrUpdate adds or updates a target in the schedule.
func (sc *Scheduler) AddOrUpdate(t *store.Target) {
	sc.mu.Lock()
	defer sc.mu.Unlock()

	if !t.Enabled || t.Type == "heartbeat" || t.Type == "heartbeat_component" {
		// Remove from schedule if disabled or heartbeat (driven by ingest)
		sc.removeLocked(t.ID)
		return
	}

	jitter := time.Duration(rand.Intn(5000)) * time.Millisecond
	nextRun := time.Now().Add(jitter)

	if job, ok := sc.jobMap[t.ID]; ok {
		job.Target = t
		if job.index < 0 {
			return // in flight: it is re-pushed with the new target when the check finishes
		}
		// Keep existing next run unless interval changed
		if job.NextRun.Before(time.Now()) {
			job.NextRun = nextRun
		}
		heap.Fix(&sc.jobs, job.index)
	} else {
		job := &Job{Target: t, NextRun: nextRun}
		heap.Push(&sc.jobs, job)
		sc.jobMap[t.ID] = job
	}
}

// Remove removes a target from the schedule.
func (sc *Scheduler) Remove(targetID int64) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	sc.removeLocked(targetID)
}

// removeLocked drops a target's job. A job that is in flight (index -1) is not in the heap;
// it is flagged so the worker neither reports its result nor reschedules it.
func (sc *Scheduler) removeLocked(targetID int64) {
	job, ok := sc.jobMap[targetID]
	if !ok {
		return
	}
	if job.index >= 0 {
		heap.Remove(&sc.jobs, job.index)
	}
	job.removed = true
	delete(sc.jobMap, targetID)
}

// ScheduleNow schedules an immediate check for a target.
func (sc *Scheduler) ScheduleNow(targetID int64) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if job, ok := sc.jobMap[targetID]; ok && job.index >= 0 {
		job.NextRun = time.Now()
		heap.Fix(&sc.jobs, job.index)
	}
}

// Reload refreshes all targets from the store.
func (sc *Scheduler) Reload(ctx context.Context) error {
	enabled := true
	targets, err := sc.store.ListTargets(ctx, store.TargetFilter{Enabled: &enabled})
	if err != nil {
		return err
	}
	for _, t := range targets {
		sc.AddOrUpdate(t)
	}
	return nil
}

func (sc *Scheduler) tick(ctx context.Context) {
	now := time.Now()
	sc.mu.Lock()
	var ready []*Job
	for sc.jobs.Len() > 0 && sc.jobs[0].NextRun.Before(now) {
		job := heap.Pop(&sc.jobs).(*Job)
		ready = append(ready, job)
	}
	sc.mu.Unlock()

	for _, job := range ready {
		select {
		case sc.workCh <- job:
		default:
			// Worker pool full — reschedule with a small delay
			sc.mu.Lock()
			job.NextRun = now.Add(5 * time.Second)
			heap.Push(&sc.jobs, job)
			sc.mu.Unlock()
			sc.log.Warn("worker pool full, rescheduling", "target", job.Target.Slug)
		}
	}
}

func (sc *Scheduler) worker(ctx context.Context) {
	for job := range sc.workCh {
		sc.runJob(ctx, job)
	}
}

func (sc *Scheduler) runJob(ctx context.Context, job *Job) {
	sc.mu.Lock()
	t := job.Target
	sc.mu.Unlock()
	checker, ok := sc.registry.Get(t.Type)
	if !ok {
		sc.log.Warn("unknown check type", "type", t.Type, "target", t.Slug)
		sc.reschedule(job)
		return
	}

	checkCtx, cancel := context.WithTimeout(ctx, time.Duration(t.TimeoutS)*time.Second+2*time.Second)
	defer cancel()

	checkedAt := time.Now()
	ct := checks.Target{
		ID:               t.ID,
		Slug:             t.Slug,
		Type:             t.Type,
		Config:           t.Config,
		IntervalS:        t.IntervalS,
		TimeoutS:         t.TimeoutS,
		FailThreshold:    t.FailThreshold,
		RecoverThreshold: t.RecoverThreshold,
		Tags:             t.Tags,
	}
	result := checker.Check(checkCtx, ct)

	sc.mu.Lock()
	removed := job.removed
	sc.mu.Unlock()
	if removed {
		return // paused/deleted while running: drop the result so it cannot overwrite the change
	}

	if sc.onResult != nil {
		sc.onResult(ctx, t, result, checkedAt)
	}

	// If failing, schedule a quick recheck
	if result.Status != checks.StatusUp {
		sc.rescheduleQuick(job, t.IntervalS)
	} else {
		sc.reschedule(job)
	}
}

func (sc *Scheduler) reschedule(job *Job) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if job.removed {
		return
	}
	jitter := time.Duration(rand.Intn(5000)) * time.Millisecond
	job.NextRun = time.Now().Add(time.Duration(job.Target.IntervalS)*time.Second + jitter)
	heap.Push(&sc.jobs, job)
	sc.jobMap[job.Target.ID] = job
}

func (sc *Scheduler) rescheduleQuick(job *Job, intervalS int) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if job.removed {
		return
	}
	quick := time.Duration(10) * time.Second
	if time.Duration(intervalS)*time.Second < quick {
		quick = time.Duration(intervalS) * time.Second
	}
	job.NextRun = time.Now().Add(quick)
	heap.Push(&sc.jobs, job)
	sc.jobMap[job.Target.ID] = job
}
