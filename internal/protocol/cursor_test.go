package protocol

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func appendCursorData(t *testing.T, path string, data []byte) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = file.Write(data)
	closeErr := file.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("append: %v, close: %v", err, closeErr)
	}
}

func scanCursor(t *testing.T, cursor *JSONLCursor, path string, want ...int64) {
	t.Helper()
	var got []int64
	if err := cursor.Scan(path, func(event Event) bool {
		got = append(got, event.Seq)
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("sequences = %v, want %v", got, want)
	}
}

func TestJSONLCursorAppendsAndPartialRecords(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	var cursor JSONLCursor
	scanCursor(t, &cursor, path) // The log need not exist when a watcher starts.
	appendCursorData(t, path, []byte("\r\ninvalid\n{\"seq\":1,\"type\":\"user\"}\r\n"))
	scanCursor(t, &cursor, path, 1)
	scanCursor(t, &cursor, path)
	appendCursorData(t, path, []byte(`{"seq":2,"type":"do`))
	scanCursor(t, &cursor, path)
	scanCursor(t, &cursor, path)
	appendCursorData(t, path, []byte(`ne"}`))
	scanCursor(t, &cursor, path, 2) // Complete JSON is accepted without a newline.
	appendCursorData(t, path, []byte("\n{broken}\n{\"seq\":3,\"type\":\"user\"}\n"))
	scanCursor(t, &cursor, path, 3)
	scanCursor(t, &cursor, path)
}

func TestJSONLCursorTruncationAndReplacement(t *testing.T) {
	path := writeTailLog(t, tailEventLine(t, tailTestEvent(1, TypeUser, strings.Repeat("x", 1000))))
	var cursor JSONLCursor
	scanCursor(t, &cursor, path, 1)
	if err := os.WriteFile(path, tailEventLine(t, tailTestEvent(2, TypeDone, "")), 0o600); err != nil {
		t.Fatal(err)
	}
	scanCursor(t, &cursor, path, 2)
	// Keep the original inode alive so replacement is detected even when the
	// new file has exactly the same size and an identical modification time.
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	appendCursorData(t, path, tailEventLine(t, tailTestEvent(3, TypeDone, "")))
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	scanCursor(t, &cursor, path, 3)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	scanCursor(t, &cursor, path)
	appendCursorData(t, path, tailEventLine(t, tailTestEvent(4, TypeDone, "")))
	scanCursor(t, &cursor, path, 4)
}

func TestJSONLCursorStopsAndResumes(t *testing.T) {
	path := writeTailLog(t, tailEventLine(t, tailTestEvent(1, TypeUser, "")), tailEventLine(t, tailTestEvent(2, TypeDone, "")))
	var cursor JSONLCursor
	if err := cursor.Scan(path, func(event Event) bool {
		if event.Seq != 1 {
			t.Fatalf("first event = %d", event.Seq)
		}
		appendCursorData(t, path, tailEventLine(t, tailTestEvent(3, TypeUser, "")))
		return false
	}); err != nil {
		t.Fatal(err)
	}
	scanCursor(t, &cursor, path, 2, 3)
	scanCursor(t, &cursor, path)
}

func TestJSONLCursorSnapshotAndLongRecords(t *testing.T) {
	long := tailTestEvent(1, TypeToolResult, strings.Repeat("x", 128*1024))
	path := writeTailLog(t, tailEventLine(t, long))
	var cursor JSONLCursor
	if err := cursor.Scan(path, func(event Event) bool {
		if event != long {
			t.Fatal("long record changed")
		}
		appendCursorData(t, path, tailEventLine(t, tailTestEvent(2, TypeDone, "")))
		return true
	}); err != nil {
		t.Fatal(err)
	}
	scanCursor(t, &cursor, path, 2) // The append was beyond the first scan's snapshot.
	appendCursorData(t, path, []byte(strings.Repeat("x", 4*1024*1024+1)))
	if err := cursor.Scan(path, func(Event) bool { return true }); err == nil {
		t.Fatal("oversized record was accepted")
	}
}
