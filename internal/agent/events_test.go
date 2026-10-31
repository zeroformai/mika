package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	"mika/internal/protocol"
)

func TestEventSequenceSurvivesReload(t *testing.T) {
	dir := t.TempDir()
	log, err := openLog(dir)
	if err != nil {
		t.Fatal(err)
	}
	first := log.Append(protocol.Event{Type: protocol.TypeUser, Text: "one"})
	second := log.Append(protocol.Event{Type: protocol.TypeAssistant, Text: "two"})
	if first.Seq != 1 || second.Seq != 2 {
		t.Fatalf("seq = %d, %d", first.Seq, second.Seq)
	}
	got := log.After(1)
	if len(got) != 1 || got[0].Seq != 2 || got[0].Text != "two" {
		t.Fatalf("after = %#v", got)
	}

	reloaded, err := openLog(dir)
	if err != nil {
		t.Fatal(err)
	}
	third := reloaded.Append(protocol.Event{Type: protocol.TypeDone})
	if third.Seq != 3 {
		t.Fatalf("reloaded seq = %d", third.Seq)
	}
	if got := reloaded.After(0); len(got) != 3 {
		t.Fatalf("len = %d", len(got))
	}
}

func TestEventLogAfterGapsAndUnorderedHistory(t *testing.T) {
	for _, sequences := range [][]int64{{}, {1, 3, 3, 8}, {8, 1, 3, 3}} {
		dir := t.TempDir()
		var data []byte
		for _, seq := range sequences {
			line, err := json.Marshal(protocol.Event{Seq: seq, Type: protocol.TypeDelta})
			if err != nil {
				t.Fatal(err)
			}
			data = append(data, line...)
			data = append(data, '\n')
		}
		if err := os.WriteFile(filepath.Join(dir, "events.jsonl"), data, 0o600); err != nil {
			t.Fatal(err)
		}
		l, err := openLog(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, after := range []int64{-1, 0, 1, 2, 3, 8, 100} {
			want := []protocol.Event{}
			for _, seq := range sequences {
				if seq > after {
					want = append(want, protocol.Event{Seq: seq, Type: protocol.TypeDelta})
				}
			}
			got := l.After(after)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("history %v after %d = %v, want %v", sequences, after, got, want)
			}
			if len(got) > 0 {
				got[0].Text = "must not mutate stored history"
				if l.After(after)[0].Text != "" {
					t.Fatal("After returned the log's backing array")
				}
			}
		}
	}
}

func TestEventLogConcurrentReadersAndWriter(t *testing.T) {
	l, err := openLog(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer close(done)
		for i := 0; i < 100; i++ {
			l.Append(protocol.Event{Type: protocol.TypeDelta})
		}
	}()
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var after int64
			for {
				for _, event := range l.After(after) {
					if event.Seq != after+1 {
						t.Errorf("event %d after %d", event.Seq, after)
						return
					}
					after = event.Seq
				}
				_ = l.LastSeq()
				select {
				case <-done:
					if got := after + int64(len(l.After(after))); got != 100 {
						t.Errorf("read %d events, want 100", got)
					}
					return
				default:
				}
			}
		}()
	}
	wg.Wait()
}

func BenchmarkEventLogAfter(b *testing.B) {
	for _, size := range []int{1000, 100000} {
		for _, pending := range []int{0, 1, 10} {
			b.Run(fmt.Sprintf("history=%d/pending=%d", size, pending), func(b *testing.B) {
				l := &eventLog{events: make([]protocol.Event, size), next: int64(size)}
				for i := range l.events {
					l.events[i] = protocol.Event{Seq: int64(i + 1), Type: protocol.TypeDelta, Text: "hello"}
				}
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					if got := l.After(int64(size - pending)); len(got) != pending {
						b.Fatalf("got %d events, want %d", len(got), pending)
					}
				}
			})
		}
	}
}
