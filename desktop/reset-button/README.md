# Mika RESET

Windows 原生 WPF 桌面应用，独立运行，不打开浏览器。红色圆形按钮始终显示 `RESET`。

- 点击开始 10 秒倒计时，圆形按钮内显示剩余秒数。
- 10 秒内再次点击取消；关闭窗口同样取消。
- 倒计时结束后，在一个 SQLite 事务中恢复所有用户的周额度和 5 小时额度至 100%，并清除编程模式优惠累计及执行中模型请求的额度预留。服务端数据库也兼容旧版 RESET 的清零操作，避免残留优惠影响新用量。
- 成功后显示影响的用户数；失败显示错误，事务整体回滚，可重新倒计时重试。
- 用户、登录会话、任务、消息和额度上限不变，两个周期原有重置时间保留。重置前已经发出的请求，其旧预留被清除，迟到响应不再扣回额度；重置后的新模型调用正常计量。

程序从自身目录和当前目录向上查找 `data/mika.sqlite`，也可用窗口底部的「选择数据库」指定路径。支持 `Mika.Reset.exe --db "C:\path\mika.sqlite"`。只打开已有数据库，不自动创建文件；操作前检查额度表结构。无需停止或重启 Mika 服务，已有网页可点击「刷新」或等待用量自动刷新。

在仓库根目录运行 `pwsh -File scripts/build-reset-button.ps1`，生成 `build/reset-button/Mika.Reset.exe`。这是包含 .NET 运行时的 Windows x64 单文件程序，双击即可运行。使用 Windows 自带的 `winsqlite3.dll`，不需要另外安装 SQLite 或 .NET。

自动化验证：`dotnet run --project desktop/reset-button-tests/Mika.Reset.Tests.csproj -c Release`。测试仅创建临时数据库，覆盖十秒边界、取消、关闭窗口、两个周期、所有用户、预留、迟到结算、失败回滚、GUI 状态和图像渲染，不修改真实 Mika 数据。
