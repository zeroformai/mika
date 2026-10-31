package host

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mika/internal/protocol"
)

// An idle title watcher polls five times per second while a model is running.
func BenchmarkTurnEndPoll(b *testing.B) {
	path := filepath.Join(b.TempDir(), "events.jsonl")
	file, err := os.Create(path)
	if err != nil {
		b.Fatal(err)
	}
	encoder := json.NewEncoder(file)
	for seq := int64(1); seq <= 10000; seq++ {
		if err := encoder.Encode(protocol.Event{Seq: seq, Type: protocol.TypeDelta, Text: strings.Repeat("x", 128)}); err != nil {
			file.Close()
			b.Fatal(err)
		}
	}
	if err := file.Close(); err != nil {
		b.Fatal(err)
	}
	var cursor protocol.JSONLCursor
	if _, err := turnEndedAfter(path, 0, &cursor); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ended, err := turnEndedAfter(path, 0, &cursor)
		if err != nil || ended {
			b.Fatalf("poll = %v, %v", ended, err)
		}
	}
}
