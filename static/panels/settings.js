// This module and its markup are requested only when settings are opened.
let showSettings;
let usernamePolicyRequest = null;

export function initialize() {
  const description = document.getElementById("usage-description");
  if (ultraOnly) {
    description.textContent = "Ultra 任务使用当前账号的额度。";
  } else {
    const allowance = state.account?.supermika === true ? "Pro 和 Ultra 共享当前账号的使用额度。" : "Pro 使用当前账号的额度。";
    description.textContent = allowance + (liteDisabled ? "" : "Lite 不消耗额度。");
  }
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
  const casdoorAccountURL = state.account?.casdoor_account_url;
  document.getElementById("settings-local-password").hidden = !!casdoorAccountURL;
  document.getElementById("settings-local-email-verification").hidden = !!casdoorAccountURL;
  document.getElementById("settings-casdoor-account").hidden = !casdoorAccountURL;
  if (casdoorAccountURL) document.getElementById("settings-casdoor-account-link").href = casdoorAccountURL;
  const loginEmailVerification = document.getElementById("settings-login-email-verification");
  if (!loginEmailVerification.disabled) loginEmailVerification.checked = state.account?.login_email_verification !== false;
}

function bindTokenActivity() {
  const card = document.getElementById("token-activity");
  const content = document.getElementById("token-activity-content");
  const status = document.getElementById("token-activity-status");
  const retry = document.getElementById("token-activity-retry");
  const plot = document.getElementById("token-activity-plot");
  const scroll = document.getElementById("token-activity-scroll");
  const detail = document.getElementById("token-activity-detail");
  const tabs = [...card.querySelectorAll("[role='tab']")];
  const number = value => new Intl.NumberFormat("zh-CN").format(value);
  const date = key => new Date(key + "T00:00:00Z");
  const key = day => day.toISOString().slice(0, 10);
  const addDays = (day, n) => new Date(+day + n * 86400_000);
  let data = null;
  let view = "daily";
  let loading = false;
  let positioned = false;
  let previousWidth = 0;
  new ResizeObserver(() => {
    const width = scroll.clientWidth;
    if (!width) return;
    const followedLatest = previousWidth && scroll.scrollLeft >= scroll.scrollWidth - previousWidth - 5;
    previousWidth = width;
    if (data && followedLatest) scroll.scrollLeft = scroll.scrollWidth;
  }).observe(scroll);
  const render = () => {
    if (!data) return;
    const focusedKey = plot.contains(document.activeElement) ? document.activeElement.dataset.key : "";
    const start = date(data.start_date);
    const end = date(data.end_date);
    const first = addDays(start, -(start.getUTCDay() + 6) % 7);
    const weeks = Math.floor((+end - first) / (7 * 86400_000)) + 1;
    const days = new Map(data.days.map(day => [day.date, day]));
    const groups = [];
    const labels = document.createElement("div");
    labels.className = "token-activity-months";
    let lastMonth = "";
    for (let i = 0; i < weeks; i++) {
      const from = addDays(first, i * 7);
      const to = addDays(from, 6);
      const group = { date: key(from < start ? start : from), end: key(to > end ? end : to), tokens: 0, requests: 0, estimated_tokens: 0 };
      for (let n = 0; n < 7; n++) {
        const day = days.get(key(addDays(from, n)));
        if (day) for (const field of ["tokens", "requests", "estimated_tokens"]) group[field] += day[field];
      }
      groups.push(group);
      const labelDate = from < start ? start : from;
      const month = labelDate.toISOString().slice(0, 7);
      if (month !== lastMonth) {
        const label = document.createElement("span");
        label.textContent = labelDate.getUTCMonth() + 1 + "月";
        label.style.gridColumn = i + 1;
        labels.append(label);
        lastMonth = month;
      }
    }
    plot.style.setProperty("--weeks", weeks);
    const graph = document.createElement("div");
    graph.className = view === "daily" ? "token-activity-grid" : "token-activity-bars" + (view === "total" ? " is-total" : "");
    const maxDaily = Math.max(1, ...data.days.map(day => day.tokens));
    const maxWeekly = Math.max(1, ...groups.map(group => group.tokens));
    let cumulative = data.total_tokens - data.period_tokens;
    const button = (item, value, label, className) => {
      const cell = document.createElement("button");
      cell.type = "button";
      cell.className = className;
      cell.dataset.key = item.date;
      cell.tabIndex = -1;
      const text = view === "total"
        ? `截至 ${item.end}：累计 ${number(value)} Token；当周 ${number(item.tokens)} Token，${number(item.requests)} 次调用`
        : `${label}：${number(value)} Token，${number(item.requests)} 次调用`;
      const fullText = text + (item.estimated_tokens ? `（其中 ${number(item.estimated_tokens)} Token 为估算）` : "");
      cell.title = fullText;
      cell.setAttribute("aria-label", fullText);
      const show = () => { detail.textContent = fullText; };
      cell.addEventListener("pointerenter", show);
      cell.addEventListener("focus", show);
      cell.addEventListener("click", show);
      graph.append(cell);
      return cell;
    };
    if (view === "daily") {
      for (let i = 0; i < weeks * 7; i++) {
        const stamp = key(addDays(first, i));
        const item = days.get(stamp);
        if (!item) {
          const blank = document.createElement("span");
          blank.className = "token-activity-cell is-padding";
          blank.setAttribute("aria-hidden", "true");
          graph.append(blank);
          continue;
        }
        const cell = button(item, item.tokens, stamp, "token-activity-cell");
        cell.dataset.level = item.tokens ? Math.min(4, Math.ceil(item.tokens / maxDaily * 4)) : 0;
      }
    } else {
      for (const item of groups) {
        cumulative += item.tokens;
        const value = view === "total" ? cumulative : item.tokens;
        const cell = button(item, value, `${item.date} 至 ${item.end}`, "token-activity-bar" + (value ? "" : " is-zero"));
        cell.style.setProperty("--height", value / (view === "total" ? Math.max(1, data.total_tokens) : maxWeekly) * 100);
      }
    }
    const cells = [...graph.querySelectorAll("button")];
    const focused = cells.find(cell => cell.dataset.key === focusedKey);
    (focused || cells.at(-1)).tabIndex = 0;
    graph.addEventListener("keydown", event => {
      if (!["ArrowLeft", "ArrowRight", "ArrowUp", "ArrowDown", "Home", "End"].includes(event.key)) return;
      const index = cells.indexOf(event.target);
      if (index < 0) return;
      event.preventDefault();
      const step = view === "daily" && ["ArrowLeft", "ArrowRight"].includes(event.key) ? 7 : 1;
      const target = event.key === "Home" ? 0 : event.key === "End" ? cells.length - 1
        : Math.max(0, Math.min(cells.length - 1, index + (["ArrowLeft", "ArrowUp"].includes(event.key) ? -step : step)));
      cells.forEach((cell, i) => { cell.tabIndex = i === target ? 0 : -1; });
      cells[target].focus({ preventScroll: true });
      cells[target].scrollIntoView({ block: "nearest", inline: "nearest" });
    });
    plot.replaceChildren(graph, labels);
    if (focused) focused.focus({ preventScroll: true });
    document.getElementById("token-activity-chart").setAttribute("aria-labelledby", "token-view-" + view);
    document.getElementById("token-activity-range").textContent = `${data.start_date} — ${data.end_date}`;
    document.getElementById("token-activity-legend").hidden = view !== "daily";
    for (const [id, field] of [["today", "today_tokens"], ["week", "week_tokens"], ["period", "period_tokens"], ["total", "total_tokens"]]) {
      document.getElementById("token-" + id).textContent = number(data[field]);
    }
    document.getElementById("token-activity-note").textContent = `按 ${data.timezone} 统计原始输入与输出 Token，包含 Lite；每周从周一开始。历史按日数据从本功能启用后开始记录，累计不随额度重置。`
      + (data.estimated_tokens ? ` 累计包含 ${number(data.estimated_tokens)} 个估算 Token。` : "");
    status.textContent = data.period_tokens ? "" : data.total_tokens ? "近十二个月暂无 Token 活动。" : "暂无 Token 活动，开始对话后将在这里显示。";
    content.hidden = false;
    if (!positioned) {
      scroll.scrollLeft = scroll.scrollWidth;
      positioned = true;
    }
  };
  const select = tab => {
    view = tab.dataset.view;
    tabs.forEach(item => {
      item.setAttribute("aria-selected", String(item === tab));
      item.tabIndex = item === tab ? 0 : -1;
    });
    detail.textContent = "悬停或点按图表查看用量";
    render();
  };
  tabs.forEach((tab, index) => {
    tab.addEventListener("click", () => select(tab));
    tab.addEventListener("keydown", event => {
      if (!["ArrowLeft", "ArrowRight", "Home", "End"].includes(event.key)) return;
      event.preventDefault();
      event.stopPropagation();
      const next = event.key === "Home" ? 0 : event.key === "End" ? tabs.length - 1 : (index + (event.key === "ArrowLeft" ? -1 : 1) + tabs.length) % tabs.length;
      select(tabs[next]);
      tabs[next].focus();
    });
  });
  const load = async () => {
    if (loading) return;
    loading = true;
    card.setAttribute("aria-busy", "true");
    retry.hidden = true;
    if (!data) status.textContent = "正在加载 Token 活动…";
    try {
      const timezone = Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
      const result = await api("/api/usage/activity?timezone=" + encodeURIComponent(timezone));
      const validDate = value => typeof value === "string" && /^\d{4}-\d{2}-\d{2}$/.test(value) && Number.isFinite(+date(value)) && key(date(value)) === value;
      if (!validDate(result?.start_date) || !validDate(result?.end_date) || !Array.isArray(result.days) || !result.days.length || result.days.length > 366
          || !["today_tokens", "week_tokens", "period_tokens", "total_tokens", "estimated_tokens"].every(field => Number.isSafeInteger(result[field]) && result[field] >= 0)
          || !result.days.every((day, i) => validDate(day.date) && day.date === key(addDays(date(result.start_date), i))
            && ["tokens", "requests", "estimated_tokens"].every(field => Number.isSafeInteger(day[field]) && day[field] >= 0))
          || result.days.at(-1).date !== result.end_date || result.total_tokens < result.period_tokens) throw new Error("Token 活动数据不完整，请重试");
      data = result;
      render();
    } catch (error) {
      data = null;
      content.hidden = true;
      status.textContent = error.message;
      retry.hidden = false;
    } finally {
      loading = false;
      card.setAttribute("aria-busy", "false");
    }
  };
  retry.addEventListener("click", load);
  return { load };
}

function bindUsage(dialog) {
  const activity = bindTokenActivity();
  const status = document.getElementById("usage-status");
  const limits = document.getElementById("usage-limits");
  const refresh = document.getElementById("usage-refresh");
  let data = null;
  let receivedAt = 0;
  let lastLoadAt = 0;
  let loading = false;
  let timer = null;
  const active = () => dialog.open && !document.getElementById("settings-usage").hidden;
  const render = () => {
    if (!data) return;
    const now = Date.parse(data.server_now) + performance.now() - receivedAt;
    for (const [kind, prefix] of [["five_hour", "usage-five-hour"], ["weekly", "usage-weekly"]]) {
      const window = data.windows.find(item => item.kind === kind);
      const reset = document.getElementById(prefix + "-reset");
      reset.closest(".usage-window").hidden = !window;
      if (!window) continue;
      const remaining = Math.max(0, Math.min(100, window.remaining_percent));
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
    void activity.load();
    loading = true;
    lastLoadAt = performance.now();
    refresh.disabled = true;
    limits.setAttribute("aria-busy", "true");
    status.textContent = "正在加载使用情况…";
    try {
      const result = await api("/api/usage");
      if (!Number.isFinite(Date.parse(result?.server_now)) || !Array.isArray(result.windows) ||
          !result.windows.some(window => window.kind === "weekly") || !result.windows.every(window => {
        return Number.isFinite(window.used) && Number.isFinite(window.limit) && window.limit > 0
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
      if (performance.now() - lastLoadAt >= 30_000) void load();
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
  const tabs = [...dialog.querySelectorAll(".settings-nav [role='tab']")];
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

