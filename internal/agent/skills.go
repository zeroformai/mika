package agent

import (
	_ "embed"
	"strings"
)

// humanizerZHSkill 是上游 op7418/humanizer-zh 的 SKILL.md，按 MIT 许可证随仓库分发。
// 文件原样保存在 internal/agent/skills/humanizer-zh/，用 //go:embed 打进容器内 agent 二进制。
//
//go:embed skills/humanizer-zh/SKILL.md
var humanizerZHSkill string

// humanizerZHBody 是去掉 YAML frontmatter 的 skill 正文。上游正文不改动，
// 只有 frontmatter 里的元数据在拼进系统提示词时去掉。
var humanizerZHBody = stripFrontMatter(humanizerZHSkill)

// writingStylePrompt 说明这套写作规则的适用范围，后面接完整正文。
const writingStylePrompt = `## 中文写作风格（humanizer-zh）

以下规则适用于写任何中文正文（回答、说明、文档、注释）：先保住事实、数字、限定与归因，再处理表达。代码、命令、路径、标识符、URL 和结构化数据保持原样。

`

// sessionSystemPrompt 是所有新任务和恢复任务共用的系统提示词。
var sessionSystemPrompt = systemPrompt + "\n\n" + writingStylePrompt + humanizerZHBody

// systemPromptForSession 返回当前版本的系统提示词。所有会话入口都从这里取，
// 避免新建会话和恢复会话拿到不同的提示词。
func systemPromptForSession() string {
	return sessionSystemPrompt
}

// stripFrontMatter 去掉开头的 YAML frontmatter（--- 到下一个 ---）。
// 没有 frontmatter 或分隔符不完整时原样返回，避免误删正文。
func stripFrontMatter(text string) string {
	text = strings.TrimPrefix(text, "\ufeff")
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return strings.TrimSpace(text)
	}
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			return strings.TrimSpace(strings.Join(lines[i+1:], "\n"))
		}
	}
	return strings.TrimSpace(text)
}
