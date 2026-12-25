package runtime

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/eleven-am/golem/go/queue"
	sqlite3 "github.com/ncruces/go-sqlite3"
)

func TestOpenQueueStorageFailureKeepsTheSQLiteBusyCause(t *testing.T) {
	open := newQueueOpenAttempt(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	value := <-open.openInBackground(t, ctx)
	open.release(t)
	if value.err == nil {
		t.Fatal("Open succeeded against a write-locked database")
	}
	if code, _ := queue.CodeOf(value.err); code != queue.CodeStoreFailure {
		t.Fatalf("Open returned %v, want a store failure", value.err)
	}
	if !errors.Is(value.err, sqlite3.BUSY) {
		t.Fatalf("Open error %v does not wrap sqlite3.BUSY", value.err)
	}
}
