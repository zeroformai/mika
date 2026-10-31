package agent

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"mika/internal/protocol"
)

type eventLog struct {
	mu     sync.RWMutex
	path   string
	events []protocol.Event
	next   int64
	subs   []chan struct{}
	// Preserve file order for legacy or manually edited logs with regressing sequences.
	unordered bool
}

func openLog(dir string) (*eventLog, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "events.jsonl")
	events, err := protocol.ReadJSONL(path)
	if err != nil {
		return nil, err
	}
	log := &eventLog{path: path, events: events}
	for i, event := range events {
		if i > 0 && event.Seq < events[i-1].Seq {
			log.unordered = true
		}
		if event.Seq > log.next {
			log.next = event.Seq
		}
	}
	return log, nil
}

func (l *eventLog) Append(event protocol.Event) protocol.Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.next++
	event.Seq = l.next
	if event.At == "" {
		event.At = time.Now().UTC().Format(time.RFC3339Nano)
	}
	l.events = append(l.events, event)
	if err := l.writeLocked(event); err != nil {
		log.Printf("write event: %v", err)
	}
	l.notifyLocked()
	return event
}

func (l *eventLog) writeLocked(event protocol.Event) error {
	file, err := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer file.Close()
	encoded, err := json.Marshal(event)
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	_, err = file.Write(encoded)
	return err
}

func (l *eventLog) After(seq int64) []protocol.Event {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if l.unordered {
		out := make([]protocol.Event, 0)
		for _, event := range l.events {
			if event.Seq > seq {
				out = append(out, event)
			}
		}
		return out
	}
	// Only copy new events. Scanning the history on every delta makes a long
	// streaming conversation quadratic in the number of recorded events.
	start := sort.Search(len(l.events), func(i int) bool { return l.events[i].Seq > seq })
	out := make([]protocol.Event, len(l.events)-start)
	copy(out, l.events[start:])
	return out
}

func (l *eventLog) LastSeq() int64 {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.next
}

func (l *eventLog) subscribe() (<-chan struct{}, func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	ch := make(chan struct{}, 1)
	l.subs = append(l.subs, ch)
	return ch, func() { l.unsubscribe(ch) }
}

func (l *eventLog) unsubscribe(target chan struct{}) {
	l.mu.Lock()
	defer l.mu.Unlock()
	next := l.subs[:0]
	for _, ch := range l.subs {
		if ch != target {
			next = append(next, ch)
		}
	}
	l.subs = next
}

func (l *eventLog) notifyLocked() {
	for _, ch := range l.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}
