package core

import (
	"testing"
	"time"
)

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
