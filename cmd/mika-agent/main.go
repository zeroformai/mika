package main

import (
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"mika/internal/agent"
	"mika/internal/mcpclient"
)

func main() {
	mcpConfig, err := mcpclient.Parse([]byte(os.Getenv("MIKA_MCP_SERVERS")))
	if err != nil {
		log.Fatal(err)
	}
	cfg := agent.Config{
		MCP:                  mcpConfig,
		Mode:                 getenv("MIKA_TASK_MODE", "work"),
		CanDelegate:          os.Getenv("MIKA_CAN_DELEGATE") == "true",
		Workspace:            getenv("MIKA_WORKSPACE", "/workspace"),
		LLMBase:              strings.TrimRight(os.Getenv("MIKA_LLM_BASE"), "/"),
		LLMToken:             os.Getenv("MIKA_LLM_TOKEN"),
		Model:                getenv("MIKA_MODEL", "gpt-4.1-mini"),
		MaxSteps:             getenvInt("MIKA_MAX_STEPS", 15),
		ContextTokens:        getenvInt("MIKA_CONTEXT_TOKENS", 0),
		WorkingContextTokens: getenvInt("MIKA_WORKING_CONTEXT_TOKENS", 16000),
		BashTimeout:          time.Duration(getenvInt("MIKA_BASH_TIMEOUT", 30)) * time.Second,
		TurnTimeout:          time.Duration(getenvInt("MIKA_TURN_TIMEOUT", 7200)) * time.Second,
		Addr:                 ":" + getenv("PORT", "8080"),
	}
	if err := agent.ListenAndServe(cfg); err != nil {
		log.Fatal(err)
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
