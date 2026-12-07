package core

import (
	"context"
	"log/slog"
	"sync"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/events"
)

// interactionConcurrency bounds the interaction handlers that run away from
// the gateway dispatch goroutine. Disgo invokes listeners synchronously, so a
// slow handler would otherwise delay the acknowledgement of every interaction
// behind it.
const interactionConcurrency = 8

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

// reset reopens a group after stopAndWait has drained it.
func (w *workerGroup) reset() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.stopped = false
}

// backgroundWorkers is the process-wide group that Start drains during
// shutdown, after runCtx is cancelled and before the database closes.
var backgroundWorkers workerGroup

// RunBackground starts fn in a goroutine that Start waits for during shutdown.
// It reports false when shutdown has already begun, in which case fn is not
// started.
func RunBackground(fn func()) bool {
	return backgroundWorkers.run(fn)
}

// newInteractionListener runs the router off the dispatch goroutine. When all
// slots are busy it applies backpressure to the gateway rather than dropping an
// interaction, which would leave Discord without a response.
func newInteractionListener(ctx context.Context, next bot.EventListener, workers *workerGroup) bot.EventListener {
	slots := make(chan struct{}, interactionConcurrency)
	return bot.NewListenerFunc(func(e *events.InteractionCreate) {
		if ctx.Err() != nil {
			return
		}
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			return
		}
		if !workers.run(func() {
			defer func() { <-slots }()
			next.OnEvent(e)
		}) {
			<-slots
		}
	})
}
