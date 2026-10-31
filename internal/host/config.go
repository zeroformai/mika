package host

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"mika/internal/websearch"
)

const (
	defaultTitle = "新任务"
	imageRef     = "mika-agent:local"
)

// Config is the web control plane configuration.
type Config struct {
	Root                 string
	DataDir              string
	StaticDir            string
	Host                 string
	PublicOrigin         string
	ProxySecret          string
	CaptchaEnabled       bool
	CaptchaNode          string
	MCPConfigPath        string
	WebSearch            websearch.Config
	Port                 string
	ProxyPort            string
	OpenAIBaseURL        string
	OpenAIAPIKey         string
	OpenAIModel          string
	MaxSteps             int
	ContextTokens        int
	WorkingContextTokens int
	BashTimeoutSec       int
	TurnTimeoutSec       int
}

// FindRoot locates the directory that contains the web assets.
func FindRoot() string {
	if root := dirWithStatic("."); root != "" {
		abs, err := filepath.Abs(root)
		if err == nil {
			return abs
		}
		return root
	}
	if exe, err := os.Executable(); err == nil {
		if root := dirWithStatic(filepath.Dir(exe)); root != "" {
			return root
		}
	}
	abs, err := filepath.Abs(".")
	if err != nil {
		return "."
	}
	return abs
}

// Load reads .env without overriding variables already set in the process.
func Load(root string) Config {
	loadDotEnv(filepath.Join(root, ".env"))
	host := getenv("MIKA_HOST", "127.0.0.1")
	port := getenv("MIKA_PORT", "8765")
	return Config{
		Root:           root,
		DataDir:        filepath.Join(root, "data"),
		StaticDir:      filepath.Join(root, "static"),
		Host:           host,
		PublicOrigin:   getenv("MIKA_PUBLIC_ORIGIN", ""),
		ProxySecret:    os.Getenv("MIKA_PROXY_SECRET"),
		CaptchaEnabled: getenv("MIKA_CAPTCHA_ENABLED", "true") != "false",
		CaptchaNode:    getenv("MIKA_CAPTCHA_NODE", "node"),
		MCPConfigPath:  getenv("MIKA_MCP_CONFIG", ""),
		WebSearch: websearch.Config{
			Provider:   getenv("MIKA_WEB_SEARCH_PROVIDER", "auto"),
			TavilyKey:  os.Getenv("TAVILY_API_KEY"),
			SerperKey:  os.Getenv("SERPER_API_KEY"),
			SearXNGURL: getenv("MIKA_SEARXNG_URL", ""),
		},
		Port:                 port,
		ProxyPort:            getenv("MIKA_PROXY_PORT", "8766"),
		OpenAIBaseURL:        strings.TrimRight(getenv("OPENAI_BASE_URL", "https://api.openai.com/v1"), "/"),
		OpenAIAPIKey:         os.Getenv("OPENAI_API_KEY"),
		OpenAIModel:          getenv("OPENAI_MODEL", "gpt-4.1-mini"),
		MaxSteps:             getenvInt("MIKA_MAX_STEPS", 15),
		ContextTokens:        getenvInt("MIKA_CONTEXT_TOKENS", 0),
		WorkingContextTokens: getenvInt("MIKA_WORKING_CONTEXT_TOKENS", 16000),
		BashTimeoutSec:       getenvInt("MIKA_BASH_TIMEOUT", 30),
		TurnTimeoutSec:       getenvInt("MIKA_TURN_TIMEOUT", 7200),
	}
}

func secureCookie(host string) bool {
	switch strings.TrimSpace(host) {
	case "127.0.0.1", "localhost", "::1":
		return true
	default:
		return false
	}
}

func dirWithStatic(dir string) string {
	if _, err := os.Stat(filepath.Join(dir, "static", "index.html")); err == nil {
		return dir
	}
	return ""
}

func loadDotEnv(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.Trim(strings.TrimSpace(value), `"'`)
		if key == "" {
			continue
		}
		if _, exists := os.LookupEnv(key); exists {
			continue
		}
		_ = os.Setenv(key, value)
	}
}

func getenv(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func getenvInt(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	return value
}

func validID(id string) bool {
	if len(id) < 8 || len(id) > 64 {
		return false
	}
	for _, c := range id {
		switch {
		case c >= '0' && c <= '9', c >= 'a' && c <= 'f':
		default:
			return false
		}
	}
	return true
}
