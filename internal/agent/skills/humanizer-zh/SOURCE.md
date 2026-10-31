# humanizer-zh 来源说明

本目录的 `SKILL.md` 和 `LICENSE` 原样取自上游仓库，正文没有改动。

- 上游项目：https://github.com/op7418/humanizer-zh
- 版本：2026-09-23（取自 `SKILL.md` frontmatter 的 `metadata.revision`）
- 许可证：MIT，版权归上游作者（见 `LICENSE`）
- 内置方式：`internal/agent/skills.go` 用 `//go:embed` 读取 `SKILL.md`，去掉 YAML frontmatter 后拼进系统提示词，所有任务会话都会带上。

更新上游内容时，直接替换 `SKILL.md` 和 `LICENSE`，并同步 `internal/agent/skills_test.go` 中的关键短语断言。
