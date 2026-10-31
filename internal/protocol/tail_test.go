package protocol

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func tailEventLine(t *testing.T, event Event) []byte {
	t.Helper()
	encoded, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	return append(encoded, '\n')
}

func writeTailLog(t *testing.T, parts ...[]byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "events.jsonl")
	if err := os.WriteFile(path, joinTailParts(parts), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func joinTailParts(parts [][]byte) []byte {
	var joined []byte
	for _, part := range parts {
		joined = append(joined, part...)
	}
	return joined
}

func tailTestEvent(seq int64, kind, text string) Event {
	return Event{Seq: seq, Type: kind, Text: text, At: "2026-10-26T00:00:00Z"}
}

func TestLastEventMissingEmptyAndCorrupt(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "events.jsonl")
	if event, ok := LastEvent(missing); ok {
		t.Fatalf("missing file = %#v", event)
	}

	for name, content := range map[string][]byte{
		"empty":           nil,
		"only newlines":   []byte("\n\n\n"),
		"only whitespace": []byte("  \r\n\t\n"),
		"corrupt line":    []byte("not json\n"),
		"corrupt partial": []byte(`{"seq":1,"type":`),
	} {
		path := writeTailLog(t, content)
		if event, ok := LastEvent(path); ok {
			t.Fatalf("%s = %#v", name, event)
		}
	}
}

func TestLastEventReadsNewestLine(t *testing.T) {
	first := tailEventLine(t, tailTestEvent(1, TypeUser, "hi"))
	second := tailEventLine(t, tailTestEvent(2, TypeAssistant, "hello"))
	third := tailEventLine(t, tailTestEvent(3, TypeDone, ""))

	cases := []struct {
		name  string
		parts [][]byte
		want  Event
	}{
		{"terminated", [][]byte{first, second, third}, tailTestEvent(3, TypeDone, "")},
		{"unterminated", [][]byte{first, second, []byte(strings.TrimSuffix(string(third), "\n"))}, tailTestEvent(3, TypeDone, "")},
		{"trailing blank", [][]byte{first, second, third, []byte("\n\n")}, tailTestEvent(3, TypeDone, "")},
		{"crlf", [][]byte{first, []byte(strings.ReplaceAll(string(second), "\n", "\r\n"))}, tailTestEvent(2, TypeAssistant, "hello")},
	}
	for _, test := range cases {
		event, ok := LastEvent(writeTailLog(t, test.parts...))
		if !ok {
			t.Fatalf("%s: no event", test.name)
		}
		if event != test.want {
			t.Fatalf("%s = %#v, want %#v", test.name, event, test.want)
		}
	}
}

func TestLastEventSkipsBrokenTail(t *testing.T) {
	valid := tailEventLine(t, tailTestEvent(7, TypeUser, "keep me"))

	cases := map[string][][]byte{
		"partial line":    {valid, []byte(`{"seq":8,"type":"assistant`)},
		"broken line":     {valid, []byte(`{"seq":8,"type":}` + "\n")},
		"broken lines":    {valid, []byte("{\n{\"seq\":9\n")},
		"partial then nl": {valid, []byte(`{"seq":8,"ty` + "\n")},
	}
	for name, parts := range cases {
		event, ok := LastEvent(writeTailLog(t, parts...))
		if !ok || event.Seq != 7 || event.Type != TypeUser {
			t.Fatalf("%s = %#v %v", name, event, ok)
		}
	}
}

func TestLastEventLongLine(t *testing.T) {
	first := tailEventLine(t, tailTestEvent(1, TypeUser, "short"))
	long := tailEventLine(t, tailTestEvent(2, TypeToolResult, strings.Repeat("x", 80*1024)))
	unterminated := []byte(strings.TrimSuffix(string(long), "\n"))

	for name, parts := range map[string][][]byte{
		"terminated":   {first, long},
		"unterminated": {first, unterminated},
	} {
		event, ok := LastEvent(writeTailLog(t, parts...))
		if !ok || event.Seq != 2 || len(event.Text) != 80*1024 {
			t.Fatalf("%s seq = %d ok = %v", name, event.Seq, ok)
		}
	}
}

func TestLastEventChunkBoundary(t *testing.T) {
	first := tailEventLine(t, tailTestEvent(1, TypeUser, "short"))

	// Make the final line exactly one chunk long, so a backward scan first sees
	// it alone and must read one more chunk to know the line starts there.
	probe := len(tailEventLine(t, tailTestEvent(2, TypeAssistant, "y")))
	padding := tailChunk - (probe - 1)
	if padding <= 0 {
		t.Fatalf("useless padding %d", padding)
	}
	long := tailEventLine(t, tailTestEvent(2, TypeAssistant, strings.Repeat("y", padding)))
	if len(long) != tailChunk {
		t.Fatalf("line length = %d, want %d", len(long), tailChunk)
	}
	event, ok := LastEvent(writeTailLog(t, first, long))
	if !ok || event.Seq != 2 || len(event.Text) != padding {
		t.Fatalf("seq = %d len = %d ok = %v", event.Seq, len(event.Text), ok)
	}
}

func TestLastEventRespectsLookbackLimit(t *testing.T) {
	// The valid event sits more than tailLookback bytes behind a corrupt tail.
	valid := tailEventLine(t, tailTestEvent(1, TypeUser, "buried"))
	junk := []byte(strings.Repeat("junk\n", tailLookback/len("junk\n")+1))
	if len(junk) <= tailLookback {
		t.Fatalf("junk = %d bytes", len(junk))
	}
	if event, ok := LastEvent(writeTailLog(t, valid, junk)); ok {
		t.Fatalf("beyond lookback = %#v", event)
	}

	// A single line longer than the lookback cap cannot be parsed either.
	huge := []byte(`{"seq":2,"type":"assistant","text":"` + strings.Repeat("z", tailLookback+1024) + `"}`)
	if event, ok := LastEvent(writeTailLog(t, huge)); ok {
		t.Fatalf("oversized line = %#v", event)
	}
}
