package protocol

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestReadJSONLPageTurnsAndAppend(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	var events []Event
	for turn := 0; turn < 45; turn++ {
		for _, typ := range []string{TypeUser, TypeDelta, TypeToolCall, TypeToolResult, TypeAssistant, TypeDone} {
			events = append(events, Event{Seq: int64(len(events) + 1), Type: typ, Text: "中文🙂" + strings.Repeat("x", 700)})
		}
	}
	var log strings.Builder
	for _, event := range events {
		line, _ := json.Marshal(event)
		log.Write(line)
		log.WriteString("\r\n")
	}
	if err := os.WriteFile(path, []byte(log.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	first, err := ReadJSONLPage(path, -1, 20)
	if err != nil || len(first.Events) != 120 || first.Events[0].Seq != 151 || first.Before == "" {
		t.Fatalf("first page = %d events, cursor %q, err %v", len(first.Events), first.Before, err)
	}
	// A new turn arriving after the initial snapshot must not shift older pages.
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = file.WriteString(`{"seq":271,"type":"user","text":"new"}` + "\n")
	file.Close()
	if err != nil {
		t.Fatal(err)
	}
	all := first.Events
	cursor := first.Before
	for cursor != "" {
		before, _ := strconv.ParseInt(cursor, 10, 64)
		page, err := ReadJSONLPage(path, before, 20)
		if err != nil {
			t.Fatal(err)
		}
		if page.Before == cursor {
			t.Fatal("cursor did not advance")
		}
		all = append(page.Events, all...)
		cursor = page.Before
	}
	if !reflect.DeepEqual(all, events) {
		t.Fatal("pagination lost, duplicated or changed events")
	}
}

func TestReadJSONLPageEdges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	if page, err := ReadJSONLPage(path, -1, 20); err != nil || len(page.Events) != 0 || page.Before != "" {
		t.Fatalf("missing = %#v, %v", page, err)
	}
	// Records spanning several read blocks, corrupt complete lines and a partial
	// tail must behave like the existing full-log reader.
	large, _ := json.Marshal(Event{Seq: 2, Type: TypeAssistant, Text: strings.Repeat("文", 70000)})
	log := "\n{\"seq\":1,\"type\":\"user\"}\ncorrupt\n" + string(large) + "\n{\"seq\":3,\"type\":"
	if err := os.WriteFile(path, []byte(log), 0o600); err != nil {
		t.Fatal(err)
	}
	page, err := ReadJSONLPage(path, -1, 20)
	full, fullErr := ReadJSONL(path)
	if err != nil || fullErr != nil || !reflect.DeepEqual(page.Events, full) || page.Before != "" {
		t.Fatalf("edge page differs from full reader: %v, %v", err, fullErr)
	}
	for _, before := range []int64{-2, int64(len(log) + 1)} {
		if _, err := ReadJSONLPage(path, before, 20); err == nil {
			t.Fatalf("accepted cursor %d", before)
		}
	}
	if _, err := ReadJSONLPage(path, -1, 0); err == nil {
		t.Fatal("accepted zero turns")
	}
	if err := os.WriteFile(path, []byte(`{"seq":1,"type":"user"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if page, err := ReadJSONLPage(path, -1, 1); err != nil || len(page.Events) != 1 || page.Before != "" {
		t.Fatalf("no newline = %#v, %v", page, err)
	}
}

func TestReadJSONLPageDoesNotReadOldPrefix(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	// The old prefix exceeds the record limit. A tail read must never visit it.
	log := strings.Repeat("x", 5*1024*1024) + "\n" + `{"seq":1,"type":"user"}` + "\n" + `{"seq":2,"type":"done"}` + "\n"
	if err := os.WriteFile(path, []byte(log), 0o600); err != nil {
		t.Fatal(err)
	}
	page, err := ReadJSONLPage(path, -1, 1)
	if err != nil || len(page.Events) != 2 || page.Before == "" {
		t.Fatalf("tail = %#v, %v", page, err)
	}
}
