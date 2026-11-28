// Exercise the production Markdown link renderer and its task-scoped downloads.
import assert from "node:assert/strict";
import fs from "node:fs";
import vm from "node:vm";

const source = fs.readFileSync(new URL("../static/app.js", import.meta.url), "utf8");
const extract = (name, next) => source.slice(source.indexOf(`function ${name}(`), source.indexOf(`function ${next}(`));
const state = { currentId: "task-123" };
const context = vm.createContext({
  state, URL,
  isDesktopWork: () => false,
  document: { createElement: tag => ({ tag, prepend() {} }) },
  siteIcon: () => ({}),
});
vm.runInContext(extract("safeHttpUrl", "appendInline") + extract("workspaceDownload", "readMarkdownHeading"), context);
const read = text => vm.runInContext(`readLink(${JSON.stringify(text)}, 0)`, context);
const rawPath = "交付/结果 (1).zip";
const encoded = rawPath.split("/").map(part => encodeURIComponent(part).replace(/\(/g, "%28").replace(/\)/g, "%29")).join("/");
const download = read(`[下载压缩包](/workspace/${encoded})`).node;
assert.equal(download.href, "/api/tasks/task-123/file?path=" + encodeURIComponent(rawPath) + "&download=1");
assert.equal(download.download, "结果 (1).zip");
assert.equal(download.textContent, "下载压缩包");
assert.equal(download.target, undefined);
assert.equal(read("[下载](</workspace/report.zip>)").node.download, "report.zip");
assert.equal(read("[下载](/workspace/reports/result.ZIP)").node.download, "result.ZIP");

for (const path of [
  "/workspace/../secret.zip", "/workspace/%2e%2e/secret.zip",
  "/workspace/.mika/private.zip", "/workspace/nested/.git/private.zip",
  "/workspace/%5csecret.zip", "/workspace/%00secret.zip", "/workspace//secret.zip",
  "/workspace/report.txt", "/workspace/bad%escape.zip", "/workspace/report.zip?other=1",
  "javascript:alert%281%29", "//example.com/report.zip", "/api/admin/delete",
]) {
  assert.equal(read(`[下载](${path})`), null, path);
}
state.currentId = "other-task";
assert.match(read("[下载](/workspace/report.zip)").node.href, /^\/api\/tasks\/other-task\/file\?/);
state.currentId = "";
assert.equal(read("[下载](/workspace/report.zip)"), null);
const external = read("[来源](https://example.com/info)").node;
assert.equal(external.href, "https://example.com/info");
assert.equal(external.target, "_blank");
assert.equal(external.rel, "noopener noreferrer");
console.log("PASS archive download links, encoded filenames, task selection and unsafe link rejection");
