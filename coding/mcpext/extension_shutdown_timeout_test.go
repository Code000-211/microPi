package mcpext

import (
	"context"
	"testing"
	"time"
)

// µPi: guards that Extension.sessionShutdown and Connection.Close bound their teardown wait
// so a stalled MCP server close, OAuth settle, or background task cannot deadlock /new.
func TestSessionShutdownBoundsStalledTeardown(t *testing.T) {
	orig := mcpShutdownTimeoutNs.Swap(int64(60 * time.Millisecond))
	t.Cleanup(func() { mcpShutdownTimeoutNs.Store(orig) })

	ext := New(nil, Options{})
	started := make(chan struct{})
	release := make(chan struct{})
	t.Cleanup(func() {
		close(release)
		ext.background.Wait()
	})

	ext.background.Go(func() {
		close(started)
		<-release
	})
	<-started

	// Also attach a connection whose settled hook blocks until ctx.Done().
	conn := &Connection{
		closedCh:    make(chan struct{}),
		endLifetime: func() {},
		settled: func(ctx context.Context) {
			<-ctx.Done()
		},
	}
	srv := &server{}
	srv.connection.Store(conn)
	ext.mu.Lock()
	ext.servers = []*server{srv}
	ext.mu.Unlock()

	done := make(chan struct{})
	go func() {
		defer close(done)
		ext.sessionShutdown(context.Background())
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Extension.sessionShutdown hung on stalled MCP teardown")
	}
}
