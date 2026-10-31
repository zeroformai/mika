package protocol

import (
	"bytes"
	"encoding/json"
	"os"
)

const (
	// tailChunk is how many bytes a backward scan reads per step.
	tailChunk = 64 * 1024
	// tailLookback caps how far LastEvent scans from the end of the file.
	tailLookback = 1 << 20
	// tailMaxLines caps how many unparsable lines the scan skips over.
	tailMaxLines = 64
)

// LastEvent returns the newest event in a JSONL log without reading the whole
// file. Only the last tailLookback bytes are inspected, so polling stays cheap
// even for large logs.
//
// A partially written or corrupt line is skipped and the scan continues
// backwards. A final line without a newline is accepted only when it parses as
// a complete event, because a half-written record never does. A missing, empty,
// or unreadable file reports (Event{}, false) instead of an error.
func LastEvent(path string) (Event, bool) {
	file, err := os.Open(path)
	if err != nil {
		return Event{}, false
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil || info.Size() <= 0 {
		return Event{}, false
	}
	size := info.Size()
	start := size
	var tail []byte
	for {
		if start > 0 && int64(len(tail)) < tailLookback {
			chunkSize := int64(tailChunk)
			if chunkSize > start {
				chunkSize = start
			}
			if room := tailLookback - int64(len(tail)); chunkSize > room {
				chunkSize = room
			}
			chunk := make([]byte, chunkSize)
			if _, err := file.ReadAt(chunk, start-chunkSize); err != nil {
				return Event{}, false
			}
			tail = append(chunk, tail...)
			start -= chunkSize
		}
		if event, ok := lastEventInTail(tail, start == 0); ok {
			return event, true
		}
		if start == 0 || int64(len(tail)) >= tailLookback {
			return Event{}, false
		}
	}
}

// lastEventInTail scans the buffered tail backwards for the newest complete
// event. atStart reports that tail begins at the start of the file, which makes
// the leftmost fragment a whole line rather than the remains of an earlier one.
func lastEventInTail(tail []byte, atStart bool) (Event, bool) {
	end := len(tail)
	if end > 0 && tail[end-1] == '\n' {
		end-- // the empty field after the final newline is not a line
	}
	attempts := 0
	for end > 0 {
		lineStart := 0
		nextEnd := 0
		if cut := bytes.LastIndexByte(tail[:end], '\n'); cut >= 0 {
			lineStart = cut + 1
			nextEnd = cut
		} else if !atStart {
			// What remains starts mid-line, so no complete line is left.
			return Event{}, false
		}
		line := bytes.TrimSpace(tail[lineStart:end])
		end = nextEnd
		if len(line) == 0 {
			continue
		}
		attempts++
		var event Event
		if err := json.Unmarshal(line, &event); err == nil {
			return event, true
		}
		if attempts >= tailMaxLines {
			return Event{}, false
		}
	}
	return Event{}, false
}
