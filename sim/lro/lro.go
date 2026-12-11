// Package lro tracks long-running operations: records that start running, do
// their work away from the request that began them, and end once, with a
// result or an error.
//
// Each cloud keeps its own record and wire shape — a google.longrunning
// Operation, a compute#operation, an Azure Resource Manager operation status —
// and tells the tracker which records are still running. The tracker persists
// them, runs their work on sim/bg, announces each one that ends to the waiters
// on it, and hands a restarted simulator the operations its predecessor left
// running, which each cloud settles its own way.
package lro

import (
	"context"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/bg"
	"github.com/e6qu/sockerless-cloud/sim/signals"
)

// Tracker holds the operations of one store.
type Tracker[T any] struct {
	store   sim.Store[T]
	running func(T) bool
	ended   *signals.Keyed[string]
}

// New tracks the operations in store. running reports whether an operation has
// yet to end. ended receives the key of every operation that ends; trackers
// over several stores whose operations one wait method serves share it.
func New[T any](store sim.Store[T], running func(T) bool, ended *signals.Keyed[string]) *Tracker[T] {
	return &Tracker[T]{store: store, running: running, ended: ended}
}

// Get returns the operation at key.
func (t *Tracker[T]) Get(key string) (T, bool) { return t.store.Get(key) }

// Record stores op under key as it stands: one that ended before the request
// returned, or one still running whose work its caller drives and ends with
// Finish.
func (t *Tracker[T]) Record(key string, op T) {
	t.store.Put(key, op)
	if !t.running(op) {
		t.ended.Announce(key)
	}
}

// Run records op, still running, and does work on sim/bg. work returns the
// settle that writes the operation's outcome, and Finish applies it.
func (t *Tracker[T]) Run(key string, op T, work func() func(*T)) {
	t.store.Put(key, op)
	bg.Go(func() { t.Finish(key, work()) })
}

// Finish applies settle to the operation at key while it runs and reports
// whether it ended. settle may leave it running, to record progress. An
// operation that already ended keeps its outcome; a cancel and the work it
// cancelled can both try to end one.
func (t *Tracker[T]) Finish(key string, settle func(*T)) bool {
	ended := false
	t.store.Update(key, func(op *T) {
		if !t.running(*op) {
			return
		}
		settle(op)
		ended = !t.running(*op)
	})
	if ended {
		t.ended.Announce(key)
	}
	return ended
}

// Await returns the operation at key once it has ended, or as it stands when
// ctx ends first; the caller bounds the wait through ctx. It reports false
// when no operation has the key.
func (t *Tracker[T]) Await(ctx context.Context, key string) (T, bool) {
	_ = t.ended.Await(ctx, key, func() bool {
		op, ok := t.store.Get(key)
		return !ok || !t.running(op)
	})
	return t.store.Get(key)
}

// Recover hands settle each operation still running, under the store's lock,
// and announces each it ended. Call it before serving requests: an operation
// still running then lost its work with the previous process. A cloud that
// fails such an operation ends it in settle; one whose work resumes from the
// resource's own state leaves it running.
func (t *Tracker[T]) Recover(settle func(key string, op *T)) {
	for _, row := range t.store.ListPrefix("") {
		if !t.running(row.Item) {
			continue
		}
		key := row.ID
		t.Finish(key, func(op *T) { settle(key, op) })
	}
}
