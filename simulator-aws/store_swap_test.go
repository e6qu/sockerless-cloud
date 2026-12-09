package main

import (
	"testing"

	"github.com/e6qu/sockerless-cloud/sim"
)

// swapInFreshStore gives the test an empty store in place of *store, so it
// runs alone as it runs after the tests that opened the simulator's stores.
func swapInFreshStore[T any](t *testing.T, store *sim.Store[T]) {
	saved := *store
	t.Cleanup(func() { *store = saved })
	*store = sim.NewStateStore[T]()
}
