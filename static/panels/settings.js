// This module and its markup are requested only when settings are opened.
let showSettings;
let usernamePolicyRequest = null;

export function initialize() {
  bindSettings();
  bindPasswordChange();
  bindLoginEmailVerification();
}

function bindLoginEmailVerification() {
  const toggle = document.getElementById("settings-login-email-verification");
  const status = document.getElementById("settings-account-status");
  toggle.addEventListener("change", async () => {
    const enabled = toggle.checked;
    const previous = state.account?.login_email_verification !== false;
    toggle.disabled = true;
    status.textContent = "正在保存…";
    try {
      const result = await api("/api/me/security", {
        method: "PATCH",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ login_email_verification: enabled }),
      });
      state.account.login_email_verification = result.login_email_verification;
      toggle.checked = result.login_email_verification;
      status.textContent = result.login_email_verification
        ? "已开启，下次登录时需通过邮箱验证身份。"
        : "已关闭，下次登录时使用邮箱和密码即可登录。";
    } catch (error) {
      toggle.checked = previous;
      status.textContent = error.message;
    } finally {
      toggle.disabled = false;
    }
  });
}

export function open(section, detail) {
  showSettings(section, detail);
}

async function loadUsernamePolicy(dialog) {
  if (state.usernamePolicy) return;
  if (!usernamePolicyRequest) {
    usernamePolicyRequest = api("/api/username-policy").then(policy => {
      if (!Array.isArray(policy?.reserved_names) || !policy.leet_folds) throw new Error("用户名规则暂时无法加载");
      state.usernamePolicy = policy;
    }).finally(() => { usernamePolicyRequest = null; });
  }
  try {
    await usernamePolicyRequest;
    if (dialog.open) document.getElementById("settings-username").dispatchEvent(new Event("input"));
  } catch {
    if (dialog.open) document.getElementById("settings-profile-status").textContent = "用户名规则暂时无法加载，保存时由服务器校验。";
  }
}

function bindPasswordChange() {
  const dialog = document.getElementById("settings-password-dialog");
  const form = document.getElementById("settings-password-form");
  const trigger = document.getElementById("settings-password-edit");
  const status = document.getElementById("settings-password-status");
  const current = document.getElementById("settings-password-current");
  const next = document.getElementById("settings-password-new");
  const confirm = document.getElementById("settings-password-confirm");
  const save = document.getElementById("settings-password-save");
  let saving = false;
  trigger.addEventListener("click", () => {
    form.reset();
    status.textContent = "";
    document.getElementById("settings-account-status").textContent = "";
    if (!dialog.open) dialog.showModal();
  });
  document.getElementById("settings-password-cancel").addEventListener("click", () => {
    if (!saving) dialog.close();
  });
  dialog.addEventListener("cancel", (event) => {
    if (saving) event.preventDefault();
  });
  dialog.addEventListener("click", (event) => {
    if (event.target !== dialog || saving) return;
    const rect = dialog.getBoundingClientRect();
    if (event.clientX < rect.left || event.clientX > rect.right || event.clientY < rect.top || event.clientY > rect.bottom) dialog.close();
  });
  dialog.addEventListener("close", () => {
    form.reset();
    status.textContent = "";
    if (document.getElementById("settings-dialog").open) trigger.focus({ preventScroll: true });
  });
  form.addEventListener("input", () => { status.textContent = ""; });
  form.addEventListener("submit", async (event) => {
    event.preventDefault();
    if (saving) return;
    if ([...next.value].length < 8 || !/[a-z]/i.test(next.value) || !/[0-9]/.test(next.value)) {
      status.textContent = "新密码至少 8 个字符，需同时包含英文字母和数字。";
      next.focus();
      return;
    }
    if (new TextEncoder().encode(next.value).length > 72) {
      status.textContent = "新密码太长，请使用不超过 72 字节的密码。";
      next.focus();
      return;
    }
    if (next.value !== confirm.value) {
      status.textContent = "两次输入的新密码不一致";
      confirm.focus();
      return;
    }
    const body = JSON.stringify({ current_password: current.value, new_password: next.value, confirm_password: confirm.value });
    saving = true;
    for (const control of form.elements) control.disabled = true;
    trigger.disabled = true;
    save.textContent = "保存中…";
    status.textContent = "";
    try {
      const result = await api("/api/me/password", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body,
      });
      document.getElementById("settings-account-status").textContent = result.message;
      state.account.password_upgrade_required = false;
      dialog.close();
    } catch (error) {
      status.textContent = error.message;
    } finally {
      saving = false;
      for (const control of form.elements) control.disabled = false;
      trigger.disabled = false;
      save.textContent = "保存";
    }
  });
}

export function renderSettings() {
  const supported = notificationsSupported();
  document.getElementById("settings-notify").checked = state.notifyOn;
  document.getElementById("settings-notify").disabled = !supported;
  document.getElementById("settings-notify-description").textContent = !supported
    ? "当前浏览器不支持通知"
    : window.Notification.permission === "denied"
      ? "通知权限已被关闭，请在浏览器的网站设置中允许通知"
      : "任务在后台完成时，发送浏览器通知";
  document.getElementById("settings-enter").checked = preferences.enterToSend;
  document.getElementById("settings-examples").checked = preferences.showExamples;
  const email = state.account?.email || "";
  document.getElementById("settings-account-name").textContent = accountName();
  document.getElementById("settings-account-email").textContent = email;
  const loginEmailVerification = document.getElementById("settings-login-email-verification");
  if (!loginEmailVerification.disabled) loginEmailVerification.checked = state.account?.login_email_verification !== false;
}

function bindUsage(dialog) {
  const status = document.getElementById("usage-status");
  const limits = document.getElementById("usage-limits");
  const refresh = document.getElementById("usage-refresh");
  let data = null;
  let receivedAt = 0;
  let loading = false;
  let timer = null;
  const active = () => dialog.open && !document.getElementById("settings-usage").hidden;
  const render = () => {
    if (!data) return;
    const now = Date.parse(data.server_now) + performance.now() - receivedAt;
    for (const [kind, prefix] of [["five_hour", "usage-five-hour"], ["weekly", "usage-weekly"]]) {
      const window = data.windows.find(item => item.kind === kind);
      const remaining = Math.max(0, Math.min(100, window.remaining_percent));
      const reset = document.getElementById(prefix + "-reset");
      if (!window.resets_at) {
        reset.textContent = "首次使用后开始计时";
        reset.removeAttribute("title");
      } else {
        const minutes = Math.max(0, Math.ceil((Date.parse(window.resets_at) - now) / 60_000));
        const days = Math.floor(minutes / 1440);
        const hours = Math.floor(minutes % 1440 / 60);
        const mins = minutes % 60;
        const duration = days ? `${days}天${hours}小时` : hours ? `${hours}小时${mins}分钟` : `${mins}分钟`;
        reset.textContent = minutes ? `${duration} 后重置` : "正在更新额度…";
        reset.title = new Date(window.resets_at).toLocaleString("zh-CN");
      }
      document.getElementById(prefix + "-remaining").textContent = `剩余 ${remaining}%`;
      document.getElementById(prefix + "-bar").value = remaining;
    }
  };
  const load = async () => {
    if (loading) return;
    loading = true;
    refresh.disabled = true;
    limits.setAttribute("aria-busy", "true");
    status.textContent = "正在加载使用情况…";
    try {
      const result = await api("/api/usage");
      if (!Number.isFinite(Date.parse(result?.server_now)) || !["weekly", "five_hour"].every(kind => {
        const window = result?.windows?.find(item => item.kind === kind);
        return window && Number.isFinite(window.used) && Number.isFinite(window.limit) && window.limit > 0
          && Number.isFinite(window.remaining_percent) && (!window.resets_at || Number.isFinite(Date.parse(window.resets_at)));
      })) throw new Error("使用情况数据不完整，请重试");
      data = result;
      updateUsage(result);
      receivedAt = performance.now();
      render();
      limits.hidden = false;
      status.textContent = result.windows.some(item => item.reserved > 0) ? "任务正在执行，用量会在每次模型调用结束后更新。" : "";
    } catch (error) {
      data = null;
      limits.hidden = true;
      status.textContent = error.message + "，可点击刷新重试。";
    } finally {
      loading = false;
      refresh.disabled = false;
      limits.setAttribute("aria-busy", "false");
    }
  };
  refresh.addEventListener("click", load);
  const stop = () => { clearInterval(timer); timer = null; };
  dialog.addEventListener("close", stop);
  return (selected) => {
    stop();
    if (!selected) return;
    void load();
    timer = setInterval(() => {
      if (!active()) { stop(); return; }
      render();
      if (data && performance.now() - receivedAt >= 30_000) void load();
    }, 1000);
  };
}

function bindGitHub(dialog) {
  const status = document.getElementById("github-status");
  const account = document.getElementById("github-account");
  const description = document.getElementById("github-description");
  const connect = document.getElementById("github-connect");
  const disconnect = document.getElementById("github-disconnect");
  const refresh = document.getElementById("github-refresh");
  let data = state.github;
  let busy = false;
  const render = () => {
    account.textContent = data?.connected ? "已连接 @" + data.account.login
      : data ? "尚未连接" : busy ? "正在读取连接状态…" : "连接状态读取失败";
    connect.textContent = data?.connected ? "重新授权 GitHub" : "连接 GitHub";
    connect.disabled = busy || !data?.oauth_available;
    disconnect.hidden = !data?.connected;
    disconnect.disabled = busy;
    refresh.disabled = busy;
    description.textContent = data && !data.oauth_available
      ? "管理员尚未开放 GitHub 授权，请稍后再试。"
      : "连接仅用于你自己的 Mika 账号。连接后新建任务，或恢复已有任务，即可使用。";
  };
  const run = async (operation, message = "") => {
    if (busy) return;
    busy = true;
    status.textContent = "";
    render();
    try {
      data = await operation();
      setGitHubConnection(data);
      status.textContent = message;
    } catch (error) {
      status.textContent = error.message;
    } finally {
      busy = false;
      render();
    }
  };
  const load = () => run(() => gitHubAPI());
  refresh.addEventListener("click", load);
  connect.addEventListener("click", async () => {
    if (busy) return;
    busy = true;
    status.textContent = "正在前往 GitHub…";
    render();
    try {
      await startGitHubAuthorization();
    } catch (error) {
      status.textContent = error.message;
      busy = false;
      render();
    }
  });
  disconnect.addEventListener("click", () => run(
    () => gitHubAPI("/api/me/github", { method: "DELETE" }),
    "已断开 GitHub，任务的后续调用将无法访问该账号。"
  ));
  let handledReturn = false;
  return active => {
    if (!active) return;
    const query = new URL(location.href);
    const outcome = query.searchParams.get("github");
    const message = { connected: "GitHub 已连接。新建任务或恢复已有任务后即可使用。", denied: "已取消 GitHub 授权。", failed: "GitHub 授权未完成，请重新连接。" }[outcome];
    if (!handledReturn && outcome) {
      handledReturn = true;
      query.searchParams.delete("github");
      history.replaceState(null, "", query.pathname + query.search + query.hash);
      run(() => gitHubAPI(), message || "");
    } else { load(); }
  };
}

function bindSettings() {
  const dialog = document.getElementById("settings-dialog");
  const selectUsage = bindUsage(dialog);
  const selectConnections = bindGitHub(dialog);
  const tabs = [...dialog.querySelectorAll("[role='tab']")];
  const selectTab = (tab) => {
    for (const item of tabs) {
      const selected = item === tab;
      item.setAttribute("aria-selected", String(selected));
      item.tabIndex = selected ? 0 : -1;
      document.getElementById(item.getAttribute("aria-controls")).hidden = !selected;
    }
    selectUsage(tab.id === "settings-usage-tab");
    selectConnections(tab.id === "settings-connections-tab");
  };
  showSettings = (section = "general", detail = "") => {
    selectTab(tabs.find(tab => tab.id === "settings-" + section + "-tab") || tabs[0]);
    renderSettings();
    document.getElementById("settings-status").textContent = "";
    if (!dialog.open) dialog.showModal();
    if (detail === "password") document.getElementById("settings-password-edit").click();
  };
  document.getElementById("settings-back").addEventListener("click", () => {
    dialog.close();
    goHome();
  });
  dialog.addEventListener("close", () => {
    const avatar = document.getElementById("account-trigger");
    const target = window.matchMedia("(max-width: 800px)").matches && !document.getElementById("sidebar-drawer").open
      ? document.getElementById("sidebar-toggle") : avatar;
    target.focus({ preventScroll: true });
  });
  dialog.addEventListener("click", (event) => {
    if (event.target !== dialog) return;
    const rect = dialog.getBoundingClientRect();
    if (event.clientX < rect.left || event.clientX > rect.right || event.clientY < rect.top || event.clientY > rect.bottom) dialog.close();
  });
  tabs.forEach((tab, index) => {
    tab.addEventListener("click", () => selectTab(tab));
    tab.addEventListener("keydown", (event) => {
      if (!["ArrowUp", "ArrowDown", "Home", "End"].includes(event.key)) return;
      event.preventDefault();
      const next = event.key === "Home" ? 0 : event.key === "End" ? tabs.length - 1
        : (index + (event.key === "ArrowUp" ? -1 : 1) + tabs.length) % tabs.length;
      selectTab(tabs[next]);
      tabs[next].focus();
    });
  });
  for (const [id, key] of [["settings-enter", "enterToSend"], ["settings-examples", "showExamples"]]) {
    document.getElementById(id).addEventListener("change", (event) => {
      preferences[key] = event.target.checked;
      applyPreferences();
      let message = "设置已保存";
      try {
        localStorage.setItem(settingsStorageKey(), JSON.stringify(preferences));
      } catch {
        message = "设置已生效，浏览器无法保存，刷新后将恢复默认值。";
      }
      document.getElementById("settings-status").textContent = message;
    });
  }
  document.getElementById("settings-notify").addEventListener("change", async (event) => {
    const control = event.target;
    control.disabled = true;
    try {
      await toggleNotify();
    } finally {
      renderSettings();
    }
  });
  document.getElementById("settings-logout").addEventListener("click", () => {
    dialog.close();
    document.getElementById("logout-trigger").click();
  });
  let savingProfile = false;
  const profileDialog = document.getElementById("settings-profile-dialog");
  document.getElementById("settings-username").addEventListener("input", () => {
    const input = document.getElementById("settings-username");
    const message = input.value ? usernameUpdateProblem(input.value) : "";
    input.setAttribute("aria-invalid", String(Boolean(message)));
    document.getElementById("settings-profile-status").textContent = message;
  });
  document.getElementById("settings-profile-edit").addEventListener("click", () => {
    if (savingProfile) return;
    document.getElementById("settings-username").value = accountName();
    document.getElementById("settings-username").setAttribute("aria-invalid", "false");
    document.getElementById("settings-profile-status").textContent = "";
    if (!profileDialog.open) profileDialog.showModal();
    document.getElementById("settings-username").select();
    void loadUsernamePolicy(profileDialog);
  });
  document.getElementById("settings-profile-cancel").addEventListener("click", () => profileDialog.close());
  profileDialog.addEventListener("click", (event) => {
    if (event.target !== profileDialog) return;
    const rect = profileDialog.getBoundingClientRect();
    if (event.clientX < rect.left || event.clientX > rect.right || event.clientY < rect.top || event.clientY > rect.bottom) profileDialog.close();
  });
  document.getElementById("settings-profile-form").addEventListener("submit", async (event) => {
    event.preventDefault();
    if (savingProfile) return;
    const input = document.getElementById("settings-username");
    const username = input.value;
    const status = document.getElementById("settings-profile-status");
    const message = usernameUpdateProblem(input.value);
    input.setAttribute("aria-invalid", String(Boolean(message)));
    if (message) {
      status.textContent = message;
      input.focus();
      return;
    }
    const button = document.getElementById("settings-profile-save");
    savingProfile = true;
    input.disabled = true;
    button.disabled = true;
    document.getElementById("settings-profile-edit").disabled = true;
    button.textContent = "保存中…";
    status.textContent = "";
    try {
      state.account = await api("/api/me", {
        method: "PATCH",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ username }),
      });
      input.value = accountName();
      renderAccount();
      renderSettings();
      profileDialog.close();
    } catch (error) {
      status.textContent = error.message;
    } finally {
      savingProfile = false;
      input.disabled = false;
      button.disabled = false;
      document.getElementById("settings-profile-edit").disabled = false;
      button.textContent = "保存";
    }
  });
}

function usernameProblem(raw) {
  const chars = [...raw];
  const policy = state.usernamePolicy;
  let marks = 0;
  for (let i = 0; i < chars.length; i += 1) {
    const char = chars[i];
    if (char === "\u200d") {
      let left = i - 1;
      while (left >= 0 && /[\p{M}\u{1f3fb}-\u{1f3ff}]/u.test(chars[left])) left -= 1;
      if (left >= 0 && i + 1 < chars.length && /\p{So}/u.test(chars[left]) && /\p{So}/u.test(chars[i + 1])) {
        marks = 0;
        continue;
      }
    }
    const variation = /[\ufe0e\ufe0f]/u.test(char) && i > 0 && /[\p{S}0-9#*]/u.test(chars[i - 1]);
    if (!/[\p{L}\p{M}\p{N}\p{P}\p{S}\p{Zs}]/u.test(char) || /\s/u.test(char) && char !== " " ||
        /[\ufffd\u2800]/u.test(char) || /\p{Default_Ignorable_Code_Point}/u.test(char) && !variation) {
      return "用户名不能包含换行、控制字符或不可见字符";
    }
    if (/\p{M}/u.test(char)) {
      marks += 1;
      if (i === 0 || chars[i - 1] === " " || marks > (policy?.max_combining_marks ?? 4)) return "用户名不能以组合符号开头或包含过多叠加符号";
    } else {
      marks = 0;
    }
  }
  const normalized = raw.normalize("NFKD");
  if (/[<>`\\/∕⁄⧵∖]/u.test(normalized)) return "用户名不能包含尖括号、斜杠或反引号";
  const username = raw.replace(/^ +| +$/g, "");
  if ([...username].length < (policy?.min_length ?? 1) || [...username].length > (policy?.max_length ?? 32)) return "用户名需为 1–32 个字符";
  if ((policy?.disallow_han ?? true) && usernameHasChinese(username)) return "新用户名不能包含中文，旧用户名可保留原样";
  const folded = [...normalized.toLowerCase()].map(char => policy?.character_folds?.[char] ?? char).join("");
  const key = folded.replace(/[^\p{L}\p{N}]/gu, "");
  if (!key && !/\p{S}/u.test(username)) return "用户名需包含文字、数字或表情";
  // Policy fetch failure only removes local word hints; the server still checks.
  if (!policy) return "";
  let tokens = "";
  for (const char of folded) {
    if (/[a-z\p{N}]/u.test(char) || policy.leet_folds[char]) tokens += char;
    else if (!/\p{M}/u.test(char)) tokens += " ";
  }
  const tokensList = tokens.split(/ +/u);
  const words = tokensList.concat(key, tokensList.join(""));
  const leetKey = value => [...value].map(char => policy.leet_folds[char] ?? char).join("");
  const matchesWord = list => words.some(word => {
    const trimmed = word.replace(/^\p{N}+|\p{N}+$/gu, "");
    return [word, trimmed, leetKey(word), leetKey(trimmed)].some(variant => list.includes(variant));
  });
  const phraseKey = key.replace(/\p{N}/gu, "");
  const phraseKeys = [key, phraseKey, leetKey(key), leetKey(tokens.replace(/ /g, ""))];
  const matchesFragment = list => list.some(word => phraseKeys.some(candidate => candidate.includes(word)));
  if (matchesFragment(policy.reserved_fragments) || matchesWord(policy.reserved_names)) return "用户名不能使用官方、客服或管理员等保留名称";
  if (matchesFragment(policy.blocked_fragments) || matchesWord(policy.blocked_words)) return "用户名包含不合规内容，请更换";
  return "";
}

function usernameHasChinese(value) {
  return /\p{Script=Han}/u.test(value) || /\p{Script=Han}/u.test(value.normalize("NFKD"));
}

function usernameUpdateProblem(raw) {
  const existing = state.account?.username;
  if (raw === existing && usernameHasChinese(existing)) return "";
  return usernameProblem(raw);
}

