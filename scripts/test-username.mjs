import assert from "node:assert/strict";
import fs from "node:fs";
import vm from "node:vm";

const root = new URL("../", import.meta.url);
const source = fs.readFileSync(new URL("static/panels/settings.js", root), "utf8");
const start = source.indexOf("function usernameProblem(raw) {");
const end = source.length;
assert.ok(start >= 0 && end > start, "username validator exists");
const state = { usernamePolicy: JSON.parse(fs.readFileSync(new URL("internal/host/username_policy.json", root), "utf8")) };
const context = vm.createContext({ state });
vm.runInContext(source.slice(start, end), context);
const messages = {
  "": "", length: "用户名需为 1–32 个字符",
  invisible: "用户名不能包含换行、控制字符或不可见字符",
  symbols: "用户名不能包含尖括号、斜杠或反引号",
  visible: "用户名需包含文字、数字或表情",
  reserved: "用户名不能使用官方、客服或管理员等保留名称",
  content: "用户名包含不合规内容，请更换",
  combining: "用户名不能以组合符号开头或包含过多叠加符号",
  chinese: "新用户名不能包含中文，旧用户名可保留原样",
};
const cases = JSON.parse(fs.readFileSync(new URL("internal/host/testdata/username_cases.json", root), "utf8"));
for (const { input, problem } of cases) {
  assert.equal(context.usernameProblem(input), messages[problem], JSON.stringify(input));
}
for (const name of ["reserved_names", "reserved_fragments", "blocked_words", "blocked_fragments"]) {
  const messageFor = input => context.usernameHasChinese(input) ? messages.chinese : name.startsWith("reserved") ? messages.reserved : messages.content;
  const seen = new Set();
  for (const word of state.usernamePolicy[name]) {
    assert.ok(!seen.has(word), `duplicate ${name} term ${word}`);
    seen.add(word);
    for (const input of [word, word.toUpperCase(), [...word].join("-")]) {
      assert.equal(context.usernameProblem(input), messageFor(input), JSON.stringify(input));
    }
  }
}
for (const [source, replacement] of Object.entries(state.usernamePolicy.character_folds)) {
  assert.equal([...source].length, 1, `fold source ${source}`);
  assert.equal([...replacement].length, 1, `fold replacement ${source}`);
}
assert.equal(context.usernameProblem("🌸".repeat(32)), "");
assert.equal(context.usernameProblem("🌸".repeat(33)), messages.length);
assert.equal(context.usernameProblem("\ud800"), messages.invisible);
state.usernamePolicy = null;
assert.equal(context.usernameProblem("海棠"), messages.chinese);
assert.equal(context.usernameProblem("海\u200b棠"), messages.invisible);
state.account = { username: "海棠 🌸" };
assert.equal(context.usernameUpdateProblem("海棠 🌸"), "");
assert.equal(context.usernameUpdateProblem("海棠"), messages.chinese);
assert.equal(context.usernameUpdateProblem("New中文"), messages.chinese);
assert.equal(context.usernameUpdateProblem("  海棠 🌸  "), messages.chinese);
assert.equal(context.usernameUpdateProblem("Alice 🌸"), "");
state.account = { username: "Alice 🌸" };
assert.equal(context.usernameUpdateProblem("海棠 🌸"), messages.chinese);
state.account = { username: "", email: "海棠@example.com" };
assert.equal(context.usernameUpdateProblem("海棠"), messages.chinese);
state.account = { username: "  旧名字  " };
assert.equal(context.usernameUpdateProblem("  旧名字  "), "");
assert.equal(context.usernameUpdateProblem("旧名字"), messages.chinese);
console.log(`Username validation: ${cases.length} shared cases and boundary/fallback checks passed.`);
