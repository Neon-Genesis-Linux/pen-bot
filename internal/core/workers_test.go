package core

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestWorkerGroupConcurrentRunAndStop(t *testing.T) {
	var workers workerGroup
	release := make(chan struct{})
	if !workers.run(func() { <-release }) {
		t.Fatal("initial work did not start")
	}

	const callers = 32
	var accepted, completed atomic.Int32
	var contenders sync.WaitGroup
	for range callers {
		contenders.Add(1)
		go func() {
			defer contenders.Done()
			workers.run(func() {
				accepted.Add(1)
				defer completed.Add(1)
				<-release
			})
		}()
	}

	stopped := make(chan struct{})
	go func() {
		workers.stopAndWait()
		close(stopped)
	}()
	contenders.Wait()
	close(release)
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("stopAndWait did not return after concurrent work finished")
	}
	if accepted.Load() != completed.Load() {
		t.Fatalf("accepted %d work items but completed %d", accepted.Load(), completed.Load())
	}
	if workers.run(func() {}) {
		t.Fatal("work started after shutdown began")
	}
}

func TestWorkerGroupWaitsForRunningWork(t *testing.T) {
	var workers workerGroup
	started := make(chan struct{})
	release := make(chan struct{})
	if !workers.run(func() {
		close(started)
		<-release
	}) {
		t.Fatal("work did not start")
	}
	<-started

	stopped := make(chan struct{})
	go func() {
		workers.stopAndWait()
		close(stopped)
	}()
	select {
	case <-stopped:
		t.Fatal("stopAndWait returned while work was running")
	case <-time.After(10 * time.Millisecond):
	}
	if workers.run(func() {}) {
		t.Fatal("work started after shutdown began")
	}
	close(release)
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("stopAndWait did not return after work finished")
	}

	workers.reset()
	ran := make(chan struct{})
	if !workers.run(func() { close(ran) }) {
		t.Fatal("work did not start after reset")
	}
	<-ran
	workers.stopAndWait()
}
