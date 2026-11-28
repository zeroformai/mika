// Verify retry rendering using the production conversation reducers.
import assert from "node:assert/strict";
import fs from "node:fs";
import vm from "node:vm";

const source = fs.readFileSync(new URL("../static/app.js", import.meta.url), "utf8");
const extract = (name, next) => source.slice(source.indexOf(`function ${name}(`), source.indexOf(`function ${next}(`));
const state = { events: [], pendingUser: "", stopping: false };
const context = vm.createContext({ state, fileTouched: () => "", needsWait: () => false, isDesktopWork: () => false });
vm.runInContext(extract("conversationItems", "coarseAction") + extract("agentWorkingStatus", "stopWaitCarousel"), context);
const items = () => vm.runInContext("conversationItems()", context);

state.events = [
  { seq: 1, type: "user", text: "修复代码" },
  { seq: 2, type: "assistant", text: "已完成第一步" },
  { seq: 3, type: "delta", name: "reasoning", text: "未完成的推理" },
  { seq: 4, type: "delta", name: "content", text: "断流前的半句话" },
  { seq: 5, type: "retry", name: "completion", text: "模型请求失败，正在自动重试（1/3）…" },
];
assert.deepEqual(Array.from(items(), item => item.text || item.content), ["修复代码", "已完成第一步"]);
assert.equal(vm.runInContext("agentWorkingStatus().label", context), state.events.at(-1).text);
state.events.push(
  { seq: 6, type: "delta", name: "content", text: "修复完成" },
  { seq: 7, type: "assistant", text: "修复完成" },
  { seq: 8, type: "done" },
);
assert.deepEqual(Array.from(items(), item => item.text || item.content), ["修复代码", "已完成第一步", "修复完成"]);

state.events = [
  { seq: 1, type: "user", text: "修复代码" },
  { seq: 2, type: "delta", name: "content", text: "检查文件" },
  { seq: 3, type: "assistant", text: "检查文件" },
  { seq: 4, type: "tool_call", name: "read_file" },
  { seq: 5, type: "tool_result", name: "read_file", ok: false },
  { seq: 6, type: "delta", name: "content", text: "暂时失败的回答" },
  { seq: 7, type: "retry", name: "tool", text: "操作失败，正在自动修复…" },
  { seq: 8, type: "delta", name: "content", text: "修复后成功" },
  { seq: 9, type: "assistant", text: "修复后成功" },
];
assert.deepEqual(Array.from(items(), item => item.text || item.content), ["修复代码", "检查文件", "修复后成功"]);
console.log("PASS retry status, partial stream cleanup and completed step preservation");
