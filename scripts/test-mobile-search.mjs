// Run: node scripts/test-mobile-search.mjs
// Real frontend checks for search layout, keyboard viewport changes, and dialog animation lifecycle.
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import fs from "node:fs";
import http from "node:http";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const temp = fs.mkdtempSync(path.join(os.tmpdir(), "mika-search-"));
const chrome = process.env.CHROME_PATH || [
  "C:/Program Files/Google/Chrome/Application/chrome.exe",
  "C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe",
].find(file => fs.existsSync(file));
assert.ok(chrome, "Chrome/Edge is required");
const task = { id: "history-test", title: "历史记录测试", status: "running", title_auto: false };
const searchTasks = Array.from({ length: 28 }, (_, index) => ({
  ...task, id: index ? "search-" + index : task.id,
  title: ["判断训练是否正常", "学 Python 基础", "LLM 运作原理", "日志分析与问题诊断"][index % 4] + (index > 3 ? " " + index : ""),
  status: ["running", "stopped", "error", "creating"][index % 4],
  updated_at: "2026-11-07T04:59:00Z",
}));
const events = [
  { seq: 1, type: "user", text: "请检查训练日志" },
  { seq: 2, type: "assistant", text: "请提供日志文件。" },
  { seq: 3, type: "done" },
];
const streams = new Set();
const server = http.createServer(async (req, res) => {
  const url = new URL(req.url, "http://localhost");
  if (url.pathname.startsWith("/api/")) {
    res.setHeader("Content-Type", "application/json");
    if (url.pathname.endsWith("/events")) {
      res.setHeader("Content-Type", "text/event-stream");
      res.write(": connected\n\n");
      streams.add(res);
      req.on("close", () => streams.delete(res));
      return;
    }
    const data = url.pathname === "/api/me" ? { id: "test", username: "测试", email: "test@example.com" }
      : url.pathname === "/api/health" ? { docker: "ready", model: "ready" }
      : url.pathname === "/api/tasks" ? { tasks: searchTasks }
      : url.pathname === "/api/tasks/" + task.id ? { task, events, busy: false }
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
  await cdp("Emulation.setDeviceMetricsOverride", { width: 390, height: 844, deviceScaleFactor: 1, mobile: true });
  await cdp("Page.navigate", { url: "http://127.0.0.1:" + server.address().port });
  for (let i = 0; i < 100; i++) {
    if (await evaluate("document.getElementById('app')?.getAttribute('aria-busy') === 'false'")) break;
    await new Promise(resolve => setTimeout(resolve, 50));
  }
  const settle = () => evaluate("new Promise(resolve => setTimeout(resolve, 260))");
  const query = text => evaluate(`document.getElementById('task-search').value = ${JSON.stringify(text)}; document.getElementById('task-search').dispatchEvent(new Event('input'))`);
  await evaluate("focusTaskSearch()");
  await check("opening uses a mobile entrance animation", "document.getElementById('task-search-dialog').getAnimations().some(animation => animation.animationName === 'task-search-mobile-enter')");
  await settle();
  await check("mobile shows all records with independent list scrolling", "document.querySelectorAll('.task-search-result').length === 28 && document.getElementById('task-search-results').scrollHeight > document.getElementById('task-search-results').clientHeight");
  await evaluate("document.querySelector('[data-task-filter=stopped]').click()");
  await check("status filter selects matching chats and updates accessible state", "document.querySelectorAll('.task-search-result').length === 7 && document.querySelector('[data-task-filter=stopped]').getAttribute('aria-pressed') === 'true'");
  await query("Python");
  await check("query combines with status filtering and highlights title safely", "document.querySelectorAll('.task-search-result').length === 7 && document.querySelector('.task-search-result mark').textContent === 'Python' && !document.getElementById('task-search-clear').hidden");
  await query("<img src=x onerror=alert(1)>");
  await check("unmatched query shows empty state without interpreting markup", "document.querySelector('.task-search-empty').textContent === '没有找到相关聊天' && !document.querySelector('#task-search-results img')");
  await evaluate("document.getElementById('task-search-clear').click()");
  await check("clear restores results and keeps input focused", "document.activeElement.id === 'task-search' && state.taskQuery === '' && document.querySelectorAll('.task-search-result').length === 7 && document.getElementById('task-search-clear').hidden");
  await evaluate("document.getElementById('task-search').dispatchEvent(new KeyboardEvent('keydown', {key:'Enter', isComposing:true}))");
  await check("IME confirmation does not dismiss the input", "document.activeElement.id === 'task-search'");
  await evaluate("document.getElementById('task-search').dispatchEvent(new KeyboardEvent('keydown', {key:'Enter'}))");
  await check("search keyboard action dismisses keyboard while retaining results", "document.activeElement.id !== 'task-search' && document.getElementById('task-search-dialog').open");
  await evaluate("document.querySelector('[data-task-filter=all]').click()");
  for (const [width, height] of [[320, 740], [390, 844], [768, 1024], [390, 420]]) {
    await cdp("Emulation.setDeviceMetricsOverride", { width, height, deviceScaleFactor: 1, mobile: true });
    await settle();
    await check(`full screen search and bottom controls fit ${width}x${height}`, `(() => {
      const dialog = document.getElementById('task-search-dialog').getBoundingClientRect();
      const head = document.querySelector('.task-search-head').getBoundingClientRect();
      const input = document.getElementById('task-search').getBoundingClientRect();
      const close = document.getElementById('task-search-close').getBoundingClientRect();
      return Math.abs(dialog.top - visualViewport.offsetTop) < 1 && Math.abs(dialog.height - visualViewport.height) < 1
        && head.bottom <= dialog.bottom && input.top >= dialog.top && close.right <= dialog.right
        && input.width > 140 && document.documentElement.scrollWidth === innerWidth;
    })()`);
    if (width === 390) {
      const screenshot = await cdp("Page.captureScreenshot", { format: "png" });
      const file = path.join(temp, `mobile-search-${width}x${height}.png`);
      fs.writeFileSync(file, Buffer.from(screenshot.data, "base64"));
      console.log("Screenshot: " + file);
    }
  }
  await evaluate(`Object.defineProperty(visualViewport, 'height', { configurable:true, value:350 });
    Object.defineProperty(visualViewport, 'offsetTop', { configurable:true, value:24 });
    visualViewport.dispatchEvent(new Event('resize'));`);
  await check("visual viewport resize keeps controls above keyboard after viewport pan", "(() => { const dialog = document.getElementById('task-search-dialog').getBoundingClientRect(); const head = document.querySelector('.task-search-head').getBoundingClientRect(); return dialog.top === 24 && dialog.height === 350 && head.bottom <= 374; })()");
  await evaluate("delete visualViewport.height; delete visualViewport.offsetTop; visualViewport.dispatchEvent(new Event('resize'))");
  await evaluate("document.getElementById('task-search-close').click()");
  await check("close keeps dialog mounted while the exit animation runs", "document.getElementById('task-search-dialog').open && document.getElementById('task-search-dialog').classList.contains('is-closing')");
  await settle();
  await check("exit releases modal and restores mobile trigger focus", "!document.getElementById('task-search-dialog').open && document.activeElement.id === 'sidebar-toggle' && document.getElementById('task-search-toggle').getAttribute('aria-expanded') === 'false'");
  await evaluate("focusTaskSearch(); closeTaskSearch(); focusTaskSearch()");
  await settle();
  await check("reopening cancels a pending exit", "document.getElementById('task-search-dialog').open && !document.getElementById('task-search-dialog').classList.contains('is-closing') && document.activeElement.id === 'task-search'");
  await cdp("Input.dispatchKeyEvent", { type: "keyDown", key: "Escape", code: "Escape", windowsVirtualKeyCode: 27 });
  await settle();
  await check("Escape finishes the same exit lifecycle", "!document.getElementById('task-search-dialog').open");
  await evaluate("focusTaskSearch()");
  await settle();
  await evaluate("document.querySelector('.task-search-result').click()");
  await check("result navigation waits for exit", "document.getElementById('task-search-dialog').open && !state.currentId");
  await settle();
  await check("result opens its conversation after exit", "!document.getElementById('task-search-dialog').open && state.currentId === 'history-test'");
  await cdp("Emulation.setEmulatedMedia", { features: [{ name: "prefers-reduced-motion", value: "reduce" }] });
  await evaluate("focusTaskSearch()");
  await check("reduced motion skips entry animation", "getComputedStyle(document.getElementById('task-search-dialog')).animationName === 'none'");
  await evaluate("closeTaskSearch()");
  await check("reduced motion closes immediately", "!document.getElementById('task-search-dialog').open");
  await cdp("Emulation.setDeviceMetricsOverride", { width: 1280, height: 900, deviceScaleFactor: 1, mobile: false });
  await evaluate("focusTaskSearch()");
  await settle();
  await check("desktop retains centered dialog with filters hidden", "(() => { const dialog = document.getElementById('task-search-dialog').getBoundingClientRect(); return Math.abs(dialog.left + dialog.width / 2 - innerWidth / 2) < 1 && dialog.width === 720 && getComputedStyle(document.querySelector('.task-search-filters')).display === 'none'; })()");
  await query("Python");
  await evaluate("document.getElementById('task-search').dispatchEvent(new KeyboardEvent('keydown', {key:'ArrowDown'}))");
  await check("desktop search still supports keyboard navigation", "document.activeElement.classList.contains('task-search-result')");
  assert.deepEqual(errors, [], "no uncaught frontend errors");
  console.log("PASS no uncaught frontend errors");
} finally {
  if (ws) ws.close();
  browser.kill();
  for (const stream of streams) stream.end();
  server.closeAllConnections();
  server.close();
}
