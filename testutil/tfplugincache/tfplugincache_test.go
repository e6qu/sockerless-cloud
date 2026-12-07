package tfplugincache

import (
	"sync"
	"sync/atomic"
	"testing"
)

func TestLockAdmitsOneHolderAtATime(t *testing.T) {
	t.Setenv("TF_PLUGIN_CACHE_DIR", t.TempDir())
	var holders, most atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			unlock, err := Lock()
			if err != nil {
				t.Error(err)
				return
			}
			n := holders.Add(1)
			for {
				m := most.Load()
				if n <= m || most.CompareAndSwap(m, n) {
					break
				}
			}
			holders.Add(-1)
			unlock()
		}()
	}
	wg.Wait()
	if most.Load() != 1 {
		t.Fatalf("%d holders held the lock at once", most.Load())
	}
}

func TestLockWithoutAPluginCache(t *testing.T) {
	t.Setenv("TF_PLUGIN_CACHE_DIR", "")
	unlock, err := Lock()
	if err != nil {
		t.Fatal(err)
	}
	unlock()
}
