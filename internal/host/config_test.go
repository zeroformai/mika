package host

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mika/internal/mcpclient"
)

func TestUltraConfig(t *testing.T) {
	t.Setenv("MIKA_ULTRA_API_KEY", "ultra-test-key")
	t.Setenv("MIKA_ULTRA_BASE_URL", "https://ultra.example/v1/")
	t.Setenv("MIKA_ULTRA_CONTEXT_TOKENS", "1000000")
	cfg := Load(t.TempDir())
	provider := cfg.forModel(modelUltra)
	if provider.OpenAIModel != modelUltra || provider.OpenAIBaseURL != "https://ultra.example/v1" || provider.OpenAIAPIKey != "ultra-test-key" || provider.ContextTokens != 1_000_000 {
		t.Fatal("Ultra configuration did not select its own credentials and 1M window")
	}
	t.Setenv("MIKA_ULTRA_CONTEXT_TOKENS", "0")
	if cfg := Load(t.TempDir()); cfg.UltraContextTokens != 0 || cfg.forModel(modelUltra).ContextTokens != cfg.ContextTokens {
		t.Fatal("Ultra did not inherit the shared context window")
	}
}

func TestRetiredAstraDefaultFallsBackToPro(t *testing.T) {
	t.Setenv("OPENAI_MODEL", retiredModelAstra)
	t.Setenv("MIKA_ULTRA_ONLY", "false")
	cfg := Load(t.TempDir())
	if model := cfg.defaultChatModel(); model != modelPro {
		t.Fatalf("default model = %q, want %q", model, modelPro)
	}
}

func TestProConfig(t *testing.T) {
	t.Setenv("OPENAI_MODEL", legacyModelPro)
	t.Setenv("OPENAI_API_KEY", "default-test-key")
	t.Setenv("MIKA_PRO_BASE_URL", "https://pro.example/v1/")
	t.Setenv("MIKA_PRO_API_KEY", "pro-test-key")
	t.Setenv("MIKA_PRO_CONTEXT_TOKENS", "100000")
	t.Setenv("MIKA_LITE_DISABLED", "true")
	t.Setenv("MIKA_ULTRA_ONLY", "false")
	cfg := Load(t.TempDir())
	pro := cfg.forModel()
	if pro.OpenAIModel != modelPro || pro.OpenAIBaseURL != "https://pro.example/v1" || pro.OpenAIAPIKey != "pro-test-key" || pro.ContextTokens != 100_000 {
		t.Fatal("Pro configuration did not select Terra and its own provider")
	}
	if !cfg.LiteDisabled || cfg.UltraOnly {
		t.Fatal("Lite should be disabled independently")
	}
	if lite := cfg.forModel(modelLite); lite.OpenAIAPIKey != "default-test-key" {
		t.Fatal("Pro credentials affected the default provider")
	}
	t.Setenv("MIKA_PRO_API_KEY", "")
	if pro := Load(t.TempDir()).forModel(); pro.OpenAIAPIKey != "" {
		t.Fatal("the default key must not be sent to the dedicated Pro provider")
	}
}

func TestContextBudgetIsPassedToContainer(t *testing.T) {
	t.Setenv("MIKA_CONTEXT_TOKENS", "64000")
	t.Setenv("MIKA_WORKING_CONTEXT_TOKENS", "12000")
	cfg := Load(t.TempDir())
	if cfg.ContextTokens != 64000 {
		t.Fatalf("context budget = %d", cfg.ContextTokens)
	}
	if cfg.WorkingContextTokens != 12000 {
		t.Fatalf("working context budget = %d", cfg.WorkingContextTokens)
	}
	env := strings.Join(containerEnv(StartSpec{ContextTokens: cfg.ContextTokens, WorkingContextTokens: cfg.WorkingContextTokens}), "\n")
	if !strings.Contains(env, "MIKA_CONTEXT_TOKENS=64000\n") {
		t.Fatalf("budget missing from container environment: %s", env)
	}
	if !strings.Contains(env, "MIKA_WORKING_CONTEXT_TOKENS=12000\n") {
		t.Fatalf("working budget missing from container environment: %s", env)
	}
}

func TestMCPHostConfigAndContainerEnvironment(t *testing.T) {
	root := t.TempDir()
	t.Setenv("MIKA_MCP_CONFIG", "")
	cfg := Load(root)
	if _, err := loadMCPConfig(cfg); err != nil {
		t.Fatal("absent default must be optional:", err)
	}
	raw := `{"mcpServers":{"remote":{"url":"https://example.com/mcp","headers":{"Authorization":"Bearer mcp-secret"}}}}`
	if err := os.WriteFile(filepath.Join(root, "mcp.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	data, err := loadMCPConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var parsed mcpclient.Config
	if err := json.Unmarshal([]byte(data), &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.Servers["remote"].Type != "http" {
		t.Fatal("config not validated/normalized")
	}
	var received string
	for _, value := range containerEnv(StartSpec{MCPConfigJSON: data}) {
		if strings.HasPrefix(value, "MIKA_MCP_SERVERS=") {
			received = strings.TrimPrefix(value, "MIKA_MCP_SERVERS=")
		}
	}
	if received != data {
		t.Fatal("MCP config not passed intact to container")
	}
	// New containers read edits, rather than retaining a stale startup snapshot.
	if err := os.WriteFile(filepath.Join(root, "mcp.json"), []byte(`{"mcpServers":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	updated, err := loadMCPConfig(cfg)
	if err != nil || updated == data {
		t.Fatal("config edit not reloaded", err)
	}
	t.Setenv("MIKA_MCP_CONFIG", "missing.json")
	if _, err := loadMCPConfig(Load(root)); err == nil {
		t.Fatal("explicit missing config accepted")
	}
	if err := os.WriteFile(filepath.Join(root, "bad.json"), []byte(`{"mcpServers":{"broken":{"type":"invalid"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.MCPConfigPath = "bad.json"
	if _, err := loadMCPConfig(cfg); err == nil {
		t.Fatal("invalid config accepted")
	}
}

func TestDefaultModelContextWindow(t *testing.T) {
	t.Setenv("MIKA_CONTEXT_TOKENS", "")
	t.Setenv("MIKA_PRO_CONTEXT_TOKENS", "")
	t.Setenv("MIKA_ULTRA_CONTEXT_TOKENS", "")
	cfg := Load(t.TempDir())
	for _, model := range []string{modelLite, modelPro, modelUltra, "future-model"} {
		if got := cfg.forModel(model).ContextTokens; got != 256_000 {
			t.Errorf("%s context = %d, want 256000", model, got)
		}
	}
	t.Setenv("MIKA_CONTEXT_TOKENS", "0")
	if cfg := Load(t.TempDir()); cfg.ContextTokens != 0 {
		t.Fatalf("explicit automatic context was ignored, got %d", cfg.ContextTokens)
	}
}

func TestTurnTimeoutIsPassedToContainer(t *testing.T) {
	t.Setenv("MIKA_TURN_TIMEOUT", "900")
	cfg := Load(t.TempDir())
	if cfg.TurnTimeoutSec != 900 {
		t.Fatalf("turn timeout = %d", cfg.TurnTimeoutSec)
	}
	env := strings.Join(containerEnv(StartSpec{TurnTimeoutSec: cfg.TurnTimeoutSec}), "\n")
	if !strings.Contains(env, "MIKA_TURN_TIMEOUT=900\n") {
		t.Fatalf("turn timeout missing from container environment: %s", env)
	}
	unlimited := strings.Join(containerEnv(StartSpec{TurnTimeoutSec: -1}), "\n")
	if !strings.Contains(unlimited, "MIKA_TURN_TIMEOUT=-1\n") {
		t.Fatalf("negative turn timeout not passed through: %s", unlimited)
	}
}
