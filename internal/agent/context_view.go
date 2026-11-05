package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const defaultWorkingContextTokens = 16000

// Build a request view without changing the transcript or the UI event log.
// Each projection depends only on the preceding messages, so appending history
// preserves the already sent prefix for the provider's prompt cache.
func (a *Agent) contextMessages() ([]oaiMessage, error) {
	a.mu.Lock()
	messages := append([]oaiMessage(nil), a.convo...)
	a.mu.Unlock()
	for i, msg := range messages {
		if len(msg.ToolCalls) > 0 {
			// Only the request copy is changed. Execution and the saved raw
			// transcript retain the exact write arguments returned by the model.
			messages[i].ToolCalls = append([]toolCall(nil), msg.ToolCalls...)
			for j := range messages[i].ToolCalls {
				call := &messages[i].ToolCalls[j]
				if call.Function.Name != "write_file" {
					continue
				}
				var args map[string]json.RawMessage
				if json.Unmarshal([]byte(argumentString(call.Function.Arguments)), &args) != nil {
					continue
				}
				var content string
				if json.Unmarshal(args["content"], &content) != nil || estimateTextTokens(content) <= 512 {
					continue
				}
				id, err := a.tools.archiveResult(content)
				if err != nil {
					return nil, fmt.Errorf("保存写入内容失败，原始上下文已保留: %w", err)
				}
				args["content"], _ = json.Marshal(fmt.Sprintf("[Historical write_file content omitted: %d bytes; read_tool_result result_id=%s retrieves the original content. See the tool result for success or failure.]", len(content), id))
				raw, err := json.Marshal(args)
				if err != nil {
					return nil, err
				}
				call.Function.Arguments = functionArguments(raw)
			}
		}
	}
	// Do not size previews using the eventual history length, latest batch, or
	// refreshed model metadata: all would retroactively change earlier messages.
	pool := a.cfg.WorkingContextTokens
	if pool == 0 {
		pool = defaultWorkingContextTokens
	}
	seen := make(map[string]string)
	for i := range messages {
		msg := &messages[i]
		if msg.Role != "tool" || msg.Content == nil {
			continue
		}
		content := *msg.Content
		budget := 1200
		if pool >= 0 {
			// Leave room for later results, retaining a small preview even
			// once the allocation is exhausted. This is not a hard token cap.
			budget = min(budget, max(128, pool/2))
		}
		tokens := estimateTextTokens(content)
		if tokens <= budget {
			if pool >= 0 {
				pool = max(0, pool-tokens)
			}
			continue
		}
		id, err := a.tools.archiveResult(content)
		if err != nil {
			return nil, fmt.Errorf("保存工具结果失败，原始上下文已保留: %w", err)
		}
		header := fmt.Sprintf("[Tool result archived: %s; %d bytes; read_tool_result(result_id, offset) for full text.]\n", id, len(content))
		if earlier, ok := seen[id]; ok {
			msg.Content = strPtr(header + "Identical to the earlier tool result " + earlier + ".")
		} else {
			seen[id] = msg.ToolCallID
			previewBudget := max(32, budget-estimateTextTokens(header)-32)
			head, rest := takeTokenPrefix(content, previewBudget*2/3)
			tail := takeTokenSuffix(rest, previewBudget/3)
			msg.Content = strPtr(header + head + "\n…[middle omitted; retrieve archived result for details]…\n" + tail)
		}
		if pool >= 0 {
			pool = max(0, pool-estimateTextTokens(*msg.Content))
		}
	}
	return messages, nil
}

func takeTokenSuffix(text string, tokens int) string {
	units := 0
	for i := len(text); i > 0; {
		r, size := utf8.DecodeLastRuneInString(text[:i])
		cost := 1
		if r >= utf8.RuneSelf {
			cost = 6
		}
		if units+cost > tokens*3 {
			return text[i:]
		}
		units += cost
		i -= size
	}
	return text
}

func (t Tools) archiveResult(content string) (string, error) {
	sum := sha256.Sum256([]byte(content))
	id := hex.EncodeToString(sum[:])
	path, err := t.resultPath(id)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(path); err == nil {
		return id, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	file, err := os.CreateTemp(filepath.Dir(path), "result-*.tmp")
	if err != nil {
		return "", err
	}
	defer os.Remove(file.Name())
	if _, err := file.WriteString(content); err != nil {
		file.Close()
		return "", err
	}
	if err := file.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return "", err
	}
	return id, nil
}

func (t Tools) resultPath(id string) (string, error) {
	if len(id) != 64 || strings.ToLower(id) != id {
		return "", fmt.Errorf("invalid result_id")
	}
	if _, err := hex.DecodeString(id); err != nil {
		return "", fmt.Errorf("invalid result_id")
	}
	return Within(t.Workspace, filepath.Join(".mika", "tool-results", id+".txt"))
}
