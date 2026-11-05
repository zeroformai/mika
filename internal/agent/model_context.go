package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"mika/internal/protocol"
)

func (a *Agent) contextWindow(ctx context.Context) (int, error) {
	if a.cfg.ContextTokens != 0 {
		return a.cfg.ContextTokens, nil
	}
	model := a.cfg.Model
	if a.turnModel != "" {
		model = a.turnModel
	}
	if a.modelContext.Model == model && a.modelContext.ContextTokens > 0 && time.Now().Before(a.modelContextUntil) {
		return a.modelContext.InputLimit(), nil
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(lookupCtx, http.MethodGet, strings.TrimRight(a.cfg.LLMBase, "/")+"/context", nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+a.cfg.LLMToken)
	req.Header.Set("X-Mika-Turn-Model", model)
	resp, err := a.http.Do(req)
	if err != nil {
		if ctx.Err() == nil && a.modelContext.Model == model && a.modelContext.ContextTokens > 0 {
			return a.keepCachedContext(), nil
		}
		return 0, fmt.Errorf("获取模型上下文窗口失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode >= 500 && ctx.Err() == nil && a.modelContext.Model == model && a.modelContext.ContextTokens > 0 {
			return a.keepCachedContext(), nil
		}
		var failure struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&failure)
		return 0, fmt.Errorf("获取模型上下文窗口失败 (%s): %s", resp.Status, failure.Error)
	}
	var info protocol.ModelContext
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&info); err != nil {
		return 0, fmt.Errorf("解析模型上下文窗口失败: %w", err)
	}
	if info.Model != model || info.ContextTokens <= 0 {
		return 0, fmt.Errorf("模型上下文元数据无效或与当前模型 %s 不匹配", model)
	}
	a.modelContext = info
	a.modelContextUntil = time.Now().Add(6 * time.Hour)
	return info.InputLimit(), nil
}

func (a *Agent) keepCachedContext() int {
	// Retry soon, retaining the actual window obtained earlier for this model.
	a.modelContextUntil = time.Now().Add(time.Minute)
	a.emit(protocol.Event{Type: protocol.TypeContext, Name: "model", Text: fmt.Sprintf("模型窗口刷新暂不可用，继续使用已获取的窗口：%d tokens，自动摘要阈值：%d tokens", a.modelContext.ContextTokens, a.modelContext.InputLimit()*4/5)})
	return a.modelContext.InputLimit()
}
