package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
)

// EventPage contains complete turns in file order. Before is an opaque byte
// cursor for the next (older) page; an empty cursor means the start was reached.
type EventPage struct {
	Events []Event `json:"events"`
	Before string  `json:"history_before"`
}

// ReadJSONLPage reads backwards from before (-1 means EOF), stopping at a user
// event so streamed replies and tool calls are never split across pages. Only
// the requested tail is read, and concurrent appends do not move older cursors.
func ReadJSONLPage(path string, before int64, turns int) (EventPage, error) {
	page := EventPage{Events: []Event{}}
	if turns < 1 || before < -1 {
		return page, fmt.Errorf("invalid history page")
	}
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return page, nil
	}
	if err != nil {
		return page, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return page, err
	}
	if before > info.Size() {
		return page, fmt.Errorf("history cursor exceeds log size")
	}
	if before == -1 {
		before = info.Size()
	}
	position := before
	var pending []byte
	users := 0
	for position > 0 {
		start := max(int64(0), position-tailChunk)
		chunk := make([]byte, position-start)
		if _, err := file.ReadAt(chunk, start); err != nil {
			return page, err
		}
		data := append(chunk, pending...)
		end := len(data)
		for end > 0 {
			cut := bytes.LastIndexByte(data[:end], '\n')
			if cut < 0 && start > 0 {
				break // Carry the partial line into the next block.
			}
			lineStart := cut + 1
			line := bytes.TrimSpace(data[lineStart:end])
			var event Event
			if len(line) > 0 && json.Unmarshal(line, &event) == nil {
				page.Events = append(page.Events, event)
				if event.Type == TypeUser {
					users++
					if users == turns {
						if offset := start + int64(lineStart); offset > 0 {
							page.Before = strconv.FormatInt(offset, 10)
						}
						slices.Reverse(page.Events)
						return page, nil
					}
				}
			}
			if cut < 0 {
				end = 0
			} else {
				end = cut
			}
		}
		pending = bytes.Clone(data[:end])
		if len(pending) > 4*1024*1024 {
			return page, fmt.Errorf("history record exceeds 4 MiB")
		}
		position = start
	}
	slices.Reverse(page.Events)
	return page, nil
}
