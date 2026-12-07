package scheduler

import (
	"container/heap"
	"testing"

	"github.com/roroleroh/watchdog/internal/store"
)

// A job popped by tick (index -1, in flight) must be removable without panicking, and must
// not be re-pushed when its check finishes.
func TestRemoveInFlightJob(t *testing.T) {
	sc := &Scheduler{jobMap: map[int64]*Job{}}
	tgt := &store.Target{ID: 1, Slug: "a", Type: "http", Enabled: true, IntervalS: 60}
	sc.AddOrUpdate(tgt)
	job := heap.Pop(&sc.jobs).(*Job) // what tick() does
	if job.index != -1 {
		t.Fatalf("popped job index = %d, want -1", job.index)
	}

	paused := *tgt
	paused.Enabled = false
	sc.AddOrUpdate(&paused) // used to panic: heap.Remove(..., -1)

	if !job.removed {
		t.Fatal("in-flight job not flagged removed")
	}
	sc.reschedule(job)
	sc.rescheduleQuick(job, 60)
	if sc.jobs.Len() != 0 || len(sc.jobMap) != 0 {
		t.Fatalf("removed job was rescheduled: heap=%d map=%d", sc.jobs.Len(), len(sc.jobMap))
	}

	// Updating an in-flight (not removed) job must not panic either.
	sc.AddOrUpdate(tgt)
	j2 := heap.Pop(&sc.jobs).(*Job)
	sc.AddOrUpdate(tgt)
	sc.ScheduleNow(tgt.ID)
	sc.reschedule(j2)
	if sc.jobs.Len() != 1 {
		t.Fatalf("heap len = %d, want 1", sc.jobs.Len())
	}
}
