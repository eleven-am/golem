package runtime

import (
	"context"
	"testing"
	"time"
)

func TestReadScopeCloseRefusesNestedUseWithoutBlockingActiveRead(t *testing.T) {
	scope := newReadScope(context.Background(), &Caller[struct{}, struct{}]{})
	_, release, err := scope.acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan struct{})
	go func() { scope.Close(); close(closed) }()
	<-scope.ctx.Done()
	time.Sleep(20 * time.Millisecond)
	nested := make(chan error, 1)
	go func() {
		_, end, err := scope.acquire(context.Background())
		if end != nil {
			end()
		}
		nested <- err
	}()
	select {
	case err := <-nested:
		if err == nil {
			t.Error("nested read entered a closing read scope")
		}
	case <-time.After(time.Second):
		t.Error("nested read blocked behind scope close while the active read awaited it")
	}
	release()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("read scope close did not drain its active read")
	}
}

func TestReadScopeCloseCancelsActiveReadAndRefusesRetainedUse(t *testing.T) {
	scope := newReadScope(context.Background(), &Caller[struct{}, struct{}]{})
	ctx, release, err := scope.acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan struct{})
	go func() { scope.Close(); close(closed) }()
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		release()
		t.Fatal("read scope close did not cancel its active read")
	}
	release()
	<-closed
	if _, release, err := scope.acquire(context.Background()); err == nil {
		release()
		t.Fatal("retained read scope accepted a read after close")
	}
}
