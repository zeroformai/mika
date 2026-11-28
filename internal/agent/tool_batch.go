package agent

import (
	"context"
	"sync"

	"mika/internal/protocol"
)

// Bound concurrency for the task container's CPU and memory limits. Only known
// built-in reads may overlap; all other tools are barriers, including MCP tools
// whose names or annotations claim they are read-only.
const maxParallelReads = 4

func parallelRead(name string) bool {
	switch name {
	case "read_file", "read_tool_result", "list_dir", "search", "web_search":
		return true
	}
	return false
}

type toolOutcome struct {
	output string
	ok     bool
	failed bool // Skipped calls must not trigger automatic failure recovery.
}

func (a *Agent) runToolCalls(ctx context.Context, calls []toolCall) (bool, error) {
	var failed bool
	for start := 0; start < len(calls); {
		end := start + 1
		if parallelRead(calls[start].Function.Name) {
			for end < len(calls) && end-start < maxParallelReads && parallelRead(calls[end].Function.Name) {
				end++
			}
		}
		batch := calls[start:end]
		results := make([]toolOutcome, len(batch))
		emitCall := func(call toolCall) {
			a.emit(protocol.Event{Type: protocol.TypeToolCall, Name: call.Function.Name, Input: argumentString(call.Function.Arguments)})
		}
		// Keep call/result events paired in model order for existing UI and log
		// readers. Workers never mutate the transcript or emit events themselves.
		emitCall(batch[0])
		run := func(i int) {
			if a.hasSteering() || ctx.Err() != nil {
				results[i].output = "Skipped: a new user instruction is waiting or execution was stopped. Reconsider this tool call after reading the latest instruction."
				return
			}
			call := batch[i]
			results[i].output, results[i].ok = a.runTool(ctx, call.Function.Name, argumentString(call.Function.Arguments))
			results[i].failed = !results[i].ok
		}
		if len(batch) == 1 {
			run(0)
		} else {
			var workers sync.WaitGroup
			for i := range batch {
				workers.Go(func() { run(i) })
			}
			// Always join workers before saving, applying steering or returning,
			// including when the turn was cancelled.
			workers.Wait()
		}
		for i, call := range batch {
			if i > 0 {
				emitCall(call)
			}
			result := results[i]
			failed = failed || result.failed
			a.emit(protocol.Event{Type: protocol.TypeToolResult, Name: call.Function.Name, Output: result.output, OK: boolPtr(result.ok)})
			a.mu.Lock()
			a.convo = append(a.convo, oaiMessage{Role: "tool", ToolCallID: call.ID, Content: strPtr(result.output)})
			err := a.saveLocked()
			a.mu.Unlock()
			if err != nil {
				return failed, err
			}
		}
		start = end
	}
	return failed, nil
}
