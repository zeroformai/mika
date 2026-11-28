// Run: node scripts/test-usage.mjs
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import fs from "node:fs";
import http from "node:http";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const temp = fs.mkdtempSync(path.join(os.tmpdir(), "mika-usage-"));
const chrome = process.env.CHROME_PATH || [
  "C:/Program Files/Google/Chrome/Application/chrome.exe",
  "C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe",
].find(file => fs.existsSync(file));
assert.ok(chrome, "Chrome/Edge is required");
let rejectUsage = false;
let delayUsage = false;
let exhausted = false;
let superMika = false;
let reserved = 0;
let settledWeekly = 0;
let settledShort = 0;
let usageCalls = 0;
let activityCalls = 0;
let rejectActivity = false;
let emptyActivity = false;
let malformedActivity = false;
const activityDays = [];
for (let day = new Date("2025-12-01T00:00:00Z"); day <= new Date("2026-11-06T00:00:00Z"); day.setUTCDate(day.getUTCDate() + 1)) {
  const i = activityDays.length;
  const tokens = i > 300 ? (i % 5 === 0 ? 0 : (i % 7 + 1) * 1100) : i % 41 < 12 ? (i % 9 + 1) * 120 : 0;
  activityDays.push({ date: day.toISOString().slice(0, 10), tokens, requests: tokens ? 2 : 0, estimated_tokens: i === 308 ? tokens : 0 });
}
const sumDays = days => days.reduce((sum, day) => sum + day.tokens, 0);
const activityFixture = {
  server_now: "2026-11-06T12:00:00Z", timezone: "Asia/Singapore", start_date: "2025-12-01", end_date: "2026-11-06",
  today_tokens: activityDays.at(-1).tokens, week_tokens: sumDays(activityDays.filter(day => day.date >= "2026-11-02")),
  period_tokens: sumDays(activityDays), total_tokens: sumDays(activityDays) + 10000,
  total_requests: activityDays.reduce((sum, day) => sum + day.requests, 0) + 10,
  estimated_tokens: activityDays.reduce((sum, day) => sum + day.estimated_tokens, 0), days: activityDays,
};
const errors = [];
const server = http.createServer(async (req, res) => {
  const url = new URL(req.url, "http://localhost");
  if (url.pathname === "/api/usage/activity") {
    activityCalls++;
    res.setHeader("Content-Type", "application/json");
    assert.ok(url.searchParams.get("timezone"), "browser supplies its timezone");
    if (delayUsage) await new Promise(resolve => setTimeout(resolve, 300));
    if (rejectActivity) { res.writeHead(503).end(JSON.stringify({ error: "模拟活动服务暂不可用" })); return; }
    if (malformedActivity) { res.end(JSON.stringify({ ...activityFixture, days: [{ date: "2026-11-06", tokens: -1 }] })); return; }
    res.end(JSON.stringify(emptyActivity ? {
      ...activityFixture, today_tokens: 0, week_tokens: 0, period_tokens: 0, total_tokens: 0, estimated_tokens: 0,
      days: activityDays.map(day => ({ ...day, tokens: 0, requests: 0, estimated_tokens: 0 })),
    } : activityFixture));
    return;
  }
  if (url.pathname === "/api/usage") {
    usageCalls++;
    res.setHeader("Content-Type", "application/json");
    if (delayUsage) await new Promise(resolve => setTimeout(resolve, 300));
    if (rejectUsage) { res.writeHead(503).end(JSON.stringify({ error: "模拟用量服务暂不可用" })); return; }
    const now = new Date();
    const reset = new Date(+now + 6 * 86400_000 + 7 * 3600_000).toISOString();
    const windows = [
      { kind: "weekly", limit: 30_000_000, used: exhausted ? 30_000_000 : 20_000_000 + settledWeekly, reserved, remaining_percent: exhausted ? 0 : Math.floor((10_000_000 - settledWeekly) / 30_000_000 * 100), resets_at: reset },
      { kind: "five_hour", limit: 7_500_000, used: exhausted ? 7_500_000 : 3_750_000 + settledShort, reserved, remaining_percent: exhausted ? 0 : Math.floor((3_750_000 - settledShort) / 7_500_000 * 100), resets_at: new Date(+now + 39 * 60_000).toISOString() },
    ];
    if (superMika) {
      windows.pop();
      windows[0].limit *= 2;
      windows[0].remaining_percent = Math.floor(100 * (1 - windows[0].used / windows[0].limit));
    }
    res.end(JSON.stringify({ server_now: now.toISOString(), windows }));
    return;
  }
  if (url.pathname.startsWith("/api/")) {
    res.setHeader("Content-Type", "application/json");
    const data = url.pathname === "/api/me" ? { id: "usage-test", username: "Mika", email: "usage@example.com", supermika: superMika }
      : url.pathname === "/api/health" ? { docker: "ok", model: "configured" }
      : url.pathname === "/api/tasks" ? { tasks: [] } : {};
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
    const png = await cdp("Page.captureScreenshot", { format: "png" });
    fs.writeFileSync(path.join(temp, name + ".png"), Buffer.from(png.data, "base64"));
  };
  await cdp("Runtime.enable");
  await cdp("Emulation.setDeviceMetricsOverride", { width: 1280, height: 900, deviceScaleFactor: 1, mobile: false });
  await cdp("Page.navigate", { url: "http://127.0.0.1:" + server.address().port });
  await wait("document.getElementById('app')?.getAttribute('aria-busy') === 'false'");
  assert.ok(usageCalls >= 1, "usage is fetched on startup to guard new conversations");
  assert.equal(activityCalls, 0, "history stays lazy until usage is opened");
  await check("ordinary accounts do not see Ultra in the picker", "document.getElementById('model-option-ultra').hidden");
  delayUsage = true;
  await evaluate("openSettings('usage')");
  await check("loading state is explicit", "document.getElementById('usage-refresh').disabled && document.getElementById('usage-status').textContent.includes('加载')");
  await wait("!document.getElementById('usage-limits').hidden");
  await check("five-hour and weekly limits reflect API", `
    document.getElementById('usage-weekly-bar').value === 33 &&
    document.querySelectorAll('#usage-limits progress').length === 2 &&
    document.getElementById('usage-five-hour-bar').value === 50 &&
    document.getElementById('usage-five-hour-reset').textContent.includes('39分钟') &&
    document.getElementById('usage-description').textContent === 'Pro 使用当前账号的额度。Lite 不消耗额度。' &&
    document.getElementById('usage-weekly-reset').textContent.includes('6天7小时')`);
  await check("quota UI continues to hide raw allowance amounts", `!/(?:30M|20M|7[.]5M|30,?000,?000|20,?000,?000)/i.test(document.getElementById('usage-limits').textContent)
    && !document.querySelector('[id$="-amount"]')`);
  await wait("!document.getElementById('token-activity-content').hidden");
  await check("daily activity uses actual dates and token counts", `document.querySelectorAll('.token-activity-grid button').length === ${activityDays.length}
    && document.querySelectorAll('.token-activity-cell[data-level="4"]').length > 0
    && document.getElementById('token-today').textContent === ${JSON.stringify(activityFixture.today_tokens.toLocaleString("zh-CN"))}
    && document.getElementById('token-week').textContent === ${JSON.stringify(activityFixture.week_tokens.toLocaleString("zh-CN"))}
    && document.getElementById('token-total').textContent === ${JSON.stringify(activityFixture.total_tokens.toLocaleString("zh-CN"))}
    && document.getElementById('token-activity-note').textContent.includes('包含 Lite')`);
  await evaluate("document.querySelector('.token-activity-grid button[data-key=\"2026-11-06\"]').click()");
  await check("touch/click reveals day details", "document.getElementById('token-activity-detail').textContent.includes('2026-11-06') && document.getElementById('token-activity-detail').textContent.includes('次调用')");
  await evaluate(`document.querySelector('.token-activity-grid button[data-key=\"2026-11-06\"]').focus();
    document.activeElement.dispatchEvent(new KeyboardEvent('keydown', {key: 'ArrowLeft', bubbles: true}))`);
  await check("heatmap supports keyboard navigation across weeks", "document.activeElement.dataset.key === '2026-10-30'");
  await evaluate("document.getElementById('token-view-weekly').click()");
  await check("weekly totals and nested tabs work", `document.getElementById('token-view-weekly').getAttribute('aria-selected') === 'true'
    && document.getElementById('settings-usage-tab').getAttribute('aria-selected') === 'true'
    && !document.getElementById('settings-usage').hidden
    && document.querySelector('.token-activity-bars button:last-child').title.includes(${JSON.stringify(activityFixture.week_tokens.toLocaleString("zh-CN") + " Token")})`);
  await evaluate("document.getElementById('token-view-weekly').dispatchEvent(new KeyboardEvent('keydown', {key: 'ArrowRight', bubbles: true}))");
  await check("cumulative totals include earlier history", `document.activeElement.id === 'token-view-total'
    && document.querySelector('.token-activity-bars button:last-child').title.includes(${JSON.stringify("累计 " + activityFixture.total_tokens.toLocaleString("zh-CN") + " Token")})
    && document.querySelector('.token-activity-bars button').title.includes(${JSON.stringify("累计 " + (10000 + sumDays(activityDays.slice(0, 7))).toLocaleString("zh-CN"))})`);
  await evaluate("document.getElementById('token-view-daily').click(); document.getElementById('token-activity').scrollIntoView({block:'center'})");
  await screenshot("usage-desktop");
  rejectActivity = true;
  await evaluate("document.getElementById('usage-refresh').click()");
  await wait("!document.getElementById('token-activity-retry').hidden");
  await check("activity failure offers retry and leaves quota usable", "document.getElementById('token-activity-status').textContent.includes('模拟活动服务暂不可用') && document.getElementById('token-activity-content').hidden && !document.getElementById('usage-limits').hidden");
  rejectActivity = false;
  malformedActivity = true;
  await evaluate("document.getElementById('token-activity-retry').click()");
  await wait("document.getElementById('token-activity-status').textContent.includes('数据不完整')");
  malformedActivity = false;
  emptyActivity = true;
  await evaluate("document.getElementById('token-activity-retry').click()");
  await wait("!document.getElementById('token-activity-content').hidden");
  await check("empty account shows zeroes without fabricated activity", "document.getElementById('token-total').textContent === '0' && document.getElementById('token-activity-status').textContent.includes('暂无') && [...document.querySelectorAll('.token-activity-grid button')].every(cell => cell.dataset.level === '0')");
  emptyActivity = false;
  rejectUsage = true;
  await evaluate("document.getElementById('usage-refresh').click()");
  await wait("document.getElementById('usage-status').textContent.includes('模拟用量服务暂不可用')");
  await check("failed refresh hides stale progress and enables retry", "document.getElementById('usage-limits').hidden && !document.getElementById('usage-refresh').disabled");
  rejectUsage = false;
  await evaluate("document.getElementById('usage-refresh').click()");
  await wait("!document.getElementById('usage-limits').hidden");
  await check("retry restores usage", "document.getElementById('usage-status').textContent === ''");
  exhausted = true;
  await evaluate("document.getElementById('usage-refresh').click()");
  await wait("!document.getElementById('usage-refresh').disabled");
  await check("exhausted shared allowance renders zero", "document.getElementById('usage-weekly-bar').value === 0 && document.getElementById('usage-weekly-remaining').textContent === '剩余 0%' && document.getElementById('usage-five-hour-bar').value === 0");
  exhausted = false;
  await evaluate(`document.getElementById('settings-account-tab').click();
    document.getElementById('settings-connections-tab').dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true }))`);
  await check("usage participates in keyboard tab navigation", "document.activeElement.id === 'settings-usage-tab' && !document.getElementById('settings-usage').hidden && document.getElementById('settings-account').hidden");
  await wait("!document.getElementById('usage-refresh').disabled");
  reserved = 3_750_000;
  await evaluate("document.getElementById('usage-refresh').click()");
  await wait("!document.getElementById('usage-refresh').disabled");
  await check("active budgets keep settled percentages stable", "document.getElementById('usage-weekly-bar').value === 33 && document.getElementById('usage-five-hour-bar').value === 50 && document.getElementById('usage-status').textContent.includes('模型调用结束后更新')");
  await check("occupied quota blocks new tasks while showing an occupancy notice", "document.getElementById('new-task').disabled && document.getElementById('quota-notice-title').textContent.includes('暂时占用') && !document.getElementById('quota-notice-description').textContent.includes('重置')");
  reserved = 0;
  await evaluate("document.getElementById('usage-refresh').click()");
  await wait("!document.getElementById('usage-refresh').disabled");
  await check("unused budgets release without raising percentages", "document.getElementById('usage-weekly-bar').value === 33 && document.getElementById('usage-five-hour-bar').value === 50 && document.getElementById('usage-status').textContent === '' && !document.getElementById('new-task').disabled");
  settledWeekly = 3_000_000;
  settledShort = 750_000;
  await evaluate("document.getElementById('usage-refresh').click()");
  await wait("!document.getElementById('usage-refresh').disabled");
  await check("actual settlement decreases percentages", "document.getElementById('usage-weekly-bar').value === 23 && document.getElementById('usage-five-hour-bar').value === 40");
  for (const width of [390, 320]) {
    await cdp("Emulation.setDeviceMetricsOverride", { width, height: 844, deviceScaleFactor: 1, mobile: true });
    await check("mobile layout has no overflow at " + width, `(() => {
      const panel = document.getElementById('settings-usage');
      const card = document.getElementById('usage-limits').getBoundingClientRect();
      return document.documentElement.scrollWidth <= ${width} && panel.scrollWidth <= panel.clientWidth
        && card.left >= 0 && card.right <= ${width}
        && [...document.querySelectorAll('.settings-tab')].every(tab => tab.scrollWidth <= tab.clientWidth);
    })()`);
    await check("activity scrolls inside its card at " + width, `(() => {
      const scroll = document.getElementById('token-activity-scroll');
      const panel = document.getElementById('settings-usage');
      return scroll.scrollWidth > scroll.clientWidth && panel.scrollWidth <= panel.clientWidth
        && !document.getElementById('token-activity-content').hidden;
    })()`);
    await evaluate("document.getElementById('token-activity').scrollIntoView({block:'center'})");
    await screenshot("usage-mobile-" + width);
  }
  await evaluate("document.getElementById('settings-dialog').close()");
  await check("dialog closes normally", "!document.getElementById('settings-dialog').open");
  superMika = true;
  await cdp("Page.reload");
  await wait("document.getElementById('app')?.getAttribute('aria-busy') === 'false' && state.account?.supermika");
  await evaluate("document.getElementById('model-trigger').click()");
  await check("Ultra picker shows only the model name", "!document.getElementById('model-option-ultra').hidden && document.getElementById('model-option-ultra').textContent.trim() === 'Mika 1.0 Ultra' && !document.getElementById('model-option-ultra').hasAttribute('title')");
  await evaluate("document.getElementById('model-option-ultra').click()");
  await check("Ultra selection uses the requested model ID", "selectedModel() === 'gpt-6.2-sol' && document.getElementById('model-value').textContent === 'Ultra' && document.getElementById('model-option-ultra').getAttribute('aria-selected') === 'true' && readSavedModel() === 'gpt-6.2-sol'");
  await check("selected Ultra name uses a text gradient", "getComputedStyle(document.getElementById('model-value')).backgroundImage.includes('linear-gradient') && getComputedStyle(document.getElementById('model-value')).webkitTextFillColor === 'rgba(0, 0, 0, 0)'");
  await evaluate("document.getElementById('model-trigger').click()");
  await screenshot("ultra-selected");
  await evaluate("document.getElementById('model-option-pro').click()");
  await check("switching to Pro restores normal text", "document.getElementById('model-value').textContent === 'Pro' && getComputedStyle(document.getElementById('model-value')).backgroundImage === 'none'");
  await evaluate("openSettings('usage')");
  await wait("state.usage?.windows.length === 1 && document.getElementById('usage-refresh')?.disabled === false");
  await check("SuperMika usage only shows the doubled weekly allowance", `state.usage.windows[0].limit === 60000000
    && document.getElementById('usage-five-hour-bar').closest('.usage-window').hidden
    && document.getElementById('usage-weekly-bar').value === 61`);
  assert.deepEqual(errors, [], "no uncaught frontend errors");
  console.log("PASS no uncaught frontend errors");
  console.log("Screenshots: " + temp);
} finally {
  if (ws) ws.close();
  browser.kill();
  server.closeAllConnections();
  server.close();
}
