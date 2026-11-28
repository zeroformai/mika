# Casdoor 4.30.0 接入 nCaptcha

`gateway.mjs` 在 Casdoor 的同源入口提供 nCaptcha 组件和挑战 API，并在转发登录、注册和发送验证码前消费与 IP、操作类型绑定的一次性令牌。OIDC 发现和授权码交换使用原有 Casdoor API。源码和浏览器资源沿用 Mika 的 `third_party/ncaptcha`。

现有 Casdoor 镜像构建时，通过 Compose 的 `additional_contexts` 将本目录作为 `ncaptcha_integration` 传入。前端构建阶段复制 `patch-casdoor.mjs`，在发布前对 4.30.0 的 `index-i4nryJ_9.js` 调用 `patchCasdoorAuth`，再按修改后的内容生成资产目录名。升级 Casdoor 时需要复核请求构建器的匹配规则。

网关镜像从本目录构建，额外传入名为 `ncaptcha` 的构建上下文，指向已执行 `npm ci` 和 `npm run build` 的 `third_party/ncaptcha`。配置 `CASDOOR_UPSTREAM` 为 Docker 网络内的 Casdoor HTTP 地址，`SSO_ORIGIN` 为浏览器使用的公开来源。将现有入口端口交给网关，Casdoor 后端只在 Docker 网络内监听。现有反向代理和本机 OAuth 客户端继续访问入口端口。

`TRUST_CLOUDFLARE=true` 适用于网关的公开 Host 只由可信 Cloudflare Tunnel 或代理转发的部署。此时网关使用 Cloudflare 提供的访客地址，包括伪 IPv4 模式携带的真实 IPv6。其他部署默认使用连接地址。

在仓库根目录运行 `node --test deploy/casdoor/gateway.test.mjs` 验证网关路由、令牌绑定及 OAuth 请求转发。
