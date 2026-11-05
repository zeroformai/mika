// Focused browser checks against the real frontend and a local mock API.
// Run with Node 24+: node scripts/test-composer-attachments.mjs
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import fs from "node:fs";
import http from "node:http";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const temp = fs.mkdtempSync(path.join(os.tmpdir(), "mika-attachments-"));
const chrome = process.env.CHROME_PATH || [
  "C:/Program Files/Google/Chrome/Application/chrome.exe",
  "C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe",
].find(file => fs.existsSync(file));
assert.ok(chrome, "Chrome/Edge is required (or set CHROME_PATH)");
const requests = [];
let rejectUpload = false;
const task = { id: "attachments-test", title: "附件测试", status: "running", title_auto: false };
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
      return;
    }
    if (url.pathname.endsWith("/files") && req.method === "POST" && rejectUpload) {
      res.writeHead(500);
      res.end(JSON.stringify({ error: "测试上传失败" }));
      return;
    }
    const data = url.pathname === "/api/me" ? { id: "test", username: "附件测试", email: "test@example.com" }
      : url.pathname === "/api/health" ? { docker: "ready", model: "ready" }
      : url.pathname === "/api/tasks" ? (req.method === "POST" ? { task } : { tasks: [task] })
      : url.pathname === "/api/tasks/" + task.id ? { task, events: [], busy: false }
      : url.pathname.endsWith("/files") ? { path: "", entries: [] } : {};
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
  const uploads = () => requests.filter(req => req.method === "POST" && req.path.endsWith("/files"));
  const screenshot = async name => {
    const result = await cdp("Page.captureScreenshot", { format: "png" });
    fs.writeFileSync(path.join(temp, name + ".png"), Buffer.from(result.data, "base64"));
  };
  const clickAt = async (x, y) => {
    await cdp("Input.dispatchMouseEvent", { type: "mousePressed", x, y, button: "left", clickCount: 1 });
    await cdp("Input.dispatchMouseEvent", { type: "mouseReleased", x, y, button: "left", clickCount: 1 });
  };
  await cdp("Runtime.enable");
  await cdp("Emulation.setDeviceMetricsOverride", { width: 1280, height: 900, deviceScaleFactor: 1, mobile: false });
  await cdp("Page.navigate", { url: "http://127.0.0.1:" + server.address().port });
  for (let i = 0; i < 100; i++) {
    if (await evaluate("document.getElementById('app')?.getAttribute('aria-busy') === 'false'")) break;
    await new Promise(resolve => setTimeout(resolve, 100));
  }
  await check("frontend boot", "document.getElementById('app').getAttribute('aria-busy') === 'false'");
  await evaluate(`(async () => {
    const canvas = document.createElement('canvas'); canvas.width = 960; canvas.height = 640;
    const ctx = canvas.getContext('2d'); ctx.fillStyle = '#f4f0ff'; ctx.fillRect(0, 0, 960, 640);
    ctx.fillStyle = '#7960b0'; ctx.beginPath(); ctx.arc(480, 250, 110, 0, Math.PI * 2); ctx.fill();
    ctx.fillStyle = '#252933'; ctx.font = '64px sans-serif'; ctx.textAlign = 'center'; ctx.fillText('Mika', 480, 470);
    const blob = await new Promise(resolve => canvas.toBlob(resolve));
    window.testImage = new File([blob], '图片预览.png', { type: 'image/png' });
    const transfer = new DataTransfer(); transfer.items.add(window.testImage);
    transfer.items.add(new File(['audio'], 'AWM_枪声增强.wav', { type: 'audio/wav' }));
    transfer.items.add(new File(['notes'], '这是一份很长很长的文件名-附件检查.txt', { type: 'text/plain' }));
    const input = document.getElementById('file-input'); input.files = transfer.files; input.dispatchEvent(new Event('change'));
    prompt.value = '查看图片与文件'; prompt.dispatchEvent(new Event('input'));
    await document.querySelector('.chip-thumb').decode();
  })()`);
  await check("image and typed file cards", "document.querySelectorAll('#pending .chip').length === 3 && document.querySelector('.chip-thumb').naturalWidth === 960 && !!document.querySelector('.chip-type.is-audio')");
  await check("attachments stay above text, hidden remove controls", "document.getElementById('pending').getBoundingClientRect().bottom < prompt.getBoundingClientRect().top && getComputedStyle(document.querySelector('.chip-remove')).opacity === '0'");
  assert.equal(uploads().length, 0);
  const rect = await evaluate("(() => { const r = document.querySelector('.chip').getBoundingClientRect(); return { x: r.x + 30, y: r.y + 30 }; })()");
  await cdp("Input.dispatchMouseEvent", { type: "mouseMoved", ...rect });
  await new Promise(resolve => setTimeout(resolve, 150));
  await check("hover reveals remove", "getComputedStyle(document.querySelector('.chip-remove')).opacity === '1'");
  await screenshot("desktop-cards");
  await clickAt(rect.x, rect.y);
  await check("lightbox uses original image", "document.getElementById('attachment-lightbox').matches(':modal') && document.getElementById('attachment-lightbox-image').src === document.querySelector('.chip-thumb').src");
  await check("lightbox fades and scales on entry", `(async () => {
    const dialog = document.getElementById('attachment-lightbox');
    const animations = dialog.getAnimations({ subtree: true });
    const properties = animations.map(animation => animation.transitionProperty);
    await Promise.allSettled(animations.map(animation => animation.finished));
    return properties.includes('opacity') && properties.includes('transform') && getComputedStyle(dialog).opacity === '1';
  })()`);
  await screenshot("lightbox");
  await cdp("Input.dispatchKeyEvent", { type: "keyDown", key: "Escape", code: "Escape", windowsVirtualKeyCode: 27 });
  await cdp("Input.dispatchKeyEvent", { type: "keyUp", key: "Escape", code: "Escape", windowsVirtualKeyCode: 27 });
  await check("Escape closes and restores focus", "!document.getElementById('attachment-lightbox').open && document.activeElement.matches('.chip-preview')");
  await check("closing retains the image until fade finishes", `(async () => {
    const dialog = document.getElementById('attachment-lightbox');
    const image = document.getElementById('attachment-lightbox-image');
    const retained = image.hasAttribute('src') && dialog.getClientRects().length > 0;
    const animations = dialog.getAnimations({ subtree: true });
    await Promise.allSettled(animations.map(animation => animation.finished));
    await new Promise(resolve => requestAnimationFrame(resolve));
    return retained && animations.some(animation => animation.transitionProperty === 'opacity') && !image.hasAttribute('src') && dialog.getClientRects().length === 0;
  })()`);
  await evaluate("document.querySelector('.chip-preview').click()");
  await clickAt(8, 8);
  await check("backdrop closes", "!document.getElementById('attachment-lightbox').open");
  await evaluate("document.querySelector('.chip-preview').click(); document.getElementById('attachment-lightbox-close').click()");
  await check("close button closes", "!document.getElementById('attachment-lightbox').open");
  await check("quick reopening preserves preview image", `(async () => {
    document.querySelector('.chip-preview').click();
    await new Promise(resolve => setTimeout(resolve, 280));
    const dialog = document.getElementById('attachment-lightbox');
    dialog.close();
    await new Promise(resolve => requestAnimationFrame(resolve));
    document.querySelector('.chip-preview').click();
    await Promise.allSettled(dialog.getAnimations({ subtree: true }).map(animation => animation.finished));
    return dialog.open && document.getElementById('attachment-lightbox-image').hasAttribute('src');
  })()`);
  await evaluate("document.getElementById('attachment-lightbox').close()");
  await cdp("Emulation.setEmulatedMedia", { features: [{ name: "prefers-reduced-motion", value: "reduce" }] });
  await check("reduced motion disables lightbox transitions", `(async () => {
    document.querySelector('.chip-preview').click();
    const dialog = document.getElementById('attachment-lightbox');
    const immediate = dialog.getAnimations({ subtree: true }).length === 0 && getComputedStyle(dialog).opacity === '1';
    dialog.close();
    await new Promise(resolve => requestAnimationFrame(resolve));
    return immediate && dialog.getClientRects().length === 0;
  })()`);
  await cdp("Emulation.setEmulatedMedia", { features: [] });
  await evaluate("document.querySelectorAll('.chip-remove')[2].click()");
  await check("remove keeps other attachments and text", "state.pending.length === 2 && prompt.value === '查看图片与文件' && !document.getElementById('attachment-lightbox').open");
  await evaluate("openTask('attachments-test')");
  await check("conversation does not upload homepage draft", "state.currentId === 'attachments-test' && state.pending.length === 0");
  await evaluate("receiveFiles([window.testImage], 'composer')");
  assert.equal(uploads().length, 0, "adding to existing conversation must not upload");
  await evaluate("goHome()");
  await check("homepage draft attachments restored", "state.pending.length === 2 && prompt.value === '查看图片与文件'");
  await evaluate("openTask('attachments-test')");
  await check("conversation attachments restored without upload", "state.pending.length === 1 && document.querySelectorAll('.chip').length === 1");
  assert.equal(uploads().length, 0);
  rejectUpload = true;
  await evaluate("prompt.value = '上传检查'; sendMessage()");
  await check("upload failure preserves attachments and text", "state.pending.length === 1 && prompt.value === '上传检查'");
  rejectUpload = false;
  await evaluate("sendMessage()");
  await check("send uploads then clears attachments", "state.pending.length === 0 && !prompt.value && !document.getElementById('pending').children.length");
  assert.equal(uploads().length, 2);
  assert.ok(uploads()[1].body.includes('filename="图片预览.png"'));
  const messageIndex = requests.findIndex(req => req.method === "POST" && req.path.endsWith("/messages"));
  assert.ok(messageIndex > requests.findLastIndex(req => req.method === "POST" && req.path.endsWith("/files")));
  await evaluate("goHome()");
  await cdp("Emulation.setDeviceMetricsOverride", { width: 390, height: 844, deviceScaleFactor: 1, mobile: true });
  await cdp("Emulation.setTouchEmulationEnabled", { enabled: true });
  await evaluate("receiveFiles(Array.from({ length: 20 }, (_, i) => new File(['x'], '测试附件-' + i + '.txt')), 'composer')");
  await check("mobile scrolls attachments without page overflow", "document.documentElement.scrollWidth === innerWidth && document.getElementById('pending').scrollWidth > document.getElementById('pending').clientWidth && getComputedStyle(document.querySelector('.chip-remove')).opacity === '1'");
  await screenshot("mobile-cards");
  await evaluate("state.pending = []; renderPending(); renderComposer(); receiveFiles([window.testImage], 'composer'); document.querySelector('.chip-preview').click()");
  await check("mobile lightbox fits viewport", "(() => { const r = document.getElementById('attachment-lightbox-image').getBoundingClientRect(); return r.left >= 0 && r.right <= innerWidth && r.top >= 0 && r.bottom <= innerHeight; })()");
  await screenshot("mobile-lightbox");
  await evaluate("document.getElementById('attachment-lightbox-close').click(); document.querySelector('.chip-remove').click()");
  await check("last removal hides attachment row", "state.pending.length === 0 && getComputedStyle(document.getElementById('pending')).display === 'none' && document.activeElement === prompt");
  await evaluate(`(() => {
    const data = new DataTransfer(); data.items.add(window.testImage);
    prompt.dispatchEvent(new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }));
    const dropped = new DataTransfer(); dropped.items.add(new File(['content'], '拖入文件.txt'));
    document.getElementById('composer').dispatchEvent(new DragEvent('drop', { dataTransfer: dropped, bubbles: true, cancelable: true }));
  })()`);
  await check("paste and drag use the same cards", "state.pending.length === 2 && document.querySelectorAll('#pending .chip-preview').length === 1");
  const beforeCreate = uploads().length;
  await evaluate("prompt.value = '首页创建并发送'; sendMessage()");
  await check("homepage send creates task and uploads attachments", "state.currentId === 'attachments-test' && state.pending.length === 0 && !prompt.value");
  assert.equal(uploads().length, beforeCreate + 1);
  assert.ok(uploads().at(-1).body.includes('filename="拖入文件.txt"'));
  await check("sent thumbnails release object URLs", "pendingThumbs.size === 0");
  assert.deepEqual(errors, [], "no uncaught frontend errors");
  console.log("PASS no uncaught frontend errors");
  console.log("Screenshots: " + temp);
} finally {
  if (ws) ws.close();
  browser.kill();
  server.closeAllConnections();
  server.close();
}
