package ai

import (
	"sync"
	"sync/atomic"
	"testing"
)

// A wait that ends while provider reactions are still running must resume after they finish, whatever the goroutine scheduling: Pi settles such a wait from a callback that runs only when the microtask queue is empty. Under a ready-queue resume the continuation lands inside the chain.
func TestAwaitExternalResumesAfterConcurrentReactionsDrain(t *testing.T) {
	const steps = 20000
	for run := range 20 {
		executor := &continuationExecutor{}
		var done atomic.Int64
		var chain func(int)
		chain = func(n int) {
			done.Add(1)
			if n+1 < steps {
				executor.post(func() { chain(n + 1) })
			}
		}
		started := make(chan struct{})
		var workers sync.WaitGroup
		executor.run(func(turn *continuationTurn) {
			observation := &StreamObservation{turn: turn}
			executor.mu.Lock()
			executor.observation = observation
			executor.mu.Unlock()
			defer observation.end()
			err := observation.AwaitExternal(func() error {
				// The response arrives while the provider's chain is running on another goroutine.
				workers.Go(func() { executor.post(func() { close(started); chain(0) }) })
				<-started
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if got := done.Load(); got != steps {
				t.Fatalf("run %d: continuation resumed after %d of %d provider reactions", run, got, steps)
			}
		})
		workers.Wait()
	}
}
