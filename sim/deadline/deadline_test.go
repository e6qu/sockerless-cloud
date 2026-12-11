package deadline

import (
	"sync"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/bg"
)

type recorder struct {
	mu      sync.Mutex
	settled []string
	fired   chan string
}

func newRecorder() *recorder { return &recorder{fired: make(chan string, 16)} }

func (r *recorder) settle(key string, _ time.Time) {
	r.mu.Lock()
	r.settled = append(r.settled, key)
	r.mu.Unlock()
	r.fired <- key
}

func (r *recorder) keys() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.settled...)
}

func TestSettleRunsDueEntriesInDueOrder(t *testing.T) {
	rec := newRecorder()
	q := New(sim.MakeStore[Entry](nil, "deadline_order"), rec.settle)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	q.Schedule("c", base.Add(3*time.Hour))
	q.Schedule("a", base.Add(time.Hour))
	q.Schedule("b", base.Add(2*time.Hour))
	q.Schedule("late", base.Add(48*time.Hour))

	q.Settle(base.Add(3 * time.Hour))
	if got := rec.keys(); len(got) != 3 || got[0] != "a" || got[1] != "b" || got[2] != "c" {
		t.Fatalf("settled %v, want [a b c]", got)
	}
	if _, ok := q.Due("a"); ok {
		t.Fatal("a settled entry keeps no deadline")
	}
	if due, ok := q.Due("late"); !ok || !due.Equal(base.Add(48*time.Hour)) {
		t.Fatalf("late is due %v %v", due, ok)
	}
	q.Settle(base.Add(3 * time.Hour))
	if got := rec.keys(); len(got) != 3 {
		t.Fatalf("a second settle at the same instant settled again: %v", got)
	}
}

func TestCancelAndRescheduleReplaceTheDeadline(t *testing.T) {
	rec := newRecorder()
	q := New(sim.MakeStore[Entry](nil, "deadline_cancel"), rec.settle)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	q.Schedule("cancelled", base.Add(time.Hour))
	q.Schedule("moved", base.Add(time.Hour))
	if !q.Cancel("cancelled") {
		t.Fatal("Cancel reports the deadline it dropped")
	}
	if q.Cancel("cancelled") {
		t.Fatal("a second Cancel finds nothing")
	}
	q.Schedule("moved", base.Add(5*time.Hour))

	q.Settle(base.Add(2 * time.Hour))
	if got := rec.keys(); len(got) != 0 {
		t.Fatalf("settled %v before any deadline", got)
	}
	q.Settle(base.Add(5 * time.Hour))
	if got := rec.keys(); len(got) != 1 || got[0] != "moved" {
		t.Fatalf("settled %v, want [moved]", got)
	}
}

func TestSettleMayScheduleTheKeyAgain(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var q *Queue
	rounds := 0
	q = New(sim.MakeStore[Entry](nil, "deadline_again"), func(key string, due time.Time) {
		rounds++
		if rounds == 1 {
			q.Schedule(key, due.Add(time.Hour))
		}
	})
	q.Schedule("waits", base)
	q.Settle(base)
	due, ok := q.Due("waits")
	if !ok || !due.Equal(base.Add(time.Hour)) {
		t.Fatalf("the rescheduled deadline is %v %v", due, ok)
	}
	q.Settle(base.Add(time.Hour))
	if _, ok := q.Due("waits"); ok || rounds != 2 {
		t.Fatalf("rounds %d, deadline kept %v", rounds, ok)
	}
}

func TestTimerSettlesAtTheDeadline(t *testing.T) {
	t.Cleanup(bg.Await)
	rec := newRecorder()
	q := New(sim.MakeStore[Entry](nil, "deadline_timer"), rec.settle)
	q.Start()
	q.Schedule("later", time.Now().Add(time.Hour))
	q.Schedule("soon", time.Now().Add(20*time.Millisecond))
	select {
	case key := <-rec.fired:
		if key != "soon" {
			t.Fatalf("settled %q first", key)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the timer never settled the due entry")
	}
	if _, ok := q.Due("later"); !ok {
		t.Fatal("the later deadline is still pending")
	}
}

func TestStartSettlesWhatCameDueWhileStopped(t *testing.T) {
	t.Cleanup(bg.Await)
	store := sim.MakeStore[Entry](nil, "deadline_restart")
	before := New(store, func(string, time.Time) { t.Error("a queue that never started settled") })
	before.Schedule("overdue", time.Now().Add(-time.Minute))

	rec := newRecorder()
	after := New(store, rec.settle)
	after.Start()
	select {
	case key := <-rec.fired:
		if key != "overdue" {
			t.Fatalf("settled %q", key)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a restarted queue did not settle the overdue entry")
	}
}
