// Run: node scripts/test-lazy-panels.mjs
// Real-browser checks for deferred panel assets, retries, forms and file loading.
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import fs from "node:fs";
import http from "node:http";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const temp = fs.mkdtempSync(path.join(os.tmpdir(), "mika-panels-"));
const chrome = process.env.CHROME_PATH || [
  "C:/Program Files/Google/Chrome/Application/chrome.exe",
  "C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe",
].find(file => fs.existsSync(file));
assert.ok(chrome, "Chrome/Edge is required");
const task = { id: "lazy-test", title: "Lazy panels", status: "running", title_auto: false };
const account = { id: "lazy-account", username: "Alice", email: "alice@example.com", password_upgrade_required: false };
const policy = JSON.parse(fs.readFileSync(path.join(root, "internal/host/username_policy.json"), "utf8"));
const requests = [];
const streams = new Set();
let failAsset = "";
let failPolicy = false;
let failFiles = false;
let panelDelay = 150;
let githubConnected = false;
let githubOAuthAvailable = true;
let failGitHub = false;
let failGitHubStart = false;
let hangGitHubMethod = "";
let failSecurity = false;
const server = http.createServer(async (req, res) => {
  const url = new URL(req.url, "http://localhost");
  requests.push({ path: url.pathname, method: req.method });
  if (url.pathname.startsWith("/api/")) {
    const chunks = [];
    for await (const chunk of req) chunks.push(chunk);
    const body = Buffer.concat(chunks).toString();
    res.setHeader("Content-Type", "application/json");
    if (url.pathname.endsWith("/events")) {
      res.setHeader("Content-Type", "text/event-stream");
      res.write(": connected\n\n");
      streams.add(res);
      res.on("close", () => streams.delete(res));
      return;
    }
    if (url.pathname === "/api/username-policy") {
      await new Promise(resolve => setTimeout(resolve, 100));
      if (failPolicy) { res.writeHead(503).end(JSON.stringify({ error: "policy unavailable" })); return; }
      res.end(JSON.stringify(policy));
      return;
    }
    if (url.pathname === "/api/me/github") {
      if (req.method === hangGitHubMethod) return;
      if (failGitHub) { res.writeHead(503).end(JSON.stringify({ error: "GitHub 状态暂时不可用" })); return; }
      if (req.method === "DELETE") githubConnected = false;
      res.end(JSON.stringify({ connected: githubConnected, oauth_available: githubOAuthAvailable, account: { login: "alice-github" } }));
      return;
    }
    if (url.pathname === "/api/me/github/oauth") {
      if (failGitHubStart) { res.writeHead(503).end(JSON.stringify({ error: "GitHub 授权暂时不可用" })); return; }
      res.end(JSON.stringify({ url: "https://github.com/login/oauth/authorize?client_id=fixture&state=fixture" }));
      return;
    }
    if (url.pathname.endsWith("/files")) {
      await new Promise(resolve => setTimeout(resolve, 150));
      if (failFiles) { res.writeHead(503).end(JSON.stringify({ error: "files unavailable" })); return; }
      res.end(JSON.stringify({ path: url.searchParams.get("path") || "", entries: [{ name: "note.txt", type: "file", size: 10 }] }));
      return;
    }
    if (url.pathname === "/api/me/security" && req.method === "PATCH") {
      await new Promise(resolve => setTimeout(resolve, 150));
      if (failSecurity) { res.writeHead(503).end(JSON.stringify({ error: "邮箱验证设置保存失败，请重试" })); return; }
      Object.assign(account, JSON.parse(body));
      res.end(JSON.stringify({ login_email_verification: account.login_email_verification }));
      return;
    }
    if (url.pathname === "/api/me" && req.method === "PATCH") Object.assign(account, JSON.parse(body));
    const data = url.pathname === "/api/me" ? account
      : url.pathname === "/api/me/password" ? { message: "密码已修改" }
      : url.pathname === "/api/health" ? { docker: "ok", model: "configured" }
      : url.pathname === "/api/tasks" ? { tasks: [task] }
      : url.pathname === "/api/tasks/" + task.id ? { task, events: [{ seq: 1, type: "user", text: "Hello" }, { seq: 2, type: "done" }], busy: false }
      : {};
    res.end(JSON.stringify(data));
    return;
  }
  if (url.pathname.startsWith("/panels/")) {
    const fail = url.pathname === failAsset;
    await new Promise(resolve => setTimeout(resolve, panelDelay));
    if (fail) { res.writeHead(503).end("asset unavailable"); return; }
  }
  const file = path.resolve(root, "static", "." + (url.pathname === "/" ? "/index.html" : url.pathname));
  if (!file.startsWith(path.join(root, "static") + path.sep) || !fs.existsSync(file)) { res.writeHead(404).end(); return; }
  const mime = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".woff2": "font/woff2" };
  res.setHeader("Content-Type", mime[path.extname(file)] || "application/octet-stream");
  // The CDN/browser may retain the settings module from before GitHub existed.
  // That release still opens settings, but leaves the new connection row inert.
  if (url.pathname === "/panels/settings.js" && url.searchParams.get("v") === "1") {
    res.setHeader("Cache-Control", "public, max-age=14400");
    res.end(fs.readFileSync(file, "utf8")
      .replace("const selectConnections = bindGitHub(dialog);", "")
      .replace('selectConnections(tab.id === "settings-connections-tab");', ""));
    return;
  }
  fs.createReadStream(file).pipe(res);
});
await new Promise(resolve => server.listen(0, "127.0.0.1", resolve));
const count = suffix => requests.filter(request => request.path.endsWith(suffix)).length;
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
  const wait = async expression => {
    for (let i = 0; i < 100; i++) {
      if (await evaluate(expression)) return;
      await new Promise(resolve => setTimeout(resolve, 50));
    }
    assert.fail("Timed out: " + expression);
  };
  assert.equal(count("/api/username-policy"), 0, "startup does not fetch username rules");
  assert.equal(count("/api/me/github"), 0, "startup does not fetch GitHub connection status");
  assert.equal(requests.filter(request => request.path.startsWith("/panels/")).length, 0, "startup does not request panel assets");
  await check("settings and shortcut DOM are absent at startup", "!document.getElementById('settings-dialog') && !shortcutsDialog()");

  failAsset = "/panels/settings.js";
  panelDelay = 1500;
  await evaluate(`window.settingsEntrances = [];
    document.addEventListener('transitionrun', event => {
      if (event.propertyName === 'transform' && event.target.open &&
          ['panel-loading-dialog', 'settings-dialog'].includes(event.target.id)) settingsEntrances.push(event.target.id);
    });`);
  await evaluate("document.getElementById('settings-trigger').click()");
  await check("first open displays an accessible loading dialog", "document.getElementById('panel-loading-dialog').open && document.getElementById('panel-loading-dialog').getAttribute('aria-busy') === 'true'");
  await evaluate("Promise.all(document.getElementById('panel-loading-dialog').getAnimations().map(animation => animation.finished))");
  await check("settings load uses a full-size skeleton without the spinner", `(() => {
    const dialog = document.getElementById('panel-loading-dialog');
    window.skeletonDesktop = { width: dialog.getBoundingClientRect().width, height: dialog.getBoundingClientRect().height };
    return dialog.classList.contains('is-settings-loading') && !document.getElementById('settings-loading-skeleton').hidden
      && document.getElementById('panel-loading-spinner').hidden
      && document.querySelectorAll('.settings-loading-row').length === 3
      && skeletonDesktop.width === innerWidth - 64;
  })()`);
  const capture = async name => {
    const png = await cdp("Page.captureScreenshot", { format: "png" });
    fs.writeFileSync(path.join(temp, name + ".png"), Buffer.from(png.data, "base64"));
  };
  await capture("settings-skeleton-desktop");
  await cdp("Emulation.setDeviceMetricsOverride", { width: 390, height: 844, deviceScaleFactor: 1, mobile: true });
  await check("settings skeleton fits mobile and keeps cancel reachable", `(() => {
    const dialog = document.getElementById('panel-loading-dialog').getBoundingClientRect();
    const cancel = document.getElementById('panel-loading-cancel').getBoundingClientRect();
    return dialog.left >= 0 && dialog.right <= innerWidth && dialog.top >= 0 && dialog.bottom <= innerHeight
      && cancel.top >= dialog.top && cancel.bottom <= dialog.bottom && cancel.right <= dialog.right;
  })()`);
  await capture("settings-skeleton-mobile");
  await cdp("Emulation.setEmulatedMedia", { features: [{ name: "prefers-reduced-motion", value: "reduce" }] });
  await check("settings skeleton respects reduced motion", "getComputedStyle(document.querySelector('.settings-loading-row .skeleton-bar')).animationName === 'none'");
  await cdp("Emulation.setEmulatedMedia", { features: [] });
  await cdp("Emulation.setDeviceMetricsOverride", { width: 1280, height: 900, deviceScaleFactor: 1, mobile: false });
  panelDelay = 150;
  await wait("!document.getElementById('panel-loading-retry').hidden");
  await check("module failure offers retry without mounting a partial settings page", "!document.getElementById('settings-dialog') && document.getElementById('panel-loading-status').textContent.includes('加载失败')");
  failAsset = "/panels/settings.html";
  await evaluate("document.getElementById('panel-loading-retry').click()");
  await wait("!document.getElementById('panel-loading-retry').hidden");
  await check("markup failure also remains retryable", "!document.getElementById('settings-dialog')");
  failAsset = "";
  await evaluate("document.getElementById('panel-loading-retry').click()");
  await wait("document.getElementById('settings-dialog')?.open");
  await new Promise(resolve => setTimeout(resolve, 300));
  await check("loaded settings keep the skeleton dimensions", `(() => {
    const rect = document.getElementById('settings-dialog').getBoundingClientRect();
    return Math.abs(rect.width - skeletonDesktop.width) < 1 && Math.abs(rect.height - skeletonDesktop.height) < 1;
  })()`);
  await check("skeleton handoff plays one entrance without replaying the settings animation",
    `(() => {
      const opacity = getComputedStyle(document.getElementById('settings-dialog')).opacity;
      const skeletonEntrances = settingsEntrances.filter(id => id === 'panel-loading-dialog').length;
      if (skeletonEntrances !== 1 || settingsEntrances.includes('settings-dialog') || opacity !== '1')
        throw new Error(JSON.stringify({ settingsEntrances, opacity }));
      return true;
    })()`);
  assert.equal(count("/api/username-policy"), 0, "general settings do not fetch username rules");
  await check("loaded settings contain one copy and use the deferred stylesheet", "document.querySelectorAll('#settings-dialog').length === 1 && getComputedStyle(document.getElementById('settings-dialog')).display === 'grid'");
  const settingsAssetCount = requests.filter(request => request.path.startsWith("/panels/settings")).length;
  await evaluate("document.getElementById('settings-enter').click(); document.getElementById('settings-dialog').close(); openSettings('account')");
  await evaluate("new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))");
  await check("cached settings opens retain the normal entrance", "settingsEntrances.includes('settings-dialog')");
  await check("reopening reuses settings and retains saved preferences", "!preferences.enterToSend && !document.getElementById('settings-account').hidden");
  assert.equal(requests.filter(request => request.path.startsWith("/panels/settings")).length, settingsAssetCount);

  await check("login email verification defaults to enabled", "document.getElementById('settings-login-email-verification').checked");
  await capture("login-email-verification-desktop");
  await evaluate("document.getElementById('settings-login-email-verification').click()");
  await check("verification switch blocks duplicate saves", "document.getElementById('settings-login-email-verification').disabled");
  await wait("!document.getElementById('settings-login-email-verification').disabled");
  assert.equal(account.login_email_verification, false, "setting is saved to the account API");
  await evaluate("document.getElementById('settings-dialog').close(); openSettings('account')");
  await check("reopening retains the saved email verification setting", "!document.getElementById('settings-login-email-verification').checked && state.account.login_email_verification === false");
  failSecurity = true;
  await evaluate("document.getElementById('settings-login-email-verification').click()");
  await wait("!document.getElementById('settings-login-email-verification').disabled");
  await check("failed setting save rolls back and explains retry", "!document.getElementById('settings-login-email-verification').checked && state.account.login_email_verification === false && document.getElementById('settings-account-status').textContent.includes('保存失败')");
  failSecurity = false;
  await evaluate("document.getElementById('settings-login-email-verification').click()");
  await wait("!document.getElementById('settings-login-email-verification').disabled");
  await check("email verification can be enabled again", "document.getElementById('settings-login-email-verification').checked && state.account.login_email_verification === true");
  await cdp("Emulation.setDeviceMetricsOverride", { width: 390, height: 844, deviceScaleFactor: 1, mobile: true });
  await check("login verification switch fits mobile", `(() => {
    const toggle = document.getElementById('settings-login-email-verification');
    toggle.scrollIntoView({ block: 'center' });
    const bounds = toggle.getBoundingClientRect();
    const label = document.querySelector('label[for="settings-login-email-verification"]').getBoundingClientRect();
    return bounds.left >= label.right && bounds.right <= innerWidth && bounds.top >= 0 && bounds.bottom <= innerHeight;
  })()`);
  await capture("login-email-verification-mobile");
  await cdp("Emulation.setDeviceMetricsOverride", { width: 1280, height: 900, deviceScaleFactor: 1, mobile: false });

  failPolicy = true;
  await evaluate("document.getElementById('settings-profile-edit').click()");
  await wait("document.getElementById('settings-profile-status').textContent.includes('服务器校验')");
  failPolicy = false;
  await evaluate("document.getElementById('settings-profile-cancel').click(); document.getElementById('settings-profile-edit').click()");
  await wait("Boolean(state.usernamePolicy)");
  await evaluate("document.getElementById('settings-username').value = 'admin'; document.getElementById('settings-username').dispatchEvent(new Event('input'))");
  await check("lazy username rules still reject reserved names", "document.getElementById('settings-username').getAttribute('aria-invalid') === 'true'");
  await evaluate("document.getElementById('settings-username').value = 'AliceNew'; document.getElementById('settings-profile-form').requestSubmit()");
  await wait("!document.getElementById('settings-profile-dialog').open");
  await check("profile save updates account UI", "state.account.username === 'AliceNew' && document.getElementById('settings-account-name').textContent === 'AliceNew'");
  const ruleCalls = count("/api/username-policy");
  await evaluate("document.getElementById('settings-profile-edit').click(); document.getElementById('settings-profile-cancel').click()");
  assert.equal(count("/api/username-policy"), ruleCalls, "loaded rules are reused");

  await evaluate("document.getElementById('settings-password-edit').click(); document.getElementById('settings-password-current').value='old'; document.getElementById('settings-password-new').value='Password123'; document.getElementById('settings-password-confirm').value='Password123'; document.getElementById('settings-password-form').requestSubmit()");
  await wait("!document.getElementById('settings-password-dialog').open");
  await wait("document.getElementById('settings-password-current').value === ''");
  await check("password form saves and clears sensitive input", "document.getElementById('settings-password-current').value === '' && document.getElementById('settings-account-status').textContent.includes('密码已修改')");
  hangGitHubMethod = "GET";
  // Exercise the real abort/recovery path without waiting fifteen seconds.
  await evaluate("window.normalAbortTimeout = AbortSignal.timeout.bind(AbortSignal); AbortSignal.timeout = ms => normalAbortTimeout(ms === 15000 ? 50 : ms)");
  await evaluate("openSettings('connections')");
  await wait("document.getElementById('github-status').textContent.includes('请求超时')");
  await check("a stalled initial status request offers retry without claiming GitHub is unconfigured",
    "document.getElementById('github-account').textContent.includes('读取失败') && !document.getElementById('github-refresh').disabled && !document.getElementById('github-description').textContent.includes('尚未开放')");
  hangGitHubMethod = "";
  await evaluate("AbortSignal.timeout = normalAbortTimeout; document.getElementById('github-refresh').click()");
  await wait("!document.getElementById('github-connect').disabled");
  await check("GitHub connection panel bypasses the old cached settings module", "!document.getElementById('settings-connections').hidden && document.getElementById('github-account').textContent.includes('尚未连接') && document.getElementById('github-disconnect').hidden");
  failGitHubStart = true;
  await evaluate("document.getElementById('github-connect').click()");
  await wait("document.getElementById('github-status').textContent.includes('暂时不可用')");
  await check("OAuth start errors remain retryable", "!document.getElementById('github-connect').disabled");
  failGitHubStart = false;
  failGitHub = true;
  await evaluate("document.getElementById('github-refresh').click()");
  await wait("document.getElementById('github-status').textContent.includes('状态暂时不可用')");
  failGitHub = false;
  githubConnected = true;
  await evaluate("document.getElementById('github-refresh').click()");
  await wait("document.getElementById('github-account').textContent.includes('@alice-github')");
  await check("connected GitHub identity offers disconnect", "!document.getElementById('github-disconnect').hidden && document.getElementById('github-connect').textContent.includes('重新授权')");
  await capture("github-connections-desktop");
  hangGitHubMethod = "DELETE";
  await evaluate("AbortSignal.timeout = ms => normalAbortTimeout(ms === 15000 ? 50 : ms); document.getElementById('github-disconnect').click()");
  await wait("document.getElementById('github-status').textContent.includes('请求超时')");
  await check("a stalled disconnect preserves identity and allows retry", "state.github.connected && document.getElementById('github-account').textContent.includes('@alice-github') && !document.getElementById('github-disconnect').disabled");
  hangGitHubMethod = "";
  await evaluate("AbortSignal.timeout = normalAbortTimeout");
  await evaluate("document.getElementById('github-disconnect').click()");
  await wait("document.getElementById('github-status').textContent.includes('已断开')");
  assert.ok(requests.some(item => item.path === "/api/me/github" && item.method === "DELETE"));
  githubOAuthAvailable = false;
  await evaluate("document.getElementById('github-refresh').click()");
  await wait("document.getElementById('github-description').textContent.includes('尚未开放')");
  await check("unconfigured OAuth app keeps connect disabled", "document.getElementById('github-connect').disabled");
  githubOAuthAvailable = true;
  await evaluate("document.getElementById('settings-dialog').close()");

  await evaluate("window.shortcutOpening = openShortcuts(); document.getElementById('panel-loading-cancel').click()");
  await check("shortcut loading does not inherit the settings skeleton", "!document.getElementById('panel-loading-dialog').classList.contains('is-settings-loading') && document.getElementById('settings-loading-skeleton').hidden");
  await evaluate("shortcutOpening");
  await check("cancelling a pending open does not show it after download", "!shortcutsDialog().open && !document.getElementById('panel-loading-dialog').open");
  const helpCalls = count("/panels/shortcuts.html");
  await evaluate("openShortcuts()");
  await check("help reflects saved send-key preferences", "shortcutsDialog().open && document.getElementById('shortcut-send-keys').textContent.includes('Ctrl')");
  assert.equal(count("/panels/shortcuts.html"), helpCalls, "cached help opens without another download");
  await evaluate("closeShortcuts()");

  await evaluate("openTask('lazy-test')");
  assert.equal(count("/files"), 0, "opening a conversation does not fetch files");
  await evaluate("toggleComputer()");
  assert.equal(count("/files"), 0, "terminal tab does not fetch files");
  await evaluate("setComputerTab('files')");
  await check("file view shows loading state", "document.getElementById('file-summary').textContent.includes('正在加载')");
  await wait("!state.fileRequest");
  await check("file view loads on demand", "document.getElementById('files').textContent.includes('note.txt')");
  const initialFiles = count("/files");
  await evaluate("closeComputer()");
  for (const stream of streams) stream.write("data: " + JSON.stringify({ seq: 3, type: "tool_result", text: "changed" }) + "\n\n");
  await wait("state.filesDirty");
  assert.equal(count("/files"), initialFiles, "hidden file panel does not refresh after tool results");
  await evaluate("toggleComputer()");
  await wait("!state.fileRequest");
  assert.equal(count("/files"), initialFiles + 1, "reopening refreshes changed files");
  failFiles = true;
  await evaluate("loadFiles('')");
  await check("file failure leaves manual retry available", "document.getElementById('file-summary').textContent.includes('重试') && !state.fileRequest");
  failFiles = false;
  await evaluate("document.getElementById('file-refresh').click()");
  await wait("!state.fileRequest");
  await check("manual file retry recovers", "document.getElementById('files').textContent.includes('note.txt')");
  await evaluate("invalidateFiles(); window.lateFiles = loadFiles(''); goHome(); lateFiles");
  await check("late file response cannot populate the home view", "!state.currentId && !document.getElementById('files').textContent.includes('note.txt')");

  await cdp("Page.reload");
  await wait("document.getElementById('app')?.getAttribute('aria-busy') === 'false'");
  await cdp("Emulation.setDeviceMetricsOverride", { width: 390, height: 844, deviceScaleFactor: 1, mobile: true });
  account.password_upgrade_required = true;
  await evaluate("showPasswordSecurityReminder(true)");
  await evaluate("document.getElementById('password-security-change').click()");
  await wait("document.getElementById('settings-password-dialog')?.open");
  await check("security reminder opens deferred password settings directly", "!document.getElementById('settings-account').hidden && !document.getElementById('password-security-dialog').open");
  await evaluate("document.getElementById('settings-password-cancel').click()");
  await new Promise(resolve => setTimeout(resolve, 300));
  await check("deferred settings fit mobile viewport", "(() => { const rect=document.getElementById('settings-dialog').getBoundingClientRect(); return rect.left >= 0 && rect.right <= innerWidth && rect.top >= 0 && rect.bottom <= innerHeight; })()");
  const screenshot = await cdp("Page.captureScreenshot", { format: "png" });
  fs.writeFileSync(path.join(temp, "lazy-settings-mobile.png"), Buffer.from(screenshot.data, "base64"));
  account.password_upgrade_required = false;
  panelDelay = 10;
  await cdp("Page.reload");
  await wait("document.getElementById('app')?.getAttribute('aria-busy') === 'false'");
  await evaluate(`window.fastEntrances = [];
    document.addEventListener('transitionrun', event => {
      if (event.propertyName === 'transform' && event.target.open &&
          ['panel-loading-dialog', 'settings-dialog'].includes(event.target.id)) fastEntrances.push(event.target.id);
    }); openSettings();`);
  await wait("document.getElementById('settings-dialog')?.open");
  await evaluate("new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))");
  await check("fast downloads also finish one entrance before showing content", `(() => {
    const dialog = document.getElementById('settings-dialog');
    return fastEntrances.length === 1 && fastEntrances[0] === 'panel-loading-dialog'
      && getComputedStyle(dialog).opacity === '1' && new DOMMatrix(getComputedStyle(dialog).transform).isIdentity
      && !document.getElementById('panel-loading-dialog').open;
  })()`);
  // Intercept the authorization navigation so this test never contacts GitHub.
  let githubNavigation = "";
  const intercept = event => {
    const message = JSON.parse(event.data);
    if (message.method !== "Fetch.requestPaused") return;
    githubNavigation = message.params.request.url;
    cdp("Fetch.fulfillRequest", { requestId: message.params.requestId, responseCode: 200, responseHeaders: [{ name: "Content-Type", value: "text/html" }], body: Buffer.from("<p>GitHub authorization fixture</p>").toString("base64") }).catch(error => errors.push(error.message));
  };
  ws.addEventListener("message", intercept);
  await cdp("Fetch.enable", { patterns: [{ urlPattern: "https://github.com/login/oauth/authorize*", requestStage: "Request" }] });
  await evaluate("openSettings('connections')");
  await wait("!document.getElementById('github-connect').disabled");
  await evaluate("document.getElementById('github-connect').click()");
  await wait("location.origin === 'https://github.com'");
  assert.equal(new URL(githubNavigation).pathname, "/login/oauth/authorize");
  assert.ok(requests.some(item => item.path === "/api/me/github/oauth" && item.method === "POST"));
  await cdp("Fetch.disable");
  ws.removeEventListener("message", intercept);
  githubConnected = true;
  await cdp("Page.navigate", { url: "http://127.0.0.1:" + server.address().port + "/?github=connected" });
  await wait("document.getElementById('settings-dialog')?.open && document.getElementById('github-account')?.textContent.includes('@alice-github')");
  await check("OAuth return opens personal connections and removes callback marker", "!document.getElementById('settings-connections').hidden && !location.search && document.getElementById('github-status').textContent.includes('已连接')");
  await check("GitHub connection controls fit mobile", "(() => { const nav = document.querySelector('.settings-nav').getBoundingClientRect(); const button = document.getElementById('github-connect').getBoundingClientRect(); return nav.right <= innerWidth && button.right <= innerWidth; })()");
  await capture("github-connections-mobile");
  assert.deepEqual(errors, [], "no uncaught frontend errors");
  console.log("PASS no uncaught frontend errors");
  console.log("Screenshot: " + path.join(temp, "lazy-settings-mobile.png"));
} finally {
  if (ws) ws.close();
  browser.kill();
  server.closeAllConnections();
  server.close();
}
