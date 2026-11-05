package protocol

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
)

const (
	TypeUser         = "user"
	TypeAssistant    = "assistant"
	TypeDelta        = "delta"
	TypeToolCall     = "tool_call"
	TypeToolResult   = "tool_result"
	TypeError        = "error"
	TypeContext      = "context"
	TypeMCP          = "mcp"
	TypeRetry        = "retry"
	TypeDone         = "done"
	TypeQueue        = "queue"
	OutputLimitBytes = 32 * 1024
)

// QueuedMessage waits for a new turn, or for a tool boundary when Steering is set.
type QueuedMessage struct {
	ID         string `json:"id"`
	Content    string `json:"content"`
	Model      string `json:"model,omitempty"`
	Repository string `json:"repository,omitempty"`
	Steering   bool   `json:"steering,omitempty"`
}

// Event is one agent lifecycle record shared by the container and the host.
type Event struct {
	Seq    int64  `json:"seq"`
	Type   string `json:"type"`
	Text   string `json:"text,omitempty"`
	Name   string `json:"name,omitempty"`
	Input  string `json:"input,omitempty"`
	Output string `json:"output,omitempty"`
	OK     *bool  `json:"ok,omitempty"`
	At     string `json:"at"`
}

// ReadJSONL loads events, skipping a truncated final line.
func ReadJSONL(path string) ([]Event, error) {
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()

	var events []Event
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var event Event
		if err := json.Unmarshal(line, &event); err != nil {
			continue
		}
		events = append(events, event)
	}
	if err := scanner.Err(); err != nil {
		return events, err
	}
	return events, nil
}
