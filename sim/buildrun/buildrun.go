// Package buildrun carries out a build service's steps: Cloud Build's steps
// under their waitFor, ACR Tasks' steps under their when.
//
// Run starts each step once every step it depends on has succeeded, runs as
// many at once as the graph allows, and stops the rest when one fails. Push
// sends an image the build produced to its registry and returns the digest
// the registry stored, which each service reports with the build. Each
// service still runs a step its own way and decides which failures it
// tolerates.
package buildrun

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"iter"
	"regexp"
	"sync"

	"github.com/moby/moby/api/types/jsonstream"
	"github.com/moby/moby/client"
)

// Run calls run for each step once every step deps names for it has
// succeeded, concurrently wherever the graph allows. deps[i] holds the
// indexes of the steps step i waits for.
//
// A run that returns an error fails the build: Run cancels the context of
// every step still running, with that error as its cause, and starts no
// other. A step whose dependency failed, or that the build stopped before it
// began, never runs. Run returns the first failure, else the cause ctx ended
// with, else nil. A dependency that names no step or closes a cycle is
// refused before any step runs.
func Run(ctx context.Context, deps [][]int, run func(ctx context.Context, step int) error) error {
	if err := checkGraph(deps); err != nil {
		return err
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	done := make([]chan struct{}, len(deps))
	for i := range done {
		done[i] = make(chan struct{})
	}
	succeeded := make([]bool, len(deps))
	var mu sync.Mutex
	var failure error
	var wg sync.WaitGroup
	for i := range deps {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer close(done[i])
			for _, dep := range deps[i] {
				select {
				case <-done[dep]:
				case <-ctx.Done():
					return
				}
				mu.Lock()
				ok := succeeded[dep]
				mu.Unlock()
				if !ok {
					return
				}
			}
			if ctx.Err() != nil {
				return
			}
			if err := run(ctx, i); err != nil {
				mu.Lock()
				if failure == nil && ctx.Err() == nil {
					failure = err
				}
				mu.Unlock()
				cancel(err)
				return
			}
			mu.Lock()
			succeeded[i] = true
			mu.Unlock()
		}()
	}
	wg.Wait()
	if failure != nil {
		return failure
	}
	if cause := context.Cause(ctx); cause != nil && !errors.Is(cause, context.Canceled) {
		return cause
	}
	return ctx.Err()
}

func checkGraph(deps [][]int) error {
	const (
		unvisited = iota
		visiting
		visited
	)
	state := make([]int, len(deps))
	var visit func(int) error
	visit = func(i int) error {
		switch state[i] {
		case visiting:
			return fmt.Errorf("step %d depends on itself through its dependencies", i)
		case visited:
			return nil
		}
		state[i] = visiting
		for _, dep := range deps[i] {
			if dep < 0 || dep >= len(deps) {
				return fmt.Errorf("step %d depends on step %d, which does not exist", i, dep)
			}
			if err := visit(dep); err != nil {
				return err
			}
		}
		state[i] = visited
		return nil
	}
	for i := range deps {
		if err := visit(i); err != nil {
			return err
		}
	}
	return nil
}

// Push pushes ref from the engine to its registry with registryAuth, the
// engine API credential for that registry ("" for none), writes the push's
// progress to progress as the docker CLI prints it to a non-terminal, and
// returns the manifest digest the registry stored.
func Push(ctx context.Context, engine *client.Client, ref, registryAuth string, progress io.Writer) (string, error) {
	if registryAuth == "" {
		// moby refuses a push without X-Registry-Auth, so send the empty
		// AuthConfig the docker CLI sends for a registry it holds no login for.
		registryAuth = base64.URLEncoding.EncodeToString([]byte("{}"))
	}
	push, err := engine.ImagePush(ctx, ref, client.ImagePushOptions{RegistryAuth: registryAuth})
	if err != nil {
		return "", err
	}
	defer func() { _ = push.Close() }()
	var digest string
	err = WriteProgress(progress, push.JSONMessages(ctx), func(m jsonstream.Message) {
		if match := pushedDigest.FindStringSubmatch(m.Status); match != nil {
			digest = match[1]
		}
	})
	if err != nil {
		return "", err
	}
	if digest == "" {
		return "", fmt.Errorf("the engine reported no digest for %s", ref)
	}
	return digest, nil
}

// pushedDigest matches the status line both of the engine's image stores
// print once the registry holds the manifest; only the graph-driver store
// also sends the digest as an aux message.
var pushedDigest = regexp.MustCompile(`: digest: (sha256:[0-9a-f]{64}) size: [0-9]+$`)

// WriteProgress prints an engine progress stream to w as the docker CLI does
// to a non-terminal, hands each message to observe when observe is not nil,
// and returns the stream's terminal error.
func WriteProgress(w io.Writer, messages iter.Seq2[jsonstream.Message, error], observe func(jsonstream.Message)) error {
	for m, err := range messages {
		if err != nil {
			return err
		}
		if m.Error != nil {
			return m.Error
		}
		if observe != nil {
			observe(m)
		}
		switch {
		case m.Stream != "":
			_, _ = io.WriteString(w, m.Stream)
		case m.Status == "" || m.Progress != nil:
		case m.ID != "":
			_, _ = fmt.Fprintf(w, "%s: %s\n", m.ID, m.Status)
		default:
			_, _ = fmt.Fprintln(w, m.Status)
		}
	}
	return nil
}
