package sqlite

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"
)

func TestDriverReadsTheColumnAfterAnEmptyBlob(t *testing.T) {
	database, _, err := New().Open(context.Background(), "file:"+filepath.Join(t.TempDir(), "empty-blob.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	var empty []byte
	var after string
	if err := database.QueryRowContext(context.Background(), `SELECT x'', 'after'`).Scan(&empty, &after); err != nil {
		t.Fatal(err)
	}
	if after != "after" {
		t.Fatalf("the SQLite driver misread the column after an empty BLOB as %q", after)
	}
	var hexed, following string
	if err := database.QueryRowContext(context.Background(), `SELECT CASE WHEN x'' IS NULL THEN NULL ELSE hex(x'') END, 'after'`).Scan(&hexed, &following); err != nil {
		t.Fatal(err)
	}
	if hexed != "" || following != "after" {
		t.Fatalf("hex projection read %q then %q; want the empty text and the following column intact", hexed, following)
	}
}

func TestDriverDistinguishesNullEmptyAndNonemptyBlobs(t *testing.T) {
	ctx := context.Background()
	database, _, err := New().Open(ctx, "file:"+filepath.Join(t.TempDir(), "blob-values.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	// Scan the driver values without converting SQL NULL or empty BLOB.
	var null, empty, binary any
	var afterEmpty string
	var afterBinary int
	err = database.QueryRowContext(ctx, `SELECT NULL, x'', 'after-empty', x'00ff80', 17`).
		Scan(&null, &empty, &afterEmpty, &binary, &afterBinary)
	if err != nil {
		t.Fatal(err)
	}
	if null != nil {
		t.Errorf("NULL = %#v (%T), want nil", null, null)
	}
	if data, ok := empty.([]byte); !ok || len(data) != 0 {
		t.Errorf("empty BLOB = %#v (%T), want a zero-length byte slice", empty, empty)
	}
	if data, ok := binary.([]byte); !ok || !bytes.Equal(data, []byte{0x00, 0xff, 0x80}) {
		t.Errorf("nonempty BLOB = %#v (%T), want 00ff80", binary, binary)
	}
	if afterEmpty != "after-empty" || afterBinary != 17 {
		t.Errorf("columns after BLOBs = (%q, %d), want (%q, 17)", afterEmpty, afterBinary, "after-empty")
	}
}
