// Run: node scripts/test-read-state.mjs
// Exercises the real frontend across fresh browser storage, API failures and SSE.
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

const tasks = [
  ["read", 9], ["unread", 4], ["legacy", null], ["legacy-local", null],
  ["import", 0], ["offline", 0], ["live", 0], ["legacy-pending", null],
].map(([id, seen_seq]) => ({ id, seen_seq, last_seq: 9, last_type: "done", title: id, title_auto: false, status: "stopped" }));
const streams = new Map();
const writes = [];
const failures = new Set(["legacy-pending"]);
const server = http.createServer(async (req, res) => {
  const url = new URL(req.url, "http://localhost");
  if (url.pathname.startsWith("/api/")) {
    res.setHeader("Content-Type", "application/json");
    const id = url.pathname.split("/")[3];
    const task = tasks.find(task => task.id === id);
    if (url.pathname.endsWith("/seen")) {
      let body = "";
      for await (const chunk of req) body += chunk;
      const seq = JSON.parse(body).seen_seq;
      writes.push({ id, seq });
      if (failures.has(id)) { res.writeHead(503).end(JSON.stringify({ error: "save failed" })); return; }
      task.seen_seq = Math.max(task.seen_seq || 0, Math.min(seq, task.last_seq));
      res.end(JSON.stringify({ seen_seq: task.seen_seq }));
      return;
    }
    if (url.pathname.endsWith("/events")) {
      res.setHeader("Content-Type", "text/event-stream");
      res.write(": connected\n\n");
      streams.set(id, res);
      req.on("close", () => { if (streams.get(id) === res) streams.delete(id); });
      return;
    }
    const data = url.pathname === "/api/me" ? { id: "test", username: "测试", email: "test@example.com" }
      : url.pathname === "/api/health" ? { docker: "ready", model: "ready" }
      : url.pathname === "/api/tasks" ? { tasks }
      : task ? { task, events: [{ seq: 8, type: "user", text: "你好" }, { seq: task.last_seq, type: "done" }], busy: false }
      : {};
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
    const passed = await evaluate(expression);
    if (!passed) console.log(await evaluate("({tasks: state.tasks, seen: [...seenSeqs], storage: {...localStorage}})"));
    assert.ok(passed, name);
    console.log("PASS " + name);
  };
  await cdp("Runtime.enable");
  await cdp("Page.enable");
  await cdp("Emulation.setDeviceMetricsOverride", { width: 1280, height: 900, deviceScaleFactor: 1, mobile: false });
  const seed = await cdp("Page.addScriptToEvaluateOnNewDocument", { source: "localStorage.setItem('mika-seen:legacy-local', '3'); localStorage.setItem('mika-seen:import', '9');" });
  await cdp("Page.navigate", { url: "http://127.0.0.1:" + server.address().port });
  for (let i = 0; i < 100; i++) {
    if (await evaluate("document.getElementById('app')?.getAttribute('aria-busy') === 'false'")) break;
    await new Promise(resolve => setTimeout(resolve, 100));
  }

  const flush = () => evaluate("Promise.all([...seenSync.keys()].map(flushSeenSync))");
  const ready = async () => {
    for (let attempt = 0; attempt < 100; attempt++) {
      if (await evaluate("state.tasks.length === 8")) return;
      await new Promise(resolve => setTimeout(resolve, 50));
    }
    assert.fail("frontend did not load tasks");
  };
  await ready();
  await check("fresh device respects account markers and preserves real unread replies",
    "!isTaskUnread(state.tasks.find(t => t.id === 'read')) && isTaskUnread(state.tasks.find(t => t.id === 'unread'))");
  await check("legacy history initializes once while existing browser progress is preserved",
    "!isTaskUnread(state.tasks.find(t => t.id === 'legacy')) && isTaskUnread(state.tasks.find(t => t.id === 'legacy-local')) && seenSeq('legacy-local') === 3");
  await check("blue dots and document title match unread tasks", "document.querySelectorAll('.task-new-dot').length === 4 && document.title === '(4) Mika'");
  await flush();
  assert.equal(tasks.find(t => t.id === "legacy").seen_seq, 9);
  assert.equal(tasks.find(t => t.id === "legacy-local").seen_seq, 3);
  assert.equal(tasks.find(t => t.id === "import").seen_seq, 9, "local read progress uploads to the account");
  tasks.find(t => t.id === "legacy-pending").last_seq = 12;
  await evaluate("refreshTasks()");
  await check("legacy initialization does not swallow new events while a save is pending",
    "seenSeq('legacy-pending') === 9 && isTaskUnread(state.tasks.find(t => t.id === 'legacy-pending'))");
  failures.delete("legacy-pending");
  await flush();
  assert.equal(tasks.find(t => t.id === "legacy-pending").seen_seq, 9);

  await evaluate("openTask('unread')");
  await flush();
  await evaluate("goHome(); refreshTasks()");
  await check("opening a conversation saves its progress and removes its blue dot",
    "seenSeq('unread') === 9 && !isTaskUnread(state.tasks.find(t => t.id === 'unread'))");
  assert.equal(tasks.find(t => t.id === "unread").seen_seq, 9);

  // Reload with empty storage and fresh JS memory: the second device has only
  // the account's response, with none of the first device's local read markers.
  await cdp("Page.removeScriptToEvaluateOnNewDocument", { identifier: seed.identifier });
  await evaluate("localStorage.clear()");
  await cdp("Page.reload");
  await new Promise(resolve => setTimeout(resolve, 400));
  await ready();
  await check("switching devices retains read state with empty local storage",
    "!isTaskUnread(state.tasks.find(t => t.id === 'unread')) && !isTaskUnread(state.tasks.find(t => t.id === 'read')) && !isTaskUnread(state.tasks.find(t => t.id === 'legacy')) && !isTaskUnread(state.tasks.find(t => t.id === 'import'))");
  await check("genuine unread messages survive switching devices",
    "isTaskUnread(state.tasks.find(t => t.id === 'offline')) && isTaskUnread(state.tasks.find(t => t.id === 'live')) && isTaskUnread(state.tasks.find(t => t.id === 'legacy-local'))");
  tasks.find(t => t.id === "unread").last_seq = 12;
  await evaluate("refreshTasks()");
  await check("new replies restore the unread dot", "isTaskUnread(state.tasks.find(t => t.id === 'unread'))");
  tasks.find(t => t.id === "unread").seen_seq = 12;
  await evaluate("refreshTasks()");
  await check("reading on another device clears the dot on the next refresh", "!isTaskUnread(state.tasks.find(t => t.id === 'unread'))");

  failures.add("offline");
  await evaluate("openTask('offline')");
  await flush();
  assert.equal(tasks.find(t => t.id === "offline").seen_seq, 0);
  await evaluate("goHome(); refreshTasks()");
  await check("failed saves retain local read progress", "seenSeq('offline') === 9 && !isTaskUnread(state.tasks.find(t => t.id === 'offline'))");
  failures.delete("offline");
  await evaluate("refreshTasks()");
  await flush();
  assert.equal(tasks.find(t => t.id === "offline").seen_seq, 9, "failed save retries on refresh");
  console.log("PASS failed read saves retry on refresh");

  await evaluate("openTask('live')");
  for (let i = 0; !streams.has("live") && i < 100; i++) await new Promise(resolve => setTimeout(resolve, 20));
  assert.ok(streams.has("live"));
  for (let seq = 10; seq <= 40; seq++) {
    streams.get("live").write("data: " + JSON.stringify({ seq, type: "delta", text: "回复" }) + "\n\n");
  }
  tasks.find(t => t.id === "live").last_seq = 40;
  for (let i = 0; i < 100; i++) {
    if (await evaluate("state.lastSeq === 40")) break;
    await new Promise(resolve => setTimeout(resolve, 20));
  }
  await flush();
  assert.equal(tasks.find(t => t.id === "live").seen_seq, 40);
  assert.ok(writes.filter(write => write.id === "live").length <= 2, "streaming deltas coalesce into at most two writes");
  console.log("PASS streaming read progress is coalesced and synced");
  await evaluate("goHome(); refreshTasks()");
  await check("local storage failures still preserve read state in memory", `(() => {
    const original = Storage.prototype.setItem;
    Storage.prototype.setItem = () => { throw new Error('storage disabled'); };
    try { markSeen('memory-only', 20); return seenSeq('memory-only') === 20; }
    finally { Storage.prototype.setItem = original; }
  })()`);
  assert.deepEqual(errors, [], "no uncaught frontend errors");
  console.log("PASS no uncaught frontend errors");
} finally {
  if (ws) ws.close();
  browser.kill();
  server.closeAllConnections();
  server.close();
}
