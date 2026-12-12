package core

import (
	"log/slog"
	"sync"
)

// workerGroup tracks spawned work so shutdown can wait for it. add refuses
// new work once stopAndWait has begun, which makes Add and Wait safe to race.
type workerGroup struct {
	mu      sync.Mutex
	group   sync.WaitGroup
	stopped bool
}

func (w *workerGroup) add() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.stopped {
		return false
	}
	w.group.Add(1)
	return true
}

func (w *workerGroup) done() {
	w.group.Done()
}

func (w *workerGroup) run(fn func()) bool {
	if !w.add() {
		return false
	}
	go func() {
		defer w.done()
		defer func() {
			if r := recover(); r != nil {
				slog.Error("background work panicked", "recover", r)
			}
		}()
		fn()
	}()
	return true
}

func (w *workerGroup) stopAndWait() {
	w.mu.Lock()
	w.stopped = true
	w.mu.Unlock()
	w.group.Wait()
}

// reset reopens a group after stopAndWait has drained it. It must not run
// concurrently with stopAndWait, which releases its lock before waiting.
func (w *workerGroup) reset() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.stopped = false
}

// backgroundWorkers is the process-wide group that Start drains during
// shutdown, after the run context is cancelled.
var backgroundWorkers workerGroup

// RunBackground starts fn in a goroutine that Start waits for during shutdown.
// It reports false when shutdown has already begun, in which case fn is not
// started.
func RunBackground(fn func()) bool {
	return backgroundWorkers.run(fn)
}
