// Package deadline settles records whose state changes when a time comes: a
// soft-deleted secret purged when its recovery window ends, a key deleted when
// its waiting period ends, a key version destroyed when its scheduled
// destruction comes due.
//
// A Queue persists each deadline in its own store, ordered by due time, and
// keeps one sim/bg timer armed for the earliest. A restarted simulator
// re-arms from the store and settles at once what came due while it was down.
package deadline

import (
	"fmt"
	"sync"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/bg"
)

// Entry is one persisted deadline.
type Entry struct {
	Key string    `json:"key"`
	Due time.Time `json:"due"`
}

// Store ids: byKey holds an entry under its key, byDue under its due time so
// ListPrefix returns the queue in due order.
const (
	byKey = "k/"
	byDue = "d/"
)

func dueID(e Entry) string {
	return fmt.Sprintf("%s%020d/%s", byDue, e.Due.UnixNano(), e.Key)
}

// Queue holds the deadlines of one kind of record.
type Queue struct {
	store  sim.Store[Entry]
	settle func(key string, due time.Time)

	mu      sync.Mutex
	started bool
	timer   *bg.Timer
	armed   time.Time
}

// New returns a queue over store that calls settle for each entry once its due
// time has passed. settle runs on the queue's timer, never on a request. A
// request can cancel the deadline while settle is on its way, so settle checks
// that the record still awaits it and tolerates a record already gone. It may
// Schedule the key again, which keeps the entry under its new due time.
func New(store sim.Store[Entry], settle func(key string, due time.Time)) *Queue {
	return &Queue{store: store, settle: settle}
}

// Start arms the queue from what its store holds. Call it once the stores
// settle reads are in place.
func (q *Queue) Start() {
	q.mu.Lock()
	q.started = true
	q.mu.Unlock()
	q.rearm()
}

// Schedule sets key's deadline to due, replacing any it had.
func (q *Queue) Schedule(key string, due time.Time) {
	q.mu.Lock()
	q.removeLocked(key)
	e := Entry{Key: key, Due: due.UTC()}
	q.store.Put(byKey+key, e)
	q.store.Put(dueID(e), e)
	earlier := q.timer == nil || !q.timer.Pending() || e.Due.Before(q.armed)
	q.mu.Unlock()
	if earlier {
		q.rearm()
	}
}

// Cancel drops key's deadline, reporting whether it had one.
func (q *Queue) Cancel(key string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.removeLocked(key)
}

// Due returns key's deadline.
func (q *Queue) Due(key string) (time.Time, bool) {
	e, ok := q.store.Get(byKey + key)
	return e.Due, ok
}

func (q *Queue) removeLocked(key string) bool {
	e, ok := q.store.Get(byKey + key)
	if !ok {
		return false
	}
	q.store.Delete(dueID(e))
	q.store.Delete(byKey + key)
	return true
}

// Settle settles, in due order, every entry due at or before now.
func (q *Queue) Settle(now time.Time) {
	for _, keyed := range q.store.ListPrefix(byDue) {
		e := keyed.Item
		if e.Due.After(now) {
			return
		}
		if current, ok := q.store.Get(byKey + e.Key); ok && current.Due.Equal(e.Due) {
			q.settle(e.Key, e.Due)
		}
		q.mu.Lock()
		if current, ok := q.store.Get(byKey + e.Key); ok && current.Due.Equal(e.Due) {
			q.removeLocked(e.Key)
		}
		q.store.Delete(keyed.ID)
		q.mu.Unlock()
	}
}

// rearm points the timer at the earliest deadline, settling first whatever is
// already due.
func (q *Queue) rearm() {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.started {
		return
	}
	if q.timer != nil {
		q.timer.Stop()
		q.timer = nil
	}
	queue := q.store.ListPrefix(byDue)
	if len(queue) == 0 {
		return
	}
	q.armed = queue[0].Item.Due
	q.timer = bg.AfterFunc(time.Until(q.armed), func() {
		q.Settle(time.Now())
		q.rearm()
	})
}
