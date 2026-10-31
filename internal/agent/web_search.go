package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"mika/internal/websearch"
)

func (a *Agent) webSearch(ctx context.Context, input websearch.Request) (websearch.Response, error) {
	if a.cfg.LLMBase == "" || a.cfg.LLMToken == "" {
		return websearch.Response{}, errors.New("web search proxy is not configured")
	}
	ctx, cancel := context.WithTimeout(ctx, 55*time.Second)
	defer cancel()
	data, err := json.Marshal(input)
	if err != nil {
		return websearch.Response{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(a.cfg.LLMBase, "/")+"/web-search", bytes.NewReader(data))
	if err != nil {
		return websearch.Response{}, errors.New("invalid web search proxy URL")
	}
	req.Header.Set("Authorization", "Bearer "+a.cfg.LLMToken)
	req.Header.Set("Content-Type", "application/json")
	client := *a.http
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return websearch.Response{}, ctx.Err()
		}
		return websearch.Response{}, errors.New("cannot reach web search proxy")
	}
	defer resp.Body.Close()
	data, err = io.ReadAll(io.LimitReader(resp.Body, websearch.MaxResponseBytes+1))
	if err != nil {
		return websearch.Response{}, errors.New("cannot read web search response")
	}
	if len(data) > websearch.MaxResponseBytes {
		return websearch.Response{}, errors.New("web search response too large")
	}
	if resp.StatusCode != http.StatusOK {
		var failure struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &failure) == nil && failure.Error != "" {
			return websearch.Response{}, errors.New(failure.Error)
		}
		return websearch.Response{}, fmt.Errorf("web search proxy returned HTTP %d", resp.StatusCode)
	}
	var result websearch.Response
	if err := json.Unmarshal(data, &result); err != nil {
		return result, errors.New("invalid web search response")
	}
	return result, nil
}
