// Package idem replays a request a client retries under the same idempotency
// token: the first request carrying a token runs, a retry with the same
// parameters gets the first one's result without running again, and a retry
// with different parameters is refused. AWS calls the token ClientToken,
// clientToken or idempotencyToken; Google Cloud calls it requestId.
//
// A Ledger persists one entry per scope and token. A token the cloud honours
// for a bounded window expires on a sim/deadline queue, so the ledger holds
// only the tokens still in force.
package idem

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/deadline"
)

// ErrMismatch is the refusal of a token a previous request used with other
// parameters.
var ErrMismatch = errors.New("the idempotency token was already used with different parameters")

type entry[T any] struct {
	Digest  string    `json:"digest"`
	Result  T         `json:"result"`
	Created time.Time `json:"created"`
}

// Ledger records the result of each request that carried a token.
type Ledger[T any] struct {
	store  sim.Store[entry[T]]
	window time.Duration
	expiry *deadline.Queue
	locks  *sim.KeyedLocks
	lapsed func(result T, now time.Time) bool
}

// New returns a ledger over the table named table. A window of zero keeps a
// token in force for the ledger's life; any other window lets the token lapse
// that long after the request that first carried it.
func New[T any](db *sql.DB, table string, window time.Duration) *Ledger[T] {
	l := &Ledger[T]{
		store:  sim.MakeStore[entry[T]](db, table),
		window: window,
		locks:  sim.NewKeyedLocks(),
	}
	if window > 0 {
		l.expiry = deadline.New(sim.MakeStore[deadline.Entry](db, table+"_expiry"), l.expire)
		l.expiry.Start()
	}
	return l
}

// LapseWhen lets a token lapse before its window ends once lapsed reports
// true of the result it recorded, as Amazon ECS lets a RunTask token lapse an
// hour after its tasks stop. Call it before the ledger serves a request.
func (l *Ledger[T]) LapseWhen(lapsed func(result T, now time.Time) bool) {
	l.lapsed = lapsed
}

func (l *Ledger[T]) expire(key string, _ time.Time) {
	unlock := l.locks.Lock(key)
	defer unlock()
	if e, ok := l.store.Get(key); ok && !l.inForce(e, time.Now()) {
		l.store.Delete(key)
	}
}

func (l *Ledger[T]) inForce(e entry[T], now time.Time) bool {
	if l.lapsed != nil && l.lapsed(e.Result, now) {
		return false
	}
	return l.window == 0 || now.Sub(e.Created) < l.window
}

// Digest fingerprints a request's parameters. Pass the request without the
// token itself and without the members the cloud ignores when it compares a
// retry, such as the Region.
func Digest(request any) string {
	encoded, err := json.Marshal(request)
	if err != nil {
		panic(fmt.Sprintf("idem: encode request: %v", err))
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

// Do runs create at most once for scope and token while the token is in
// force. A retry whose request has the same Digest returns the recorded result
// with replayed true; one whose request differs returns ErrMismatch with the
// recorded result, which some clouds name in the refusal. An empty
// token runs create every time. A failed create records nothing, so the
// client's retry runs again. Requests carrying one token serialize on it.
func (l *Ledger[T]) Do(scope, token string, request any, create func() (T, error)) (result T, replayed bool, err error) {
	if token == "" {
		result, err = create()
		return result, false, err
	}
	key := scope + "\x00" + token
	unlock := l.locks.Lock(key)
	defer unlock()
	digest := Digest(request)
	now := time.Now()
	if e, ok := l.store.Get(key); ok && l.inForce(e, now) {
		if e.Digest != digest {
			return e.Result, false, ErrMismatch
		}
		return e.Result, true, nil
	}
	result, err = create()
	if err != nil {
		return result, false, err
	}
	l.store.Put(key, entry[T]{Digest: digest, Result: result, Created: now})
	if l.expiry != nil {
		l.expiry.Schedule(key, now.Add(l.window))
	}
	return result, false, nil
}
