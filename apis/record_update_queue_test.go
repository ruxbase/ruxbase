package apis

import (
	"context"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/core"
)

// ruxbase: the queue of modifier updates releases on every path and keeps no entry
func TestRecordUpdateQueue(t *testing.T) {
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: t.TempDir()})
	entries := func() int {
		queue := app.Store().Get(recordQueueStoreKey).(*recordQueue)
		queue.mu.Lock()
		defer queue.mu.Unlock()
		return len(queue.slots)
	}

	release := queueRecordUpdate(t.Context(), app, "a")

	// a disconnected client doesn't wait
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	start := time.Now()
	queueRecordUpdate(cancelled, app, "a")()
	if time.Since(start) >= recordQueueMaxWait {
		t.Fatal("expected the cancelled request not to wait")
	}

	// the wait is bounded and the holder keeps its slot
	start = time.Now()
	queueRecordUpdate(t.Context(), app, "a")()
	if waited := time.Since(start); waited < recordQueueMaxWait {
		t.Fatalf("expected a bounded wait, got %s", waited)
	}
	if entries() != 1 {
		t.Fatalf("expected the entry of the holder, got %d", entries())
	}

	// released also by a panic, and only once
	func() {
		defer func() { _ = recover() }()
		defer queueRecordUpdate(t.Context(), app, "b")()
		panic("test")
	}()
	release()
	release()

	if entries() != 0 {
		t.Fatalf("expected no entries, got %d", entries())
	}
}
