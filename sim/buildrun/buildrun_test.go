package buildrun

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
)

// Steps that wait on nothing start together, and a step that waits on both
// starts only once both have succeeded.
func TestRunStartsEachStepOnceItsDependenciesSucceed(t *testing.T) {
	a, b := make(chan struct{}), make(chan struct{})
	var mu sync.Mutex
	var order []int
	err := Run(context.Background(), [][]int{{}, {}, {0, 1}}, func(ctx context.Context, step int) error {
		switch step {
		case 0:
			close(a)
			<-b
		case 1:
			<-a
			close(b)
		}
		mu.Lock()
		order = append(order, step)
		mu.Unlock()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if order[2] != 2 {
		t.Fatalf("the joining step ran before its dependencies finished: %v", order)
	}
}

// A failure cancels the steps still running with the failure as their cause,
// keeps its dependents from starting, and is what Run returns.
func TestRunStopsTheBuildAtTheFirstFailure(t *testing.T) {
	failure := errors.New("step 0 failed")
	started := make(chan struct{})
	var mu sync.Mutex
	var ran []int
	err := Run(context.Background(), [][]int{{}, {}, {0}}, func(ctx context.Context, step int) error {
		mu.Lock()
		ran = append(ran, step)
		mu.Unlock()
		switch step {
		case 0:
			<-started
			return failure
		case 1:
			close(started)
			<-ctx.Done()
			if !errors.Is(context.Cause(ctx), failure) {
				t.Errorf("the running step was cancelled by %v", context.Cause(ctx))
			}
			return ctx.Err()
		}
		return nil
	})
	if !errors.Is(err, failure) {
		t.Fatalf("Run returned %v, want the first failure", err)
	}
	if slices.Contains(ran, 2) {
		t.Fatalf("a step whose dependency failed ran: %v", ran)
	}
}

func TestRunRefusesABrokenGraph(t *testing.T) {
	for name, deps := range map[string][][]int{
		"unknown": {{3}},
		"cycle":   {{1}, {0}},
	} {
		err := Run(context.Background(), deps, func(context.Context, int) error {
			t.Fatalf("%s: a step ran", name)
			return nil
		})
		if err == nil || !strings.Contains(err.Error(), "step") {
			t.Errorf("%s: Run returned %v", name, err)
		}
	}
}

// A build stopped from outside starts no further step and returns the stop's
// cause.
func TestRunReturnsTheCauseTheBuildStoppedWith(t *testing.T) {
	stopped := errors.New("build timed out")
	ctx, cancel := context.WithCancelCause(context.Background())
	var ran []int
	err := Run(ctx, [][]int{{}, {0}}, func(ctx context.Context, step int) error {
		ran = append(ran, step)
		cancel(stopped)
		return nil
	})
	if !errors.Is(err, stopped) || len(ran) != 1 {
		t.Fatalf("Run returned %v after running %v", err, ran)
	}
}

// The engine's status line carries the pushed manifest's digest whichever
// image store it runs.
func TestPushedDigestReadsTheEngineStatusLine(t *testing.T) {
	const digest = "sha256:c64c687cbea9300178b30c95835354e34c4e4febc4badfe27102879de0483b5e"
	match := pushedDigest.FindStringSubmatch("t: digest: " + digest + " size: 1023")
	if match == nil || match[1] != digest {
		t.Fatalf("read %v", match)
	}
	if pushedDigest.MatchString("Pushed") {
		t.Fatal("a layer status matched")
	}
}
