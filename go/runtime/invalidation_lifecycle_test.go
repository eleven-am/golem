package runtime

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/eleven-am/golem/go/events"
)

type lifecycleMemberStream struct {
	closes  atomic.Int64
	onClose func()
}

func (stream *lifecycleMemberStream) Close() error {
	stream.closes.Add(1)
	if stream.onClose != nil {
		stream.onClose()
	}
	return nil
}

func expectLifecycleEndedWith(t *testing.T, lifecycle *invalidationLifecycle, code events.ErrorCode) error {
	t.Helper()
	select {
	case <-lifecycle.context.Done():
	default:
		t.Fatal("the lifecycle context is still live")
	}
	failure := lifecycle.wait(context.Background())
	if got, ok := events.CodeOf(failure); !ok || got != code {
		t.Fatalf("terminal failure = %v, want %s", failure, code)
	}
	return failure
}

func TestInvalidationLifecycleKeepsTheFirstFailure(t *testing.T) {
	lifecycle := newInvalidationLifecycle(context.Background(), func() {})
	lifecycle.end(dependencyChangedFailure())
	lifecycle.end(events.Failure(events.CodeSubscriptionCancelled))
	lifecycle.end(events.Failure(events.CodeSubscriptionSourceClosed))
	failure := expectLifecycleEndedWith(t, lifecycle, events.CodeSubscriptionResync)
	if reason, ok := events.ReasonOf(failure); !ok || reason != events.ReasonDependencyChanged {
		t.Fatalf("terminal failure = %v, want reason %s", failure, events.ReasonDependencyChanged)
	}
}

func TestInvalidationLifecycleClosesAdoptedStreamsWhenItEnds(t *testing.T) {
	lifecycle := newInvalidationLifecycle(context.Background(), func() {})
	early := &lifecycleMemberStream{}
	if !lifecycle.adopt(early) {
		t.Fatal("a live lifecycle refused a member stream")
	}
	if got := early.closes.Load(); got != 0 {
		t.Fatalf("a live lifecycle closed its member stream %d times", got)
	}
	if lifecycle.finished() {
		t.Fatal("a live lifecycle reported that it had finished")
	}
	lifecycle.end(dependencyChangedFailure())
	if !lifecycle.finished() {
		t.Fatal("an ended lifecycle reported that it had not finished")
	}
	if got := early.closes.Load(); got != 1 {
		t.Fatalf("ending closed the adopted stream %d times, want 1", got)
	}
	late := &lifecycleMemberStream{}
	if lifecycle.adopt(late) {
		t.Fatal("an ended lifecycle adopted a member stream")
	}
	if got := late.closes.Load(); got != 1 {
		t.Fatalf("adopting after the end closed the stream %d times, want 1", got)
	}
	if got := early.closes.Load(); got != 1 {
		t.Fatalf("a refused adoption closed the earlier stream again: %d closes", got)
	}
}

func TestInvalidationLifecycleReleasesTheReservationOnce(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var releases atomic.Int64
	lifecycle := newInvalidationLifecycle(ctx, func() { releases.Add(1) })
	if got := releases.Load(); got != 0 {
		t.Fatalf("a live lifecycle released its reservation %d times", got)
	}
	lifecycle.end(dependencyChangedFailure())
	lifecycle.end(events.Failure(events.CodeSubscriptionCancelled))
	cancel()
	stream := &invalidationStream{lifecycle: lifecycle}
	if err := stream.Close(); err != nil {
		t.Fatal(err)
	}
	if got := releases.Load(); got != 1 {
		t.Fatalf("the reservation was released %d times, want 1", got)
	}
	expectLifecycleEndedWith(t, lifecycle, events.CodeSubscriptionResync)
}

func TestInvalidationLifecycleEndsCancelledWithTheCallerContext(t *testing.T) {
	type valueKey struct{}
	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), valueKey{}, "kept"))
	lifecycle := newInvalidationLifecycle(ctx, func() {})
	if lifecycle.context.Value(valueKey{}) != "kept" {
		t.Fatal("the lifecycle context lost the caller's values")
	}
	waiting, stop := context.WithCancel(context.Background())
	stop()
	failure := lifecycle.wait(waiting)
	if code, ok := events.CodeOf(failure); !ok || code != events.CodeSubscriptionCancelled || !errors.Is(failure, context.Canceled) {
		t.Fatalf("an ended wait context returned %v, want %s wrapping the context error", failure, events.CodeSubscriptionCancelled)
	}
	if lifecycle.context.Err() != nil {
		t.Fatal("an ended wait context ended the subscription")
	}
	cancel()
	<-lifecycle.context.Done()
	failure = expectLifecycleEndedWith(t, lifecycle, events.CodeSubscriptionCancelled)
	if !errors.Is(failure, context.Canceled) {
		t.Fatalf("terminal failure = %v, want it to wrap the caller's context error", failure)
	}
}

func TestInvalidationLifecycleConcurrentChangeAndCloseEndOnce(t *testing.T) {
	for iteration := 0; iteration < 1000; iteration++ {
		var releases atomic.Int64
		lifecycle := newInvalidationLifecycle(context.Background(), func() { releases.Add(1) })
		member := &lifecycleMemberStream{onClose: func() { lifecycle.end(events.Failure(events.CodeSubscriptionCancelled)) }}
		if !lifecycle.adopt(member) {
			t.Fatal("a live lifecycle refused a member stream")
		}
		stream := &invalidationStream{lifecycle: lifecycle}
		start := make(chan struct{})
		var finished sync.WaitGroup
		finished.Add(2)
		go func() {
			defer finished.Done()
			<-start
			lifecycle.end(dependencyChangedFailure())
		}()
		go func() {
			defer finished.Done()
			<-start
			_ = stream.Close()
		}()
		close(start)
		failure := stream.Wait(context.Background())
		finished.Wait()
		code, ok := events.CodeOf(failure)
		if !ok || code != events.CodeSubscriptionResync && code != events.CodeSubscriptionCancelled {
			t.Fatalf("iteration %d: terminal failure = %v, want %s or %s", iteration, failure, events.CodeSubscriptionResync, events.CodeSubscriptionCancelled)
		}
		if again := stream.Wait(context.Background()); again != failure {
			t.Fatalf("iteration %d: terminal failure changed from %v to %v", iteration, failure, again)
		}
		if releases.Load() != 1 || member.closes.Load() != 1 {
			t.Fatalf("iteration %d: releases=%d member closes=%d, want 1 and 1", iteration, releases.Load(), member.closes.Load())
		}
	}
}
