package host

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"mika/internal/mailer"
	"mika/internal/websearch"
)

const (
	defaultTitle = "新任务"
	imageRef     = "mika-agent:subagents-v1"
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
	GitHubClientID       string
	GitHubClientSecret   string
	Casdoor              casdoorConfig
	WebSearch            websearch.Config
	SMTP                 mailer.Config
	Port                 string
	ProxyPort            string
	OpenAIBaseURL        string
	OpenAIAPIKey         string
	OpenAIModel          string
	UltraOnly            bool
	LiteDisabled         bool
	ProBaseURL           string
	ProAPIKey            string
	ProContextTokens     int
	UltraBaseURL         string
	UltraAPIKey          string
	UltraContextTokens   int
	MaxSteps             int
	ContextTokens        int
	WorkingContextTokens int
	BashTimeoutSec       int
	TurnTimeoutSec       int
	WeeklyTokenLimit     int64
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
	model := getenv("OPENAI_MODEL", "gpt-4.1-mini")
	if model == legacyModelPro || model == retiredModelAstra {
		model = modelPro
	}
	return Config{
		Root:               root,
		DataDir:            filepath.Join(root, "data"),
		StaticDir:          filepath.Join(root, "static"),
		Host:               host,
		PublicOrigin:       getenv("MIKA_PUBLIC_ORIGIN", ""),
		ProxySecret:        os.Getenv("MIKA_PROXY_SECRET"),
		CaptchaEnabled:     getenv("MIKA_CAPTCHA_ENABLED", "true") != "false",
		CaptchaNode:        getenv("MIKA_CAPTCHA_NODE", "node"),
		MCPConfigPath:      getenv("MIKA_MCP_CONFIG", ""),
		GitHubClientID:     os.Getenv("MIKA_GITHUB_CLIENT_ID"),
		GitHubClientSecret: os.Getenv("MIKA_GITHUB_CLIENT_SECRET"),
		Casdoor: casdoorConfig{
			Issuer:         os.Getenv("MIKA_CASDOOR_ISSUER"),
			LocalOrigin:    os.Getenv("MIKA_CASDOOR_LOCAL_ORIGIN"),
			ClientID:       os.Getenv("MIKA_CASDOOR_CLIENT_ID"),
			ClientSecret:   os.Getenv("MIKA_CASDOOR_CLIENT_SECRET"),
			SuperMikaGroup: os.Getenv("MIKA_CASDOOR_SUPERMIKA_GROUP"),
		},
		SMTP: mailer.Config{
			Host:               getenv("MIKA_SMTP_HOST", ""),
			Port:               getenvInt("MIKA_SMTP_PORT", 465),
			Security:           strings.ToLower(getenv("MIKA_SMTP_SECURITY", "tls")),
			Username:           os.Getenv("MIKA_SMTP_USERNAME"),
			Password:           os.Getenv("MIKA_SMTP_PASSWORD"),
			From:               getenv("MIKA_SMTP_FROM", os.Getenv("MIKA_SMTP_USERNAME")),
			InsecureSkipVerify: getenv("MIKA_SMTP_INSECURE_SKIP_VERIFY", "false") == "true",
		},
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
		OpenAIModel:          model,
		UltraOnly:            getenv("MIKA_ULTRA_ONLY", "false") == "true",
		LiteDisabled:         getenv("MIKA_LITE_DISABLED", "false") == "true",
		ProBaseURL:           strings.TrimRight(getenv("MIKA_PRO_BASE_URL", ""), "/"),
		ProAPIKey:            os.Getenv("MIKA_PRO_API_KEY"),
		ProContextTokens:     getenvInt("MIKA_PRO_CONTEXT_TOKENS", 0),
		UltraBaseURL:         strings.TrimRight(getenv("MIKA_ULTRA_BASE_URL", "https://www.hejuapi.com/v1"), "/"),
		UltraAPIKey:          os.Getenv("MIKA_ULTRA_API_KEY"),
		UltraContextTokens:   getenvInt("MIKA_ULTRA_CONTEXT_TOKENS", 0),
		MaxSteps:             getenvInt("MIKA_MAX_STEPS", 15),
		ContextTokens:        getenvInt("MIKA_CONTEXT_TOKENS", 256_000),
		WorkingContextTokens: getenvInt("MIKA_WORKING_CONTEXT_TOKENS", 16000),
		BashTimeoutSec:       getenvInt("MIKA_BASH_TIMEOUT", 30),
		TurnTimeoutSec:       getenvInt("MIKA_TURN_TIMEOUT", 7200),
		WeeklyTokenLimit:     int64(getenvInt("MIKA_WEEKLY_TOKEN_LIMIT", defaultWeeklyTokenLimit)),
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
