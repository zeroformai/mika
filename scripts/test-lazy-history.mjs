// Run: node scripts/test-lazy-history.mjs
// Checks the real frontend against a local API with delayed history responses.
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import fs from "node:fs";
import http from "node:http";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const temp = fs.mkdtempSync(path.join(os.tmpdir(), "mika-history-"));
const chrome = process.env.CHROME_PATH || [
  "C:/Program Files/Google/Chrome/Application/chrome.exe",
  "C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe",
].find(file => fs.existsSync(file));
assert.ok(chrome, "Chrome/Edge is required");
const task = { id: "history-test", title: "历史记录测试", status: "running", title_auto: false };
const events = [];
for (let turn = 1; turn <= 45; turn++) {
  for (const type of ["user", "tool_call", "tool_result", "delta", "assistant", "done"]) {
    events.push({ seq: events.length + 1, type, text: type === "user" ? `用户 ${turn} 独有词${turn}号` : `回复 ${turn} ` + "验证完整历史记录。".repeat(12),
      ...(type === "tool_call" ? { name: "bash", input: JSON.stringify({ command: `echo ${turn}` }) } : {}) });
  }
}
const requests = [];
const streams = new Set();
let rejectHistory = false;
const server = http.createServer(async (req, res) => {
  const url = new URL(req.url, "http://localhost");
  if (url.pathname.startsWith("/api/")) {
    requests.push(url);
    res.setHeader("Content-Type", "application/json");
    if (url.pathname.endsWith("/events")) {
      res.setHeader("Content-Type", "text/event-stream");
      res.write(": connected\n\n");
      streams.add(res);
      req.on("close", () => streams.delete(res));
      return;
    }
    if (url.pathname.endsWith("/history")) {
      const fail = rejectHistory;
      await new Promise(resolve => setTimeout(resolve, 250));
      if (fail) { res.writeHead(500).end(JSON.stringify({ error: "模拟加载失败" })); return; }
      const end = Number(url.searchParams.get("before"));
      const start = Math.max(0, end - 120);
      res.end(JSON.stringify({ events: events.slice(start, end), history_before: start ? String(start) : "" }));
      return;
    }
    const data = url.pathname === "/api/me" ? { id: "test", username: "测试", email: "test@example.com" }
      : url.pathname === "/api/health" ? { docker: "ready", model: "ready" }
      : url.pathname === "/api/tasks" ? { tasks: [task] }
      : url.pathname === "/api/tasks/" + task.id ? { task, events: events.slice(-120), history_before: "150", busy: false }
      : url.pathname.endsWith("/files") ? { path: "", entries: [] } : {};
    res.end(JSON.stringify(data));
    return;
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
  const errors = [];
  ws.addEventListener("message", event => {
    const message = JSON.parse(event.data);
    if (message.method === "Runtime.exceptionThrown") errors.push(message.params.exceptionDetails);
    const entry = pending.get(message.id);
    if (!entry) return;
    pending.delete(message.id);
    clearTimeout(entry.timer);
    if (message.error) entry.reject(new Error(message.error.message));
    else entry.resolve(message.result);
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
  const check = async (name, expression) => {
    assert.ok(await evaluate(expression), name);
    console.log("PASS " + name);
  };
  await cdp("Runtime.enable");
  await cdp("Emulation.setDeviceMetricsOverride", { width: 1280, height: 900, deviceScaleFactor: 1, mobile: false });
  await cdp("Page.navigate", { url: "http://127.0.0.1:" + server.address().port });
  for (let i = 0; i < 100; i++) {
    if (await evaluate("document.getElementById('app')?.getAttribute('aria-busy') === 'false'")) break;
    await new Promise(resolve => setTimeout(resolve, 100));
  }
  await evaluate("openTask('history-test')");
  await check("initial render contains only latest 20 complete turns",
    "state.events.length === 120 && document.querySelectorAll('#transcript .msg.user').length === 20 && state.historyBefore === '150'");
  assert.equal(requests.filter(url => url.pathname.endsWith("/history")).length, 0, "opening does not eagerly request older history");
  await check("initial viewport is at latest message", "nearBottom(document.getElementById('transcript'))");
  await new Promise(resolve => setTimeout(resolve, 100));
  assert.ok(requests.some(url => url.pathname.endsWith("/events") && url.searchParams.get("after") === "270"), "SSE resumes after latest event");

  rejectHistory = true;
  await evaluate("document.getElementById('transcript').scrollTop = 0");
  await new Promise(resolve => setTimeout(resolve, 500));
  await check("scrolling to top requests history and exposes retry after failure",
    "state.historyError && state.events.length === 120 && document.querySelector('.history-load').textContent.includes('重试')");
  rejectHistory = false;
  await evaluate(`window.anchor = document.querySelector('#transcript .msg.user');
    window.anchorTop = anchor.getBoundingClientRect().top;
    state.selectedStep = 2;
    document.querySelector('.history-load').click();
    window.requestOne = state.historyRequest; window.requestTwo = loadOlderHistory();`);
  await check("parallel triggers share one pending request", "requestOne === requestTwo");
  for (const stream of streams) stream.write("data: " + JSON.stringify({ seq: 271, type: "assistant", text: "实时消息" }) + "\n\n");
  await evaluate("requestOne");
  await check("older turns prepend without losing live events or changing playback selection",
    "state.events.length === 241 && state.events.at(-1).seq === 271 && state.lastSeq === 271 && state.selectedStep === 22");
  await check("viewport stays anchored to the same message", "Math.abs(anchor.getBoundingClientRect().top - anchorTop) < 2");
  await check("streamed text is reconciled without duplicate replies", "document.querySelectorAll('#transcript .msg.agent').length === 41");

  await evaluate("openChatSearch()");
  await evaluate("document.getElementById('chat-search-input').value = '独有词1号'; refreshChatSearch(true)");
  await check("search includes initially unloaded history",
    "!state.historyBefore && state.searchMatches.length === 1 && document.querySelectorAll('#transcript .msg.user').length === 45");

  await evaluate("closeChatSearch(false); openTask('history-test')");
  await evaluate(`window.exportText = '';
    const originalCreate = URL.createObjectURL;
    URL.createObjectURL = blob => { window.exportBlob = blob; return originalCreate(blob); };
    HTMLAnchorElement.prototype.click = function () {};
    (async () => { await exportConversation(); window.exportText = await exportBlob.text(); })();`);
  await check("export loads all history before generating Markdown",
    "exportText.includes('用户 1 独有词1号') && exportText.includes('用户 45 独有词45号') && !state.historyBefore");

  await evaluate("openTask('history-test')");
  await evaluate("window.staleRequest = loadOlderHistory(); goHome(); staleRequest");
  await check("late history response cannot populate the home screen", "state.currentId === '' && state.events.length === 0 && state.historyBefore === ''");

  await cdp("Emulation.setDeviceMetricsOverride", { width: 390, height: 844, deviceScaleFactor: 1, mobile: true });
  await evaluate("openTask('history-test')");
  await evaluate("loadOlderHistory()");
  await check("mobile pagination keeps transcript within viewport", "state.events.length === 240 && document.documentElement.scrollWidth <= 390");
  const screenshot = await cdp("Page.captureScreenshot", { format: "png" });
  fs.writeFileSync(path.join(temp, "lazy-history-mobile.png"), Buffer.from(screenshot.data, "base64"));
  assert.deepEqual(errors, [], "no uncaught frontend errors");
  console.log("PASS no uncaught frontend errors");
  console.log("Screenshot: " + path.join(temp, "lazy-history-mobile.png"));
} finally {
  if (ws) ws.close();
  browser.kill();
  server.closeAllConnections();
  server.close();
}
