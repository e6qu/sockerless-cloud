package idem

import (
	"errors"
	"sync"
	"testing"
	"time"
)

type launch struct {
	Image string
	Count int
}

func TestLedgerReplaysARetryAndRefusesAMismatch(t *testing.T) {
	ledger := New[string](nil, "idem_replay", 0)
	runs := 0
	create := func() (string, error) {
		runs++
		return "i-1", nil
	}
	got, replayed, err := ledger.Do("us-east-1", "token", launch{"ami-1", 1}, create)
	if err != nil || replayed || got != "i-1" {
		t.Fatalf("first request: %q, %v, %v", got, replayed, err)
	}
	got, replayed, err = ledger.Do("us-east-1", "token", launch{"ami-1", 1}, create)
	if err != nil || !replayed || got != "i-1" || runs != 1 {
		t.Fatalf("retry: %q, %v, %v after %d runs", got, replayed, err, runs)
	}
	if recorded, _, err := ledger.Do("us-east-1", "token", launch{"ami-1", 2}, create); !errors.Is(err, ErrMismatch) || recorded != "i-1" {
		t.Fatalf("a retry with other parameters: %q, %v, want the recorded result and ErrMismatch", recorded, err)
	}
	if _, replayed, err := ledger.Do("us-east-1b", "token", launch{"ami-1", 2}, create); err != nil || replayed {
		t.Fatalf("another scope runs anew: %v, %v", replayed, err)
	}
	if _, replayed, _ := ledger.Do("us-east-1", "", launch{"ami-1", 1}, create); replayed || runs != 3 {
		t.Fatalf("no token runs every time: replayed %v after %d runs", replayed, runs)
	}
}

func TestLedgerRecordsNothingForAFailedCreate(t *testing.T) {
	ledger := New[string](nil, "idem_failed", 0)
	failure := errors.New("capacity")
	if _, _, err := ledger.Do("s", "token", launch{"ami-1", 1}, func() (string, error) { return "", failure }); !errors.Is(err, failure) {
		t.Fatalf("got %v", err)
	}
	if _, replayed, err := ledger.Do("s", "token", launch{"ami-1", 1}, func() (string, error) { return "i-2", nil }); err != nil || replayed {
		t.Fatalf("the retry after a failure runs: %v, %v", replayed, err)
	}
}

func TestLedgerSerializesConcurrentRetries(t *testing.T) {
	ledger := New[int](nil, "idem_concurrent", 0)
	var mu sync.Mutex
	runs := 0
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			_, _, _ = ledger.Do("s", "token", launch{"ami-1", 1}, func() (int, error) {
				mu.Lock()
				defer mu.Unlock()
				runs++
				return runs, nil
			})
		})
	}
	wg.Wait()
	if runs != 1 {
		t.Fatalf("create ran %d times for one token", runs)
	}
}

func TestLedgerLetsATokenLapseAfterItsWindow(t *testing.T) {
	ledger := New[string](nil, "idem_window", time.Minute)
	created := time.Now()
	if _, _, err := ledger.Do("s", "token", launch{"ami-1", 1}, func() (string, error) { return "b-1", nil }); err != nil {
		t.Fatal(err)
	}
	if due, ok := ledger.expiry.Due("s\x00token"); !ok || due.Before(created.Add(time.Minute)) {
		t.Fatalf("the token expires at %v, %v", due, ok)
	}
	ledger.expiry.Settle(created.Add(time.Minute))
	ledger.store.Update("s\x00token", func(e *entry[string]) { e.Created = created.Add(-time.Minute) })
	ledger.expiry.Settle(created.Add(2 * time.Minute))
	if _, ok := ledger.store.Get("s\x00token"); ok {
		t.Fatal("a lapsed token stays in the ledger")
	}
	if got, replayed, err := ledger.Do("s", "token", launch{"ami-1", 2}, func() (string, error) { return "b-2", nil }); err != nil || replayed || got != "b-2" {
		t.Fatalf("a lapsed token is new again: %q, %v, %v", got, replayed, err)
	}
}

func TestLedgerLetsATokenLapseWhenItsResultSaysSo(t *testing.T) {
	ledger := New[string](nil, "idem_lapse_when", 24*time.Hour)
	stopped := map[string]bool{}
	ledger.LapseWhen(func(task string, _ time.Time) bool { return stopped[task] })
	runs := 0
	create := func() (string, error) {
		runs++
		return "task-" + string(rune('0'+runs)), nil
	}
	first, _, err := ledger.Do("cluster", "token", launch{"web", 1}, create)
	if err != nil {
		t.Fatal(err)
	}
	if got, replayed, err := ledger.Do("cluster", "token", launch{"web", 1}, create); err != nil || !replayed || got != first {
		t.Fatalf("a retry while the task runs: %q, %v, %v", got, replayed, err)
	}
	stopped[first] = true
	got, replayed, err := ledger.Do("cluster", "token", launch{"web", 2}, create)
	if err != nil || replayed || got == first || runs != 2 {
		t.Fatalf("a lapsed token runs anew with any parameters: %q, %v, %v after %d runs", got, replayed, err, runs)
	}
}
