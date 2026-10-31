# 第三方反代防护

这些措施用于阻止第三方域名直接复用 Mika 页面、浏览器跨站读取和绕过自有网关访问后端。允许继续使用自有 HTTPS 反向代理。修改后需重编译并重启控制面；不需要重建 agent 镜像。

## 应用中的防护

- `MIKA_PUBLIC_ORIGIN` 固定唯一对外来源，校验协议、Host 和端口，不信任 `X-Forwarded-Host`、`X-Forwarded-Proto`。公网来源必须使用 HTTPS；域名使用 ASCII / Punycode，不支持通配符。
- GET、HEAD、OPTIONS 与写请求一样检查携带的 Origin。跨站和同站不同来源的 Fetch Metadata 请求会被拒绝，正常跳转到官方站点的顶层 GET/HEAD 导航仍可用。非导航请求携带的 Referer 也必须与官方来源一致。缺少这些头的命令行请求仍需正常的会话或任务鉴权，不能把请求头当作身份凭据。
- 配置官方来源后，CSP 的脚本、网络连接、样式、图片、字体和表单来源固定到该来源，避免镜像中的 `'self'` 被解释为镜像域名。保留内联样式、图片 data/blob 支持，禁止 iframe 嵌入；CORP 和 COOP 设为 `same-origin`。
- 可选的 `MIKA_PROXY_SECRET` 要求所有控制面请求携带自有网关注入的 `X-Mika-Proxy-Secret`，覆盖登录、静态文件、验证码、文件下载、API 和事件流。缺少、错误或重复的密钥头返回 `403`，使用固定长度摘要的常量时间比较。校验后移除密钥头，不向下游处理器或浏览器传递。
- 网关密钥只控制后端入口，API 仍验证用户会话和任务归属。容器使用的独立模型转发端口继续验证任务令牌，不要求网关密钥；该端口不能对公网开放。

## 配置自有 HTTPS 网关

在 `.env` 配置真实官方域名和随机密钥：

```dotenv
MIKA_HOST=127.0.0.1
MIKA_PUBLIC_ORIGIN=https://mika.example.com
MIKA_PROXY_SECRET=在此填入本机生成的随机密钥
```

密钥必须为 32–256 字节的可打印 ASCII 字符（不含空白）。建议用已有 Node.js 在本机生成 32 个随机字节并转为 64 位十六进制：

```powershell
node -e "console.log(require('node:crypto').randomBytes(32).toString('hex'))"
```

将输出分别填入 `.env` 和网关私有配置，不要提交或放入前端脚本。配置密钥但未配置官方来源、使用过短密钥或公网 HTTP 来源时，控制面会在打开数据库前拒绝启动；错误信息不包含密钥。

在已配置证书的 Nginx HTTPS `server` 块中使用以下配置（替换域名和密钥）：

```nginx
server_name mika.example.com;

location / {
    proxy_pass http://127.0.0.1:8765;
    proxy_http_version 1.1;
    proxy_set_header Host $http_host;
    # 必须覆盖客户端传入值，不使用 $http_x_mika_proxy_secret。
    proxy_set_header X-Mika-Proxy-Secret "替换为与后端一致的64位十六进制密钥";
    proxy_buffering off;
    proxy_read_timeout 3600s;
    client_max_body_size 32m;
}
```

网关保留客户端的 Origin、Referer 和 Sec-Fetch-*，不要把它们强制改成官方域名；不要删除或覆盖 Mika 返回的 CSP、CORP 和 COOP。默认虚拟主机应拒绝未知 Host；后端 `8765` 只允许自有网关连接，模型转发 `8766` 只供本机及任务容器使用。网关与后端跨机器时使用受保护的私有连接或 HTTPS，避免密钥经明文公网传输。

重编译到单独文件，停止原控制面后再替换程序并按原方式启动：

```powershell
go build -o build/mika.exe ./cmd/mika
```

网关配置检查通过后重新加载；密钥两端需保持一致。启用密钥后，直接打开后端地址也会返回 `403`，应通过官方 HTTPS 域名访问。

## 验证与边界

运行 `go test ./internal/... ./cmd/...` 和 `go vet ./internal/... ./cmd/...`。`internal/host/anti_proxy_test.go` 覆盖网关缺失/错误/重复密钥、正确网关仍须登录、密钥不进入下游、伪造转发头、带合法会话的镜像读取、官方页面导航和 CSP 来源固定、启动配置校验。

部署后确认官方域名的登录、验证码、任务列表和事件流可用；绕过网关直连后端应为 `403`。来自第三方来源的读取应为 `403`，合法网关请求的页面响应应包含固定官方来源的 CSP。

网关密钥阻止的是直连后端。第三方仍可请求官方公开网关，由网关代为注入密钥。第三方若完整改写 Host、Origin、Referer、Fetch Metadata、CSP、HTML 和 Cookie，并使用有效账号，应用层无法可靠区分这种转发与正常客户端。这些防护不能承诺彻底杜绝反代；对这类转发应结合网关侧访问控制、账号配额及滥用处理。
