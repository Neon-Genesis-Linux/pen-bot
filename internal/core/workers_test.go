package core

import (
	"context"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/events"
)

func TestInteractionListenerDoesNotBlockDispatch(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started := make(chan struct{})
	release := make(chan struct{})
	next := bot.NewListenerFunc(func(*events.InteractionCreate) {
		close(started)
		<-release
	})
	var workers workerGroup
	listener := newInteractionListener(ctx, next, &workers)

	returned := make(chan struct{})
	go func() {
		listener.OnEvent(&events.InteractionCreate{})
		close(returned)
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not start")
	}
	select {
	case <-returned:
	case <-time.After(2 * time.Second):
		t.Fatal("dispatch waited for the handler")
	}
	close(release)
	workers.stopAndWait()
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
