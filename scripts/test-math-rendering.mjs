// Real-browser regression checks: node scripts/test-math-rendering.mjs (Node 24+).
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import fs from "node:fs";
import http from "node:http";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const temp = fs.mkdtempSync(path.join(os.tmpdir(), "mika-math-"));
const chrome = process.env.CHROME_PATH || [
  "C:/Program Files/Google/Chrome/Application/chrome.exe",
  "C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe",
].find(file => fs.existsSync(file));
assert.ok(chrome, "Chrome/Edge is required (or set CHROME_PATH)");
const task = { id: "math-test", title: "帮我读懂 Attention is all you need", status: "running", title_auto: false };
const requests = [];
let failMath = false;
let mathDelay = 0;
const server = http.createServer(async (req, res) => {
  const url = new URL(req.url, "http://localhost");
  requests.push(url.pathname);
  if (url.pathname.startsWith("/api/")) {
    res.setHeader("Content-Type", "application/json");
    if (url.pathname.endsWith("/events")) {
      res.setHeader("Content-Type", "text/event-stream");
      res.write(": connected\n\n");
      return;
    }
    const data = url.pathname === "/api/me" ? { id: "test", username: "测试", email: "test@example.com" }
      : url.pathname === "/api/health" ? { docker: "ready", model: "ready" }
      : url.pathname === "/api/tasks" ? { tasks: [task] }
      : url.pathname === "/api/tasks/" + task.id ? { task, events: [
        { seq: 1, type: "user", text: "帮我读懂 Attention is all you need" },
        { seq: 2, type: "assistant", text: "先看位置编码。" },
        { seq: 3, type: "done" },
      ], busy: false }
      : url.pathname.endsWith("/files") ? { path: "", entries: [] } : {};
    res.end(JSON.stringify(data));
    return;
  }
  if (url.pathname.startsWith("/vendor/katex/")) {
    await new Promise(resolve => setTimeout(resolve, mathDelay));
    if (failMath) { res.writeHead(503).end(); return; }
  }
  const file = path.resolve(root, "static", "." + (url.pathname === "/" ? "/index.html" : url.pathname));
  if (!file.startsWith(path.join(root, "static") + path.sep) || !fs.existsSync(file)) { res.writeHead(404).end(); return; }
  const mime = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".woff2": "font/woff2" };
  res.setHeader("Content-Type", mime[path.extname(file)] || "application/octet-stream");
  res.setHeader("Content-Security-Policy", "default-src 'self'; script-src 'self'; connect-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: https:; object-src 'none'");
  fs.createReadStream(file).pipe(res);
});
await new Promise(resolve => server.listen(0, "127.0.0.1", resolve));
const browser = spawn(chrome, ["--headless=new", "--disable-gpu", "--no-first-run", "--no-default-browser-check", "--remote-debugging-port=0", "--user-data-dir=" + path.join(temp, "profile"), "about:blank"], { windowsHide: true, stdio: "ignore" });
let ws;
try {
  const portFile = path.join(temp, "profile", "DevToolsActivePort");
  for (let i = 0; !fs.existsSync(portFile) && i < 100; i++) await new Promise(resolve => setTimeout(resolve, 100));
  const port = fs.readFileSync(portFile, "utf8").split("\n")[0];
  const tabs = await (await fetch("http://127.0.0.1:" + port + "/json")).json();
  ws = new WebSocket(tabs.find(tab => tab.type === "page").webSocketDebuggerUrl);
  await new Promise((resolve, reject) => { ws.addEventListener("open", resolve, { once: true }); ws.addEventListener("error", reject, { once: true }); });
  let seq = 0;
  const pending = new Map();
  const errors = [];
  ws.addEventListener("message", event => {
    const message = JSON.parse(event.data);
    if (message.method === "Runtime.exceptionThrown") errors.push(message.params.exceptionDetails);
    const entry = pending.get(message.id);
    if (!entry) return;
    pending.delete(message.id);
    clearTimeout(entry.timer);
    if (message.error) entry.reject(new Error(message.error.message)); else entry.resolve(message.result);
  });
  const cdp = (method, params = {}) => new Promise((resolve, reject) => {
    const id = ++seq;
    const timer = setTimeout(() => { pending.delete(id); reject(new Error("CDP timeout: " + method)); }, 15000);
    pending.set(id, { resolve, reject, timer });
    ws.send(JSON.stringify({ id, method, params }));
  });
  const evaluate = async expression => {
    const result = await cdp("Runtime.evaluate", { expression, returnByValue: true, awaitPromise: true });
    assert.ok(!result.exceptionDetails, JSON.stringify(result.exceptionDetails));
    return result.result.value;
  };
  const wait = async expression => {
    for (let i = 0; i < 100; i++) {
      if (await evaluate(expression)) return;
      await new Promise(resolve => setTimeout(resolve, 50));
    }
    assert.fail("Timed out: " + expression);
  };
  const check = async (name, expression) => { assert.ok(await evaluate(expression), name); console.log("PASS " + name); };
  const render = (source, caret = false) => evaluate(`renderMarkdownInto(document.querySelector('.answer'), ${JSON.stringify(source)}, ${caret})`);
  const screenshot = async name => {
    await evaluate("document.fonts.ready");
    const png = await cdp("Page.captureScreenshot", { format: "png" });
    fs.writeFileSync(path.join(temp, name + ".png"), Buffer.from(png.data, "base64"));
  };
  await cdp("Runtime.enable");
  await cdp("Emulation.setDeviceMetricsOverride", { width: 1280, height: 900, deviceScaleFactor: 1, mobile: false });
  await cdp("Page.navigate", { url: "http://127.0.0.1:" + server.address().port });
  await wait("document.getElementById('app')?.getAttribute('aria-busy') === 'false'");
  await evaluate("openTask('math-test')");
  assert.ok(!requests.some(url => url.startsWith("/vendor/katex/")), "plain chat loads no math assets");

  const example = String.raw`因此 Transformer 给每个位置加上 **位置编码**，与词向量相加后输入模型。论文使用固定的正弦/余弦函数：

\[
PE_{(pos,2i)}=\sin\!\left(\frac{pos}{10000^{2i/d_{\text{model}}}}\right)
\]
\[
PE_{(pos,2i+1)}=\cos\!\left(\frac{pos}{10000^{2i/d_{\text{model}}}}\right)
\]

其中 \(pos\) 是位置，\(i\) 是维度索引。这种设计让模型学习相对位置关系。

## 整体结构：Encoder–Decoder

Transformer 沿用经典的编码器–解码器框架，用于翻译这类“输入序列 → 输出序列”任务。`;
  failMath = true;
  await render(example);
  await wait("mathAssetsRequest === null");
  await check("failed assets preserve TeX and surrounding Markdown", "document.querySelector('.md-math').textContent.includes('PE_{(pos,2i)}') && !!document.querySelector('.answer h2')");
  failMath = false;
  mathDelay = 150;
  await render(String.raw`\[x_i\]`, true);
  await render(String.raw`\[y_i\]`, true); // Supersede detached nodes while loading.
  await wait("document.querySelector('.answer .katex')");
  await check("deferred rendering retains the streaming cursor outside the formula", "!!document.querySelector('.answer > .stream-caret') && !document.querySelector('.md-math .stream-caret')");
  await render(example);
  await wait("document.querySelectorAll('.answer .katex').length === 4");
  await check("screenshot formulas, subscripts and fractions render with accessible MathML", "document.querySelectorAll('.answer .katex-display').length === 2 && document.querySelectorAll('.answer math').length === 4 && !document.querySelector('.md-math em') && !!document.querySelector('.md-math .mfrac')");
  await check("styles and local math fonts load under the production CSP", "getComputedStyle(document.querySelector('.katex')).fontFamily.includes('KaTeX_Main') && document.querySelector('.katex-mathml').getBoundingClientRect().width < 3");
  await screenshot("math-desktop");
  mathDelay = 0;

  const alternatives = String.raw`行内 $x_i^2$ 和 \(d_{model}\)，**加粗中的 \(a_b\)**。

$$
\begin{aligned}
a_1 &= \frac{1}{2} \\

a_2 &= \sqrt{x}
\end{aligned}
$$

前文 $$\sum_{i=1}^n x_i$$ 后文

> 引用里的 \(x_i\)

- 列表里的 $y_j$

| 名称 | 值 |
| --- | --- |
| 变量 | \(z_k\) |`;
  await render(alternatives);
  await check("both dollar delimiters, multiline math and nested Markdown work", "document.querySelectorAll('.answer .katex').length === 8 && document.querySelectorAll('.answer .katex-display').length === 2 && !!document.querySelector('strong .katex') && !!document.querySelector('blockquote .katex') && !!document.querySelector('li .katex') && !!document.querySelector('td .katex')");

  const code = '代码：`' + String.raw`\(x_i\)` + '`' + String.raw`，价格 $5 and $10，转义 \$x_i\$。

` + '```latex\n' + String.raw`\[x_i\] $$x_i$$` + '\n```';
  await render(code);
  await check("code blocks, inline code, escaped dollars and currency stay literal", "!document.querySelector('.answer .katex') && document.querySelector('.answer pre code').textContent === String.raw`\\[x_i\\] $$x_i$$` && document.querySelector('.answer p code').textContent === String.raw`\\(x_i\\)` && document.querySelector('.answer p').textContent.includes('$5 and $10')");
  await render('``' + String.raw`\(x_i\) ` + '` $$y_j$$' + '``');
  await check("code spans with multiple backticks keep math literal", "!document.querySelector('.answer .katex') && document.querySelectorAll('.answer code').length === 1");

  const formula = String.raw`\[\frac{x_i}{\sqrt{y_j}}\]`;
  await evaluate(`(() => {
    const answer = document.querySelector('.answer');
    const source = ${JSON.stringify(formula)};
    for (let end = 1; end <= source.length; end++) renderMarkdownInto(answer, source.slice(0, end), true);
  })()`);
  await check("streaming an expression character by character reaches a rendered formula", "document.querySelectorAll('.answer .katex').length === 1 && !!document.querySelector('.stream-caret')");
  await render(String.raw`\[\frac{x_`, true);
  await check("incomplete streaming formulas stay readable", "!document.querySelector('.answer .katex') && document.querySelector('.md-math').textContent === String.raw`\\[\\frac{x_` && !document.querySelector('.md-math em')");
  await render(String.raw`\(\notARealCommand{x}\) 正文继续。`);
  await check("invalid TeX keeps its original text without breaking the reply", "!document.querySelector('.answer .katex') && document.querySelector('.md-math').textContent === String.raw`\\(\\notARealCommand{x}\\)` && document.querySelector('.answer').textContent.includes('正文继续')");
  await render(String.raw`\(\href{javascript:alert(1)}{click}\) \(\htmlClass{injected}{x}\) <img src=x onerror=alert(1)>`);
  await check("math commands cannot inject HTML or executable links", "!document.querySelector('.answer a, .answer img, .answer .injected') && document.querySelector('.answer').textContent.includes('<img')");
  await render(String.raw`\(\def\a{\a}\a\)`);
  await check("recursive macros stop and leave readable source", "!document.querySelector('.answer .katex') && document.querySelector('.md-math').textContent.includes('def')");

  for (const width of [390, 320]) {
    await cdp("Emulation.setDeviceMetricsOverride", { width, height: 844, deviceScaleFactor: 1, mobile: true });
    await render(example + '\n\n' + String.raw`\[` + 'a+b+'.repeat(50) + String.raw`z\]`);
    await check("long formulas scroll locally at mobile width " + width, `document.documentElement.scrollWidth <= ${width} && document.querySelector('.answer').scrollWidth <= document.querySelector('.answer').clientWidth && [...document.querySelectorAll('.md-math-display')].some(node => node.scrollWidth > node.clientWidth)`);
    await screenshot("math-mobile-" + width);
  }
  assert.ok(requests.some(url => url.endsWith(".woff2") && url.startsWith("/vendor/katex/fonts/")), "math fonts served locally");
  assert.deepEqual(errors, [], "no uncaught frontend errors");
  console.log("PASS no uncaught frontend errors; screenshots: " + temp);
} finally {
  if (ws) ws.close();
  browser.kill();
  server.closeAllConnections();
  server.close();
}
