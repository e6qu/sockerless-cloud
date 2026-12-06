package lro

import (
	"context"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/bg"
	"github.com/e6qu/sockerless-cloud/sim/signals"
)

type op struct {
	Status string `json:"status"`
	Result string `json:"result,omitempty"`
}

func running(o op) bool { return o.Status == "RUNNING" }

func newTracker(name string) *Tracker[op] {
	return New(sim.MakeStore[op](nil, name), running, signals.New[string]())
}

func TestRunEndsTheOperationWithItsWorkOutcome(t *testing.T) {
	t.Cleanup(bg.Await)
	tr := newTracker("lro_run")
	release := make(chan struct{})
	tr.Run("a", op{Status: "RUNNING"}, func() func(*op) {
		<-release
		return func(o *op) { o.Status, o.Result = "DONE", "built" }
	})
	if got, _ := tr.Get("a"); got.Status != "RUNNING" {
		t.Fatalf("before its work ends the operation reads %q", got.Status)
	}
	close(release)
	got, ok := tr.Await(context.Background(), "a")
	if !ok || got.Status != "DONE" || got.Result != "built" {
		t.Fatalf("Await = %+v %v, want the settled operation", got, ok)
	}
}

func TestAwaitReturnsTheRunningOperationWhenItsContextEnds(t *testing.T) {
	tr := newTracker("lro_bounded")
	tr.Record("a", op{Status: "RUNNING"})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	got, ok := tr.Await(ctx, "a")
	if !ok || got.Status != "RUNNING" {
		t.Fatalf("Await = %+v %v, want the operation still running", got, ok)
	}
	if _, ok := tr.Await(context.Background(), "missing"); ok {
		t.Fatal("Await found an operation nothing recorded")
	}
}

func TestFinishKeepsTheOutcomeOfAnOperationThatEnded(t *testing.T) {
	tr := newTracker("lro_finish")
	tr.Record("a", op{Status: "RUNNING"})
	if !tr.Finish("a", func(o *op) { o.Status, o.Result = "DONE", "cancelled" }) {
		t.Fatal("Finish did not end a running operation")
	}
	if tr.Finish("a", func(o *op) { o.Result = "late" }) {
		t.Fatal("Finish ended an operation twice")
	}
	if got, _ := tr.Get("a"); got.Result != "cancelled" {
		t.Fatalf("result = %q, want the first outcome", got.Result)
	}
	if tr.Finish("a2", func(o *op) { o.Status = "DONE" }) {
		t.Fatal("Finish ended an operation nothing recorded")
	}
}

// Progress written while an operation runs wakes no waiter.
func TestFinishThatLeavesTheOperationRunningAnnouncesNothing(t *testing.T) {
	tr := newTracker("lro_progress")
	tr.Record("a", op{Status: "RUNNING"})
	changed := tr.ended.Changed("a")
	if tr.Finish("a", func(o *op) { o.Result = "half" }) {
		t.Fatal("progress ended the operation")
	}
	select {
	case <-changed:
		t.Fatal("progress announced the operation's end")
	default:
	}
}

func TestRecoverSettlesOnlyTheOperationsLeftRunning(t *testing.T) {
	tr := newTracker("lro_recover")
	tr.Record("lost", op{Status: "RUNNING"})
	tr.Record("resumes", op{Status: "RUNNING"})
	tr.Record("ended", op{Status: "DONE", Result: "kept"})
	var seen []string
	tr.Recover(func(key string, o *op) {
		seen = append(seen, key)
		if key == "lost" {
			o.Status, o.Result = "DONE", "interrupted"
		}
	})
	if len(seen) != 2 {
		t.Fatalf("Recover visited %v, want the two running operations", seen)
	}
	if got, _ := tr.Get("lost"); got.Result != "interrupted" {
		t.Fatalf("lost = %+v", got)
	}
	if got, _ := tr.Get("resumes"); got.Status != "RUNNING" {
		t.Fatalf("resumes = %+v, want it still running", got)
	}
	if got, _ := tr.Get("ended"); got.Result != "kept" {
		t.Fatalf("ended = %+v", got)
	}
}

// One wait method can serve operations kept in several stores.
func TestTrackersSharingASignalWakeOneWaiter(t *testing.T) {
	ended := signals.New[string]()
	first := New(sim.MakeStore[op](nil, "lro_first"), running, ended)
	second := New(sim.MakeStore[op](nil, "lro_second"), running, ended)
	second.Record("b", op{Status: "RUNNING"})
	woken := ended.Changed("b")
	first.Record("a", op{Status: "DONE"})
	second.Finish("b", func(o *op) { o.Status = "DONE" })
	select {
	case <-woken:
	default:
		t.Fatal("the end of b in the second store woke no waiter on the shared signal")
	}
}
