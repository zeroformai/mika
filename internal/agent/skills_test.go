package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 上游文件原样内嵌，正文不能带 YAML frontmatter。
func TestHumanizerZHSkillEmbeddedWithoutFrontMatter(t *testing.T) {
	if strings.TrimSpace(humanizerZHSkill) == "" {
		t.Fatal("embedded SKILL.md is empty")
	}
	if !strings.HasPrefix(humanizerZHSkill, "---\nname: humanizer-zh\n") {
		t.Fatal("embedded SKILL.md lost its upstream frontmatter, file may be damaged")
	}
	body := stripFrontMatter(humanizerZHSkill)
	if body == "" || len(body) < 10000 {
		t.Fatalf("skill body too short: %d bytes", len(body))
	}
	if !strings.HasPrefix(body, "# Humanizer-zh") {
		t.Fatalf("skill body starts with %q", body[:min(len(body), 40)])
	}
	for _, frontMatterOnly := range []string{"name: humanizer-zh", "allowed-tools:", "trigger: 编辑或审阅中文文本", "revision: \"2026-09-23\""} {
		if strings.Contains(body, frontMatterOnly) {
			t.Fatalf("skill body still contains frontmatter line %q", frontMatterOnly)
		}
	}
	for _, want := range []string{
		"## 编辑约束与优先级",
		"## 模式的使用方式",
		"## A. 铺垫代替陈述",
		"## F. 中文表达的补充检查",
		"## 交付前核对",
		"## 来源",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("skill body is missing section %q", want)
		}
	}
}

func TestStripFrontMatterEdgeCases(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"no frontmatter", "# 标题\n正文", "# 标题\n正文"},
		{"unterminated", "---\nname: x\n# 标题", "---\nname: x\n# 标题"},
		{"crlf", "---\r\nname: x\r\n---\r\n# 标题\r\n正文", "# 标题\n正文"},
		{"bom", "\ufeff---\nname: x\n---\n# 标题", "# 标题"},
		{"empty", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := stripFrontMatter(tc.in); got != tc.want {
				t.Fatalf("stripFrontMatter(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// 系统提示词 = 原 systemPrompt + 中文写作风格段落 + humanizer-zh 完整正文。
func TestSystemPromptForSessionIncludesOriginalPromptAndSkill(t *testing.T) {
	prompt := systemPromptForSession()
	if !strings.HasPrefix(prompt, systemPrompt) {
		t.Fatal("session system prompt does not start with the original system prompt")
	}
	if !strings.Contains(prompt, "## 中文写作风格（humanizer-zh）") {
		t.Fatal("session system prompt is missing the writing style heading")
	}
	for _, want := range []string{
		"写任何中文正文（回答、说明、文档、注释）",
		"代码、命令、路径、标识符、URL 和结构化数据保持原样",
		"先保住事实、数字、限定与归因，再处理表达",
		"保留信息和确定程度",
		"不是词语黑名单",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("session system prompt is missing %q", want)
		}
	}
	// 完整正文：正文末尾的来源小节也必须在系统提示词里。
	if !strings.Contains(prompt, "## 来源") || !strings.Contains(prompt, "Wikipedia: Signs of AI writing") {
		t.Fatal("session system prompt does not contain the full skill body")
	}
	if got := strings.Count(prompt, humanizerZHBody); got != 1 {
		t.Fatalf("skill body occurrences = %d", got)
	}
}

// 新建任务：系统消息、上下文请求和落盘会话都要带完整提示词。
func TestNewSessionUsesHumanizerSystemPrompt(t *testing.T) {
	workspace := t.TempDir()
	ag, err := New(Config{Workspace: workspace})
	if err != nil {
		t.Fatal(err)
	}
	if len(ag.convo) == 0 || ag.convo[0].Role != "system" || ag.convo[0].Content == nil {
		t.Fatalf("new conversation has no system message: %#v", ag.convo)
	}
	if *ag.convo[0].Content != systemPromptForSession() {
		t.Fatal("new conversation does not use the session system prompt")
	}
	messages, err := ag.contextMessages()
	if err != nil {
		t.Fatal(err)
	}
	if messages[0].Content == nil || *messages[0].Content != *ag.convo[0].Content {
		t.Fatal("model context request dropped the session system prompt")
	}
	saved, err := os.ReadFile(filepath.Join(workspace, ".mika", "conversation.json"))
	if err != nil {
		t.Fatal(err)
	}
	var persisted []oaiMessage
	if err := json.Unmarshal(saved, &persisted); err != nil {
		t.Fatal(err)
	}
	if len(persisted) == 0 || persisted[0].Content == nil || *persisted[0].Content != systemPromptForSession() {
		t.Fatal("saved conversation does not persist the session system prompt")
	}
}

// 恢复任务：旧提示词、缺少系统消息、空会话文件都要升级到当前提示词。
func TestRestoredSessionUsesHumanizerSystemPrompt(t *testing.T) {
	const legacyPrompt = "You are Mika, a coding agent inside a Linux container.\nOlder prompt."
	cases := []struct {
		name     string
		messages []oaiMessage
		wantLen  int
	}{
		{"legacy system prompt", []oaiMessage{
			{Role: "system", Content: strPtr(legacyPrompt)},
			{Role: "user", Content: strPtr("继续执行")},
		}, 2},
		{"no system message", []oaiMessage{
			{Role: "user", Content: strPtr("继续执行")},
		}, 2},
		{"empty conversation file", nil, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			workspace := t.TempDir()
			path := filepath.Join(workspace, ".mika", "conversation.json")
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := saveMessages(path, tc.messages); err != nil {
				t.Fatal(err)
			}
			ag, err := New(Config{Workspace: workspace})
			if err != nil {
				t.Fatal(err)
			}
			if len(ag.convo) == 0 || ag.convo[0].Role != "system" || ag.convo[0].Content == nil {
				t.Fatalf("restored conversation has no system message: %#v", ag.convo)
			}
			if *ag.convo[0].Content != systemPromptForSession() {
				t.Fatal("restored conversation does not use the session system prompt")
			}
			if !strings.Contains(*ag.convo[0].Content, "## 中文写作风格（humanizer-zh）") {
				t.Fatal("restored conversation is missing the humanizer-zh rules")
			}
			if len(ag.convo) != tc.wantLen {
				t.Fatalf("restored conversation length = %d, want %d", len(ag.convo), tc.wantLen)
			}
		})
	}
}
