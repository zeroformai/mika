// Run: node scripts/test-quota-notice.mjs
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import fs from "node:fs";
import http from "node:http";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const temp = fs.mkdtempSync(path.join(os.tmpdir(), "mika-quota-notice-"));
const chrome = process.env.CHROME_PATH || [
  "C:/Program Files/Google/Chrome/Application/chrome.exe",
  "C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe",
].find(file => fs.existsSync(file));
assert.ok(chrome, "Chrome/Edge is required");
let mode = "five_hour";
let ultraOnly = false;
let liteDisabled = false;
let rejectUsage = false;
let rejectNextCreate = false;
let rejectNextMessage = false;
let createCalls = 0;
let messageCalls = 0;
let lastCreateModel = "";
let lastMessageModel = "";
const errors = [];
const task = { id: "quota-chat", title: "项目计划", status: "running", title_auto: false };
const events = [
  { seq: 1, type: "user", text: "请帮我整理项目的下一步计划。" },
  { seq: 2, type: "assistant", text: "可以。我们可以先确认目标、列出优先事项，再逐步安排接下来的工作。" },
  { seq: 3, type: "done" },
];
function usage() {
  const now = new Date();
  const used = mode === "both" || mode === "weekly";
  return { server_now: now.toISOString(), windows: [
    { kind: "weekly", limit: 30_000_000, used: used ? 30_000_000 : 20_000_000, reserved: 0, remaining_percent: used ? 0 : 33, resets_at: new Date(+now + 6 * 86400_000).toISOString() },
    { kind: "five_hour", limit: 7_500_000, used: mode === "rounding" ? 7_499_999 : ["five_hour", "both"].includes(mode) ? 7_500_000 : 0,
      reserved: mode === "reserved" ? 7_500_000 : 0, remaining_percent: ["five_hour", "both", "rounding"].includes(mode) ? 0 : 100, resets_at: new Date(+now + 39 * 60_000).toISOString() },
  ] };
}
function reject(res) {
  res.writeHead(429).end(JSON.stringify({ code: "quota_exceeded", error: "5 小时使用额度不足，请在「设置 → 使用情况」查看重置时间。", blocked_kind: "five_hour", usage: usage() }));
}
const server = http.createServer(async (req, res) => {
  const url = new URL(req.url, "http://localhost");
  if (url.pathname.endsWith("/events")) { res.setHeader("Content-Type", "text/event-stream"); res.write(": connected\n\n"); return; }
  if (url.pathname.startsWith("/api/")) {
    res.setHeader("Content-Type", "application/json");
    if (url.pathname === "/api/usage") {
      if (rejectUsage) { res.writeHead(503).end(JSON.stringify({ error: "模拟网络故障" })); return; }
      res.end(JSON.stringify(usage())); return;
    }
    if (url.pathname === "/api/tasks" && req.method === "POST") {
      createCalls++;
      let body = "";
      for await (const chunk of req) body += chunk;
      lastCreateModel = JSON.parse(body).model;
      if (rejectNextCreate) { rejectNextCreate = false; mode = "five_hour"; reject(res); return; }
      res.writeHead(201).end(JSON.stringify({ task, events, busy: false })); return;
    }
    if (url.pathname.endsWith("/messages") && req.method === "POST") {
      messageCalls++;
      let body = "";
      for await (const chunk of req) body += chunk;
      lastMessageModel = JSON.parse(body).model;
      if (rejectNextMessage) { rejectNextMessage = false; mode = "five_hour"; reject(res); return; }
      res.writeHead(202).end(JSON.stringify({ status: "accepted" })); return;
    }
    const data = url.pathname === "/api/me" ? { id: "test", username: "Mika", email: "test@example.com", ultra_only: ultraOnly, lite_disabled: liteDisabled }
      : url.pathname === "/api/health" ? { docker: "ok", model: "configured" }
      : url.pathname === "/api/tasks" ? { tasks: [task] }
      : url.pathname === "/api/tasks/" + task.id ? { task, events, busy: false }
      : url.pathname.endsWith("/files") ? { path: "", entries: [] } : {};
    res.end(JSON.stringify(data)); return;
  }
  const file = path.resolve(root, "static", "." + (url.pathname === "/" ? "/index.html" : url.pathname));
  if (!file.startsWith(path.join(root, "static") + path.sep) || !fs.existsSync(file)) { res.writeHead(404).end(); return; }
  const mime = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".woff2": "font/woff2" };
  res.setHeader("Content-Type", mime[path.extname(file)] || "application/octet-stream");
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
  const screenshot = async name => {
    await new Promise(resolve => setTimeout(resolve, 400));
    const png = await cdp("Page.captureScreenshot", { format: "png" });
    fs.writeFileSync(path.join(temp, name + ".png"), Buffer.from(png.data, "base64"));
  };
  await cdp("Runtime.enable");
  await cdp("Emulation.setDeviceMetricsOverride", { width: 1280, height: 900, deviceScaleFactor: 1, mobile: false });
  await cdp("Page.navigate", { url: "http://127.0.0.1:" + server.address().port });
  await wait("document.getElementById('app')?.getAttribute('aria-busy') === 'false'");
  await check("startup locks exhausted allowance and disables new conversations", "!document.getElementById('quota-notice').hidden && document.getElementById('new-task').disabled && document.getElementById('new-task-mobile').disabled");
  await check("notice names period and shows reset date", "document.getElementById('quota-notice-title').textContent.includes('5 小时') && /月.*日/.test(document.getElementById('quota-notice-description').textContent)");
  await evaluate("prompt.value = '保留我的草稿'; prompt.dispatchEvent(new Event('input')); sendMessage(); createTask()");
  assert.equal(createCalls, 0, "home send and direct create cannot bypass exhausted allowance");
  await check("draft remains editable and send is disabled", "prompt.value === '保留我的草稿' && !prompt.disabled && document.getElementById('send').disabled");
  await evaluate("modelSelect.value = 'iceman-contributor-free'; modelSelect.dispatchEvent(new Event('change', { bubbles: true }))");
  await check("Lite unlocks home creation and sending with exhausted allowance", "document.getElementById('quota-notice').hidden && !document.getElementById('new-task').disabled && !document.getElementById('new-task-mobile').disabled && !document.getElementById('send').disabled");
  await evaluate("modelSelect.value = proModel; modelSelect.dispatchEvent(new Event('change', { bubbles: true }))");
  await check("switching back to Pro restores exhausted controls and keeps draft", "!document.getElementById('quota-notice').hidden && document.getElementById('send').disabled && prompt.value === '保留我的草稿'");
  await screenshot("quota-notice-home");
  await evaluate("openTask('quota-chat')");
  await check("existing conversation remains readable while quota notice stays above composer", `(() => {
    const notice = document.getElementById('quota-notice').getBoundingClientRect();
    const composer = document.getElementById('composer').getBoundingClientRect();
    return state.currentId === 'quota-chat' && document.querySelectorAll('#transcript .msg').length >= 2 && notice.bottom <= composer.top;
  })()`);
  await screenshot("quota-notice-desktop");
  await evaluate("document.getElementById('quota-notice-usage').click()");
  await wait("document.getElementById('settings-dialog')?.open && !document.getElementById('settings-usage').hidden && !document.getElementById('usage-refresh').disabled");
  await check("notice action opens real usage settings", "document.getElementById('settings-dialog').matches(':modal') && document.getElementById('usage-five-hour-bar').value === 0");
  await evaluate("document.getElementById('settings-dialog').close()");
  mode = "both";
  await evaluate("refreshUsage()");
  await check("when both periods block, later weekly reset is shown", "document.getElementById('quota-notice-title').textContent.includes('每周')");
  rejectUsage = true;
  await evaluate("refreshUsage()");
  await check("failed polling cannot unlock blocked controls", "!document.getElementById('quota-notice').hidden && document.getElementById('new-task').disabled");
  rejectUsage = false;
  mode = "healthy";
  await evaluate("refreshUsage()");
  await check("reset unlocks controls automatically", "document.getElementById('quota-notice').hidden && !document.getElementById('new-task').disabled");
  mode = "rounding";
  await evaluate("refreshUsage()");
  await check("rounded zero percent with positive remainder is not exhausted", "document.getElementById('quota-notice').hidden && !document.getElementById('new-task').disabled");
  mode = "reserved";
  await evaluate("refreshUsage()");
  await check("in-flight reservations also block new conversations", "!document.getElementById('quota-notice').hidden && document.getElementById('new-task').disabled");
  await check("reserved allowance is described as occupied", "document.getElementById('quota-notice-title').textContent.includes('暂时占用') && document.getElementById('quota-notice-description').textContent.includes('任务结束后')");
  mode = "healthy";
  await evaluate("refreshUsage()");
  await evaluate("goHome(); prompt.value = '跨标签页草稿'; prompt.dispatchEvent(new Event('input'))");
  rejectNextCreate = true;
  await evaluate("createTask()");
  assert.equal(createCalls, 1, "server is still authoritative if allowance changes between polls");
  await check("creation race shows composer notice and preserves draft without top banner", "!document.getElementById('quota-notice').hidden && prompt.value === '跨标签页草稿' && banner.hidden && !state.currentId");
  mode = "healthy";
  await evaluate("refreshUsage()");
  await evaluate("openTask('quota-chat')");
  rejectNextMessage = true;
  await evaluate("prompt.value = '消息发送失败后仍保留'; prompt.dispatchEvent(new Event('input')); sendMessage()");
  assert.equal(messageCalls, 1);
  await check("message race uses composer notice and keeps draft", "!document.getElementById('quota-notice').hidden && banner.hidden && prompt.value === '消息发送失败后仍保留' && !state.pendingUser && document.getElementById('send').disabled");
  await evaluate("state.busy = true; prompt.value = ''; renderComposer()");
  await check("stop remains available when quota is exhausted", "document.getElementById('send').getAttribute('aria-label') === '停止' && !document.getElementById('send').disabled");
  await evaluate("state.busy = false; renderComposer()");
  for (const width of [390, 320]) {
    await cdp("Emulation.setDeviceMetricsOverride", { width, height: 844, deviceScaleFactor: 1, mobile: true });
    await check("mobile notice and composer remain visible at " + width, `(() => {
      const notice = document.getElementById('quota-notice').getBoundingClientRect();
      const composer = document.getElementById('composer').getBoundingClientRect();
      return document.documentElement.scrollWidth <= ${width} && notice.left >= 0 && notice.right <= ${width}
        && notice.top >= 0 && notice.bottom <= composer.top && composer.bottom <= 844;
    })()`);
    await screenshot("quota-notice-mobile-" + width);
  }
  await check("notice exposes no token numbers or unsupported upgrade/reset actions", "!/(tokens|30M|7[.]5M|升级|重置使用量)/i.test(document.getElementById('quota-notice').textContent)");
  await evaluate("modelSelect.value = 'iceman-contributor-free'; modelSelect.dispatchEvent(new Event('change', { bubbles: true })); prompt.value = 'Lite message'; prompt.dispatchEvent(new Event('input')); sendMessage()");
  assert.equal(messageCalls, 2, "Lite sends through exhausted allowance");
  assert.equal(lastMessageModel, "iceman-contributor-free");
  await evaluate("goHome(); createTask()");
  assert.equal(createCalls, 2, "Lite creates through exhausted allowance");
  assert.equal(lastCreateModel, "iceman-contributor-free", "creation sends selected model for server quota admission");
  ultraOnly = true;
  mode = "five_hour";
  await cdp("Page.reload");
  await wait("document.getElementById('app')?.getAttribute('aria-busy') === 'false' && state.account?.ultra_only");
  await evaluate("document.getElementById('model-trigger').click()");
  await check("Ultra-only mode overrides saved Lite and only offers Ultra", `selectedModel() === ultraModel
    && document.getElementById('model-value').textContent === 'Ultra'
    && document.querySelectorAll('#model-menu [role=option]:not([hidden])').length === 1
    && document.getElementById('model-trigger').getAttribute('aria-activedescendant') === 'model-option-ultra'`);
  await check("Ultra-only quota notice omits the Lite fallback", "!document.getElementById('quota-notice').hidden && !document.getElementById('quota-notice-description').textContent.includes('Lite')");
  await evaluate("goHome(); modelSelect.value = proModel; modelSelect.dispatchEvent(new Event('change', { bubbles: true }))");
  await check("a stale model selection cannot change Ultra or overwrite the saved preference", "modelSelect.value === ultraModel && readSavedModel() === 'iceman-contributor-free'");
  mode = "healthy";
  await evaluate("refreshUsage()");
  await evaluate("createTask()");
  assert.equal(createCalls, 3);
  assert.equal(lastCreateModel, await evaluate("ultraModel"));
  ultraOnly = false;
  liteDisabled = true;
  mode = "five_hour";
  await evaluate("localStorage.setItem(modelStorageKey, 'gpt-6.2-astra')");
  await cdp("Page.reload");
  await wait("document.getElementById('app')?.getAttribute('aria-busy') === 'false' && state.account?.lite_disabled");
  await evaluate("document.getElementById('model-trigger').click()");
  await check("a saved Astra selection falls back to Pro while Lite is paused", `selectedModel() === 'gpt-6.1-terra'
    && document.getElementById('model-option-lite').hidden
    && !document.getElementById('model-option-pro').hidden
    && document.getElementById('model-option-ultra').hidden
    && !document.getElementById('model-option-astra')
    && !Array.from(modelSelect.options).some(option => option.value === 'gpt-6.2-astra')
    && document.getElementById('model-value').textContent === 'Pro'
    && !document.getElementById('quota-notice').hidden
    && document.getElementById('new-task').disabled`);
  await evaluate("createTask()");
  assert.equal(createCalls, 3, "Pro cannot create with exhausted allowance");
  mode = "healthy";
  await evaluate("refreshUsage()");
  await evaluate("createTask()");
  assert.equal(createCalls, 4);
  assert.equal(lastCreateModel, "gpt-6.1-terra");
  await evaluate("prompt.value = 'Pro message'; prompt.dispatchEvent(new Event('input')); sendMessage()");
  assert.equal(messageCalls, 3);
  assert.equal(lastMessageModel, "gpt-6.1-terra");
  assert.deepEqual(errors, [], "no uncaught frontend errors");
  console.log("PASS no uncaught frontend errors");
  console.log("Screenshots: " + temp);
} finally {
  if (ws) ws.close();
  browser.kill();
  server.closeAllConnections();
  server.close();
}
