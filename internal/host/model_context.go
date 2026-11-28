package host

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"mika/internal/protocol"
)

const (
	modelCatalogURL           = "https://models.dev/api.json"
	modelContextTTL           = 6 * time.Hour
	modelContextRetryTTL      = time.Minute
	modelContextLookupTimeout = 35 * time.Second
	modelCatalogTimeout       = 20 * time.Second
)

type modelContextCall struct {
	done    chan struct{}
	value   protocol.ModelContext
	err     error
	expires time.Time
	cached  protocol.ModelContext
}

type modelLimits struct {
	Context int `json:"context"`
	Input   int `json:"input"`
}

type modelMetadata struct {
	ID               string      `json:"id"`
	ContextWindow    int         `json:"context_window"`
	ContextLength    int         `json:"context_length"`
	MaxContextLength int         `json:"max_context_length"`
	MaxModelLen      int         `json:"max_model_len"`
	MaxInputTokens   int         `json:"max_input_tokens"`
	Limit            modelLimits `json:"limit"`
	Provider         struct {
		API string `json:"api"`
	} `json:"provider"`
}

func (m modelMetadata) contextInfo(model, source string) (protocol.ModelContext, bool) {
	window := 0
	for _, n := range []int{m.ContextWindow, m.ContextLength, m.MaxContextLength, m.MaxModelLen, m.Limit.Context} {
		if n > 0 {
			window = n
			break
		}
	}
	input := m.MaxInputTokens
	if m.Limit.Input > 0 && (input <= 0 || m.Limit.Input < input) {
		input = m.Limit.Input
	}
	if window <= 0 {
		return protocol.ModelContext{}, false
	}
	return protocol.ModelContext{Model: model, ContextTokens: window, InputTokens: max(0, input), Source: source}, true
}

// Concurrent tasks share a lookup. Canceling one caller does not cancel the
// lookup for other tasks; failures expire quickly instead of becoming defaults.
func (s *Server) modelContext(ctx context.Context, models ...string) (protocol.ModelContext, error) {
	cfg := s.cfg.forModel(models...)
	if cfg.ContextTokens != 0 {
		source := "MIKA_CONTEXT_TOKENS"
		if cfg.OpenAIModel == modelPro && cfg.ProContextTokens != 0 {
			source = "MIKA_PRO_CONTEXT_TOKENS"
		} else if cfg.OpenAIModel == modelUltra && cfg.UltraContextTokens != 0 {
			source = "MIKA_ULTRA_CONTEXT_TOKENS"
		}
		return protocol.ModelContext{Model: cfg.OpenAIModel, ContextTokens: cfg.ContextTokens, Source: source}, nil
	}
	key := cfg.OpenAIBaseURL + "\x00" + cfg.OpenAIModel
	cached, fetchedAt := s.readModelContextCache(cfg.OpenAIModel)
	for {
		call := &modelContextCall{done: make(chan struct{}), cached: cached}
		actual, loaded := s.contextFlight.LoadOrStore(key, call)
		if loaded {
			call = actual.(*modelContextCall)
		} else if cached.ContextTokens > 0 && time.Since(fetchedAt) < modelContextTTL {
			call.value = cached
			call.expires = fetchedAt.Add(modelContextTTL)
			close(call.done)
		} else {
			go func() {
				runCtx, cancel := context.WithTimeout(context.Background(), modelContextLookupTimeout)
				defer cancel()
				call.value, call.err = s.lookupModelContext(runCtx, cfg.OpenAIModel)
				ttl := modelContextTTL
				if call.err != nil {
					ttl = modelContextRetryTTL
					if call.cached.ContextTokens > 0 {
						log.Printf("模型上下文元数据刷新失败，沿用已验证缓存: %v", call.err)
						call.value, call.err = call.cached, nil
					}
				} else if err := s.writeModelContextCache(call.value, cfg.OpenAIModel); err != nil {
					// A read-only or full cache directory must not reject valid metadata.
					log.Printf("保存模型上下文缓存: %v", err)
				}
				call.expires = time.Now().Add(ttl)
				close(call.done)
			}()
		}
		if err := ctx.Err(); err != nil {
			return protocol.ModelContext{}, err
		}
		// Keep serving a previously verified window while it refreshes. Never
		// substitute a generic number for a model that has not been resolved.
		if call.cached.ContextTokens > 0 {
			select {
			case <-call.done:
			default:
				return call.cached, nil
			}
		}
		select {
		case <-ctx.Done():
			return protocol.ModelContext{}, ctx.Err()
		case <-call.done:
			if time.Now().Before(call.expires) {
				return call.value, call.err
			}
			if call.value.ContextTokens > 0 {
				cached, fetchedAt = call.value, time.Time{}
			}
			s.contextFlight.CompareAndDelete(key, call)
		}
	}
}

func (s *Server) lookupModelContext(ctx context.Context, models ...string) (protocol.ModelContext, error) {
	cfg := s.cfg.forModel(models...)
	base := strings.TrimRight(cfg.OpenAIBaseURL, "/")
	model := cfg.OpenAIModel
	var list struct {
		Data []modelMetadata `json:"data"`
	}
	if err := s.fetchModelJSON(ctx, base+"/models", cfg.OpenAIAPIKey, &list); err == nil {
		for _, entry := range list.Data {
			if entry.ID == model {
				if info, ok := entry.contextInfo(model, base+"/models"); ok {
					return info, nil
				}
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return protocol.ModelContext{}, err
	}
	detailURL := base + "/models/" + url.PathEscape(model)
	var detail modelMetadata
	if err := s.fetchModelJSON(ctx, detailURL, cfg.OpenAIAPIKey, &detail); err == nil && detail.ID == model {
		if info, ok := detail.contextInfo(model, detailURL); ok {
			return info, nil
		}
	}
	var catalog map[string]struct {
		API    string                   `json:"api"`
		Models map[string]modelMetadata `json:"models"`
	}
	// Never send the upstream API key to the public catalog.
	if err := s.fetchModelJSON(ctx, modelCatalogURL, "", &catalog); err != nil {
		return protocol.ModelContext{}, fmt.Errorf("无法获取模型 %s 的上下文窗口: %w", model, err)
	}
	var found protocol.ModelContext
	for provider, entry := range catalog {
		metadata, ok := entry.Models[model]
		if !ok || metadata.ID != model {
			continue
		}
		endpoint := metadata.Provider.API
		if endpoint == "" {
			endpoint = entry.API
		}
		if canonicalModelEndpoint(base) != canonicalModelEndpoint(endpoint) {
			continue
		}
		if info, ok := metadata.contextInfo(model, "models.dev/"+provider); ok && (found.ContextTokens == 0 || info.InputLimit() < found.InputLimit()) {
			found = info
		}
	}
	if found.ContextTokens > 0 {
		return found, nil
	}
	return protocol.ModelContext{}, fmt.Errorf("无法获取模型 %s 在当前服务商的上下文窗口；请检查模型元数据或设置 MIKA_CONTEXT_TOKENS", model)
}

// OpenCode moved its endpoints. Match the documented service aliases while
// still requiring the exact provider and model, rather than guessing by name.
func canonicalModelEndpoint(raw string) string {
	parsed, err := url.Parse(strings.TrimRight(raw, "/"))
	if err != nil {
		return raw
	}
	if parsed.Scheme == "https" && parsed.Host == "opencode.ai" {
		switch parsed.Path {
		case "/zen/go/v1":
			parsed.Path = "/inference/go/openai/v1"
		case "/zen/v1":
			parsed.Path = "/inference/openai/v1"
		}
	}
	return parsed.String()
}

func (s *Server) fetchModelJSON(ctx context.Context, endpoint, key string, dst any) error {
	timeout := 5 * time.Second
	if endpoint == modelCatalogURL {
		timeout = modelCatalogTimeout
	}
	requestCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(requestCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "mika/1.0")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	client := s.quick
	if client == nil {
		client = http.DefaultClient
	}
	// The per-request context owns this timeout. The shared quick client has a
	// shorter timeout for UI calls and must not truncate a catalog download.
	metadataClient := *client
	metadataClient.Timeout = 0
	resp, err := metadataClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("模型元数据接口返回 %s", resp.Status)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(dst)
}

func (s *Server) proxyModelContext(w http.ResponseWriter, r *http.Request) {
	task, ok := s.modelTask(w, r)
	if !ok {
		return
	}
	member, ok := s.readSuperMikaMember(w, task.UserID)
	if !ok {
		return
	}
	model := s.cfg.accountDefaultChatModel(member)
	// Older agents validate against their startup model and send no header.
	// Updated agents always identify the active turn, even when it is queued.
	if selected := r.Header.Get("X-Mika-Turn-Model"); allowedChatModel(selected) {
		model = selected
	}
	if !s.allowAvailableChatModel(w, model, member) {
		return
	}
	info, err := s.modelContext(r.Context(), model)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, info)
}
