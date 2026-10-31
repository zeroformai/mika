// Package websearch provides bounded web searches using free services or free API tiers.
package websearch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

const MaxResponseBytes = 2 << 20

type Config struct {
	Provider   string
	TavilyKey  string
	SerperKey  string
	SearXNGURL string
}

type Request struct {
	Query      string `json:"query"`
	MaxResults int    `json:"max_results,omitempty"`
}

func (r *Request) Validate() error {
	r.Query = strings.TrimSpace(r.Query)
	if r.Query == "" || !utf8.ValidString(r.Query) || utf8.RuneCountInString(r.Query) > 500 {
		return errors.New("query must contain 1 to 500 characters")
	}
	if r.MaxResults == 0 {
		r.MaxResults = 5
	}
	if r.MaxResults < 1 || r.MaxResults > 10 {
		return errors.New("max_results must be between 1 and 10")
	}
	return nil
}

type Result struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
}

type Response struct {
	Query    string   `json:"query"`
	Provider string   `json:"provider"`
	Results  []Result `json:"results"`
	Warnings []string `json:"warnings,omitempty"`
}

type Client struct {
	Config Config
	HTTP   *http.Client
}

func (c Client) Search(ctx context.Context, input Request) (Response, error) {
	if err := input.Validate(); err != nil {
		return Response{}, err
	}
	provider := strings.ToLower(strings.TrimSpace(c.Config.Provider))
	if provider == "off" {
		return Response{}, errors.New("web search is disabled (MIKA_WEB_SEARCH_PROVIDER=off)")
	}
	var providers []string
	switch provider {
	case "", "auto":
		if strings.TrimSpace(c.Config.TavilyKey) != "" {
			providers = append(providers, "tavily")
		}
		if strings.TrimSpace(c.Config.SerperKey) != "" {
			providers = append(providers, "serper")
		}
		if strings.TrimSpace(c.Config.SearXNGURL) != "" {
			providers = append(providers, "searxng")
		}
		providers = append(providers, "duckduckgo")
	case "tavily", "serper", "searxng", "duckduckgo":
		providers = []string{provider}
	default:
		return Response{}, errors.New("unknown MIKA_WEB_SEARCH_PROVIDER; use auto, duckduckgo, tavily, serper, searxng, or off")
	}
	ctx, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()
	var warnings []string
	for _, name := range providers {
		if err := ctx.Err(); err != nil {
			return Response{}, err
		}
		results, err := c.searchProvider(ctx, name, input)
		if err != nil {
			warnings = append(warnings, name+": "+err.Error())
			continue
		}
		return Response{Query: input.Query, Provider: name, Results: cleanResults(results, input.MaxResults), Warnings: warnings}, nil
	}
	return Response{}, fmt.Errorf("web search failed: %s", strings.Join(warnings, "; "))
}

func (c Client) searchProvider(ctx context.Context, provider string, input Request) ([]Result, error) {
	var endpoint, key string
	var payload any
	switch provider {
	case "tavily":
		key, endpoint = c.Config.TavilyKey, "https://api.tavily.com/search"
		if strings.TrimSpace(key) == "" {
			return nil, errors.New("TAVILY_API_KEY is not set")
		}
		// Basic search costs one credit; never enable automatic depth upgrades.
		payload = map[string]any{"query": input.Query, "max_results": input.MaxResults, "search_depth": "basic", "auto_parameters": false, "include_answer": false, "include_raw_content": false}
	case "serper":
		key, endpoint = c.Config.SerperKey, "https://google.serper.dev/search"
		if strings.TrimSpace(key) == "" {
			return nil, errors.New("SERPER_API_KEY is not set")
		}
		payload = map[string]any{"q": input.Query, "num": input.MaxResults}
	case "searxng":
		u, err := url.Parse(strings.TrimSpace(c.Config.SearXNGURL))
		if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return nil, errors.New("MIKA_SEARXNG_URL must be an http(s) instance URL without credentials, query, or fragment")
		}
		u.Path = strings.TrimRight(u.Path, "/") + "/search"
		u.RawQuery = url.Values{"q": {input.Query}, "format": {"json"}}.Encode()
		endpoint = u.String()
	case "duckduckgo":
		endpoint = "https://html.duckduckgo.com/html/?" + url.Values{"q": {input.Query}}.Encode()
	}
	method := http.MethodGet
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return nil, errors.New("cannot encode search request")
		}
		body, method = bytes.NewReader(data), http.MethodPost
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return nil, errors.New("invalid search endpoint")
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; Mika/1.0)")
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if provider == "tavily" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if provider == "serper" {
		req.Header.Set("X-API-KEY", key)
	}
	if provider == "duckduckgo" {
		req.Header.Set("Accept", "text/html")
	}
	client := http.Client{Timeout: 12 * time.Second}
	if c.HTTP != nil {
		client = *c.HTTP
	}
	// Reject redirects, including those that would forward X-API-KEY.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		// Do not expose URLs, credentials, or upstream error bodies in tool logs.
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("network request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == 429 {
			return nil, errors.New("rate limit or free quota reached (HTTP 429)")
		}
		if provider == "duckduckgo" && resp.StatusCode == 202 {
			return nil, errors.New("search blocked by a bot challenge; configure Tavily, Serper, or SearXNG")
		}
		return nil, fmt.Errorf("search service returned HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes+1))
	if err != nil {
		return nil, errors.New("cannot read search response")
	}
	if len(data) > MaxResponseBytes {
		return nil, errors.New("search response exceeds 2 MiB")
	}
	if provider == "duckduckgo" {
		return parseDuckDuckGo(data)
	}
	var decoded struct {
		Results []struct {
			Title   string `json:"title"`
			URL     string `json:"url"`
			Content string `json:"content"`
		} `json:"results"`
		Organic []struct {
			Title   string `json:"title"`
			Link    string `json:"link"`
			Snippet string `json:"snippet"`
		} `json:"organic"`
		Error json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		return nil, errors.New("search service returned invalid JSON")
	}
	if len(decoded.Error) > 0 && string(decoded.Error) != "null" {
		return nil, errors.New("search service reported an error")
	}
	results := make([]Result, 0)
	if provider == "serper" {
		if decoded.Organic == nil {
			return nil, errors.New("search response is missing organic results")
		}
		for _, r := range decoded.Organic {
			results = append(results, Result{r.Title, r.Link, r.Snippet})
		}
	} else {
		if decoded.Results == nil {
			return nil, errors.New("search response is missing results")
		}
		for _, r := range decoded.Results {
			results = append(results, Result{r.Title, r.URL, r.Content})
		}
	}
	return results, nil
}

func cleanResults(results []Result, count int) []Result {
	cleaned := make([]Result, 0, count)
	seen := make(map[string]bool)
	for _, result := range results {
		u, err := url.Parse(strings.TrimSpace(result.URL))
		if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil {
			continue
		}
		u.Fragment = ""
		result.URL = u.String()
		if seen[result.URL] {
			continue
		}
		seen[result.URL] = true
		result.Title = textLimit(result.Title, 200)
		result.Snippet = textLimit(result.Snippet, 800)
		if result.Title == "" {
			result.Title = u.Hostname()
		}
		cleaned = append(cleaned, result)
		if len(cleaned) >= count {
			break
		}
	}
	return cleaned
}

func textLimit(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
