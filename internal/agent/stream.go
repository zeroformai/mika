package agent

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"mika/internal/protocol"
)

type deltaWriter struct {
	agent *Agent
	kind  string
	buf   strings.Builder
	last  time.Time
}

func (d *deltaWriter) add(kind, text string) {
	if text == "" {
		return
	}
	if d.buf.Len() > 0 && d.kind != kind {
		d.flush()
	}
	if d.kind != kind {
		d.kind = kind
		d.agent.emit(protocol.Event{Type: protocol.TypeDelta, Name: kind, Text: text})
		d.last = time.Now()
		return
	}
	d.buf.WriteString(text)
	if d.buf.Len() >= 32 || time.Since(d.last) >= 70*time.Millisecond {
		d.flush()
	}
}

func (d *deltaWriter) flush() {
	if d.buf.Len() == 0 {
		return
	}
	d.agent.emit(protocol.Event{Type: protocol.TypeDelta, Name: d.kind, Text: d.buf.String()})
	d.buf.Reset()
	d.last = time.Now()
}

func (a *Agent) readChatStream(r io.Reader) (oaiMessage, error) {
	writer := &deltaWriter{agent: a}
	msg, err := parseChatStream(r, writer.add)
	writer.flush()
	return msg, err
}

func looksLikeSSE(raw []byte) bool {
	trimmed := bytes.TrimSpace(raw)
	return bytes.HasPrefix(trimmed, []byte("data:"))
}

func parseCompletion(raw []byte) (oaiMessage, error) {
	var parsed struct {
		Choices []struct {
			Message oaiMessage `json:"message"`
		} `json:"choices"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return oaiMessage{}, &responseError{err}
	}
	if parsed.Error != nil && parsed.Error.Message != "" {
		return oaiMessage{}, &responseError{fmt.Errorf("%s", parsed.Error.Message)}
	}
	if len(parsed.Choices) == 0 {
		return oaiMessage{}, &responseError{fmt.Errorf("model returned no choices")}
	}
	return normalizeMessage(parsed.Choices[0].Message), nil
}

type callAcc struct {
	id   string
	typ  string
	name strings.Builder
	args strings.Builder
}

func parseChatStream(r io.Reader, onDelta func(kind, text string)) (oaiMessage, error) {
	reader := bufio.NewReaderSize(r, 64*1024)
	var content strings.Builder
	calls := map[int]*callAcc{}
	var order []int
	var finished bool
	for {
		line, err := reader.ReadString('\n')
		if len(line) > 4<<20 {
			return oaiMessage{}, fmt.Errorf("stream line is too large")
		}
		if len(line) > 0 {
			done, err := applyStreamLine(line, &content, calls, &order, &finished, onDelta)
			if err != nil {
				return oaiMessage{}, err
			}
			if done {
				break
			}
		}
		if err == io.EOF {
			if finished {
				break
			}
			return oaiMessage{}, &responseError{io.ErrUnexpectedEOF}
		}
		if err != nil {
			return oaiMessage{}, err
		}
	}
	msg := oaiMessage{Role: "assistant"}
	if text := content.String(); text != "" {
		msg.Content = strPtr(text)
	}
	for _, idx := range order {
		acc := calls[idx]
		msg.ToolCalls = append(msg.ToolCalls, toolCall{
			ID:   acc.id,
			Type: acc.typ,
			Function: functionCall{
				Name:      acc.name.String(),
				Arguments: functionArguments(argumentString(functionArguments(acc.args.String()))),
			},
		})
	}
	return normalizeMessage(msg), nil
}

func applyStreamLine(line string, content *strings.Builder, calls map[int]*callAcc, order *[]int, finished *bool, onDelta func(kind, text string)) (bool, error) {
	line = strings.TrimRight(line, "\r\n")
	if line == "" || strings.HasPrefix(line, ":") {
		return false, nil
	}
	if !strings.HasPrefix(line, "data:") {
		return false, nil
	}
	data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
	if data == "" {
		return false, nil
	}
	if data == "[DONE]" {
		return true, nil
	}
	var chunk struct {
		Choices []struct {
			FinishReason *string `json:"finish_reason"`
			Delta        struct {
				Content          *string `json:"content"`
				ReasoningContent *string `json:"reasoning_content"`
				Reasoning        *string `json:"reasoning"`
				ToolCalls        []struct {
					Index    *int   `json:"index"`
					ID       string `json:"id"`
					Type     string `json:"type"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"delta"`
			Message oaiMessage `json:"message"`
		} `json:"choices"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(data), &chunk); err != nil {
		return false, &responseError{fmt.Errorf("stream chunk: %w", err)}
	}
	if chunk.Error != nil && chunk.Error.Message != "" {
		return false, &responseError{fmt.Errorf("%s", chunk.Error.Message)}
	}
	if len(chunk.Choices) == 0 {
		return false, nil
	}
	choice := chunk.Choices[0]
	if choice.Delta.ReasoningContent != nil {
		onDelta("reasoning", *choice.Delta.ReasoningContent)
	} else if choice.Delta.Reasoning != nil {
		onDelta("reasoning", *choice.Delta.Reasoning)
	}
	if choice.Delta.Content != nil && *choice.Delta.Content != "" {
		content.WriteString(*choice.Delta.Content)
		onDelta("content", *choice.Delta.Content)
	}
	for _, tc := range choice.Delta.ToolCalls {
		// Some compatible gateways omit index, even for parallel calls. Match
		// their stable IDs instead of merging every call into the zero index.
		idx := 0
		if tc.Index != nil {
			idx = *tc.Index
		} else if tc.ID != "" {
			found := false
			for _, candidate := range *order {
				if calls[candidate].id == tc.ID {
					idx, found = candidate, true
					break
				}
			}
			if !found {
				for calls[idx] != nil {
					idx++
				}
			}
		} else if len(calls) == 1 {
			idx = (*order)[0]
		} else if len(calls) > 1 {
			return false, &responseError{fmt.Errorf("stream tool call is missing an index or ID and cannot be matched to multiple calls")}
		}
		acc, ok := calls[idx]
		if !ok {
			acc = &callAcc{}
			calls[idx] = acc
			*order = append(*order, idx)
		}
		if tc.ID != "" {
			acc.id = tc.ID
		}
		if tc.Type != "" {
			acc.typ = tc.Type
		}
		if tc.Function.Name != "" {
			acc.name.WriteString(tc.Function.Name)
		}
		if tc.Function.Arguments != "" {
			acc.args.WriteString(tc.Function.Arguments)
		}
	}
	if choice.Message.Content != nil && content.Len() == 0 {
		content.WriteString(*choice.Message.Content)
		onDelta("content", *choice.Message.Content)
	}
	if len(choice.Message.ToolCalls) > 0 && len(calls) == 0 {
		for i, call := range choice.Message.ToolCalls {
			acc := &callAcc{id: call.ID, typ: call.Type}
			acc.name.WriteString(call.Function.Name)
			acc.args.WriteString(string(call.Function.Arguments))
			calls[i] = acc
			*order = append(*order, i)
		}
	}
	// Usage can arrive after finish_reason. Keep consuming through [DONE] or
	// EOF so the host can account for the complete response.
	if choice.FinishReason != nil && *choice.FinishReason != "" {
		*finished = true
	}
	return false, nil
}

func normalizeMessage(msg oaiMessage) oaiMessage {
	msg.Role = "assistant"
	if msg.Content != nil && strings.TrimSpace(*msg.Content) == "" && len(msg.ToolCalls) > 0 {
		msg.Content = nil
	}
	return msg
}
