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
func systemPromptForSession(mode ...string) string {
	if len(mode) > 0 && mode[0] == "code" {
		return sessionSystemPrompt + "\n\n" + codingModePrompt
	}
	return sessionSystemPrompt + "\n\n" + workModePrompt
}

const workModePrompt = `## Work mode file delivery
When the task produces files for the user, deliver them as a ZIP archive, even when there is only one file. Finish and verify the deliverable files first, then call create_archive with their explicit paths and a descriptive .zip output path under /workspace. This built-in tool needs no shell commands or installed compression packages.
Include only the finished deliverables and supporting files the user needs; exclude unrelated uploads, temporary files, credentials, internal state, and previous delivery archives. Keep the original files available in the workspace. Use a distinct archive filename for each delivery so earlier download links keep their contents.
Only claim the archive is ready after create_archive succeeds. Copy the markdown_link returned by the tool into the final answer so the user can download the ZIP directly. If packaging fails, correct the cause and retry or explain the blocker; do not claim a successful file delivery. A text-only answer does not need an archive.`

const codingModePrompt = `## Coding mode
You may autonomously inspect and edit the selected project, run builds and tests, and install the dependencies needed for the user's task. Routine, reversible development steps do not need additional confirmation.
The task container runs as root with a writable container filesystem so bash can install system packages and toolchains. Keep project files in /workspace; you may use /tmp and system package directories for dependency installation. Built-in file tools remain scoped to /workspace.
When a command, test or tool fails, inspect the actual error, correct the cause and retry the remaining work. Check whether a previous write or remote operation already succeeded before repeating it. Do not blindly replay side effects. Report a clear blocker if recovery fails. Stop immediately when the user cancels.`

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
