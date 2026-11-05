#!/usr/bin/env node
/**
 * Mika 浏览器端冒烟验证脚本（零 npm 依赖，Node 24+，Windows）
 *
 * 用法：
 *   node scripts/browser-smoke.mjs            # 全量断言，失败时退出码非 0
 *   node scripts/browser-smoke.mjs --keep     # 保留临时目录便于排障
 *
 * 流程：go build → 复制 static + exe 到临时 app root → 启动控制面（无需 Docker，
 * Docker 不可用时创建任务返回 503 属预期）→ 注册用户 → headless Chrome CDP 注入
 * session → 断言登录页/首页/任务页/搜索/导出/快捷键/草稿/未读等行为 →
 * 截图 + 结构化报告。
 *
 * 注意（本机 DSH 沙箱限制，脚本内已做兼容）：
 *   - 子进程 Go 构建缓存必须放到可写临时目录（GOCACHE），否则 go build 失败。
 *   - Chrome 必须带 --no-sandbox 启动：DSH 受限令牌下 crashpad OpenProcess 被拒，
 *     Chrome 会自终止（已实测）。
 *   - data/tmp/verify 若不可写（EPERM），截图/报告回退到 scripts/.verify-artifacts。
 */

import { spawn, spawnSync } from "node:child_process";
import { createServer } from "node:net";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

// ---------------------------------------------------------------------------
// 基础配置
// ---------------------------------------------------------------------------

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const KEEP = process.argv.includes("--keep");
const RUN_TAG = new Date().toISOString().replace(/[:.]/g, "-").slice(0, 19);
const RUN_DIR = fs.mkdtempSync(path.join(os.tmpdir(), "mika-smoke-"));
const GO_CACHE = path.join(os.tmpdir(), "mika-smoke-gocache");
let smtpMock;
const smtpCodes = new Map();
const STATIC_SRC = path.join(ROOT, "static");
const EVIDENCE_LIMIT = 900;

const CHROME_CANDIDATES = [
  { name: "chrome", exe: "C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe" },
  { name: "chrome-x86", exe: "C:\\Program Files (x86)\\Google\\Chrome\\Application\\chrome.exe" },
  { name: "edge", exe: "C:\\Program Files (x86)\\Microsoft\\Edge\\Application\\msedge.exe" },
  { name: "edge-x64", exe: "C:\\Program Files\\Microsoft\\Edge\\Application\\msedge.exe" },
];

// 未读/示例等断言使用的固定任务标题（后端 rename 后以改名后的标题渲染）
const TASK_TITLE = "验证任务";
const TASK_TITLE_RENAMED = "验证任务 改名";
const USER_TEXT = "请验证搜索与导出功能";
const ASSIST_MARK = "MIKA-SMOKE 对话内容标记";
const ERROR_TEXT = "验证用错误：这一步失败了";
const SEARCH_TERM = "霓虹灯";
const UPLOAD_NAME = "smoke-note.txt";
const UPLOAD_BODY = "smoke file content 123";
const DRAFT_TEXT = "草稿持久化验证文本";

// ---------------------------------------------------------------------------
// 断言收集
// ---------------------------------------------------------------------------

const checks = [];
const notes = [];
const screenshots = [];
const browserBlock = { blocked: false, reason: "" };
let artifacts = { dir: path.join(RUN_DIR, "artifacts"), fallbackReason: "" };

function pass(name, kind, evidence = "") {
  checks.push({ name, kind, status: "PASS", evidence: truncate(evidence) });
}
function fail(name, kind, evidence = "") {
  checks.push({ name, kind, status: "FAIL", evidence: truncate(evidence) });
}
function skip(name, kind, reason) {
  checks.push({ name, kind, status: "SKIP", evidence: truncate(reason) });
  console.log(`[SKIP] ${kind === "feature" ? "功能" : "基线"} ${name} — ${String(reason).slice(0, 160)}`);
}
function degrade(name, kind, evidence) {
  checks.push({ name, kind, status: "PASS", degraded: true, evidence: truncate(evidence) });
}

// 浏览器不可用（如 DSH 受限沙箱阻断 Chrome Mojo 命名管道）时跳过的断言。
const BROWSER_CHECK_NAMES = [
  ["注册密码要求、确认密码与移动端布局", "feature"],
  ["登录页渲染（含注册入口）", "core"],
  ["法务页面可滚动（用户协议 + 隐私政策）", "core"],
  ["首页加载（session 注入 + boot 完成）", "core"],
  ["任务搜索输入与过滤（原功能）", "core"],
  ["任务未读标记 + document.title 计数", "feature"],
  ["首页示例任务按钮 2 个", "feature"],
  ["点击示例后 #prompt 非空", "feature"],
  ["导出按钮在首页隐藏", "feature"],
  ["通知入口存在", "feature"],
  ["快捷键/帮助入口存在", "feature"],
  ["帮助弹窗打开（? 或入口）且 Escape 关闭", "feature"],
  ["草稿 localStorage 持久化（reload 后恢复）", "feature"],
  ["点击任务项打开任务页", "core"],
  ["任务对话渲染（用户/助手/错误/代码块/工具）", "core"],
  ["文件面板展示已导入文件（原功能）", "core"],
  ["回放条与移动端关键 DOM（原功能）", "core"],
  ["会话内搜索 Ctrl+F（计数>0 + CSS.highlights）", "feature"],
  ["导出对话为 Markdown（Blob 内容含对话）", "feature"],
  ["错误消息含「继续执行」按钮", "feature"],
  ["打开任务后未读标记清除", "feature"],
  ["Notification API 可用性（信息，不强制弹窗）", "core"],
  ["截图文件生成", "core"],
  ["无未捕获异常 / console.error", "core"],
  ["头像设置入口、分类与关闭", "feature"],
  ["用户名编辑弹窗、保存与刷新", "feature"],
  ["设置偏好持久化与发送快捷键", "feature"],
  ["移动端设置与编辑弹窗", "feature"],
  ["设置弹窗进出场动画与减少动态效果", "feature"],
  ["修改密码校验、保存与重新登录", "feature"],
  ["旧密码登录安全提醒、跳过与前往修改", "feature"],
];

function skipBrowserChecks(reason) {
  for (const [name, kind] of BROWSER_CHECK_NAMES) skip(name, kind, "跳过：" + reason);
}
function truncate(text) {
  const value = typeof text === "string" ? text : JSON.stringify(text);
  if (!value) return "";
  return value.length > EVIDENCE_LIMIT ? value.slice(0, EVIDENCE_LIMIT) + " …" : value;
}
function note(text) {
  notes.push(text);
  console.log("[note]", text);
}
async function check(name, kind, fn) {
  try {
    const out = await fn();
    if (out && typeof out === "object" && "ok" in out) {
      const evidence = out.evidence === undefined ? "" : out.evidence;
      if (out.degraded && out.ok) checks.push({ name, kind, status: "PASS", degraded: true, evidence: truncate(evidence) });
      else if (out.ok) pass(name, kind, evidence);
      else fail(name, kind, evidence);
    } else if (out === true) {
      pass(name, kind, "");
    } else if (out === false || out === undefined || out === null) {
      fail(name, kind, "断言返回 " + String(out));
    } else {
      pass(name, kind, String(out));
    }
  } catch (err) {
    fail(name, kind, "脚本/页面异常: " + (err && err.message ? err.message : String(err)));
  }
  const last = checks[checks.length - 1];
  const tag = last.status === "PASS" ? (last.degraded ? "PASS*" : "PASS") : "FAIL";
  console.log(`[${tag}] ${last.kind === "feature" ? "功能" : "基线"} ${name}${last.evidence ? " — " + last.evidence : ""}`);
}

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

// ---------------------------------------------------------------------------
// 通用工具
// ---------------------------------------------------------------------------

function freePort() {
  return new Promise((resolve, reject) => {
    const server = createServer();
    server.on("error", reject);
    server.listen(0, "127.0.0.1", () => {
      const port = server.address().port;
      server.close(() => resolve(port));
    });
  });
}

async function pollHttp(url, timeoutMs, accept = (res) => res.ok) {
  const deadline = Date.now() + timeoutMs;
  let lastError = "";
  while (Date.now() < deadline) {
    try {
      const res = await fetch(url, { signal: AbortSignal.timeout(3000) });
      if (accept(res)) return res;
      lastError = "HTTP " + res.status;
    } catch (err) {
      lastError = err && err.message ? err.message : String(err);
    }
    await sleep(200);
  }
  throw new Error(`轮询 ${url} 超时（${lastError}）`);
}

async function pollJson(url, timeoutMs) {
  try {
    const res = await pollHttp(url, timeoutMs);
    return await res.json();
  } catch {
    return null;
  }
}

function killTree(child, label) {
  if (!child || child.killed) return;
  try {
    child.kill();
  } catch {
    /* ignore */
  }
  if (child.pid) {
    try {
      spawnSync("taskkill", ["/PID", String(child.pid), "/T", "/F"], { stdio: "ignore" });
    } catch {
      /* ignore */
    }
  }
  if (label) note(`已结束进程 ${label}（pid ${child.pid || "?"}）`);
}

function readLogTail(file, limit = 3000) {
  try {
    const text = fs.readFileSync(file, "utf8");
    return text.length > limit ? "…" + text.slice(-limit) : text;
  } catch {
    return "";
  }
}

function prepareArtifacts() {
  const candidates = [
    { dir: path.join(ROOT, "data", "tmp", "verify"), reason: "" },
    {
      dir: path.join(ROOT, "scripts", ".verify-artifacts"),
      reason: "data/tmp/verify 不可写（DSH 沙箱 EPERM），回退到 scripts/.verify-artifacts",
    },
  ];
  for (const candidate of candidates) {
    try {
      fs.mkdirSync(candidate.dir, { recursive: true });
      const probe = path.join(candidate.dir, `.write-probe-${process.pid}-${Date.now()}`);
      fs.writeFileSync(probe, "ok");
      fs.rmSync(probe);
      artifacts = { dir: candidate.dir, fallbackReason: candidate.reason };
      return;
    } catch {
      /* try next */
    }
  }
  artifacts = { dir: path.join(RUN_DIR, "artifacts"), fallbackReason: "工作区与回退目录均不可写，使用系统临时目录" };
  fs.mkdirSync(artifacts.dir, { recursive: true });
}

// ---------------------------------------------------------------------------
// 构建 + 启动控制面
// ---------------------------------------------------------------------------

function cleanEnv(extra) {
  const env = { ...process.env, ...extra };
  // This broad UI suite creates test accounts directly; captcha has its own integration suite.
  env.MIKA_CAPTCHA_ENABLED = "false";
  // Never inherit real SMTP credentials into an automated UI run.
  for (const key of Object.keys(env)) if (key.startsWith('MIKA_SMTP_')) delete env[key];
  if (smtpMock) Object.assign(env, {
    MIKA_SMTP_HOST: '127.0.0.1', MIKA_SMTP_PORT: String(smtpMock.address().port),
    MIKA_SMTP_SECURITY: 'none', MIKA_SMTP_FROM: 'auth@example.test',
  });
  delete env.MIKA_PUBLIC_ORIGIN;
  delete env.MIKA_PROXY_SECRET;
  return env;
}

async function buildServer() {
  const exe = path.join(RUN_DIR, "mika.exe");
  const logFile = path.join(RUN_DIR, "go-build.log");
  fs.mkdirSync(GO_CACHE, { recursive: true });
  const fd = fs.openSync(logFile, "w");
  const started = Date.now();
  const result = spawnSync("go", ["build", "-o", exe, "./cmd/mika"], {
    cwd: ROOT,
    env: cleanEnv({ GOCACHE: GO_CACHE, GOTMPDIR: RUN_DIR }),
    stdio: ["ignore", fd, fd],
    timeout: 300000,
  });
  fs.closeSync(fd);
  const elapsed = Date.now() - started;
  const ok = result.status === 0 && fs.existsSync(exe);
  return { ok, exe, elapsed, log: ok ? "" : readLogTail(logFile) };
}

function prepareAppRoot(exe) {
  const appRoot = path.join(RUN_DIR, "app");
  fs.mkdirSync(appRoot, { recursive: true });
  fs.cpSync(STATIC_SRC, path.join(appRoot, "static"), { recursive: true });
  fs.copyFileSync(exe, path.join(appRoot, "mika.exe"));
  const exeCopy = path.join(appRoot, "mika.exe");
  const ok = fs.existsSync(path.join(appRoot, "static", "index.html")) && fs.existsSync(exeCopy);
  return { ok, appRoot, exe: exeCopy };
}

async function startServer(appRoot) {
  let lastLog = "";
  for (let attempt = 1; attempt <= 3; attempt++) {
    const uiPort = await freePort();
    const proxyPort = await freePort();
    const base = `http://127.0.0.1:${uiPort}`;
    const logFile = path.join(RUN_DIR, `server-${attempt}.log`);
    const fd = fs.openSync(logFile, "w");
    const child = spawn(path.join(appRoot, "mika.exe"), [], {
      cwd: appRoot,
      env: cleanEnv({ MIKA_HOST: "127.0.0.1", MIKA_PORT: String(uiPort), MIKA_PROXY_PORT: String(proxyPort), OPENAI_API_KEY: "" }),
      stdio: ["ignore", fd, fd],
    });
    let exited = false;
    child.on("exit", () => {
      exited = true;
    });
    try {
      await pollHttp(base + "/login", 30000);
      fs.closeSync(fd);
      return { child, base, uiPort, proxyPort, logFile };
    } catch (err) {
      fs.closeSync(fd);
      killTree(child, "控制面（启动重试）");
      lastLog = readLogTail(logFile);
      if (exited) await sleep(300);
      if (attempt === 3) throw new Error("控制面启动失败: " + (lastLog || err.message));
      await sleep(400);
    }
  }
  throw new Error("控制面启动失败: " + lastLog);
}

async function startSMTPMock() {
  const server = createServer(socket => {
    socket.setEncoding('utf8');
    let buffer = '', recipient = '', data = null;
    socket.write('220 local SMTP\r\n');
    socket.on('data', chunk => {
      buffer += chunk;
      while (buffer.includes('\r\n')) {
        const end = buffer.indexOf('\r\n');
        const line = buffer.slice(0, end); buffer = buffer.slice(end + 2);
        if (data !== null) {
          if (line === '.') {
            const raw = data.join('\r\n');
            // The plain-text alternative comes first, followed by the HTML version.
            const boundary = raw.match(/Content-Type: multipart\/alternative; boundary="?([^";\r\n]+)"?/i)?.[1];
            const plain = boundary ? raw.split('--' + boundary).find(part => /Content-Type: text\/plain;/i.test(part)) : raw;
            const encoded = plain?.split('\r\n\r\n').slice(1).join('\r\n\r\n').trim();
            const body = Buffer.from(encoded || '', 'base64').toString('utf8');
            const code = body.match(/验证码是：(\d{6})/)?.[1];
            if (code) smtpCodes.set(recipient, code);
            data = null; socket.write('250 queued\r\n');
          } else data.push(line.startsWith('..') ? line.slice(1) : line);
          continue;
        }
        if (line.startsWith('EHLO ')) socket.write('250 localhost\r\n');
        else if (line.startsWith('MAIL FROM:')) socket.write('250 accepted\r\n');
        else if (line.startsWith('RCPT TO:')) { recipient = line.match(/<([^>]+)>/)?.[1] || ''; socket.write('250 accepted\r\n'); }
        else if (line === 'DATA') { data = []; socket.write('354 send data\r\n'); }
        else if (line === 'QUIT') socket.end('221 bye\r\n');
        else socket.write('500 unsupported\r\n');
      }
    });
    socket.on('error', () => {});
  });
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
  return server;
}

// ---------------------------------------------------------------------------
// HTTP API 辅助
// ---------------------------------------------------------------------------

function makeApi(base, cookie) {
  async function api(pathname, options = {}) {
    const headers = { ...(options.headers || {}), Cookie: cookie };
    const res = await fetch(base + pathname, { ...options, headers, redirect: "manual", signal: AbortSignal.timeout(options.timeout || 20000) });
    const text = await res.text();
    let data = null;
    if (text) {
      try {
        data = JSON.parse(text);
      } catch {
        data = text;
      }
    }
    return { status: res.status, data, headers: res.headers };
  }
  return api;
}

async function registerUser(base) {
  const email = `smoke-${Date.now()}-${Math.random().toString(16).slice(2, 8)}@example.test`;
  const password = "smoke-test-pass-123";
  let res = await fetch(base + "/register", {
    method: "POST",
    headers: { "Content-Type": "application/x-www-form-urlencoded" },
    body: new URLSearchParams({ email, password, confirm_password: password }).toString(),
    redirect: "manual",
    signal: AbortSignal.timeout(20000),
  });
  const challenge = res.headers.getSetCookie().map(value => value.split(';')[0]).find(value => value.startsWith('mika-email-challenge='));
  const code = smtpCodes.get(email);
  if (res.status === 303 && challenge && code) {
    res = await fetch(base + '/verify-email', {
      method: 'POST', headers: { 'Content-Type': 'application/x-www-form-urlencoded', Cookie: challenge },
      body: new URLSearchParams({ code }).toString(), redirect: 'manual', signal: AbortSignal.timeout(20000),
    });
  }
  const setCookies = typeof res.headers.getSetCookie === "function" ? res.headers.getSetCookie() : [];
  const session = setCookies.map((value) => value.split(";")[0]).find((value) => value.startsWith("mika-session="));
  return { status: res.status, email, session: session ? session.slice("mika-session=".length) : "", raw: setCookies.join(" | ").slice(0, 300) };
}

// ---------------------------------------------------------------------------
// Chrome + 最小 CDP 客户端
// ---------------------------------------------------------------------------

const cdpState = {
  exceptions: [],
  consoleErrors: [],
  logErrors: [],
  consoleWarnings: [],
  loadWaiters: [],
  onEvent: null,
};

class Cdp {
  constructor(ws) {
    this.ws = ws;
    this.nextId = 0;
    this.pending = new Map();
    ws.addEventListener("message", (event) => {
      let msg;
      try {
        msg = JSON.parse(event.data);
      } catch {
        return;
      }
      if (msg.id !== undefined) {
        const waiter = this.pending.get(msg.id);
        if (!waiter) return;
        this.pending.delete(msg.id);
        clearTimeout(waiter.timer);
        if (msg.error) waiter.reject(new Error(msg.error.message || JSON.stringify(msg.error)));
        else waiter.resolve(msg.result);
        return;
      }
      if (msg.method && cdpState.onEvent) cdpState.onEvent(msg);
    });
  }
  static async connect(wsUrl) {
    const ws = new WebSocket(wsUrl);
    await new Promise((resolve, reject) => {
      const timer = setTimeout(() => reject(new Error("CDP WebSocket 连接超时")), 10000);
      ws.addEventListener(
        "open",
        () => {
          clearTimeout(timer);
          resolve();
        },
        { once: true },
      );
      ws.addEventListener(
        "error",
        () => {
          clearTimeout(timer);
          reject(new Error("CDP WebSocket 连接失败"));
        },
        { once: true },
      );
    });
    return new Cdp(ws);
  }
  send(method, params = {}, timeout = 20000) {
    return new Promise((resolve, reject) => {
      const id = ++this.nextId;
      const timer = setTimeout(() => {
        this.pending.delete(id);
        reject(new Error(`CDP ${method} 超时`));
      }, timeout);
      this.pending.set(id, { resolve, reject, timer });
      try {
        this.ws.send(JSON.stringify({ id, method, params }));
      } catch (err) {
        clearTimeout(timer);
        this.pending.delete(id);
        reject(err);
      }
    });
  }
  close() {
    try {
      this.ws.close();
    } catch {
      /* ignore */
    }
  }
}

function attachCdpEventHandlers() {
  cdpState.onEvent = (msg) => {
    if (msg.method === "Page.loadEventFired") {
      const waiters = cdpState.loadWaiters.splice(0);
      for (const resolve of waiters) resolve();
      return;
    }
    if (msg.method === "Runtime.exceptionThrown") {
      const details = msg.params && msg.params.exceptionDetails;
      const description = (details && details.exception && details.exception.description) || (details && details.text) || "未知异常";
      cdpState.exceptions.push({ description, url: details && details.url, line: details && details.lineNumber });
      return;
    }
    if (msg.method === "Runtime.consoleAPICalled") {
      const params = msg.params || {};
      const args = (params.args || []).map((arg) => (arg.value !== undefined ? String(arg.value) : arg.description || arg.type || ""));
      const entry = { type: params.type, text: args.join(" ").slice(0, 500) };
      if (params.type === "error") cdpState.consoleErrors.push(entry);
      else if (params.type === "warning") cdpState.consoleWarnings.push(entry);
      return;
    }
    if (msg.method === "Log.entryAdded") {
      const entry = (msg.params && msg.params.entry) || {};
      if (entry.level === "error") cdpState.logErrors.push({ source: entry.source, text: (entry.text || "").slice(0, 500), url: entry.url || "" });
    }
  };
}

function waitForLoad(timeout = 20000) {
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error("等待页面 load 事件超时")), timeout);
    cdpState.loadWaiters.push(() => {
      clearTimeout(timer);
      resolve();
    });
  });
}

async function launchChrome() {
  const baseArgs = (debugPort, profile) => [
    "--headless=new",
    "--disable-gpu",
    "--no-first-run",
    "--no-default-browser-check",
    `--user-data-dir=${profile}`,
    `--remote-debugging-port=${debugPort}`,
    "--window-size=1440,960",
    "--disable-extensions",
    "--mute-audio",
    "--disable-background-networking",
    "--disable-sync",
    "--disable-crash-reporter",
    "--disable-breakpad",
    // DSH 受限令牌下 crashpad 无法 OpenProcess 会导致 Chrome 自终止，必须禁用沙箱。
    ...(process.env.MIKA_SMOKE_BROWSER_SANDBOX === "1" ? [] : ["--no-sandbox"]),
    "about:blank",
  ];
  for (const candidate of CHROME_CANDIDATES) {
    if (!fs.existsSync(candidate.exe)) continue;
    for (let attempt = 1; attempt <= 2; attempt++) {
      const debugPort = await freePort();
      const profile = path.join(RUN_DIR, `profile-${candidate.name}-${attempt}-${Date.now()}`);
      fs.mkdirSync(profile, { recursive: true });
      const logFile = path.join(RUN_DIR, `browser-${candidate.name}-${attempt}.log`);
      const fd = fs.openSync(logFile, "w");
      const child = spawn(candidate.exe, baseArgs(debugPort, profile), { stdio: ["ignore", fd, fd] });
      const version = await pollJson(`http://127.0.0.1:${debugPort}/json/version`, 15000);
      if (version && version.webSocketDebuggerUrl) {
        fs.closeSync(fd);
        return { child, candidate, debugPort, profile, version, logFile };
      }
      fs.closeSync(fd);
      const stderr = readLogTail(logFile, 1200);
      killTree(child, `浏览器（${candidate.name} 启动重试）`);
      await sleep(400);
      if (attempt === 2 && candidate !== CHROME_CANDIDATES[CHROME_CANDIDATES.length - 1]) {
        note(`浏览器 ${candidate.name} 启动失败（${stderr.split("\n")[0] || "无输出"}），尝试下一个候选`);
      }
    }
  }
  throw new Error("没有可用的 Chrome/Edge 可启动");
}

// ---------------------------------------------------------------------------
// 页面辅助：注入 JS 工具函数 + 常用操作
// ---------------------------------------------------------------------------

const PAGE_HELPERS = `
window.__smoke = window.__smoke || {};
window.__smoke.visible = function (el) {
  if (!el || !el.isConnected) return false;
  if (el.closest && el.closest('[hidden]')) return false;
  const style = getComputedStyle(el);
  if (style.display === 'none' || style.visibility === 'hidden' || style.opacity === '0') return false;
  const rect = el.getBoundingClientRect();
  return rect.width > 0 && rect.height > 0;
};
window.__smoke.label = function (el) {
  if (!el) return '';
  const className = typeof el.className === 'string' ? el.className : '';
  return [
    el.textContent || '',
    el.getAttribute ? (el.getAttribute('aria-label') || '') : '',
    el.getAttribute ? (el.getAttribute('title') || '') : '',
    el.id || '',
    className,
  ].join(' ').replace(/\\s+/g, ' ').trim();
};
window.__smoke.all = function () {
  return Array.prototype.slice.call(document.querySelectorAll('button, a, [role="button"], [role="tab"], [data-example], [data-action], [data-export]'));
};
window.__smoke.find = function (re) {
  return window.__smoke.all().find(function (el) { return re.test(window.__smoke.label(el)); }) || null;
};
window.__smoke.visibleFind = function (re) {
  return window.__smoke.all().find(function (el) { return window.__smoke.visible(el) && re.test(window.__smoke.label(el)); }) || null;
};
window.__smoke.dispatchKey = function (key, mods) {
  const opts = Object.assign({ key: key, bubbles: true, cancelable: true }, mods || {});
  let target = document.activeElement;
  if (!target || target === document.body || target === document.documentElement) target = document.body;
  target.dispatchEvent(new KeyboardEvent('keydown', opts));
  return true;
};
window.__smoke.dialogState = function () {
  const vis = window.__smoke.visible;
  const dialog = document.querySelector('dialog');
  if (dialog && dialog.open) return { open: true, kind: 'dialog', text: (dialog.textContent || '').trim().slice(0, 160) };
  const candidates = Array.prototype.slice.call(document.querySelectorAll('[role="dialog"], .dialog, .modal, .help-modal, .shortcuts, #help, #shortcut-help, .help-panel'));
  const hit = candidates.find(function (el) { return vis(el) && (el.textContent || '').trim().length > 10; });
  return hit ? { open: true, kind: 'panel', text: (hit.textContent || '').trim().slice(0, 160) } : { open: false, kind: 'none', dialogs: document.querySelectorAll('dialog').length };
};
window.__smoke.clearPrompt = function () {
  const prompt = document.getElementById('prompt');
  if (!prompt) return false;
  prompt.value = '';
  prompt.dispatchEvent(new Event('input', { bubbles: true }));
  return true;
};
window.__smoke.scrollState = function () {
  const de = document.documentElement;
  const b = document.body;
  const back = document.querySelector('.legal-back a');
  return {
    y: Math.round(window.scrollY || 0),
    htmlTop: Math.round(de.scrollTop || 0),
    bodyTop: Math.round(b.scrollTop || 0),
    innerHeight: window.innerHeight,
    backTop: back ? Math.round(back.getBoundingClientRect().top) : null,
  };
};
true;
`;

const HELPERS_READY = `window.__smoke && typeof window.__smoke.visible === 'function'`;

class Page {
  constructor(cdp, base) {
    this.cdp = cdp;
    this.base = base;
  }
  async installHelpers() {
    await this.cdp.send("Runtime.evaluate", { expression: PAGE_HELPERS, returnByValue: true });
  }
  async evaluate(expression) {
    const result = await this.cdp.send("Runtime.evaluate", {
      expression,
      returnByValue: true,
      awaitPromise: true,
      userGesture: true,
    });
    if (result.exceptionDetails) {
      const description = (result.exceptionDetails.exception && result.exceptionDetails.exception.description) || result.exceptionDetails.text;
      throw new Error("页面 JS 异常: " + description);
    }
    return result.result ? result.result.value : undefined;
  }
  async navigate(url, { waitMs = 250 } = {}) {
    const loaded = waitForLoad();
    await this.cdp.send("Page.navigate", { url });
    await loaded;
    await sleep(waitMs);
    await this.installHelpers();
  }
  async reload({ waitMs = 250 } = {}) {
    const loaded = waitForLoad();
    await this.cdp.send("Page.reload", { ignoreCache: true });
    await loaded;
    await sleep(waitMs);
    await this.installHelpers();
  }
  async wheel(deltaY) {
    await this.cdp.send("Input.dispatchMouseEvent", {
      type: "mouseWheel",
      x: 400,
      y: 400,
      deltaX: 0,
      deltaY,
      pointerType: "mouse",
    });
  }
  async waitFor(description, expression, timeout = 8000, interval = 150) {
    const deadline = Date.now() + timeout;
    let lastError = "";
    while (Date.now() < deadline) {
      try {
        const value = await this.evaluate(expression);
        if (value) return value;
      } catch (err) {
        lastError = err.message;
      }
      await sleep(interval);
    }
    throw new Error(`等待「${description}」超时${lastError ? "（" + lastError + "）" : ""}`);
  }
  async screenshot(name) {
    const result = await this.cdp.send("Page.captureScreenshot", { format: "png" });
    const file = path.join(artifacts.dir, `${name}.png`);
    fs.writeFileSync(file, Buffer.from(result.data, "base64"));
    screenshots.push(file);
    return file;
  }
}

// ---------------------------------------------------------------------------
// 事件文件（模拟容器 agent 的 events.jsonl）
// ---------------------------------------------------------------------------

function eventFiles(appRoot) {
  const dataDir = path.join(appRoot, "data");
  return {
    dataDir,
    workspace(taskId) {
      return path.join(dataDir, "tasks", taskId, "workspace");
    },
    events(taskId) {
      return path.join(this.workspace(taskId), ".mika", "events.jsonl");
    },
  };
}

const SAMPLE_EVENTS = [
  { seq: 1, type: "user", text: USER_TEXT, at: "2026-10-26T13:00:00Z" },
  {
    seq: 2,
    type: "assistant",
    text:
      "收到，下面是验证用的 Markdown 回复。\n\n" +
      ASSIST_MARK +
      "\n\n```go\nfmt.Println(\"hello smoke\")\n```\n\n搜索关键词：" +
      SEARCH_TERM +
      "标记。",
    at: "2026-10-26T13:00:05Z",
  },
  { seq: 3, type: "tool_call", name: "bash", input: "{\"command\":\"echo hi\"}", at: "2026-10-26T13:00:06Z" },
  { seq: 4, type: "tool_result", name: "bash", output: "hi\n", ok: true, at: "2026-10-26T13:00:07Z" },
  // 第二个工具步骤：回放条 range.max = Math.max(0, steps.length-1)，需要 ≥2 步才有可回放区间。
  { seq: 5, type: "tool_call", name: "search", input: "{\"pattern\":\"霓虹灯\"}", at: "2026-10-26T13:00:07Z" },
  { seq: 6, type: "tool_result", name: "search", output: "a.txt:1: 霓虹灯", ok: true, at: "2026-10-26T13:00:08Z" },
  { seq: 7, type: "error", text: ERROR_TEXT, at: "2026-10-26T13:00:08Z" },
  { seq: 8, type: "done", text: "完成", at: "2026-10-26T13:00:09Z" },
];

function writeEvents(files, taskId) {
  const target = files.events(taskId);
  fs.mkdirSync(path.dirname(target), { recursive: true });
  fs.writeFileSync(target, SAMPLE_EVENTS.map((event) => JSON.stringify(event)).join("\n") + "\n", "utf8");
  return { file: target, count: SAMPLE_EVENTS.length, lastSeq: SAMPLE_EVENTS[SAMPLE_EVENTS.length - 1].seq, lastType: SAMPLE_EVENTS[SAMPLE_EVENTS.length - 1].type };
}

// ---------------------------------------------------------------------------
// 报告
// ---------------------------------------------------------------------------

function writeReports(context) {
  const summary = {
    total: checks.length,
    pass: checks.filter((check) => check.status === "PASS").length,
    fail: checks.filter((check) => check.status === "FAIL").length,
    skip: checks.filter((check) => check.status === "SKIP").length,
    coreFail: checks.filter((check) => check.status === "FAIL" && check.kind === "core").length,
    featureFail: checks.filter((check) => check.status === "FAIL" && check.kind === "feature").length,
    degraded: checks.filter((check) => check.degraded).length,
    browserBlocked: browserBlock.blocked,
  };
  const report = {
    generatedAt: new Date().toISOString(),
    runTag: RUN_TAG,
    root: ROOT,
    baseUrl: context.base || "",
    artifactsDir: artifacts.dir,
    artifactsFallbackReason: artifacts.fallbackReason,
    browserBlocked: browserBlock.blocked,
    browserBlockReason: browserBlock.reason || "",
    env: { node: process.version, platform: process.platform, browser: context.browser || null, docker: context.docker || "unavailable" },
    summary,
    checks,
    screenshots,
    notes,
    console: {
      exceptions: cdpState.exceptions.slice(0, 20),
      consoleErrors: cdpState.consoleErrors.slice(0, 20),
      logErrors: cdpState.logErrors.slice(0, 20),
      consoleWarnings: cdpState.consoleWarnings.slice(0, 20),
    },
  };
  const jsonFile = path.join(artifacts.dir, "report.json");
  fs.writeFileSync(jsonFile, JSON.stringify(report, null, 2), "utf8");

  const lines = [];
  lines.push(`# Mika 冒烟验证报告 (${report.generatedAt})`);
  lines.push("");
  lines.push(`- 运行目录: \`${RUN_DIR}\``);
  lines.push(`- 截图/报告目录: \`${artifacts.dir}\`${artifacts.fallbackReason ? "（" + artifacts.fallbackReason + "）" : ""}`);
  lines.push(`- 控制面: ${context.base || "未启动"} | 浏览器: ${(context.browser && (context.browser.candidate + " " + context.browser.version.Browser)) || "未启动"}`);
  lines.push(`- 合计: PASS ${summary.pass} / FAIL ${summary.fail} / SKIP ${summary.skip}（基线 FAIL ${summary.coreFail}，功能 FAIL ${summary.featureFail}），降级 ${summary.degraded}`);
  if (browserBlock.blocked) {
    lines.push("");
    lines.push(`> ⚠ 浏览器断言被跳过：${browserBlock.reason}`);
    lines.push(">");
    lines.push("> 该环境无法让 Chrome/Edge 渲染页面；请在普通终端或 DSH「完全权限」下重跑本脚本以获得浏览器 PASS/FAIL 结果。");
  }
  lines.push("");
  lines.push("| 结果 | 类型 | 断言 | 证据 |");
  lines.push("|---|---|---|---|");
  for (const check of checks) {
    const status = check.status === "PASS" ? (check.degraded ? "PASS*" : "PASS") : check.status;
    lines.push(`| ${status} | ${check.kind} | ${check.name} | ${String(check.evidence || "").replace(/\|/g, "\\|").replace(/\n/g, " ")} |`);
  }
  lines.push("");
  if (screenshots.length) {
    lines.push("## 截图");
    for (const file of screenshots) lines.push(`- ${file}`);
    lines.push("");
  }
  if (notes.length) {
    lines.push("## 说明");
    for (const text of notes) lines.push(`- ${text}`);
    lines.push("");
  }
  lines.push("## 控制台/异常");
  lines.push("```json");
  lines.push(JSON.stringify(report.console, null, 2));
  lines.push("```");
  const mdFile = path.join(artifacts.dir, "report.md");
  fs.writeFileSync(mdFile, lines.join("\n"), "utf8");
  return { jsonFile, mdFile, summary };
}

// ---------------------------------------------------------------------------
// 主流程
// ---------------------------------------------------------------------------

async function main() {
  prepareArtifacts();
  note(`工作目录 ${ROOT}`);
  note(`临时目录 ${RUN_DIR}`);
  note(`截图/报告目录 ${artifacts.dir}${artifacts.fallbackReason ? "（" + artifacts.fallbackReason + "）" : ""}`);

  let server = null;
  let browser = null;
  let cdp = null;
  let page = null;
  let taskId = "";
  let sessionCookie = "";
  let dockerMode = "unavailable";
  let base = "";

  try {
    // ---- 1. 构建 ---------------------------------------------------------
    let buildResult = { ok: false, exe: "", log: "", elapsed: 0 };
    await check("go build ./cmd/mika", "core", async () => {
      buildResult = await buildServer();
      return { ok: buildResult.ok, evidence: buildResult.ok ? `${path.basename(buildResult.exe)} ${(fs.statSync(buildResult.exe).size / 1048576).toFixed(1)}MB，${buildResult.elapsed}ms` : buildResult.log };
    });
    if (!buildResult.ok) throw new Error("go build 失败，无法继续");

    let app = { ok: false, appRoot: "", exe: "" };
    await check("临时 app root（static + exe 副本）", "core", async () => {
      app = prepareAppRoot(buildResult.exe);
      return { ok: app.ok, evidence: app.appRoot };
    });
    if (!app.ok) throw new Error("准备 app root 失败");

    // ---- 2. 启动控制面 ---------------------------------------------------
    smtpMock = await startSMTPMock();
    await check("控制面启动（无需 Docker）", "core", async () => {
      server = await startServer(app.appRoot);
      base = server.base;
      return { ok: true, evidence: `${base}（proxy 端口 ${server.proxyPort}）` };
    });

    // ---- 3. 注册 / 登录态 ------------------------------------------------
    await check("注册用户并取得 session", "core", async () => {
      const result = await registerUser(base);
      sessionCookie = result.session;
      return {
        ok: result.status === 303 && Boolean(result.session),
        evidence: result.status === 303 ? `303 → session cookie 已获取（${result.email}）` : `HTTP ${result.status}，Set-Cookie: ${result.raw || "(空)"}`,
      };
    });
    if (!sessionCookie) throw new Error("注册未取得 session，无法继续");
    const api = makeApi(base, `mika-session=${sessionCookie}`);

    // ---- 4. 基础 API 回归 ------------------------------------------------
    await check("GET /api/health", "core", async () => {
      const result = await api("/api/health");
      const data = result.data || {};
      if (result.status === 200) {
        if (data.docker && data.docker !== "ok") dockerMode = "unavailable";
        else dockerMode = "ok";
      }
      return { ok: result.status === 200 && typeof data.docker === "string", evidence: `HTTP ${result.status} ${JSON.stringify(data).slice(0, 200)}` };
    });

    await check("GET /api/me 返回本账号", "core", async () => {
      const result = await api("/api/me");
      return { ok: result.status === 200 && Boolean(result.data && result.data.email), evidence: `HTTP ${result.status} ${JSON.stringify(result.data || {}).slice(0, 160)}` };
    });

    // ---- 5. 创建任务（Docker 不可用时预期 503 + task.id） ------------------
    let createdTask = null;
    await check("POST /api/tasks（Docker 不可用预期 503，响应含 task.id）", "core", async () => {
      const result = await api("/api/tasks", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ title: TASK_TITLE }) });
      const task = result.data && result.data.task;
      taskId = (task && task.id) || "";
      createdTask = task || null;
      const expected = dockerMode === "unavailable" ? 503 : 201;
      return {
        ok: result.status === expected && Boolean(taskId),
        evidence: `HTTP ${result.status}，task.id=${taskId || "(缺失)"}，status=${task && task.status}，error=${String((result.data && result.data.error) || "").slice(0, 120)}`,
      };
    });
    if (!taskId) throw new Error("创建任务失败，未取得 task.id");

    // ---- 6. 写入事件文件，验证回放与任务列表元数据 ------------------------
    const files = eventFiles(app.appRoot);
    let eventsInfo = null;
    await check("写入 .mika/events.jsonl（user/assistant/tool_call/tool_result/error/done）", "core", async () => {
      eventsInfo = writeEvents(files, taskId);
      return { ok: fs.existsSync(eventsInfo.file), evidence: `${eventsInfo.file}（${eventsInfo.count} 条）` };
    });

    await check("GET /api/tasks/{id} 事件回放（6 条、seq 递增）", "core", async () => {
      const result = await api(`/api/tasks/${taskId}`);
      const events = (result.data && result.data.events) || [];
      const seqs = events.map((event) => event.seq);
      const increasing = seqs.every((seq, index) => index === 0 || seq > seqs[index - 1]);
      return {
        ok: result.status === 200 && events.length === SAMPLE_EVENTS.length && increasing,
        evidence: `HTTP ${result.status}，events=${events.length}，seq=${seqs.join(",")}，types=${events.map((event) => event.type).join(",")}`,
      };
    });

    await check("GET /api/tasks 含 last_seq/last_type（未读/通知依赖）", "feature", async () => {
      const result = await api("/api/tasks");
      const list = (result.data && result.data.tasks) || [];
      const task = list.find((item) => item.id === taskId);
      return {
        ok: Boolean(task) && task.last_seq === eventsInfo.lastSeq && task.last_type === eventsInfo.lastType,
        evidence: task ? `HTTP ${result.status}，last_seq=${task.last_seq}（期望 ${eventsInfo.lastSeq}），last_type=${task.last_type}（期望 ${eventsInfo.lastType}）` : `HTTP ${result.status}，任务不在列表中`,
      };
    });

    // ---- 7. 其余 API 回归 ------------------------------------------------
    await check("PATCH /api/tasks/{id} 重命名", "core", async () => {
      const result = await api(`/api/tasks/${taskId}`, { method: "PATCH", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ title: TASK_TITLE_RENAMED }) });
      const title = result.data && result.data.task && result.data.task.title;
      return { ok: result.status === 200 && title === TASK_TITLE_RENAMED, evidence: `HTTP ${result.status}，title=${title}` };
    });

    await check("POST /api/tasks/{id}/files 导入文件", "core", async () => {
      const form = new FormData();
      form.append("path", "");
      form.append("file", new Blob([UPLOAD_BODY], { type: "text/plain" }), UPLOAD_NAME);
      const res = await fetch(`${base}/api/tasks/${taskId}/files`, { method: "POST", headers: { Cookie: `mika-session=${sessionCookie}` }, body: form, signal: AbortSignal.timeout(20000) });
      const data = await res.json().catch(() => null);
      const saved = (data && data.saved) || [];
      return { ok: res.status === 200 && saved.some((entry) => entry.name === UPLOAD_NAME), evidence: `HTTP ${res.status}，${JSON.stringify(saved).slice(0, 200)}` };
    });

    await check("GET /api/tasks/{id}/files 与 file 预览", "core", async () => {
      const list = await api(`/api/tasks/${taskId}/files`);
      const entries = (list.data && list.data.entries) || [];
      const found = entries.some((entry) => entry.name === UPLOAD_NAME);
      const preview = await api(`/api/tasks/${taskId}/file?path=${encodeURIComponent(UPLOAD_NAME)}`);
      const text = preview.data && preview.data.text;
      return { ok: list.status === 200 && found && preview.status === 200 && typeof text === "string" && text.includes(UPLOAD_BODY), evidence: `entries=${entries.length}，preview=${JSON.stringify(preview.data || {}).slice(0, 160)}` };
    });

    await check("创建并删除临时任务（DELETE 回归）", "core", async () => {
      const created = await api("/api/tasks", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ title: "临时删除验证" }) });
      const id = created.data && created.data.task && created.data.task.id;
      if (!id) return { ok: false, evidence: `创建失败 HTTP ${created.status}` };
      const removed = await api(`/api/tasks/${id}`, { method: "DELETE" });
      const after = await api(`/api/tasks/${id}`);
      return { ok: removed.status === 200 && after.status === 404, evidence: `DELETE HTTP ${removed.status}，之后 GET HTTP ${after.status}` };
    });

    // ---- 8. 启动浏览器 ---------------------------------------------------
    attachCdpEventHandlers();
    await check("headless Chrome 启动 + CDP 连接", "core", async () => {
      try {
        browser = await launchChrome();
      } catch (err) {
        browserBlock.blocked = true;
        browserBlock.reason = "没有可用的 Chrome/Edge：" + err.message;
        return { ok: false, evidence: browserBlock.reason };
      }
      const targets = await pollJson(`http://127.0.0.1:${browser.debugPort}/json/list`, 8000);
      const pageTarget = (targets || []).find((target) => target.type === "page");
      if (!pageTarget) {
        browserBlock.blocked = true;
        browserBlock.reason = "未找到 page target";
        return { ok: false, evidence: browserBlock.reason };
      }
      cdp = await Cdp.connect(pageTarget.webSocketDebuggerUrl);
      page = new Page(cdp, base);
      // 渲染域预检：Browser.* 由浏览器进程处理，Page/Runtime 需要渲染进程。
      // DSH 受限沙箱会拦截 Chrome 的 Mojo 命名管道（错误 0x5 拒绝访问），此时
      // 页面域命令会全部超时，无法渲染任何页面 —— 需要普通终端/完全权限运行。
      try {
        await cdp.send("Page.enable", {}, 6000);
        await cdp.send("Runtime.enable", {}, 6000);
      } catch (err) {
        const log = readLogTail(browser.logFile, 2500);
        const sandboxHint = /mojo|platform_channel|0x5|拒绝访问|named pipe/i.test(log)
          ? "Chrome 渲染进程 IPC 被沙箱拦截（Mojo 命名管道拒绝访问）：请在普通终端或 DSH「完全权限」下运行本脚本"
          : "无法启用 Page/Runtime 域：" + err.message;
        browserBlock.blocked = true;
        browserBlock.reason = sandboxHint;
        note(`浏览器渲染预检失败：${sandboxHint}`);
        if (log) note(`Chrome stderr 尾部：${log.replace(/\s+/g, " ").slice(-600)}`);
        return { ok: false, evidence: sandboxHint };
      }
      try {
        await cdp.send("Log.enable", {}, 6000);
        await cdp.send("Network.enable", {}, 6000);
        await cdp.send("Emulation.setDeviceMetricsOverride", { width: 1440, height: 960, deviceScaleFactor: 1, mobile: false });
      } catch (err) {
        note("部分 CDP 域启用失败（不阻塞）：" + err.message);
      }
      return { ok: true, evidence: `${browser.candidate.name} ${browser.version.Browser}，debug 端口 ${browser.debugPort}，Page/Runtime 可用` };
    });

    if (!page) {
      browserBlock.blocked = true;
      if (!browserBlock.reason) browserBlock.reason = "浏览器页面未就绪（CDP 页面域不可用）";
    }
    if (browserBlock.blocked) {
      skipBrowserChecks(browserBlock.reason);
      note("浏览器相关断言已跳过；构建/服务/API 断言仍有效。");
    } else {

    // ---- 9. 登录页 -------------------------------------------------------
    await check("登录页渲染（含注册入口）", "core", async () => {
      await page.navigate(base + "/login");
      const result = await page.evaluate(`(() => ({
        path: location.pathname,
        title: document.title,
        h1: (document.querySelector('h1') || {}).textContent || '',
        hasForm: !!document.querySelector('form input[name="email"]'),
        hasRegister: /注册/.test(document.body.innerText) && !!document.querySelector('a[href="/register"]'),
        body: (document.body.innerText || '').slice(0, 120)
      }))()`);
      await page.screenshot("01-login");
      return { ok: result.path === "/login" && result.hasForm && result.hasRegister, evidence: JSON.stringify(result).slice(0, 400) };
    });

    await check("注册密码要求、确认密码与移动端布局", "feature", async () => {
      await cdp.send('Emulation.setDeviceMetricsOverride', { width: 1920, height: 1080, deviceScaleFactor: 1, mobile: false });
      await page.navigate(base + '/register');
      await page.screenshot('00-register-desktop');
      const states = await page.evaluate(`(() => {
        const password = document.getElementById('password');
        const confirm = document.getElementById('confirm-password');
        const form = password.form;
        document.getElementById('email').value = 'browser-password@example.test';
        const set = (field, value) => { field.value = value; field.dispatchEvent(new Event('input', { bubbles: true })); };
        const rules = () => [...document.querySelectorAll('.auth-password-requirements li')].map(el => el.dataset.met === 'true');
        const initial = rules();
        set(password, 'abcdefgh');
        const lettersOnly = rules();
        set(password, '12345678');
        const digitsOnly = rules();
        set(password, 'abc123');
        const short = rules();
        set(password, '😀😀😀😀a1');
        const unicodeShort = !password.validity.valid;
        set(password, 'Browser123');
        const strong = rules();
        const missingBlocked = !form.checkValidity();
        set(confirm, 'Different123');
        confirm.dispatchEvent(new Event('blur'));
        const mismatchBlocked = !form.checkValidity() && !document.getElementById('password-confirm-error').hidden;
        form.requestSubmit();
        const stayed = location.pathname === '/register';
        set(confirm, 'Browser123');
        const matching = form.checkValidity() && document.getElementById('password-confirm-error').hidden && !confirm.hasAttribute('aria-invalid');
        set(password, 'Changed123');
        const editRechecked = !form.checkValidity();
        set(password, 'a1' + '密'.repeat(24));
        set(confirm, password.value);
        const byteLimit = !form.checkValidity();
        set(password, ''); set(confirm, '');
        return { initial, lettersOnly, digitsOnly, short, unicodeShort, strong, missingBlocked, mismatchBlocked, stayed, matching, editRechecked, byteLimit };
      })()`);
      await cdp.send('Emulation.setDeviceMetricsOverride', { width: 390, height: 844, deviceScaleFactor: 1, mobile: true });
      const mobileFits = await page.evaluate(`document.documentElement.scrollWidth <= innerWidth && document.querySelector('.auth-submit').getBoundingClientRect().bottom < innerHeight`);
      await page.screenshot('00-register-mobile');
      await cdp.send('Emulation.setDeviceMetricsOverride', { width: 1440, height: 960, deviceScaleFactor: 1, mobile: false });
      const expected = JSON.stringify([[false,false],[true,false],[true,false],[false,true],[true,true]]);
      const actual = JSON.stringify([states.initial, states.lettersOnly, states.digitsOnly, states.short, states.strong]);
      return { ok: expected === actual && ['unicodeShort', 'missingBlocked', 'mismatchBlocked', 'stayed', 'matching', 'editRechecked', 'byteLimit'].every(key => states[key]) && mobileFits,
        evidence: JSON.stringify({ ...states, mobileFits }) };
    });

    await check("邮箱验证页面、倒计时和注册完成", "feature", async () => {
      const email = `browser-${Date.now()}@example.test`;
      const initial = await fetch(base + '/register', { method: 'POST', headers: { 'Content-Type': 'application/x-www-form-urlencoded' },
        body: new URLSearchParams({ email, password: 'Browser123', confirm_password: 'Browser123' }).toString(), redirect: 'manual' });
      const challenge = initial.headers.getSetCookie().map(value => value.split(';')[0]).find(value => value.startsWith('mika-email-challenge='));
      if (!challenge || initial.headers.getSetCookie().some(value => value.startsWith('mika-session='))) return { ok: false, evidence: '注册跳过邮箱验证' };
      await cdp.send('Network.setCookie', { name: 'mika-email-challenge', value: challenge.split('=')[1], url: base+'/', path: '/', httpOnly: true, secure: false, sameSite: 'Lax' });
      await cdp.send('Emulation.setDeviceMetricsOverride', { width: 1920, height: 1080, deviceScaleFactor: 1, mobile: false });
      await page.navigate(base + '/verify-email');
      await page.waitFor('验证码倒计时', `document.querySelector('[data-retry-at]')?.disabled === true`);
      await page.screenshot('00-email-verification-desktop');
      const desktop = await page.evaluate(`(() => ({ title: document.querySelector('h1').textContent, width: document.querySelector('main').getBoundingClientRect().width,
        resendInField: !!document.querySelector('.email-code-field .email-resend'), countdown: /\\d+s/.test(document.querySelector('.email-resend').textContent) }))()`);
      await cdp.send('Emulation.setDeviceMetricsOverride', { width: 390, height: 844, deviceScaleFactor: 1, mobile: true });
      await page.screenshot('00-email-verification-mobile');
      const fits = await page.evaluate(`document.documentElement.scrollWidth <= window.innerWidth && document.querySelector('.auth-submit').getBoundingClientRect().bottom < innerHeight`);
      // Exercise the resend controller while the test server keeps captcha
      // disabled; real purpose/IP/replay enforcement is covered in Go tests.
      await page.evaluate(`(() => {
        const form = document.getElementById('email-resend');
        form.dataset.captchaEnabled = 'true';
        document.querySelector('.email-resend').dataset.retryAt = '0';
        document.getElementById('email-code').value = '123';
        window.__emailCaptchaCalls = 0;
        window.verifyCaptcha = ({action}) => {
          window.__emailCaptchaAction = action;
          window.__emailCaptchaCalls++;
          return new Promise((resolve, reject) => { window.__cancelEmailCaptcha = () => reject(new Error('已取消安全验证，邮件尚未发送。')); });
        };
        form.requestSubmit(); form.requestSubmit();
      })()`);
      await sleep(1100);
      const pending = await page.evaluate(`window.__emailCaptchaCalls === 1 && window.__emailCaptchaAction === 'email-send' && document.querySelector('.email-resend').disabled && location.pathname === '/verify-email'`);
      await page.evaluate(`window.__cancelEmailCaptcha(); true`);
      await page.waitFor('取消重发恢复按钮', `!document.querySelector('.email-resend').disabled && !document.getElementById('email-resend-error').hidden`);
      const cancelled = await page.evaluate(`document.getElementById('email-captcha-token').value === '' && document.getElementById('email-code').value === '123' && document.getElementById('email-resend-error').textContent.includes('已取消')`);
      await page.evaluate(`window.verifyCaptcha = undefined; document.getElementById('email-resend').requestSubmit(); true`);
      await page.waitFor('验证码加载失败禁止重发', `document.getElementById('email-resend-error').textContent.includes('加载失败') && !document.querySelector('.email-resend').disabled`);
      // Expire the cooldown only in this run's isolated SQLite database.
      const { DatabaseSync } = await import('node:sqlite');
      const emailDB = new DatabaseSync(path.join(app.appRoot, 'data', 'mika.sqlite'));
      emailDB.exec('PRAGMA busy_timeout=5000; UPDATE email_send_limits SET resets_at = 0');
      emailDB.close();
      await page.evaluate(`window.verifyCaptcha = async ({action}) => { if (action !== 'email-send') throw new Error('wrong captcha purpose'); return 'a'.repeat(64); }; document.getElementById('email-resend').requestSubmit(); true`);
      await page.waitFor('验证后重新发送邮件', `document.querySelector('.email-resend')?.disabled && /\\d+s/.test(document.querySelector('.email-resend').textContent) && document.querySelector('.email-resend').dataset.retryAt !== '0'`, 10000);
      // Submit from the page so native validation, forms, and cookies are exercised.
      await page.evaluate(`document.getElementById('email-code').value = ${JSON.stringify(smtpCodes.get(email))}; document.querySelector('.auth-submit').click(); true`);
      await page.waitFor('邮箱验证后进入首页', `location.pathname === '/' && document.getElementById('app')?.getAttribute('aria-busy') === 'false'`, 15000);
      await cdp.send('Network.clearBrowserCookies');
      await cdp.send('Emulation.setDeviceMetricsOverride', { width: 1440, height: 960, deviceScaleFactor: 1, mobile: false });
      return { ok: desktop.title === '验证您的邮箱' && desktop.width === 420 && desktop.resendInField && desktop.countdown && fits && pending && cancelled,
        evidence: JSON.stringify({ ...desktop, mobileFits: fits, resendCaptchaPurpose: pending, cancelledKeptDraft: cancelled, failedLoadBlocked: true, verifiedResend: true }) };
    });

    // ---- 9b. 法务页面可滚动（回归：锁定视口不能裁掉长文） -----------------
    await check("法务页面可滚动（用户协议 + 隐私政策）", "core", async () => {
      const evidence = {};
      for (const [label, pathname] of [["用户协议", "/terms"], ["隐私政策", "/privacy"]]) {
        await page.navigate(base + pathname);
        await page.waitFor(`${label}正文渲染`, `!!document.querySelector('.legal-page')`, 8000);
        const before = await page.evaluate("window.__smoke.scrollState()");
        await page.wheel(900);
        await sleep(400);
        const afterWheel = await page.evaluate("window.__smoke.scrollState()");
        for (let i = 0; i < 20; i++) {
          await page.wheel(900);
          await sleep(60);
        }
        await sleep(300);
        const bottom = await page.evaluate("window.__smoke.scrollState()");
        const moved = afterWheel.y > before.y + 8 || afterWheel.htmlTop > before.htmlTop + 8 || afterWheel.bodyTop > before.bodyTop + 8;
        const footerVisible = bottom.backTop !== null && bottom.backTop > 0 && bottom.backTop < bottom.innerHeight;
        evidence[label] = { moved, footerVisible, beforeY: before.y, wheelY: afterWheel.y, bottomY: bottom.y, backTop: bottom.backTop };
        if (!moved || !footerVisible) {
          return { ok: false, evidence: `${label}无法滚动（${JSON.stringify(evidence[label])}）` };
        }
      }
      return { ok: true, evidence: JSON.stringify(evidence).slice(0, 400) };
    });

    // ---- 10. 注入 session，清空 localStorage，进入首页 -------------------
    await page.evaluate("localStorage.clear(); true");
    await cdp.send("Network.setCookie", {
      name: "mika-session",
      value: sessionCookie,
      url: base + "/",
      path: "/",
      httpOnly: true,
      secure: false,
      sameSite: "Lax",
    });
    await check("首页加载（session 注入 + boot 完成）", "core", async () => {
      await page.navigate(base + "/");
      const state = await page.waitFor(
        "首页 boot（账号邮箱 + 任务列表）",
        `(() => {
          const email = document.getElementById('account-email');
          const tasks = document.querySelectorAll('#task-list .task');
          const emailText = (email && email.textContent || '').trim();
          if (!emailText || !tasks.length) return null;
          return {
            email: emailText,
            tasks: tasks.length,
            hero: !!document.querySelector('#transcript .hero, #transcript .hero-title'),
            path: location.pathname
          };
        })()`,
        12000,
      );
      return {
        ok: Boolean(state.email) && state.tasks >= 1 && state.path === "/",
        evidence: `email=${state.email}，任务项=${state.tasks}，hero=${state.hero}`,
      };
    });

    // ---- 11. 任务搜索（原功能回归） --------------------------------------
    await check("任务搜索输入与过滤（原功能）", "core", async () => {
      await page.evaluate(`document.getElementById('task-search-toggle').click(); true`);
      const search = await page.evaluate(`(() => { const el = document.getElementById('task-search'); return el ? { found: true, visible: window.__smoke.visible(el) } : { found: false }; })()`);
      if (!search.found) return { ok: false, evidence: "未找到 #task-search" };
      await page.evaluate(`(() => { const el = document.getElementById('task-search'); el.value = '不存在的任务xyz'; el.dispatchEvent(new Event('input', { bubbles: true })); return true; })()`);
      await sleep(250);
      const filtered = await page.evaluate(`(() => ({ count: document.querySelectorAll('.task-search-result').length, empty: (document.querySelector('.task-search-empty') || {}).textContent || '' }))()`);
      await page.evaluate(`(() => { const el = document.getElementById('task-search'); el.value = ''; el.dispatchEvent(new Event('input', { bubbles: true })); return true; })()`);
      await sleep(250);
      const restored = await page.evaluate(`document.querySelectorAll('.task-search-result').length`);
      await page.evaluate(`document.getElementById('task-search-close').click(); true`);
      return { ok: filtered.count === 0 && restored >= 1, evidence: `过滤后任务数=${filtered.count}，空提示=${filtered.empty}，清空后=${restored}` };
    });

    // ---- 12. 未读标记（功能） --------------------------------------------
    await check("任务未读标记 + document.title 计数", "feature", async () => {
      await page.evaluate("localStorage.clear(); true");
      await page.reload();
      await page.waitFor("任务列表重载", `document.querySelectorAll('#task-list .task').length >= 1`, 10000);
      const state = await page.evaluate(`(() => {
        const title = document.title;
        const tasks = Array.prototype.slice.call(document.querySelectorAll('#task-list .task'));
        const el = tasks.find(function (task) { return (task.querySelector('.task-title') || task).textContent.trim() === ${JSON.stringify(TASK_TITLE_RENAMED)}; }) || tasks[0];
        if (!el) return { found: false, title: title, count: tasks.length };
        const nodes = Array.prototype.slice.call(el.querySelectorAll('*'));
        const haystack = [
          el.outerHTML,
          el.className && el.className.toString ? el.className.toString() : '',
          Array.prototype.map.call(nodes, function (node) {
            return [node.className && node.className.toString ? node.className.toString() : '', node.getAttribute('aria-label') || '', node.getAttribute('title') || '', node.getAttribute('data-unread') || ''].join(' ');
          }).join(' ')
        ].join(' ');
        return { found: true, marked: /unread|未读|未查看|unseen|is-new|task-new|新回复|有新回复|badge/i.test(haystack), title: title, html: el.outerHTML.slice(0, 300) };
      })()`);
      const titleHasNumber = /\d/.test(state.title || "");
      return {
        ok: Boolean(state.found && state.marked && titleHasNumber),
        evidence: `marked=${state.marked}，title=${state.title}，html=${String(state.html || "").slice(0, 220)}`,
      };
    });

    // ---- 13. 首页六项功能断言 --------------------------------------------
    await check("首页示例任务按钮 2 个", "feature", async () => {
      await page.waitFor("首页示例完成入场", `document.querySelectorAll('#home-examples .hero-example').length === 2 && [...document.querySelectorAll('#home-examples .hero-example')].every(window.__smoke.visible)`);
      const result = await page.evaluate(`(() => {
        const vis = window.__smoke.visible;
        const buttons = [...document.querySelectorAll('#home-examples .hero-example')].filter(vis);
        return { count: buttons.length, texts: buttons.map(el => el.textContent.trim()), where: 'home-examples' };
      })()`);
      return { ok: result.count === 2, evidence: `count=${result.count}，where=${result.where}，texts=${JSON.stringify(result.texts)}` };
    });

    await check("点击示例后 #prompt 非空", "feature", async () => {
      const clicked = await page.evaluate(`(() => {
        const vis = window.__smoke.visible;
        const roots = [document.querySelector('#home-examples')].filter(Boolean);
        for (const root of roots) {
          const buttons = Array.prototype.slice.call(root.querySelectorAll('button, [role="button"], [data-example], .example, .example-item, .example-card'))
            .filter(function (el) { return vis(el) && (el.textContent || '').trim().length > 0; });
          if (buttons.length) { buttons[0].click(); return { clicked: true, label: (buttons[0].textContent || '').trim().slice(0, 40) }; }
        }
        return { clicked: false };
      })()`);
      await sleep(400);
      const value = await page.evaluate("(() => { const el = document.getElementById('prompt'); return el ? el.value : null; })()");
      await page.evaluate("window.__smoke.clearPrompt()");
      return { ok: Boolean(clicked.clicked) && typeof value === "string" && value.trim().length > 0, evidence: `clicked=${clicked.clicked}，label=${clicked.label || ""}，prompt="${String(value || "").slice(0, 60)}"` };
    });

    await check("导出按钮在首页隐藏", "feature", async () => {
      const result = await page.evaluate(`(() => {
        const all = window.__smoke.all();
        const hits = all.filter(function (el) { return /导出|export|markdown|\.md/i.test(window.__smoke.label(el)); });
        return { found: hits.length > 0, visible: hits.filter(window.__smoke.visible).length, labels: hits.map(function (el) { return window.__smoke.label(el).slice(0, 30); }) };
      })()`);
      return { ok: result.found && result.visible === 0, evidence: `found=${result.found}，visible=${result.visible}，labels=${JSON.stringify(result.labels)}` };
    });

    await check("通知入口存在", "feature", async () => {
      const result = await page.evaluate(`(() => {
        const all = window.__smoke.all();
        const hits = all.filter(function (el) { return /通知|提醒|notification|bell/i.test(window.__smoke.label(el)); });
        return { found: hits.length > 0, visible: hits.filter(window.__smoke.visible).length, labels: hits.map(function (el) { return window.__smoke.label(el).slice(0, 30); }) };
      })()`);
      return { ok: result.found, evidence: `found=${result.found}，visible=${result.visible}，labels=${JSON.stringify(result.labels)}` };
    });

    await check("快捷键/帮助入口存在", "feature", async () => {
      const result = await page.evaluate(`(() => {
        const all = window.__smoke.all();
        const hits = all.filter(function (el) { return /快捷键|帮助|shortcut|help|键盘/i.test(window.__smoke.label(el)); });
        return { found: hits.length > 0, visible: hits.filter(window.__smoke.visible).length, labels: hits.map(function (el) { return window.__smoke.label(el).slice(0, 30); }) };
      })()`);
      return { ok: result.found, evidence: `found=${result.found}，visible=${result.visible}，labels=${JSON.stringify(result.labels)}` };
    });

    // ---- 14. 帮助弹窗（? / 入口 + Escape） --------------------------------
    await check("帮助弹窗打开（? 或入口）且 Escape 关闭", "feature", async () => {
      let trigger = "none";
      const entry = await page.evaluate(`(() => {
        document.getElementById('account-trigger').click();
        const hit = window.__smoke.visibleFind(/快捷键|帮助|shortcut|help/i);
        if (hit) { hit.click(); return { clicked: true, label: window.__smoke.label(hit).slice(0, 40) }; }
        return { clicked: false };
      })()`);
      if (entry.clicked) trigger = "click:" + entry.label;
      await sleep(350);
      let state = await page.evaluate("window.__smoke.dialogState()");
      if (!state.open) {
        await page.evaluate("window.__smoke.dispatchKey('?', { shiftKey: true, keyCode: 191 }); true");
        await sleep(350);
        trigger = trigger === "none" ? "key:?" : trigger + "+key:?";
        state = await page.evaluate("window.__smoke.dialogState()");
      }
      if (state.open) await page.screenshot("04-help");
      let closed = false;
      if (state.open) {
        await page.evaluate("window.__smoke.dispatchKey('Escape', { keyCode: 27 }); true");
        await sleep(350);
        const after = await page.evaluate("window.__smoke.dialogState()");
        closed = !after.open;
      }
      return {
        ok: Boolean(state.open && closed),
        evidence: `trigger=${trigger}，open=${state.open}，kind=${state.kind}，closedByEscape=${closed}，text=${(state.text || "").slice(0, 100)}`,
      };
    });

    // ---- 15. 草稿持久化（reload 后恢复） ----------------------------------
    await check("草稿 localStorage 持久化（reload 后恢复）", "feature", async () => {
      await page.evaluate(`(() => { const el = document.getElementById('prompt'); el.value = ${JSON.stringify(DRAFT_TEXT)}; el.dispatchEvent(new Event('input', { bubbles: true })); return true; })()`);
      await sleep(600);
      await page.reload();
      const restored = await page.waitFor(
        "刷新后草稿恢复",
        `(() => { const el = document.getElementById('prompt'); return el ? el.value : ''; })()`,
        6000,
      );
      return { ok: String(restored || "").includes(DRAFT_TEXT), evidence: `刷新后 #prompt="${String(restored || "").slice(0, 60)}"（期望含「${DRAFT_TEXT}」）` };
    });
    await page.evaluate("window.__smoke.clearPrompt()");
    await page.waitFor("首页渲染完成", `!!document.querySelector('#task-list')`, 8000);
    await sleep(400);
    await page.screenshot("02-home");

    await check("头像设置入口、分类与关闭", "feature", async () => {
      const result = await page.evaluate(`(async () => {
        document.getElementById('account-trigger').click();
        await openSettings();
        const open = document.getElementById('settings-dialog').matches(':modal');
        const menuClosed = !document.getElementById('account-menu').matches(':popover-open');
        document.getElementById('settings-general-tab').focus();
        window.__smoke.dispatchKey('ArrowDown');
        const account = !document.getElementById('settings-account').hidden
          && document.activeElement.id === 'settings-account-tab';
        window.__smoke.dispatchKey('ArrowUp');
        window.__smoke.dispatchKey('k', { ctrlKey: true });
        return { open, menuClosed, account, searchClosed: !document.getElementById('task-search-dialog').open };
      })()`);
      await sleep(280);
      await page.screenshot("08-settings-general");
      await cdp.send("Input.dispatchKeyEvent", { type: "keyDown", key: "Escape", code: "Escape", windowsVirtualKeyCode: 27 });
      await cdp.send("Input.dispatchKeyEvent", { type: "keyUp", key: "Escape", code: "Escape", windowsVirtualKeyCode: 27 });
      await page.waitFor("Esc 关闭设置", `!document.getElementById('settings-dialog').open`);
      return { ok: Object.values(result).every(Boolean), evidence: JSON.stringify(result) };
    });

    await check("用户名编辑弹窗、保存与刷新", "feature", async () => {
      // Seed only the disposable test database to represent an older release.
      const profile = await api('/api/me');
      const { DatabaseSync } = await import('node:sqlite');
      const legacyDB = new DatabaseSync(path.join(app.appRoot, 'data', 'mika.sqlite'));
      legacyDB.prepare("UPDATE users SET username = ?, updated_at = '2000-01-01T00:00:00Z' WHERE id = ?").run('海棠 🌸', profile.data.id);
      legacyDB.close();
      await page.reload();
      await page.waitFor("旧中文用户名展示", `document.getElementById('account-email').textContent === '海棠 🌸' && document.getElementById('app').getAttribute('aria-busy') === 'false'`);
      const legacyValid = await page.evaluate(`(async () => {
        document.getElementById('account-trigger').click();
        await openSettings();
        document.getElementById('settings-account-tab').click();
        document.getElementById('settings-profile-edit').click();
        document.getElementById('settings-username').dispatchEvent(new Event('input'));
        const valid = document.getElementById('settings-username').getAttribute('aria-invalid') === 'false';
        document.getElementById('settings-profile-form').requestSubmit();
        return valid;
      })()`);
      await page.waitFor("旧用户名原样保存", `!document.getElementById('settings-profile-dialog').open && document.getElementById('settings-account-name').textContent === '海棠 🌸'`);
      const checkDB = new DatabaseSync(path.join(app.appRoot, 'data', 'mika.sqlite'));
      const legacyKept = legacyValid && checkDB.prepare('SELECT updated_at FROM users WHERE id = ?').get(profile.data.id).updated_at === '2000-01-01T00:00:00Z';
      checkDB.close();
      await page.evaluate(`document.getElementById('settings-dialog').close(); true`);
      await page.waitFor("旧用户名设置关闭", `!document.getElementById('settings-dialog').open`);
      const result = await page.evaluate(`(async () => {
        document.getElementById('account-trigger').click();
        await openSettings();
        document.getElementById('settings-account-tab').click();
        const initiallyClosed = !document.getElementById('settings-profile-dialog').open;
        const oldName = document.getElementById('settings-account-name').textContent;
        document.getElementById('settings-profile-edit').click();
        const modal = document.getElementById('settings-profile-dialog').matches(':modal');
        document.getElementById('settings-username').value = '取消的名字';
        document.getElementById('settings-profile-cancel').click();
        const cancelled = document.getElementById('settings-account-name').textContent === oldName;
        document.getElementById('settings-profile-edit').click();
        const reset = document.getElementById('settings-username').value === oldName;
        document.getElementById('settings-username').value = 'a'.repeat(33);
        document.getElementById('settings-profile-form').requestSubmit();
        const invalid = document.getElementById('settings-profile-status').textContent.includes('1–32');
        const compliance = ['新名字', 'Alice中文', '𠮷', '㍿', 'ＡＤＭＩＮ123', '𝒶𝒹𝓂𝒾𝓃', 'adm1n', 'mіkа', 'admin张三', '裸-聊123', '色1情', 'sh1t', '海' + String.fromCodePoint(0x200b) + '棠'].every(value => {
          const input = document.getElementById('settings-username');
          input.value = value;
          input.dispatchEvent(new Event('input'));
          const immediate = input.getAttribute('aria-invalid') === 'true' && !!document.getElementById('settings-profile-status').textContent;
          document.getElementById('settings-profile-form').requestSubmit();
          return immediate && document.getElementById('settings-profile-dialog').open && !input.disabled;
        });
        document.getElementById('settings-username').value = 'Alice 🌸';
        document.getElementById('settings-username').dispatchEvent(new Event('input'));
        const cleared = document.getElementById('settings-username').getAttribute('aria-invalid') === 'false' && !document.getElementById('settings-profile-status').textContent;
        return { initiallyClosed, modal, cancelled, reset, invalid, compliance, cleared };
      })()`);
      await sleep(280);
      await page.screenshot("09-settings-edit-name");
      await page.evaluate(`document.getElementById('settings-profile-form').requestSubmit(); true`);
      await page.waitFor("用户名保存", `!document.getElementById('settings-profile-dialog').open && document.getElementById('settings-account-name').textContent === 'Alice 🌸'`);
      const synced = await page.evaluate(`['account-email', 'account-menu-name'].every(id => document.getElementById(id).textContent === 'Alice 🌸')`);
      await sleep(220);
      await page.screenshot("10-settings-account");
      await page.reload();
      await page.waitFor("刷新后用户名保留", `document.getElementById('account-email').textContent === 'Alice 🌸' && document.getElementById('app').getAttribute('aria-busy') === 'false'`);
      return { ok: Object.values(result).every(Boolean) && legacyKept && synced, evidence: JSON.stringify({ ...result, legacyKept, synced, persisted: true }) };
    });

    await check("设置偏好持久化与发送快捷键", "feature", async () => {
      await page.evaluate(`(async () => {
        document.getElementById('account-trigger').click();
        await openSettings();
        document.getElementById('settings-enter').click();
        document.getElementById('settings-examples').click();
        document.getElementById('settings-back').click();
        return true;
      })()`);
      await page.reload();
      await page.waitFor("偏好刷新完成", `document.getElementById('app').getAttribute('aria-busy') === 'false'`);
      const result = await page.evaluate(`(async () => {
        const prompt = document.getElementById('prompt');
        prompt.value = '';
        function prevented(mods) {
          const event = new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true, ...mods });
          prompt.dispatchEvent(event);
          return event.defaultPrevented;
        }
        const enterNewline = !prevented({});
        const ctrlSend = prevented({ ctrlKey: true });
        const metaSend = prevented({ metaKey: true });
        const imeSafe = !prevented({ ctrlKey: true, isComposing: true });
        const hidden = document.getElementById('home-examples').hidden;
        document.getElementById('account-trigger').click();
        await openSettings();
        const persisted = !document.getElementById('settings-enter').checked && !document.getElementById('settings-examples').checked;
        document.getElementById('settings-enter').click();
        document.getElementById('settings-examples').click();
        document.getElementById('settings-back').click();
        return { enterNewline, ctrlSend, metaSend, imeSafe, hidden, persisted, restored: !document.getElementById('home-examples').hidden };
      })()`);
      return { ok: Object.values(result).every(Boolean), evidence: JSON.stringify(result) };
    });

    await check("移动端设置与编辑弹窗", "feature", async () => {
      try {
        await cdp.send("Emulation.setDeviceMetricsOverride", { width: 390, height: 844, deviceScaleFactor: 1, mobile: true });
        await page.waitFor("移动端侧栏", `document.getElementById('sidebar').parentElement.id === 'sidebar-drawer'`);
        const result = await page.evaluate(`(async () => {
          document.getElementById('sidebar-toggle').click();
          document.getElementById('account-trigger').click();
          await openSettings();
          const rect = document.getElementById('settings-dialog').getBoundingClientRect();
          const fits = rect.left >= 0 && rect.right <= innerWidth && rect.top >= 0 && rect.bottom <= innerHeight;
          const drawerClosed = !document.getElementById('sidebar-drawer').open;
          document.getElementById('settings-account-tab').click();
          document.getElementById('settings-profile-edit').click();
          const editor = document.getElementById('settings-profile-dialog').getBoundingClientRect();
          return { fits, drawerClosed, editorFits: editor.left >= 0 && editor.right <= innerWidth, editorOpen: document.getElementById('settings-profile-dialog').matches(':modal') };
        })()`);
        await sleep(280);
        await page.screenshot("11-settings-mobile-edit");
        await page.evaluate(`document.getElementById('settings-profile-cancel').click(); true`);
        await sleep(220);
        await page.screenshot("12-settings-mobile");
        await cdp.send("Input.dispatchKeyEvent", { type: "keyDown", key: "Escape", code: "Escape", windowsVirtualKeyCode: 27 });
        await cdp.send("Input.dispatchKeyEvent", { type: "keyUp", key: "Escape", code: "Escape", windowsVirtualKeyCode: 27 });
        await page.waitFor("手机关闭设置后恢复焦点", `!document.getElementById('settings-dialog').open && document.activeElement.id === 'sidebar-toggle'`);
        return { ok: Object.values(result).every(Boolean), evidence: JSON.stringify(result) };
      } finally {
        await page.evaluate(`document.getElementById('settings-profile-dialog').close(); document.getElementById('settings-dialog').close(); true`);
        await cdp.send("Emulation.setDeviceMetricsOverride", { width: 1440, height: 960, deviceScaleFactor: 1, mobile: false });
      }
    });

    await check("设置弹窗进出场动画与减少动态效果", "feature", async () => {
      const results = await page.evaluate(`(async () => {
        const results = [];
        for (const id of ['settings-dialog', 'settings-profile-dialog', 'settings-password-dialog', 'password-security-dialog', 'logout-dialog']) {
          const dialog = document.getElementById(id);
          // Commit the closed style before each entry and allow two frames for
          // native dialog transitions to start.
          await new Promise(resolve => setTimeout(resolve, 280));
          dialog.showModal();
          await new Promise(requestAnimationFrame);
          await new Promise(requestAnimationFrame);
          const entry = dialog.getAnimations().some(animation => animation.playState === 'running');
          await new Promise(resolve => setTimeout(resolve, 280));
          dialog.close();
          await new Promise(requestAnimationFrame);
          await new Promise(requestAnimationFrame);
          const exit = dialog.getAnimations().some(animation => animation.playState === 'running')
            && dialog.getClientRects().length > 0 && !dialog.open;
          await new Promise(resolve => setTimeout(resolve, 220));
          results.push({ id, entry, exit, removed: dialog.getClientRects().length === 0 });
        }
        return results;
      })()`);
      await cdp.send("Emulation.setEmulatedMedia", { features: [{ name: "prefers-reduced-motion", value: "reduce" }] });
      let reduced;
      try {
        reduced = await page.evaluate(`(() => {
          const dialog = document.getElementById('settings-dialog');
          dialog.showModal();
          const duration = getComputedStyle(dialog).transitionDuration;
          dialog.close();
          return duration === '0s';
        })()`);
      } finally {
        await cdp.send("Emulation.setEmulatedMedia", { features: [] });
      }
      return { ok: results.every(result => result.entry && result.exit && result.removed) && reduced, evidence: JSON.stringify({ results, reduced }) };
    });

    await check("修改密码校验、保存与重新登录", "feature", async () => {
      await page.evaluate(`(async () => {
        document.getElementById('account-trigger').click();
        await openSettings();
        document.getElementById('settings-account-tab').click();
        document.getElementById('settings-password-edit').click();
        return true;
      })()`);
      const client = await page.evaluate(`(() => {
        const current = document.getElementById('settings-password-current');
        const next = document.getElementById('settings-password-new');
        const confirm = document.getElementById('settings-password-confirm');
        const form = document.getElementById('settings-password-form');
        const status = document.getElementById('settings-password-status');
        current.value = 'smoke-test-pass-123';
        next.value = confirm.value = '12345678';
        form.requestSubmit();
        const digitsOnly = status.textContent.includes('英文字母和数字');
        next.value = confirm.value = 'abcdefgh';
        form.requestSubmit();
        const lettersOnly = status.textContent.includes('英文字母和数字');
        next.value = confirm.value = 'abc123';
        form.requestSubmit();
        const short = status.textContent.includes('至少 8');
        next.value = 'Changed-pass-456';
        confirm.value = 'Different-pass-789';
        form.requestSubmit();
        const mismatch = status.textContent.includes('不一致');
        current.value = 'wrong-password';
        confirm.value = next.value;
        form.requestSubmit();
        return { digitsOnly, lettersOnly, short, mismatch };
      })()`);
      await page.waitFor("原密码错误提示", `document.getElementById('settings-password-status').textContent.includes('原密码不正确') && !document.getElementById('settings-password-save').disabled`);
      // This test deliberately sends one wrong current password. Its handled
      // 400 response is expected; retain all other browser network errors.
      const expectedError = cdpState.logErrors.findIndex(entry => entry.source === 'network'
        && entry.url === base + '/api/me/password' && entry.text.includes('400 (Bad Request)'));
      if (expectedError >= 0) cdpState.logErrors.splice(expectedError, 1);
      const kept = await page.evaluate(`document.getElementById('settings-password-dialog').open`);
      await cdp.send("Emulation.setDeviceMetricsOverride", { width: 390, height: 844, deviceScaleFactor: 1, mobile: true });
      await sleep(300);
      const mobile = await page.evaluate(`(() => {
        const dialog = document.getElementById('settings-password-dialog');
        const rect = dialog.getBoundingClientRect();
        return rect.left >= 0 && rect.right <= innerWidth && rect.top >= 0 && rect.bottom <= innerHeight;
      })()`);
      await page.screenshot("13-settings-password-mobile");
      await cdp.send("Emulation.setDeviceMetricsOverride", { width: 1440, height: 960, deviceScaleFactor: 1, mobile: false });
      await page.evaluate(`(() => {
        document.getElementById('settings-password-current').value = 'smoke-test-pass-123';
        document.getElementById('settings-password-current').dispatchEvent(new Event('input', { bubbles: true }));
        return true;
      })()`);
      await sleep(280);
      await page.screenshot("14-settings-password");
      await page.evaluate(`document.getElementById('settings-password-form').requestSubmit(); true`);
      await page.waitFor("密码保存成功", `!document.getElementById('settings-password-dialog').open && document.getElementById('settings-account-status').textContent.includes('密码已修改')`);
      const cleared = await page.evaluate(`['current', 'new', 'confirm'].every(key => document.getElementById('settings-password-' + key).value === '')`);
      // The current browser stays authenticated after a password change.
      await page.reload();
      await page.waitFor("修改密码后仍然登录", `document.getElementById('app').getAttribute('aria-busy') === 'false' && document.getElementById('account-email').textContent === 'Alice 🌸'`);
      const profile = await api('/api/me');
      const statuses = [];
      for (const password of ['smoke-test-pass-123', 'Changed-pass-456']) {
        const login = await fetch(base + '/login', {
          method: 'POST',
          headers: { 'Content-Type': 'application/x-www-form-urlencoded' },
          body: new URLSearchParams({ email: profile.data.email, password }).toString(),
          redirect: 'manual',
        });
        statuses.push(login.status);
        // Remove the extra test session without affecting the browser session.
        const cookie = login.headers.getSetCookie().map(value => value.split(';')[0]).find(value => value.startsWith('mika-session='));
        if (cookie) await fetch(base + '/logout', { method: 'POST', headers: { Cookie: cookie }, redirect: 'manual' });
      }
      await page.evaluate(`(async () => {
        document.getElementById('account-trigger').click();
        await openSettings();
        document.getElementById('settings-account-tab').click();
        document.getElementById('settings-password-edit').click();
        document.getElementById('settings-password-current').value = 'Changed-pass-456';
        document.getElementById('settings-password-cancel').click();
        document.getElementById('settings-dialog').close();
        return true;
      })()`);
      const cancelled = await page.waitFor("取消后清除密码", `document.getElementById('settings-password-current').value === ''`);
      await sleep(240);
      return { ok: Object.values(client).every(Boolean) && kept && mobile && cleared && cancelled && statuses[0] === 401 && statuses[1] === 303,
        evidence: JSON.stringify({ ...client, wrongCurrentHandled: kept, mobile, cleared, cancelled, oldLogin: statuses[0], newLogin: statuses[1] }) };
    });

    await check("旧密码登录安全提醒、跳过与前往修改", "feature", async () => {
      // Seed a legacy credential only inside this run's isolated database.
      const { DatabaseSync } = await import('node:sqlite');
      const legacy = await registerUser(base);
      const legacyDB = new DatabaseSync(path.join(app.appRoot, 'data', 'mika.sqlite'));
      legacyDB.exec('PRAGMA busy_timeout=5000');
      legacyDB.prepare('UPDATE users SET password_hash = ? WHERE email = ?')
        .run('$2a$10$sVw1EGtGb4b4iU8EDA.Hg.PD1dSx56zCSeCUYRHlCNGH9fUg4Lw82', legacy.email);
      legacyDB.close();
      async function loginLegacy(password) {
        const response = await fetch(base + '/login', {
          method: 'POST', headers: { 'Content-Type': 'application/x-www-form-urlencoded' },
          body: new URLSearchParams({ email: legacy.email, password }).toString(), redirect: 'manual',
        });
        const cookie = response.headers.getSetCookie().map(value => value.split(';')[0])
          .find(value => value.startsWith('mika-session='));
        if (response.status !== 303 || !cookie) throw new Error('旧账号登录失败');
        await cdp.send('Network.setCookie', { name: 'mika-session', value: cookie.slice('mika-session='.length), url: base + '/', path: '/', httpOnly: true, secure: false, sameSite: 'Lax' });
        await page.navigate(base + '/');
      }
      try {
        await loginLegacy('legacy-password');
        await page.waitFor('首页安全提醒', `document.getElementById('password-security-dialog').matches(':modal') && document.getElementById('app').getAttribute('aria-busy') === 'false'`);
        await sleep(280);
        await page.screenshot('15-password-security-reminder');
        // Real pointer and keyboard events exercise native dialog dismissal.
        for (const type of ['mousePressed', 'mouseReleased']) {
          await cdp.send('Input.dispatchMouseEvent', { type, x: 12, y: 12, button: 'left', clickCount: 1 });
        }
        const backdropBlocked = await page.evaluate(`document.getElementById('password-security-dialog').open`);
        await cdp.send('Input.dispatchKeyEvent', { type: 'keyDown', key: 'Escape', code: 'Escape', windowsVirtualKeyCode: 27 });
        await cdp.send('Input.dispatchKeyEvent', { type: 'keyUp', key: 'Escape', code: 'Escape', windowsVirtualKeyCode: 27 });
        const escapeBlocked = await page.evaluate(`document.getElementById('password-security-dialog').open`);
        await page.evaluate(`document.getElementById('password-security-skip').click(); true`);
        await page.waitFor('显式跳过提醒', `!document.getElementById('password-security-dialog').open`);
        await page.reload();
        await page.waitFor('跳过后刷新首页', `document.getElementById('app').getAttribute('aria-busy') === 'false'`);
        const refreshed = await page.evaluate(`document.getElementById('password-security-dialog').open`);
        await page.evaluate(`document.getElementById('password-security-skip').click(); true`);
        await page.waitFor('跳过当前弹窗', `!document.getElementById('password-security-dialog').open`);
        await page.evaluate(`document.getElementById('new-task').click(); true`);
        await page.waitFor('重新进入首页再次提醒', `document.getElementById('password-security-dialog').open`);
        const reentered = true;
        await page.evaluate(`document.getElementById('password-security-change').click(); true`);
        await page.waitFor('首次加载修改密码表单', `document.getElementById('settings-password-dialog')?.open`);
        await page.evaluate(`document.getElementById('settings-password-cancel').click(); true`);
        await page.waitFor('取消修改密码', `!document.getElementById('settings-password-dialog').open`);
        await page.evaluate(`document.getElementById('settings-back').click(); true`);
        await page.waitFor('设置返回首页再次提醒', `document.getElementById('password-security-dialog').open`);
        const settingsReturn = true;
        await loginLegacy('legacy-password');
        await page.waitFor('再次登录仍提醒', `document.getElementById('password-security-dialog').open`);
        await cdp.send('Emulation.setDeviceMetricsOverride', { width: 390, height: 844, deviceScaleFactor: 1, mobile: true });
        await sleep(280);
        const mobile = await page.evaluate(`(() => { const r = document.getElementById('password-security-dialog').getBoundingClientRect(); return r.left >= 0 && r.right <= innerWidth && r.top >= 0 && r.bottom <= innerHeight; })()`);
        await page.screenshot('16-password-security-mobile');
        await page.evaluate(`document.getElementById('password-security-change').click(); true`);
        const destination = await page.waitFor('设置密码表单加载', `document.getElementById('settings-password-dialog')?.matches(':modal') && !document.getElementById('settings-account').hidden && !document.getElementById('password-security-dialog').open`);
        await page.evaluate(`(() => {
          document.getElementById('settings-password-current').value = 'legacy-password';
          document.getElementById('settings-password-new').value = 'Upgrade123';
          document.getElementById('settings-password-confirm').value = 'Upgrade123';
          document.getElementById('settings-password-form').requestSubmit();
          return true;
        })()`);
        await page.waitFor('旧密码升级成功', `!document.getElementById('settings-password-dialog').open && document.getElementById('settings-account-status').textContent.includes('密码已修改')`);
        await page.reload();
        await page.waitFor('升级后刷新首页', `document.getElementById('app').getAttribute('aria-busy') === 'false'`);
        const upgraded = await page.evaluate(`!document.getElementById('password-security-dialog').open`);
        await loginLegacy('Upgrade123');
        await page.waitFor('新密码登录首页', `document.getElementById('app').getAttribute('aria-busy') === 'false'`);
        const strongLogin = await page.evaluate(`!document.getElementById('password-security-dialog').open`);
        const result = { backdropBlocked, escapeBlocked, refreshed, reentered, settingsReturn, mobile, destination, upgraded, strongLogin };
        return { ok: Object.values(result).every(Boolean), evidence: JSON.stringify(result) };
      } finally {
        await cdp.send('Emulation.setDeviceMetricsOverride', { width: 1440, height: 960, deviceScaleFactor: 1, mobile: false });
        await cdp.send('Network.setCookie', { name: 'mika-session', value: sessionCookie, url: base + '/', path: '/', httpOnly: true, secure: false, sameSite: 'Lax' });
        await page.navigate(base + '/');
        await page.waitFor('恢复原测试账号', `document.getElementById('app').getAttribute('aria-busy') === 'false'`);
      }
    });

    // ---- 16. 打开任务页 --------------------------------------------------
    await check("点击任务项打开任务页", "core", async () => {
      const clicked = await page.evaluate(`(() => {
        const tasks = Array.prototype.slice.call(document.querySelectorAll('#task-list .task'));
        const el = tasks.find(function (task) { return (task.querySelector('.task-title') || task).textContent.trim() === ${JSON.stringify(TASK_TITLE_RENAMED)}; }) || tasks[0];
        if (!el) return { ok: false, count: tasks.length };
        el.click();
        return { ok: true, count: tasks.length };
      })()`);
      if (!clicked.ok) return { ok: false, evidence: `任务列表项=${clicked.count}` };
      const state = await page.waitFor(
        "任务页渲染（标题 + 对话）",
        `(() => {
          const title = document.getElementById('title');
          const transcript = document.getElementById('transcript');
          const text = transcript ? (transcript.innerText || '') : '';
          const state = {
            title: (title && title.textContent || '').trim(),
            hasUser: text.includes(${JSON.stringify(USER_TEXT)}),
            hasMark: text.includes(${JSON.stringify(ASSIST_MARK)}),
            topbar: !document.getElementById('topbar').hidden
          };
          return state.topbar && state.hasUser && state.hasMark ? state : null;
        })()`,
        12000,
      );
      return { ok: state.topbar && state.title === TASK_TITLE_RENAMED && state.hasUser && state.hasMark, evidence: JSON.stringify(state).slice(0, 300) };
    });

    await check("任务对话渲染（用户/助手/错误/代码块/工具）", "core", async () => {
      const result = await page.evaluate(`(() => {
        const transcript = document.getElementById('transcript');
        const text = transcript ? (transcript.innerText || '') : '';
        return {
          hasUser: text.includes(${JSON.stringify(USER_TEXT)}),
          hasMark: text.includes(${JSON.stringify(ASSIST_MARK)}),
          hasError: text.includes(${JSON.stringify(ERROR_TEXT)}),
          hasCode: !!transcript.querySelector('pre'),
          hasTool: /bash|工具|执行|终端/i.test(text),
          chars: text.length
        };
      })()`);
      await page.screenshot("03-task");
      return { ok: result.hasUser && result.hasMark && result.hasError && result.hasCode, evidence: JSON.stringify(result) };
    });

    await check("文件面板展示已导入文件（原功能）", "core", async () => {
      await page.evaluate("(() => { const btn = document.getElementById('computer-toggle'); if (btn) btn.click(); return true; })()");
      await sleep(400);
      await page.evaluate("(() => { const btn = document.getElementById('tab-files'); if (btn) btn.click(); return true; })()");
      await sleep(700);
      const result = await page.evaluate(`(() => {
        const files = document.getElementById('files');
        const text = files ? (files.innerText || '') : '';
        return { text: text.slice(0, 300), found: text.includes(${JSON.stringify(UPLOAD_NAME)}) };
      })()`);
      return { ok: result.found, evidence: `#files 内容="${result.text.replace(/\n/g, " | ").slice(0, 220)}"` };
    });

    await check("回放条与移动端关键 DOM（原功能）", "core", async () => {
      const result = await page.evaluate(`(() => {
        const range = document.getElementById('play-range');
        const drawer = document.getElementById('sidebar-drawer');
        const model = document.getElementById('model');
        return {
          rangeMax: range ? Number(range.max) : -1,
          playBtn: !!document.getElementById('play-toggle'),
          mobileDrawer: !!drawer && document.getElementById('sidebar-toggle')?.getAttribute('aria-controls') === drawer.id,
          modelOptions: model ? model.options.length : 0,
          taskSearch: !!document.getElementById('task-search')
        };
      })()`);
      await page.screenshot("05-task-files");
      // fixture 固定 2 个工具步骤；renderPlayback 的 range.max = Math.max(0, steps.length-1) = 1。
      const playbackOk = result.rangeMax === 1;
      return {
        ok: playbackOk && result.playBtn && result.mobileDrawer && result.modelOptions >= 2 && result.taskSearch,
        evidence: `${JSON.stringify(result)}（2 个工具步骤时 range.max 期望=1）`,
      };
    });

    // ---- 17. 会话内搜索 Ctrl/Cmd+F（功能） -------------------------------
    await check("会话内搜索 Ctrl+F（计数>0 + CSS.highlights）", "feature", async () => {
      await page.evaluate("(() => { if (document.activeElement && document.activeElement.blur) document.activeElement.blur(); window.__smoke.dispatchKey('f', { ctrlKey: true }); return true; })()");
      await sleep(400);
      const searchInput = await page.evaluate(`(() => {
        const known = { prompt: 1, 'task-search': 1, 'task-search-mobile': 1, 'title-input': 1, model: 1, 'file-input': 1, email: 1, password: 1 };
        const inputs = Array.prototype.slice.call(document.querySelectorAll('input')).filter(function (el) { return window.__smoke.visible(el) && !known[el.id]; });
        const hit = inputs.find(function (el) { return /search|text|find/i.test(el.type) || /搜索|查找|search|内容/i.test((el.placeholder || '') + ' ' + (el.getAttribute('aria-label') || '')); });
        return {
          found: !!hit,
          id: hit ? hit.id : '',
          placeholder: hit ? ((hit.placeholder || '') + ' ' + (hit.getAttribute('aria-label') || '')).trim() : '',
          candidates: inputs.map(function (el) { return (el.id || el.type) + ':' + (el.placeholder || ''); })
        };
      })()`);
      if (!searchInput.found) return { ok: false, evidence: `Ctrl+F 后未出现会话搜索输入；候选=${JSON.stringify(searchInput.candidates).slice(0, 250)}` };
      const typed = await page.evaluate(`(() => {
        const known = { prompt: 1, 'task-search': 1, 'task-search-mobile': 1, 'title-input': 1, model: 1, 'file-input': 1 };
        const inputs = Array.prototype.slice.call(document.querySelectorAll('input')).filter(function (el) { return window.__smoke.visible(el) && !known[el.id]; });
        const hit = inputs.find(function (el) { return /search|text|find/i.test(el.type) || /搜索|查找|search|内容/i.test((el.placeholder || '') + ' ' + (el.getAttribute('aria-label') || '')); });
        if (!hit) return { ok: false };
        hit.focus();
        hit.value = ${JSON.stringify(SEARCH_TERM)};
        hit.dispatchEvent(new Event('input', { bubbles: true }));
        return { ok: true };
      })()`);
      await sleep(600);
      const state = await page.evaluate(`(() => {
        const vis = window.__smoke.visible;
        const countSelectors = ['#search-count', '#chat-search-count', '.search-count', '[data-search-count]', '.find-count', '.match-count', '.search-results-count'];
        let countText = '';
        for (const selector of countSelectors) {
          const node = document.querySelector(selector);
          if (node && vis(node)) { countText = (node.textContent || '').trim(); break; }
        }
        if (!countText) {
          const scope = document.querySelector('#transcript') ? document.getElementById('transcript').parentElement.parentElement : document;
          const nodes = Array.prototype.slice.call(scope.querySelectorAll('span, div, small, output')).filter(function (el) { return vis(el) && /^[0-9]+(\\s*[\\/／]\\s*[0-9]+)?$/.test((el.textContent || '').trim()); });
          countText = nodes.length ? (nodes[0].textContent || '').trim() : '';
        }
        const match = countText.match(/[0-9]+/);
        const highlightsSize = (window.CSS && CSS.highlights && typeof CSS.highlights.size === 'number') ? CSS.highlights.size : -1;
        const marks = document.querySelectorAll('mark, .search-hit, .search-match, .highlight').length;
        return {
          countText: countText,
          count: match ? Number(match[0]) : 0,
          highlightsSize: highlightsSize,
          marks: marks,
          supportsHighlights: Boolean(window.CSS && 'highlights' in CSS),
          value: (document.activeElement && document.activeElement.value) || ''
        };
      })()`);
      await page.screenshot("06-search");
      const highlightOk = state.highlightsSize > 0 || state.marks > 0;
      if (!state.supportsHighlights && state.count > 0) {
        return { ok: true, degraded: true, evidence: `CSS.highlights 不支持，降级为计数校验：countText=${state.countText}，marks=${state.marks}` };
      }
      return {
        ok: typed.ok && state.count > 0 && highlightOk,
        evidence: `input="${searchInput.placeholder}"，countText=${state.countText}，count=${state.count}，CSS.highlights.size=${state.highlightsSize}，marks=${state.marks}`,
      };
    });
    await page.evaluate("window.__smoke.dispatchKey('Escape', { keyCode: 27 }); true");

    // ---- 18. 导出 Markdown（功能） --------------------------------------
    await check("导出对话为 Markdown（Blob 内容含对话）", "feature", async () => {
      await page.evaluate(`document.getElementById('conversation-more').click(); true`);
      await page.waitFor("更多会话操作已展开", `document.getElementById('conversation-menu').matches(':popover-open')`);
      await page.evaluate(`(() => {
        window.__mikaBlobs = window.__mikaBlobs || [];
        if (!window.__mikaBlobHook) {
          window.__mikaBlobHook = true;
          const original = URL.createObjectURL.bind(URL);
          URL.createObjectURL = function (blob) { try { window.__mikaBlobs.push(blob); } catch (err) {} return original(blob); };
        }
        return true;
      })()`);
      const clicked = await page.evaluate(`(() => {
        const hit = window.__smoke.visibleFind(/导出|export|markdown|\\.md/i);
        if (!hit) return { clicked: false, buttons: window.__smoke.all().map(function (el) { return window.__smoke.label(el).slice(0, 24); }).slice(0, 20) };
        hit.click();
        return { clicked: true, label: window.__smoke.label(hit).slice(0, 40) };
      })()`);
      if (!clicked.clicked) return { ok: false, evidence: "任务页未找到可见导出按钮；候选=" + JSON.stringify(clicked.buttons).slice(0, 300) };
      let count = 0;
      for (let i = 0; i < 20; i++) {
        await sleep(150);
        count = await page.evaluate("window.__mikaBlobs ? window.__mikaBlobs.length : 0");
        if (count > 0) break;
      }
      if (!count) return { ok: false, evidence: `点击「${clicked.label}」后 3 秒内未捕获 Blob（URL.createObjectURL 未被调用）` };
      const blob = await page.evaluate(`(async () => {
        const blob = window.__mikaBlobs[0];
        if (!blob) return { ok: false };
        const text = await blob.text();
        return {
          ok: true,
          size: text.length,
          type: blob.type,
          hasMark: text.includes(${JSON.stringify(ASSIST_MARK)}),
          hasUser: text.includes(${JSON.stringify(USER_TEXT)}),
          hasCode: text.includes('fmt.Println') || text.includes('\`\`\`'),
          sample: text.slice(0, 200)
        };
      })()`);
      return { ok: Boolean(blob && blob.ok && blob.size > 30 && blob.hasMark), evidence: `label=${clicked.label}，size=${blob && blob.size}，type=${blob && blob.type}，hasUser=${blob && blob.hasUser}，hasCode=${blob && blob.hasCode}，sample=${JSON.stringify((blob && blob.sample) || "").slice(0, 160)}` };
    });

    // ---- 19. 错误消息「继续执行」按钮（功能） ----------------------------
    await check("错误消息含「继续执行」按钮", "feature", async () => {
      const result = await page.evaluate(`(() => {
        const vis = window.__smoke.visible;
        const errors = Array.prototype.slice.call(document.querySelectorAll('#transcript .msg.error, #transcript article.error, #transcript .error'));
        const container = errors.find(function (el) { return (el.textContent || '').includes(${JSON.stringify(ERROR_TEXT)}); }) || errors[0] || document.getElementById('transcript');
        const buttons = Array.prototype.slice.call(container.querySelectorAll('button, a, [role="button"]')).filter(vis);
        const hit = buttons.find(function (el) { return /继续执行/.test((el.textContent || '') + ' ' + (el.getAttribute('aria-label') || '')); });
        return {
          found: !!hit,
          label: hit ? (hit.textContent || '').trim().slice(0, 30) : '',
          buttons: buttons.map(function (el) { return (el.textContent || '').trim().slice(0, 20); }),
          errors: errors.length
        };
      })()`);
      return { ok: result.found, evidence: `errors=${result.errors}，label=${result.label}，容器按钮=${JSON.stringify(result.buttons)}` };
    });

    // ---- 20. 打开任务后未读清除（功能） ----------------------------------
    await check("打开任务后未读标记清除", "feature", async () => {
      await page.navigate(base + "/");
      await page.waitFor("首页任务列表", `document.querySelectorAll('#task-list .task').length >= 1`, 10000);
      await sleep(500);
      const state = await page.evaluate(`(() => {
        const title = document.title;
        const tasks = Array.prototype.slice.call(document.querySelectorAll('#task-list .task'));
        const el = tasks.find(function (task) { return (task.querySelector('.task-title') || task).textContent.trim() === ${JSON.stringify(TASK_TITLE_RENAMED)}; }) || tasks[0];
        if (!el) return { found: false, title: title };
        const nodes = Array.prototype.slice.call(el.querySelectorAll('*'));
        const haystack = [el.outerHTML, Array.prototype.map.call(nodes, function (node) {
          return [node.className && node.className.toString ? node.className.toString() : '', node.getAttribute('aria-label') || '', node.getAttribute('title') || ''].join(' ');
        }).join(' ')].join(' ');
        return { found: true, marked: /unread|未读|未查看|unseen|is-new|task-new|新回复|有新回复|badge/i.test(haystack), title: title };
      })()`);
      const titleHasNumber = /\d/.test(state.title || "");
      return { ok: Boolean(state.found && !state.marked && !titleHasNumber), evidence: `marked=${state.marked}，title=${state.title}` };
    });

    await page.screenshot("07-home-after-read");

    // ---- 21. 通知能力信息 + 控制台 -------------------------------------------------
    await check("Notification API 可用性（信息，不强制弹窗）", "core", async () => {
      const info = await page.evaluate(`(() => ({
        available: typeof Notification !== 'undefined',
        permission: typeof Notification !== 'undefined' ? Notification.permission : 'n/a',
        secureContext: window.isSecureContext,
        serviceWorker: 'serviceWorker' in navigator
      }))()`);
      note(`Notification: ${JSON.stringify(info)}`);
      return { ok: true, evidence: JSON.stringify(info) };
    });

    // ---- 22. 截图落盘 ----------------------------------------------------
    await check("截图文件生成", "core", async () => {
      const missing = screenshots.filter((file) => !fs.existsSync(file) || fs.statSync(file).size < 500);
      return { ok: missing.length === 0 && screenshots.length >= 4, evidence: `${screenshots.length} 张：${screenshots.map((file) => path.basename(file)).join(", ")}${missing.length ? "；异常：" + missing.map((file) => path.basename(file)).join(",") : ""}` };
    });

    // ---- 23. 控制台/异常 ------------------------------------------------
    await check("无未捕获异常 / console.error", "core", async () => {
      const exceptions = cdpState.exceptions;
      const consoleErrors = cdpState.consoleErrors;
      const ignored = /ERR_ABORTED|favicon\.ico|net::ERR_/i;
      const logErrors = cdpState.logErrors.filter((entry) => !ignored.test(entry.text || "") && !ignored.test(entry.url || ""));
      const ok = exceptions.length === 0 && consoleErrors.length === 0 && logErrors.length === 0;
      return {
        ok,
        evidence: `exceptions=${exceptions.length}，console.error=${consoleErrors.length}，log.error=${logErrors.length}${ok ? "" : "；样例=" + JSON.stringify({ exceptions: exceptions.slice(0, 3), console: consoleErrors.slice(0, 3), log: logErrors.slice(0, 3) }).slice(0, 500)}`,
      };
    });

    } // end 浏览器断言套件（browserBlock.blocked 时跳过）
  } finally {
    // ---- 清理 -----------------------------------------------------------
    if (cdp) cdp.close();
    if (browser && browser.child) killTree(browser.child, "Chrome");
    // 删除测试任务：Docker 可用时创建任务会启动容器，遗留会一直占用资源。
    if (server && server.child && !server.child.killed && taskId && sessionCookie) {
      try {
        await fetch(`${base}/api/tasks/${taskId}`, {
          method: "DELETE",
          headers: { Cookie: `mika-session=${sessionCookie}` },
          signal: AbortSignal.timeout(10000),
        });
      } catch {
        /* 清理失败不影响测试结论 */
      }
    }
    if (server && server.child) killTree(server.child, "控制面");
    if (smtpMock) smtpMock.close();
    await sleep(600);
    if (browser && browser.profile) {
      for (let attempt = 0; attempt < 4; attempt++) {
        try {
          fs.rmSync(browser.profile, { recursive: true, force: true, maxRetries: 2 });
          break;
        } catch {
          await sleep(400);
        }
      }
    }
    if (!KEEP) {
      try {
        fs.rmSync(RUN_DIR, { recursive: true, force: true, maxRetries: 2 });
      } catch (err) {
        note(`临时目录清理失败（${err.message}），保留 ${RUN_DIR}`);
      }
    } else {
      note(`--keep：保留临时目录 ${RUN_DIR}`);
    }
  }

  // ---- 报告 -------------------------------------------------------------
  const { jsonFile, mdFile, summary } = writeReports({ base, browser, docker: dockerMode });
  console.log("");
  console.log("=== 摘要 ===");
  console.log(`合计 ${summary.total} 条断言：PASS ${summary.pass} / FAIL ${summary.fail} / SKIP ${summary.skip}（基线 FAIL ${summary.coreFail}，功能 FAIL ${summary.featureFail}），降级 ${summary.degraded}`);
  if (browserBlock.blocked) {
    console.log(`⚠ 浏览器断言未执行：${browserBlock.reason}`);
    console.log("   → 请在普通终端或 DSH「完全权限」下重跑 node scripts/browser-smoke.mjs");
  }
  const failures = checks.filter((check) => check.status === "FAIL");
  if (failures.length) {
    console.log("--- FAIL 列表 ---");
    for (const failure of failures) console.log(`[FAIL] ${failure.kind} ${failure.name} — ${String(failure.evidence || "").slice(0, 300)}`);
  }
  const degraded = checks.filter((check) => check.degraded);
  if (degraded.length) {
    console.log("--- 降级项 ---");
    for (const item of degraded) console.log(`[DEGRADED] ${item.name} — ${String(item.evidence || "").slice(0, 200)}`);
  }
  console.log(`报告: ${jsonFile}`);
  console.log(`报告: ${mdFile}`);
  console.log(`截图目录: ${artifacts.dir}`);
  const exitCode = browserBlock.blocked ? 2 : summary.fail > 0 ? 1 : 0;
  console.log(`退出码: ${exitCode}${exitCode === 2 ? "（2=环境受限，浏览器断言跳过）" : exitCode === 1 ? "（1=存在断言失败）" : "（0=全部通过）"}`);

  process.exitCode = exitCode;
}

main().catch((err) => {
  console.error("[fatal]", err && err.stack ? err.stack : err);
  process.exitCode = 1;
});
