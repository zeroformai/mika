// Chat mode isolation checks against the real frontend and a local mock API.
// Run with Node 24+: node scripts/test-home-modes.mjs
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import fs from "node:fs";
import http from "node:http";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const temp = fs.mkdtempSync(path.join(os.tmpdir(), "mika-home-modes-"));
const chrome = process.env.CHROME_PATH || [
  "C:/Program Files/Google/Chrome/Application/chrome.exe",
  "C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe",
].find(file => fs.existsSync(file));
assert.ok(chrome, "Chrome/Edge is required (or set CHROME_PATH)");
const requests = [];
const listDelays = { work: 0, code: 0 };
let listFailure = false;
let created = 0;
let githubConnected = false;
let superMika = false;
let githubFailure = false;
let githubDelay = 0;
let oauthFailure = false;
let repositoriesFailure = false;
let repositoriesDelay = 0;
let codeChanges = { files: 17, additions: 709, deletions: 37 };
const codeStreams = new Set();
const tasks = [
  { id: "work-chat", mode: "work", title: "工作记录", status: "running", title_auto: false },
  { id: "code-chat", mode: "code", repository: "alice/private-project", title: "编程记录", status: "running", title_auto: false },
  { id: "legacy-chat", title: "历史记录", status: "running", title_auto: false },
];
const server = http.createServer(async (req, res) => {
  const url = new URL(req.url, "http://localhost");
  if (url.pathname.startsWith("/api/")) {
    const chunks = [];
    for await (const chunk of req) chunks.push(chunk);
    requests.push({ path: url.pathname, method: req.method, body: Buffer.concat(chunks).toString() });
    res.setHeader("Content-Type", "application/json");
    if (url.pathname.endsWith("/events")) {
      res.setHeader("Content-Type", "text/event-stream");
      res.write(": connected\n\n");
      if (url.pathname === "/api/tasks/code-chat/events") {
        codeStreams.add(res);
        res.on("close", () => codeStreams.delete(res));
      }
      return;
    }
    let data;
    if (url.pathname === "/api/me/github") {
      data = { connected: githubConnected, oauth_available: true, account: { login: "mode-user" } };
      await new Promise(resolve => setTimeout(resolve, githubDelay));
      if (githubFailure) { res.writeHead(503).end(JSON.stringify({ error: "GitHub 状态暂不可用" })); return; }
    } else if (url.pathname === "/api/me/github/repositories") {
      await new Promise(resolve => setTimeout(resolve, repositoriesDelay));
      if (repositoriesFailure) { res.writeHead(503).end(JSON.stringify({error: "仓库加载失败"})); return; }
      data = url.searchParams.get("page") === "2"
        ? { repositories: [{ full_name: "org/second-project", private: false }], has_more: false }
        : { repositories: [{ full_name: "alice/private-project", private: true }, { full_name: "alice/public-project", private: false }], has_more: true };
    } else if (url.pathname.endsWith("/changes")) {
      data = url.pathname === "/api/tasks/code-chat/changes" && tasks.find(task => task.id === "code-chat").repository === "alice/private-project"
        ? codeChanges : { files: 0, additions: 0, deletions: 0 };
    } else if (url.pathname.endsWith("/repository") && req.method === "PUT") {
      const task = tasks.find(task => url.pathname === "/api/tasks/" + task.id + "/repository");
      task.repository = JSON.parse(Buffer.concat(chunks).toString()).repository;
      data = { task };
    } else if (url.pathname === "/api/me/github/oauth") {
      if (oauthFailure) { res.writeHead(503).end(JSON.stringify({ error: "GitHub 授权暂不可用" })); return; }
      data = { url: "https://github.com/login/oauth/authorize?client_id=fixture&state=fixture" };
    } else if (url.pathname === "/api/tasks") {
      if (req.method === "POST") {
        const body = JSON.parse(Buffer.concat(chunks).toString());
        const task = { id: "created-" + (++created), mode: body.mode, repository: body.repository || "", title: "新建记录", status: "running", title_auto: false };
        tasks.unshift(task);
        data = { task, events: [], busy: false };
      } else {
        const mode = url.searchParams.get("mode") || "work";
        data = { tasks: tasks.filter(task => (task.mode || "work") === mode) };
        await new Promise(resolve => setTimeout(resolve, listDelays[mode] || 0));
        if (listFailure) { res.writeHead(503).end(JSON.stringify({ error: "聊天记录加载失败" })); return; }
      }
    } else if (tasks.some(task => url.pathname === "/api/tasks/" + task.id)) {
      const task = tasks.find(task => url.pathname === "/api/tasks/" + task.id);
      data = { task, events: [{ seq: 1, type: "user", text: task.title + "独有内容" }], busy: false };
    } else {
      data = url.pathname === "/api/me" ? { id: "test", username: "测试", email: "test@example.com", supermika: superMika }
        : url.pathname === "/api/health" ? { docker: "ready", model: "ready" }
        : url.pathname.endsWith("/files") ? { path: "", entries: [] } : {};
    }
    res.end(JSON.stringify(data));
    return;
  }
  const file = path.resolve(root, "static", "." + (url.pathname === "/" ? "/index.html" : url.pathname));
  if (!file.startsWith(path.join(root, "static") + path.sep) || !fs.existsSync(file)) {
    res.writeHead(404).end();
    return;
  }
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
  await check("frontend boot", "document.getElementById('app').getAttribute('aria-busy') === 'false'");
  await check("work chats remain a flat list", "!document.querySelector('#task-list .task-project-group') && document.querySelectorAll('#task-list > .task').length === 2");

  await check("work mode includes legacy chats and excludes code", "state.mode === 'work' && state.tasks.length === 2 && document.getElementById('task-list').textContent.includes('工作记录') && !document.getElementById('task-list').textContent.includes('编程记录')");
  assert.equal(requests.filter(req => req.path === "/api/me/github").length, 0, "work mode does not require GitHub");
  await evaluate("prompt.value = '工作草稿'; receiveFiles([new File(['work'], '工作附件.txt')], 'composer'); stashDraft(); pushHistory('', '工作输入历史')");
  await evaluate("document.querySelector('.home-mode-switch [data-mode=nami]').click()");
  await check("Nami replaces the right workspace with the SuperMika offer", String.raw`(() => {
    const notice = document.getElementById('nami-notice');
    const heading = notice.querySelector('h1').innerText.replace(/\s+/g, ' ');
    const benefits = [...notice.querySelectorAll('li')].map(item => item.textContent);
    return heading === 'Nami 只对 SuperMika 订阅用户开放'
      && benefits.join('|') === '无 5 小时额度限制|2 倍使用额度|解锁 Ultra 访问权限|解锁 Nami 访问权限|Lite、Pro 模型更高思考深度'
      && notice.querySelector('.nami-purchase span').textContent === '¥ 20/月'
      && !notice.hidden && getComputedStyle(document.getElementById('split')).display === 'none'
      && document.querySelector('.home-mode-switch [aria-pressed=true]').dataset.mode === 'nami'
      && document.querySelectorAll('#task-list > .task').length === 2;
  })()`);
  await evaluate("document.getElementById('nami-purchase').click()");
  await check("the purchase button reports subscription availability", "document.getElementById('nami-purchase-status').textContent === 'SuperMika 订阅暂未开放。'");
  await evaluate("sendMessage()");
  assert.equal(requests.filter(req => req.path === "/api/tasks" && req.method === "POST").length, 0, "Nami cannot create a task");
  await evaluate("document.querySelector('.home-mode-switch [data-mode=work]').click()");
  await check("returning from Nami restores the work composer and draft", "document.getElementById('nami-notice').hidden && getComputedStyle(document.getElementById('split')).display !== 'none' && prompt.value === '工作草稿' && state.pending[0].name === '工作附件.txt'");
  await evaluate("switchMode('code')");
  await check("unconnected code mode shows the GitHub connection page", "!document.getElementById('github-code-gate').hidden && document.getElementById('github-code-title').textContent === '连接至 GitHub 以使用编程' && document.getElementById('github-code-connect').textContent === '连接' && getComputedStyle(document.querySelector('#split > .chat')).display === 'none' && composerDisabled()");
  await evaluate("prompt.value='未绑定编程草稿'; createTask()");
  await evaluate("sendMessage(); openTask('code-chat')");
  assert.equal(requests.filter(req => req.path === "/api/tasks" && req.method === "POST").length, 0, "unconnected code cannot create a task");
  assert.equal(requests.filter(req => req.path === "/api/tasks/code-chat").length, 0, "unconnected code cannot open an existing task");
  await check("blocked code actions preserve the draft", "prompt.value === '未绑定编程草稿' && !state.currentId");
  oauthFailure = true;
  await evaluate("document.getElementById('github-code-connect').click()");
  for (let i = 0; i < 100 && !await evaluate("state.githubError"); i++) await new Promise(resolve => setTimeout(resolve, 20));
  await check("failed OAuth can retry from the connection page", "document.getElementById('github-code-status').textContent.includes('授权暂不可用') && !document.getElementById('github-code-connect').disabled");
  oauthFailure = false;
  githubFailure = true;
  await evaluate("refreshGitHubConnection()");
  await check("connection status failure keeps programming locked", "codeNeedsGitHub() && !document.getElementById('github-code-gate').hidden && document.getElementById('github-code-connect').textContent === '重试'");
  githubFailure = false;
  githubConnected = true;
  await evaluate("refreshGitHubConnection().then(() => { prompt.value=''; })");
  await check("a connected account unlocks programming", "document.getElementById('github-code-gate').hidden && !composerDisabled()");
  await check("code composer exposes project shelf", "!document.getElementById('code-composer-tools').hidden && document.getElementById('project-label').textContent === '选择项目' && parseFloat(getComputedStyle(prompt).minHeight) >= 88");
  await check("project shelf has no plugins button", "!document.getElementById('code-plugins') && !document.getElementById('code-composer-tools').textContent.includes('插件')");
  repositoriesFailure = true;
  repositoriesDelay = 220;
  await evaluate("document.getElementById('project-trigger').click()");
  for (let i = 0; i < 50 && !await evaluate("state.repositoriesLoading"); i++) await new Promise(resolve => setTimeout(resolve, 10));
  await check("initial repository load shows animated skeleton rows", "document.querySelectorAll('.project-skeleton-row').length === 4 && document.getElementById('project-list').getAttribute('aria-busy') === 'true' && getComputedStyle(document.querySelector('.project-skeleton .skeleton-bar')).animationName === 'skeleton-shimmer' && document.getElementById('project-status').classList.contains('visually-hidden')");
  for (let i = 0; i < 100 && !await evaluate("state.repositoriesError"); i++) await new Promise(resolve => setTimeout(resolve, 20));
  await check("repository failures offer retry", "document.getElementById('project-status').textContent.includes('仓库加载失败') && !document.getElementById('project-more').hidden");
  await check("failed loads remove skeleton and expose error", "!document.querySelector('.project-skeleton') && document.getElementById('project-list').getAttribute('aria-busy') === 'false' && !document.getElementById('project-status').classList.contains('visually-hidden')");
  repositoriesFailure = false;
  await evaluate("loadRepositories()");
  await check("compact repository rows only show a lock for private repositories", "(() => { const rows = [...document.querySelectorAll('#project-list .project-option')]; const privateRow = rows.find(row => row.textContent === 'alice/private-project'); const publicRow = rows.find(row => row.textContent === 'alice/public-project'); return privateRow?.querySelector('.project-lock') && !publicRow?.querySelector('.project-lock') && !document.querySelector('#project-list small') && !document.getElementById('project-list').textContent.includes('私有仓库') && !document.getElementById('project-list').textContent.includes('公开仓库'); })()");
  await evaluate("void loadRepositories()");
  await check("pagination retains loaded repositories with skeleton below", "document.querySelectorAll('.project-skeleton-row').length === 2 && document.getElementById('project-list').textContent.includes('alice/private-project') && document.getElementById('project-more').hidden");
  for (let i = 0; i < 100 && await evaluate("state.repositoriesLoading"); i++) await new Promise(resolve => setTimeout(resolve, 20));
  repositoriesDelay = 0;
  await evaluate("document.getElementById('project-search').value='second'; renderRepositories()");
  await check("search includes repositories loaded from following pages", "document.getElementById('project-list').textContent.includes('org/second-project') && !document.getElementById('project-list').textContent.includes('alice/') && document.getElementById('project-more').hidden");
  await evaluate("document.querySelector('#project-list .project-option').click()");
  await check("selection updates project without altering the draft", "state.projectRepository === 'org/second-project' && document.getElementById('project-label').textContent === 'org/second-project' && !document.getElementById('project-menu').matches(':popover-open') && !prompt.value");
  for (const [width, height] of [[1280,900],[390,844],[320,740]]) {
    await cdp("Emulation.setDeviceMetricsOverride", { width, height, deviceScaleFactor: 1, mobile: width <= 800 });
    await evaluate("document.getElementById('project-trigger').scrollIntoView({block:'nearest'}); document.getElementById('project-menu').showPopover()");
    await new Promise(resolve => setTimeout(resolve, 100));
    await check(`project picker fits viewport at ${width}`, `(() => { const rect=document.getElementById('project-menu').getBoundingClientRect(); return rect.left >= 0 && rect.right <= innerWidth && rect.top >= 0 && rect.bottom <= innerHeight && document.documentElement.scrollWidth === innerWidth; })()`);
    const screenshot = await cdp("Page.captureScreenshot", { format: "png" });
    const file = path.join(temp, "code-project-" + width + ".png");
    fs.writeFileSync(file, Buffer.from(screenshot.data,"base64"));
    console.log("Screenshot: " + file);
    await evaluate("document.getElementById('project-menu').hidePopover()");
  }
  await cdp("Emulation.setDeviceMetricsOverride", { width:1280,height:900,deviceScaleFactor:1,mobile:false });
  await check("code mode has separate chat list, draft, files, and input history", "state.mode === 'code' && state.tasks.length === 1 && document.getElementById('task-list').textContent.includes('编程记录') && !document.getElementById('task-list').textContent.includes('工作记录') && !prompt.value && state.pending.length === 0 && readHistory('').length === 0");
  const longRepository = "organization/" + "long-project-name-".repeat(5);
  tasks.unshift(
    { id: "group-unassigned", mode: "code", title: "未归类旧会话", status: "running" },
    { id: "group-same", mode: "code", repository: "ALICE/PRIVATE-PROJECT", title: "同项目第二个会话", status: "running" },
    { id: "group-other", mode: "code", repository: "org/private-project", title: "不同项目的会话", status: "running" },
    { id: "group-long", mode: "code", repository: longRepository, title: "长项目名称会话", status: "running" },
  );
  await evaluate("refreshTasks()");
  assert.deepEqual(await evaluate("[...document.querySelectorAll('#task-list .task-project-group')].map(group => [group.getAttribute('aria-label'), [...group.querySelectorAll('.task-title')].map(node => node.textContent)])"), [
    ["ALICE/PRIVATE-PROJECT", ["同项目第二个会话", "编程记录"]],
    ["org/private-project", ["不同项目的会话"]],
    [longRepository, ["长项目名称会话"]],
    ["未选择项目", ["未归类旧会话"]],
  ], "all code chats group by full repository, merge case variants, retain order and put unassigned last");
  await check("project headings count every chat once", "document.querySelectorAll('#task-list .task').length === 5 && !document.querySelector('#task-list > .task') && document.querySelector('#task-list .task-project-count').textContent === '2'");
  for (const width of [1280, 320]) {
    await cdp("Emulation.setDeviceMetricsOverride", { width, height: 900, deviceScaleFactor: 1, mobile: width <= 800 });
    if (width <= 800) await evaluate("document.getElementById('sidebar-toggle').click()");
    await new Promise(resolve => setTimeout(resolve, 300));
    await check(`project groups fit sidebar at ${width}`, "(() => { const list = document.getElementById('task-list'); return list.scrollWidth <= list.clientWidth && [...list.querySelectorAll('.task-project-heading')].every(node => node.scrollWidth <= node.clientWidth); })()");
    const screenshot = await cdp("Page.captureScreenshot", { format: "png" });
    const file = path.join(temp, `code-project-groups-${width}.png`);
    fs.writeFileSync(file, Buffer.from(screenshot.data, "base64"));
    console.log("Screenshot: " + file);
    if (width <= 800) await evaluate("document.getElementById('sidebar-close').click()");
  }
  await cdp("Emulation.setDeviceMetricsOverride", { width:1280,height:900,deviceScaleFactor:1,mobile:false });
  await evaluate("document.getElementById('task-search-toggle').click()");
  await check("chat search groups programming results", "document.querySelectorAll('#task-search-results .task-project-group').length === 4 && document.querySelectorAll('#task-search-results .task-search-result').length === 5");
  await evaluate("document.getElementById('task-search').value = 'alice/private-PROJECT'; document.getElementById('task-search').dispatchEvent(new Event('input'))");
  await check("repository search finds all matching chats case-insensitively", "document.querySelectorAll('#task-search-results .task-project-group').length === 1 && document.querySelectorAll('#task-search-results .task-search-result').length === 2 && document.getElementById('task-search-count').textContent === '2 个聊天'");
  await evaluate("document.getElementById('task-search').dispatchEvent(new KeyboardEvent('keydown', {key: 'ArrowDown', bubbles:true}))");
  await check("keyboard navigation reaches grouped search results", "document.activeElement.classList.contains('task-search-result')");
  await evaluate("state.taskQuery='不同项目'; renderTaskSearchResults()");
  await check("title search retains the matching project heading", "document.querySelector('#task-search-results .task-project-group').getAttribute('aria-label') === 'org/private-project' && document.querySelectorAll('#task-search-results .task-search-result').length === 1");
  await evaluate("state.taskQuery='no-matching-project'; renderTaskSearchResults()");
  await check("empty project search has no empty groups", "!document.querySelector('#task-search-results .task-project-group') && document.querySelector('#task-search-results .task-search-empty').textContent === '没有找到相关聊天'");
  await evaluate("document.getElementById('task-search-dialog').close()");
  tasks.splice(0, 4);
  await evaluate("refreshTasks()");
  await evaluate("document.getElementById('task-search-toggle').click()");
  await check("search is restricted to code chats", "document.getElementById('task-search-results').textContent.includes('编程记录') && !document.getElementById('task-search-results').textContent.includes('工作记录') && !document.getElementById('task-search-results').textContent.includes('历史记录')");
  await evaluate("document.getElementById('task-search-dialog').close(); prompt.value = '编程草稿'; receiveFiles([new File(['code'], '编程附件.txt')], 'composer'); stashDraft(); pushHistory('', '编程输入历史')");
  await evaluate("switchMode('work')");
  await check("switching back restores work draft and attachment", "prompt.value === '工作草稿' && state.pending.length === 1 && state.pending[0].name === '工作附件.txt' && readHistory('')[0] === '工作输入历史'");
  await evaluate("openTask('work-chat')");
  await check("work conversation contains only its messages", "document.getElementById('transcript').textContent.includes('工作记录独有内容') && !document.getElementById('transcript').textContent.includes('编程记录独有内容')");
  await check("work conversation hides the code changes badge", "document.getElementById('code-changes').hidden");
  assert.ok(!requests.some(req => req.path === "/api/tasks/work-chat/changes"));
  await evaluate("goHome(); switchMode('code')");
  await check("code draft and attachment survive conversation navigation", "prompt.value === '编程草稿' && state.pending.length === 1 && state.pending[0].name === '编程附件.txt' && readHistory('')[0] === '编程输入历史'");
  await evaluate("openTask('work-chat')");
  await check("cross mode task cannot open into current mode", "!state.currentId && state.mode === 'code' && !document.getElementById('transcript').textContent.includes('工作记录独有内容')");
  await evaluate("clearBanner(); openTask('code-chat')");
  await check("code conversation contains only its messages", "document.getElementById('transcript').textContent.includes('编程记录独有内容') && !document.getElementById('transcript').textContent.includes('工作记录独有内容')");
  for (let i = 0; i < 100 && await evaluate("codeChangesRequest !== null"); i++) await new Promise(resolve => setTimeout(resolve, 20));
  await check("code changes badge presents the file total and colored line counts above the composer", `(() => {
    const badge = document.getElementById('code-changes');
    const [files, additions, deletions] = badge.children;
    return !badge.hidden && badge.nextElementSibling.id === 'composer'
      && badge.getBoundingClientRect().bottom < badge.nextElementSibling.getBoundingClientRect().top
      && files.textContent === '17 个文件已更改' && additions.textContent === '+709' && deletions.textContent === '-37'
      && getComputedStyle(additions).color === 'rgb(53, 213, 133)' && getComputedStyle(deletions).color === 'rgb(255, 102, 102)';
  })()`);
  for (const [width, height] of [[1280, 900], [320, 740]]) {
    await cdp("Emulation.setDeviceMetricsOverride", { width, height, deviceScaleFactor: 1, mobile: width < 600 });
    await evaluate("new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))");
    await check("code changes badge fits the composer at " + width, `(() => {
      const badge = document.getElementById('code-changes').getBoundingClientRect();
      const composer = document.getElementById('composer').getBoundingClientRect();
      return badge.left >= composer.left && badge.right <= composer.right && badge.bottom < composer.top;
    })()`);
    const screenshot = await cdp("Page.captureScreenshot", { format: "png" });
    const file = path.join(temp, "code-changes-" + width + ".png");
    fs.writeFileSync(file, Buffer.from(screenshot.data, "base64"));
    console.log("Screenshot: " + file);
  }
  await cdp("Emulation.setDeviceMetricsOverride", { width: 1280, height: 900, deviceScaleFactor: 1, mobile: false });
  assert.ok(codeStreams.size > 0, "code chat stream is open");
  codeChanges = { files: 2, additions: 8, deletions: 3 };
  for (const stream of codeStreams) {
    stream.write(`id: 2\ndata: ${JSON.stringify({ seq: 2, type: "tool_result", name: "mcp__github__push_files_0123456789ab", ok: true })}\n\n`);
  }
  for (let i = 0; i < 100 && !await evaluate("document.querySelector('.code-changes-additions').textContent === '+8'"); i++) await new Promise(resolve => setTimeout(resolve, 20));
  await check("successful GitHub writes refresh the counts in place", "document.querySelector('.code-changes-files').textContent === '2 个文件已更改' && document.querySelector('.code-changes-deletions').textContent === '-3'");
  await evaluate("selectRepository('org/second-project')");
  await check("changing the project removes the previous project's badge", "document.getElementById('code-changes').hidden");
  await evaluate("selectRepository('alice/private-project')");
  await evaluate("goHome(); createTask()");
  const codeCreate = requests.find(req => req.method === "POST" && req.path === "/api/tasks");
  assert.equal(JSON.parse(codeCreate.body).mode, "code");
  assert.equal(JSON.parse(codeCreate.body).repository, "org/second-project");
  await check("created task carries its selected repository", "state.task.repository === 'org/second-project' && document.getElementById('project-label').textContent === 'org/second-project'");
  await check("new code conversations hide the badge until they have file changes", "document.getElementById('code-changes').hidden");
  await evaluate("selectRepository('alice/private-project')");
  await check("existing task can persist a new project", "state.task.repository === 'alice/private-project' && !state.repositorySaving");
  await check("changing repository immediately merges the chat into its project", "document.querySelectorAll('#task-list .task-project-group').length === 1 && document.querySelector('#task-list .task-project-count').textContent === '2' && document.querySelector('#task-list .task-project-group').getAttribute('aria-label') === 'alice/private-project' && document.querySelector('#task-list .task[aria-current=true]')");
  await evaluate("document.getElementById('project-trigger').click()");
  for (let i = 0; i < 100 && !await evaluate("state.repositoryPage > 0 && !state.repositoriesLoading"); i++) await new Promise(resolve => setTimeout(resolve, 20));
  await check("project picker marks the current repository", "document.querySelector('#project-list .project-option[aria-pressed=true]')?.textContent === 'alice/private-project'");
  await cdp("Input.dispatchKeyEvent", { type: "keyDown", key: "Escape", code: "Escape", windowsVirtualKeyCode: 27 });
  await cdp("Input.dispatchKeyEvent", { type: "keyUp", key: "Escape", code: "Escape", windowsVirtualKeyCode: 27 });
  await new Promise(resolve => setTimeout(resolve, 200));
  await check("Escape closes the picker and updates its trigger", "!document.getElementById('project-menu').matches(':popover-open') && document.getElementById('project-trigger').getAttribute('aria-expanded') === 'false'");
  await evaluate("document.getElementById('project-trigger').click()");
  for (let i = 0; i < 100 && !await evaluate("state.repositoryPage > 0 && !state.repositoriesLoading"); i++) await new Promise(resolve => setTimeout(resolve, 20));
  await new Promise(resolve => setTimeout(resolve, 200));
  const selectedProjectScreenshot = await cdp("Page.captureScreenshot", { format: "png" });
  const selectedProjectFile = path.join(temp, "code-project-selected.png");
  fs.writeFileSync(selectedProjectFile, Buffer.from(selectedProjectScreenshot.data, "base64"));
  console.log("Screenshot: " + selectedProjectFile);
  await evaluate("document.getElementById('project-search').value='no-matching-repository'; renderRepositories()");
  await check("empty search keeps the clear project action available", "!document.querySelector('#project-list .project-option') && document.getElementById('project-status').textContent.includes('没有匹配') && !document.getElementById('project-clear').disabled && document.getElementById('project-clear').getBoundingClientRect().height > 0");
  await evaluate("document.getElementById('project-clear').click()");
  for (let i = 0; i < 100 && await evaluate("state.repositorySaving"); i++) await new Promise(resolve => setTimeout(resolve, 20));
  await check("clearing a project updates task and label", "state.task.repository === '' && document.getElementById('project-label').textContent === '选择项目'");
  await check("clearing repository immediately moves the chat to unassigned", "document.querySelectorAll('#task-list .task-project-group').length === 2 && document.querySelector('#task-list .task-project-group:last-child').getAttribute('aria-label') === '未选择项目' && document.querySelector('#task-list .task-project-group:last-child .task[aria-current=true]')");
  await evaluate("selectRepository('alice/private-project')");
  await check("new chat persists code mode", "state.task.mode === 'code' && state.currentId === 'created-1' && prompt.value === '编程草稿' && state.pending[0].name === '编程附件.txt'");
  await evaluate("goHome(); switchMode('work')");
  await check("work mode hides project controls", "document.getElementById('code-composer-tools').hidden");
  await check("new code chat stays out of work list", "state.tasks.every(task => (task.mode || 'work') === 'work') && !state.tasks.some(task => task.id === 'created-1') && prompt.value === '工作草稿'");
  listDelays.code = 180;
  listDelays.work = 30;
  await evaluate("Promise.all([switchMode('code'), switchMode('work')])");
  await check("slow previous mode response cannot replace active list", "state.mode === 'work' && state.tasks.length === 2 && !state.tasks.some(task => task.mode === 'code')");
  listDelays.code = 800;
  await evaluate("void (window.modeSwitchRequest = switchMode('code'))");
  await check("mode switch immediately shows history skeleton rows", "document.querySelectorAll('#task-list .task-skeleton-row').length === 6 && document.getElementById('task-list').getAttribute('aria-busy') === 'true' && !document.querySelector('#task-list .task') && getComputedStyle(document.querySelector('#task-list .skeleton-bar')).animationName === 'skeleton-shimmer'");
  await check("routine renders preserve the running skeleton animation", "(() => { const skeleton = document.querySelector('.task-list-skeleton'); renderTasks(); return skeleton === document.querySelector('.task-list-skeleton'); })()");
  await evaluate("window.modeSwitchRequest");
  await check("loaded history replaces skeleton with project groups", "!document.querySelector('.task-list-skeleton') && document.getElementById('task-list').getAttribute('aria-busy') === 'false' && document.querySelector('#task-list .task-project-group .task')");
  await evaluate("switchMode('work')");
  listDelays.code = 100;
  listDelays.work = 800;
  await evaluate("void (window.oldModeRequest = switchMode('code')); void (window.modeSwitchRequest = switchMode('work'))");
  await evaluate("window.oldModeRequest");
  await check("stale response cannot clear the current history skeleton", "state.mode === 'work' && state.tasksLoading && document.querySelectorAll('#task-list .task-skeleton-row').length === 6");
  await evaluate("window.modeSwitchRequest");
  await check("work history also replaces skeleton when ready", "!state.tasksLoading && !document.querySelector('.task-list-skeleton') && document.querySelectorAll('#task-list > .task').length === 2");
  listDelays.code = 0;
  listDelays.work = 0;
  listFailure = true;
  await evaluate("switchMode('code')");
  await check("failed history load clears skeleton and displays error", "!state.tasksLoading && !document.querySelector('.task-list-skeleton') && document.getElementById('task-list').getAttribute('aria-busy') === 'false' && document.getElementById('banner').textContent.includes('聊天记录加载失败')");
  listFailure = false;
  await evaluate("clearBanner(); switchMode('work')");
  await evaluate("createTask()");
  assert.equal(JSON.parse(requests.filter(req => req.method === "POST" && req.path === "/api/tasks").at(-1).body).mode, "work");
  await check("new work chat retains work draft", "state.task.mode === 'work' && prompt.value === '工作草稿' && state.pending[0].name === '工作附件.txt'");
  await evaluate("goHome(); switchMode('code')");
  await cdp("Page.reload");
  await new Promise(resolve => setTimeout(resolve, 350));
  for (let i = 0; i < 100; i++) {
    if (await evaluate("document.getElementById('app')?.getAttribute('aria-busy') === 'false'")) break;
    await new Promise(resolve => setTimeout(resolve, 100));
  }
  await check("reload restores selected mode and isolated list", "state.mode === 'code' && state.tasks.length === 2 && state.tasks.every(task => task.mode === 'code') && document.querySelector('.home-mode-switch [data-mode=code]').getAttribute('aria-pressed') === 'true'");
  await check("reload restores saved project grouping", "document.querySelectorAll('#task-list .task-project-group').length === 1 && document.querySelector('#task-list .task-project-group').getAttribute('aria-label') === 'alice/private-project' && document.querySelector('#task-list .task-project-count').textContent === '2'");
  for (const [width, height] of [[320, 740], [390, 844], [393, 852], [768, 1024], [844, 390], [1280, 480], [1280, 900], [1920, 1080]]) {
    await cdp("Emulation.setDeviceMetricsOverride", { width, height, deviceScaleFactor: 1, mobile: width <= 800 });
    await evaluate("new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))");
    await check(`mode switch occupies mobile logo position at ${width}x${height}`, `(() => {
      const capsule = document.querySelector('.home-mode-switch');
      if (innerWidth > 800) return capsule.parentElement.id === 'workspace';
      const rect = capsule.getBoundingClientRect();
      const sidebar = document.getElementById('sidebar-toggle').getBoundingClientRect();
      const create = document.getElementById('new-task-mobile').getBoundingClientRect();
      return capsule.parentElement.classList.contains('mobile-bar') && !document.querySelector('.mobile-brand')
        && Math.abs(rect.top + rect.height / 2 - sidebar.top - sidebar.height / 2) < 1
        && Math.abs(rect.top + rect.height / 2 - create.top - create.height / 2) < 1
        && rect.left >= sidebar.right + 6 && rect.right <= create.left - 6;
    })()`);
    await check(`slider stays inside capsule at ${width}x${height}`, `(() => {
      const capsule = document.querySelector('.home-mode-switch');
      const rect = capsule.getBoundingClientRect();
      const slider = getComputedStyle(capsule, '::before');
      const sliderWidth = parseFloat(slider.width);
      const sliderHeight = parseFloat(slider.height);
      return Math.abs(sliderWidth - (rect.width - 4) / 3) < 1
        && Math.abs(sliderHeight - (rect.height - 4)) < 1
        && rect.left >= 0 && rect.right <= innerWidth
        && rect.bottom <= document.querySelector('.hero').getBoundingClientRect().top
        && document.documentElement.scrollWidth === innerWidth;
    })()`);
    await check(`slider animates within capsule at ${width}x${height}`, `(async () => {
      const capsule = document.querySelector('.home-mode-switch');
      await new Promise(resolve => setTimeout(resolve, 260));
      const start = new DOMMatrix(getComputedStyle(capsule, '::before').transform).m41;
      const next = state.mode === 'code' ? 'work' : 'code';
      capsule.querySelector('[data-mode=' + next + ']').click();
      await new Promise(resolve => setTimeout(resolve, 60));
      const mid = new DOMMatrix(getComputedStyle(capsule, '::before').transform).m41;
      await new Promise(resolve => setTimeout(resolve, 260));
      const end = new DOMMatrix(getComputedStyle(capsule, '::before').transform).m41;
      return mid > Math.min(start, end) && mid < Math.max(start, end)
        && Math.abs(end - (next === 'code' ? (capsule.clientWidth - 4) / 3 : 0)) < 1;
    })()`);
    await check(`Nami keeps the subscription offer centered and reachable at ${width}x${height}`, `(async () => {
      const capsule = document.querySelector('.home-mode-switch');
      const button = capsule.querySelector('[data-mode=nami]');
      button.click();
      await new Promise(resolve => setTimeout(resolve, 260));
      const slider = getComputedStyle(capsule, '::before');
      const notice = document.getElementById('nami-notice');
      const area = notice.getBoundingClientRect();
      const content = notice.querySelector('.nami-content').getBoundingClientRect();
      const purchase = document.getElementById('nami-purchase');
      purchase.scrollIntoView({ block: 'nearest' });
      const purchaseBounds = purchase.getBoundingClientRect();
      return Math.abs(new DOMMatrix(slider.transform).m41 - 2 * parseFloat(slider.width)) < 1
        && Math.abs(content.left + content.width / 2 - area.left - area.width / 2) < 1
        && content.top >= capsule.getBoundingClientRect().bottom
        && purchaseBounds.top >= area.top && purchaseBounds.bottom < area.bottom + 1
        && notice.scrollWidth === notice.clientWidth && document.documentElement.scrollWidth === innerWidth
        && !document.getElementById('nami-purchase-status').textContent;
    })()`);
    if (width === 1920 || width === 390) {
      const screenshot = await cdp("Page.captureScreenshot", { format: "png" });
      const file = path.join(temp, `nami-subscription-${width}.png`);
      fs.writeFileSync(file, Buffer.from(screenshot.data, "base64"));
      console.log("Screenshot: " + file);
    }
    await evaluate("switchMode(state.mode)");
  }
  await evaluate("goHome(); switchMode('code')");
  await evaluate("openTask('code-chat')");
  githubConnected = false;
  await evaluate("refreshGitHubConnection()");
  await check("unlink closes the active code chat and restores the gate", "!state.currentId && !document.getElementById('github-code-gate').hidden && composerDisabled()");
  githubConnected = true;
  githubDelay = 120;
  await evaluate("window.lateGitHub = refreshGitHubConnection(); setGitHubConnection({connected:false,oauth_available:true}); lateGitHub");
  await check("an older connection response cannot undo a disconnect", "codeNeedsGitHub() && !state.github.connected");
  githubConnected = false;
  githubDelay = 0;
  await evaluate("refreshGitHubConnection()");
  for (const [width, height] of [[1920, 1080], [390, 844], [320, 740], [844, 390]]) {
    await cdp("Emulation.setDeviceMetricsOverride", { width, height, deviceScaleFactor: 1, mobile: width <= 800 });
    await evaluate("new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))");
    await check(`GitHub gate stays usable at ${width}x${height}`, `(() => {
      const card = document.querySelector('.github-code-permissions').getBoundingClientRect();
      const button = document.getElementById('github-code-connect');
      button.scrollIntoView({block:'nearest'});
      const rect = button.getBoundingClientRect();
      return document.documentElement.scrollWidth === innerWidth && card.left >= 0 && card.right <= innerWidth
        && rect.top >= 0 && rect.bottom <= innerHeight && rect.left >= 0 && rect.right <= innerWidth
        && getComputedStyle(document.querySelector('#split > .chat')).display === 'none'
        && document.querySelector('.home-mode-switch').getBoundingClientRect().bottom <= innerHeight;
    })()`);
    if (width === 1920 || width === 390) {
      const screenshot = await cdp("Page.captureScreenshot", { format: "png" });
      const file = path.join(temp, "github-code-gate-" + width + ".png");
      fs.writeFileSync(file, Buffer.from(screenshot.data, "base64"));
      console.log("Screenshot: " + file);
    }
  }
  // Fulfill the navigation locally; this test does not send requests to GitHub.
  let authorizeURL = "";
  const intercept = event => {
    const message = JSON.parse(event.data);
    if (message.method !== "Fetch.requestPaused") return;
    authorizeURL = message.params.request.url;
    cdp("Fetch.fulfillRequest", { requestId: message.params.requestId, responseCode: 200, responseHeaders: [{ name: "Content-Type", value: "text/html" }], body: Buffer.from("<p>GitHub authorization fixture</p>").toString("base64") }).catch(error => errors.push(error.message));
  };
  ws.addEventListener("message", intercept);
  await cdp("Fetch.enable", { patterns: [{ urlPattern: "https://github.com/login/oauth/authorize*", requestStage: "Request" }] });
  await evaluate("document.getElementById('github-code-connect').click()");
  for (let i = 0; i < 100 && !await evaluate("location.origin === 'https://github.com'"); i++) await new Promise(resolve => setTimeout(resolve, 20));
  assert.equal(new URL(authorizeURL).pathname, "/login/oauth/authorize");
  await cdp("Fetch.disable");
  ws.removeEventListener("message", intercept);
  githubConnected = true;
  await cdp("Page.navigate", { url: "http://127.0.0.1:" + server.address().port + "/?github=connected" });
  for (let i = 0; i < 100 && !await evaluate("document.getElementById('app')?.getAttribute('aria-busy') === 'false'"); i++) await new Promise(resolve => setTimeout(resolve, 20));
  await check("authorization returns to unlocked programming without opening settings", "state.mode === 'code' && state.github.connected && document.getElementById('github-code-gate').hidden && !composerDisabled() && !location.search && !document.getElementById('settings-dialog')");
  superMika = true;
  await cdp("Page.reload");
  for (let i = 0; i < 100 && !await evaluate("document.getElementById('app')?.getAttribute('aria-busy') === 'false' && state.account?.supermika"); i++) await new Promise(resolve => setTimeout(resolve, 20));
  await evaluate("switchMode('nami')");
  await check("SuperMika opens the Nami composer and can select Ultra", `state.mode === 'nami'
    && document.getElementById('nami-notice').hidden
    && !document.getElementById('model-option-ultra').hidden
    && getComputedStyle(document.getElementById('split')).display !== 'none'
    && !composerDisabled()`);
  await evaluate("modelSelect.value = ultraModel; modelSelect.dispatchEvent(new Event('change')); createTask()");
  const namiRequest = requests.findLast(req => req.path === "/api/tasks" && req.method === "POST");
  assert.equal(JSON.parse(namiRequest.body).mode, "nami");
  assert.equal(JSON.parse(namiRequest.body).model, "gpt-6.2-sol");
  await cdp("Page.reload");
  for (let i = 0; i < 100 && !await evaluate("document.getElementById('app')?.getAttribute('aria-busy') === 'false' && state.account?.supermika"); i++) await new Promise(resolve => setTimeout(resolve, 20));
  await check("Nami reload restores only Nami history", "state.mode === 'nami' && state.tasks.length === 1 && state.tasks[0].mode === 'nami'");
  assert.deepEqual(errors, [], "no uncaught frontend errors");
  console.log("PASS no uncaught frontend errors");
} finally {
  if (ws) ws.close();
  browser.kill();
  server.closeAllConnections();
  server.close();
}
