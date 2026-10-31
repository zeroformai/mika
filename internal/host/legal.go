package host

import (
	"html/template"
	"net/http"
)

const (
	legalContactEmail = "contact@gravitychat.top"
	legalUpdated      = "2026-10-31"
)

type legalDoc struct {
	Title string
	Body  string
}

var legalShell = template.Must(template.New("legal").Parse(`<!DOCTYPE html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <meta name="color-scheme" content="light">
  <title>{{.Title}} · Mika</title>
  <link rel="icon" type="image/svg+xml" href="/favicon.svg?v=2">
  <link rel="stylesheet" href="/style.css?v=5">
</head>
<body class="legal">
  <main class="legal-page">
    <h1>{{.Title}}</h1>
    <p class="legal-meta">更新日期：{{.Updated}} · 生效日期：{{.Updated}} · 适用服务：Mika（{{.Origin}}）</p>
    {{.Body}}
    <p class="legal-back"><a href="/">返回 Mika</a></p>
  </main>
</body>
</html>
`))

type legalView struct {
	Title   string
	Updated string
	Origin  string
	Body    template.HTML
}

// Legal pages are public: they must stay readable before login. They only
// display static text plus the configured contact address.
func (s *Server) legalPage(doc legalDoc) http.HandlerFunc {
	page := legalShell
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		origin := s.cfg.PublicOrigin
		if origin == "" {
			origin = "本服务"
		}
		_ = page.Execute(w, legalView{
			Title:   doc.Title,
			Updated: legalUpdated,
			Origin:  origin,
			Body:    template.HTML(doc.Body),
		})
	}
}

var legalTerms = legalDoc{Title: "用户协议", Body: `
<h2>1. 服务说明</h2>
<p>Mika 是一个 AI 编程助手网页应用。你可以在浏览器中创建任务，由 AI 代理在隔离的 Linux 容器内执行命令、读写文件。模型能力由第三方模型服务提供，本服务负责账号、任务编排与模型请求转发。</p>
<p>本服务按当前功能和状态提供，运营者可根据实际情况调整、暂停或终止部分功能，具体以页面实际提供为准。</p>

<h2>2. 账号注册与安全</h2>
<ul>
<li>你需要使用有效的邮箱和至少 8 位密码注册账号。请保证注册信息真实、准确。</li>
<li>账号仅供你本人使用，不得出借、转让或共享；你应对账号下的一切操作负责。</li>
<li>请妥善保管密码。发现账号异常或密码泄露，请立即修改密码并通过下方联系方式告知我们。</li>
<li>为保护账号安全，登录和注册有频率限制，重复失败会暂时限制尝试。</li>
</ul>

<h2>3. 使用规范</h2>
<p>使用本服务时，你不得：</p>
<ul>
<li>发布、生成或传播违反法律法规、侵犯他人合法权益的内容；</li>
<li>未经授权访问、扫描、探测或攻击他人系统、网络与数据；</li>
<li>运行恶意程序、挖矿程序，或滥用本服务的计算、存储与带宽资源；</li>
<li>尝试突破账号认证、访问控制、限速或容器隔离；</li>
<li>上传或执行你无权处理的文件，或处理他人的敏感个人信息；</li>
<li>将本服务转售、出租，或以批量、自动化方式提供给第三方使用；</li>
<li>实施其他违反法律法规、公序良俗或损害运营者及他人利益的行为。</li>
</ul>

<h2>4. AI 生成内容与风险提示</h2>
<ul>
<li>AI 生成的代码、命令和结论可能不准确、不完整或不适用，不构成法律、医疗、投资等专业建议。</li>
<li>容器内的代码会被真实执行，并可能访问网络。请在运行前自行审阅生成内容，不要将你不希望提供给第三方模型服务的信息放入任务。</li>
<li>你对自己账号下执行的操作、产生的文件及其后果负责。</li>
</ul>

<h2>5. 你的内容与授权</h2>
<p>你上传、输入的内容以及由 AI 生成的内容（合称“用户内容”）的权利归你或原权利人所有。为向你提供服务，你授权运营者在必要范围内存储、复制、传输和处理用户内容，包括发送给为本服务提供模型能力的第三方服务商。具体见<a href="/privacy">《隐私政策》</a>。</p>
<p>你保证对用户内容拥有合法权利，且内容不侵犯他人权益、不违反法律法规。</p>

<h2>6. 服务变更、中断与终止</h2>
<p>运营者可因维护、升级、安全或不可抗力暂停服务，并尽可能提前告知。若你违反本协议或法律法规，运营者可限制、暂停或终止你的账号，情节严重的可删除相关数据。你可以随时停止使用本服务。</p>

<h2>7. 免责与责任限制</h2>
<p>本服务按“现状”和“可用”状态提供。在法律允许的最大范围内，运营者不对因使用或无法使用本服务造成的间接损失、附带损失、数据丢失或第三方服务故障承担责任。因运营者故意或重大过失造成的直接损失，按法律规定承担。</p>

<h2>8. 协议变更</h2>
<p>运营者可能更新本协议。更新后的协议将在本页面公布并注明更新日期；若变更对你有重大影响，我们会以显著方式提示。变更生效后你继续使用本服务，即视为接受更新后的协议。</p>

<h2>9. 法律适用与争议解决</h2>
<p>本协议适用中华人民共和国法律（不含冲突规范）。因本协议产生的争议，双方应先友好协商；协商不成的，任何一方可向运营者所在地有管辖权的人民法院提起诉讼。</p>

<h2>10. 联系我们</h2>
<p>如对本协议有疑问，请联系：<a href="mailto:` + legalContactEmail + `">` + legalContactEmail + `</a>。</p>
`}

var legalPrivacy = legalDoc{Title: "隐私政策", Body: `
<p>本政策说明 Mika 在你使用期间收集哪些信息、如何使用与保存，以及你享有的权利。Mika 是部署在特定服务器上的应用，运营者为该服务的部署者，联系方式见文末。</p>

<h2>1. 我们收集的信息</h2>
<ul>
<li><strong>账号信息</strong>：注册邮箱，以及密码的 bcrypt 哈希（不可逆，运营者无法看到明文密码）。我们不要求手机号或实名信息。</li>
<li><strong>登录状态</strong>：会话令牌的 SHA-256 摘要与过期时间。会话默认 30 天有效；重新登录会撤销该浏览器之前的会话。</li>
<li><strong>任务数据</strong>：任务标题、你发送的消息、AI 回复与工具执行记录（可能包含命令输出、文件内容片段、错误信息）、对话上下文与摘要，以及任务工作区中的文件（包含你上传的文件和 AI 生成的文件）。这些数据保存在部署主机的数据目录中。</li>
<li><strong>运行信息</strong>：控制面运行时日志（任务 ID、错误信息等，保留在部署主机）；登录与注册限速状态仅保存在内存，重启即清空，不单独留存 IP 记录。</li>
<li><strong>安全验证</strong>：登录与注册使用部署在同一主机的 nCaptcha。验证码处理来源 IP、有限的操作轨迹、填写耗时与字段顺序，用于工作量证明和图片回正验证，不采集邮箱或密码的输入内容。这些验证状态保存在内存中，按有效期自动清理，服务重启后失效；不会发送给外部验证码服务。</li>
<li>本服务不使用广告或统计分析 SDK，不进行用户画像，不采集设备指纹。</li>
</ul>

<h2>2. 信息的用途</h2>
<p>我们使用上述信息用于：提供注册登录与任务功能；在容器内执行你的任务；把对话发送给模型服务以生成回复；保障账号与服务安全（频率限制、异常排查）；以及履行法律法规义务。我们不会将你的信息用于与上述目的无关的用途。</p>

<h2>3. 第三方共享与委托处理</h2>
<ul>
<li><strong>模型服务提供商</strong>：为生成回复，本服务会把系统提示、对话消息、工具定义与工具执行结果发送给你所选模型对应的上游服务商，并附带一个任务标识请求头。这些内容会被第三方按其公开的隐私政策处理；模型服务的 API 密钥只保存在部署主机，不会下发给容器。</li>
<li><strong>模型目录服务</strong>：为获取模型上下文长度，本服务会向公开的模型目录（models.dev）请求模型元数据，请求中不包含 API 密钥、对话内容或账号信息。</li>
<li><strong>联网搜索服务</strong>：使用联网搜索工具时，本服务会把搜索查询词和结果数量发送给部署者配置的搜索服务（Tavily、Serper、SearXNG 或 DuckDuckGo），以获取网页标题、链接和摘要。查询词可能根据你的任务内容生成；搜索请求不附带整段聊天记录、模型密钥或任务令牌。搜索结果作为工具记录保存，并发送给模型服务用于生成回答；搜索 API 密钥只保存在部署主机。</li>
<li><strong>反向代理与网络服务</strong>：本服务通常部署在 HTTPS 反向代理之后。代理或网络服务商可能记录访问 IP、时间和请求路径，用于安全防护与故障排查，具体取决于部署者的配置。</li>
<li>除上述情形及法律法规要求外，我们不会出售、出租或向第三方披露你的个人信息。</li>
</ul>

<h2>4. Cookie 与浏览器本地存储</h2>
<p>本服务只使用一个登录会话 Cookie（名为 <code>mika-session</code>），用于识别登录状态，属性为 HttpOnly、Secure、SameSite=Lax，默认 30 天有效。我们不使用广告或追踪 Cookie，也不加载第三方脚本。页面还会在浏览器本地（localStorage）保存输入草稿和模型选择偏好，你可以通过清除浏览器站点数据删除它们。</p>

<h2>5. 存储地点与保存期限</h2>
<p>账号与任务数据保存在部署主机的数据目录（数据库、<code>data/tasks/</code> 下的任务工作区、模型窗口缓存）。你的数据只会在为你提供服务、保障安全及履行法律义务所需的期间保存：</p>
<ul>
<li>账号信息与任务记录保存至你删除任务、注销账号，或我们按你的请求清理；</li>
<li>删除任务会停止对应容器并删除任务记录，但任务工作区目录中的文件会保留在主机上，需要你联系我们按请求清理；</li>
<li>登录会话在过期、登出或重新登录后失效；模型窗口缓存约 6 小时后刷新。</li>
</ul>
<p>使用第三方模型服务可能涉及将相关对话内容传输至该服务商所在的国家或地区，请你在提交任务前自行评估。</p>

<h2>6. 数据安全</h2>
<p>我们采取的措施包括：密码使用 bcrypt 单向哈希存储；会话令牌只保存摘要；每个任务运行在隔离容器中（只读根文件系统、去掉特权、限制内存与进程数、使用一次性任务令牌）；通过 HTTPS 反向代理访问；对页面请求校验来源与 CSRF；设置内容安全策略等。但互联网传输与存储不存在绝对安全，请勿在任务中提交不必要的敏感信息。</p>

<h2>7. 你的权利</h2>
<p>你可以要求查阅、复制、更正、删除你的个人信息，撤回授权，或注销账号。请通过下方联系方式提出请求，我们会在 15 个工作日内处理。注销账号后，我们会删除账号及关联任务数据（工作区文件按你的请求一并清理），法律法规要求保留的除外。</p>

<h2>8. 未成年人保护</h2>
<p>本服务不面向未满 14 周岁的未成年人。未满 18 周岁的未成年人应在监护人同意和指导下使用本服务。</p>

<h2>9. 政策更新</h2>
<p>我们可能更新本政策，更新版本会在本页面公布并注明日期；若变更对你权利有重大影响，我们会以显著方式提示。</p>

<h2>10. 联系我们</h2>
<p>如对本政策或个人信息处理有疑问，请联系：<a href="mailto:` + legalContactEmail + `">` + legalContactEmail + `</a>。</p>
`}
