package handle

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	providerfault "github.com/eleven-am/golem/go/internal/provider/fault"
	internalsqlite "github.com/eleven-am/golem/go/provider/sqlite/internal/engine"
)

func TestWriterAdmissionPreservesArrivalOrderAcrossCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var admission writeAdmission
	release, err := admission.acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}

	type grant struct {
		writer  int
		release func()
		err     error
	}
	grants := make(chan grant, 4)
	queue := func(writer, waiting int, ctx context.Context) {
		t.Helper()
		go func() {
			release, err := admission.acquire(ctx)
			grants <- grant{writer: writer, release: release, err: err}
		}()
		for {
			admission.mu.Lock()
			queued := admission.waiters.Len()
			admission.mu.Unlock()
			if queued == waiting {
				return
			}
			select {
			case <-ctx.Done():
				t.Fatalf("writer %d did not queue: %v", writer, ctx.Err())
			case <-time.After(time.Millisecond):
			}
		}
	}
	next := func() grant {
		t.Helper()
		select {
		case result := <-grants:
			return result
		case <-ctx.Done():
			t.Fatalf("writer admission did not complete: %v", ctx.Err())
			return grant{}
		}
	}

	cancelled, stopWaiting := context.WithCancel(ctx)
	defer stopWaiting()
	queue(1, 1, ctx)
	queue(2, 2, cancelled)
	queue(3, 3, ctx)
	stopWaiting()
	if result := next(); result.writer != 2 || !errors.Is(result.err, context.Canceled) || result.release != nil {
		t.Fatalf("cancelled writer: %+v", result)
	}
	queue(4, 3, ctx)

	release()
	writers := []int{1, 3, 4}
	for index, writer := range writers {
		result := next()
		if result.writer != writer || result.err != nil || result.release == nil {
			t.Fatalf("want writer %d, got %+v", writer, result)
		}
		release()
		admission.mu.Lock()
		queued := admission.waiters.Len()
		held := admission.held
		admission.mu.Unlock()
		if !held || queued != len(writers)-index-1 {
			t.Fatalf("duplicate release for previous grant while writer %d holds the slot: held=%t, queued=%d", writer, held, queued)
		}
		result.release()
		release = result.release
	}
}

func TestWriterAdmissionReleaseIsIdempotent(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var admission writeAdmission

	first, err := admission.acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	first()

	second, err := admission.acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer second()

	first()
	admission.mu.Lock()
	held := admission.held
	admission.mu.Unlock()
	if !held {
		t.Fatal("duplicate release cleared the next writer's slot")
	}
}

func TestWriterAdmissionBoundsBackgroundWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var session sqliteSession
		ctx := context.Background()
		release, err := session.AcquireMutationWriter(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer release()

		start := time.Now()
		if next, err := session.AcquireMutationWriter(ctx); next != nil || !errors.Is(err, errSQLiteWriterAdmissionTimeout) ||
			session.ClassifyProviderFault(err) != providerfault.Unavailable {
			t.Fatalf("background contender should return unavailable: %v", err)
		}
		if elapsed := time.Since(start); elapsed != internalsqlite.WriterBusyTimeout {
			t.Fatalf("background contender waited %v, want %v", elapsed, internalsqlite.WriterBusyTimeout)
		}

		caller, cancel := context.WithTimeout(ctx, time.Millisecond)
		defer cancel()
		if next, err := session.AcquireMutationWriter(caller); next != nil || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("caller deadline should win: %v", err)
		}
		release()
		next, err := session.AcquireMutationWriter(ctx)
		if err != nil {
			t.Fatalf("timed-out contenders blocked the next writer: %v", err)
		}
		next()
	})
}
