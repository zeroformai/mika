# 服务端性能优化

2026-10-31，在 Windows/amd64、Go 1.27.3、AMD Ryzen AI MAX+ PRO 395 上测量。以下是本机微基准结果，不能直接换算成整体接口吞吐或模型响应速度。

| 场景 | 优化前单次耗时 | 优化后单次耗时 | 优化前 / 后分配 |
| --- | --- | --- | --- |
| 10 万条历史，取最新 10 条事件 | 134–137 µs | 188–209 ns | 3856 B / 1152 B；5 次 / 1 次 |
| 1 万条历史，标题等待的空闲轮询 | 5.8–9.3 ms | 84–105 µs | 约 5.7 MB / 488 B；约 10040 次 / 4 次 |

两组数据均为 `-benchtime=300ms -count=2` 的测量范围。标题轮询在首次扫描后测量；首次仍需遍历已有记录，后续仅读取新增内容。文件打开、状态检查和关闭的耗时仍保留。

## 实现

- `internal/agent/events.go`：按序号二分定位新增事件，一次分配复制结果，使用读写锁允许并发查询。遇到旧日志中的乱序序号时保留原有顺序并回退到过滤扫描。
- `internal/protocol/cursor.go`：保留 JSONL 字节偏移，后续扫描只解析新增内容；半条 JSON 留到下次重试，截断和文件替换后重新扫描。扫描使用文件大小快照和 4 MB 单行限制，不保存整份历史。
- `internal/host/title.go`：每个等待器复用增量游标，替代每 200 ms 加载整份事件数组；读取发送前的最大序号也改为逐条处理。
- `internal/host/server.go`：已有生成标题、手动命名或未配置模型密钥时，发送消息跳过标题日志扫描及后台等待器。
- `internal/host/store.go`：迁移建立 `(user_id, updated_at DESC)` 复合索引，替换原有单列用户索引，任务列表查询不再使用临时排序。

## 验证与复测

```powershell
go test ./internal/... ./cmd/...
go vet ./internal/... ./cmd/...
go build ./cmd/...
go test ./internal/agent ./internal/host -run '^$' -bench 'Benchmark(EventLogAfter|TurnEndPoll)$' -benchmem -benchtime=300ms -count=2
```

单测覆盖新增记录、空闲轮询、部分写入、CRLF、损坏行、长记录、日志截断与替换、扫描期间追加、提前停止后续读、乱序与重复序号，以及多个读者与追加写入并发。数据库迁移测试通过 `EXPLAIN QUERY PLAN` 验证使用索引且无临时排序。新增边界测试已重复运行 10 次通过。

完整单测、`go vet` 和构建通过。已尝试 `go test -race ./internal/... ./cmd/...`，当前环境的 `CGO_ENABLED=0` 且没有可用的 C 编译器，未能执行竞态检测。具备 CGO 工具链的环境可复跑该命令。测试未请求真实模型，也未启动 Docker 容器。

## 生效方式

重新编译并重启控制面后，标题检测与数据库索引优化生效；索引迁移在打开数据库时自动执行。容器事件查询优化需要重新构建 `mika-agent:local`，已有任务停止后再恢复以使用新镜像。更新命令见根目录 README。
