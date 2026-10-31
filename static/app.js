"use strict";

const statusLabel = {
  creating: "创建中",
  running: "运行中",
  stopped: "已停止",
  error: "失败",
};

const state = {
  tasks: [],
  currentId: "",
  loadingTaskId: "",
  task: null,
  events: [],
  busy: false,
  queue: [],
  sending: false,
  queueActions: new Set(),
  creating: false,
  filePath: "",
  fileList: null,
  fileCount: null,
  preview: null,
  source: null,
  lastSeq: 0,
  bannerLock: false,
  offline: false,
  health: null,
  pending: [],
  uploading: false,
  stopping: false,
  renaming: false,
  taskQuery: "",
  importWhere: "composer",
  computerOpen: false,
  computerTab: "terminal",
  computerDismissed: false,
  selectedStep: -1,
  pinStep: false,
  pendingUser: "",
  holdTranscript: false,
  scrubbed: false,
  playing: false,
  playTimer: null,
  searchOpen: false,
  searchQuery: "",
  searchMatches: [],
  searchIndex: 0,
  searchTimer: 0,
  searchRefreshTimer: 0,
  historyIndex: -1,
  historyDraft: "",
  draftTimer: 0,
  notifyOn: false,
  notifySeqs: {},
  notified: {},
  notifyReady: false,
  tickBusy: false,
};

let transcriptSig = "";
let taskSearchSig = "";
let taskLoadVersion = 0;
let waitCarousel = null;
let waitSourcesVersion = 0;
let messageCopyFrame = 0;

const banner = document.getElementById("banner");
const prompt = document.getElementById("prompt");
const modelSelect = document.getElementById("model");
const modelStorageKey = "mika-model";
const modelIDs = ["iceman-contributor-free", "deepseek-v4.1-flash"];
const drafts = {};

const draftPrefix = "mika-draft:";
const historyPrefix = "mika-history:";
const seenPrefix = "mika-seen:";
const notifyStorageKey = "mika-notify";
const maxHistoryItems = 50;
const heroExamples = [
  { label: "开发一款游戏", icon: "game", prompt: "帮我开发一款小游戏，先和我一起确定玩法和风格。" },
  { label: "深度研究", icon: "research", prompt: "我想深入研究一个主题，请先帮我明确研究问题、范围和目标。" },
  { label: "做一个个人网站", icon: "document-code", prompt: "帮我做一个个人网站，先和我确认用途、页面内容和喜欢的视觉风格。" },
  { label: "把想法做成应用", icon: "document-code", prompt: "我有一个应用想法，帮我梳理用户、核心功能和最小可用版本，再逐步实现。" },
  { label: "排查代码报错", icon: "document-code", prompt: "帮我排查代码报错，我会提供代码和错误信息，请定位原因并给出修复方案。" },
  { label: "读懂一个项目", icon: "document-code", prompt: "帮我读懂一个代码项目，我会提供项目文件，请梳理目录结构、运行方式和核心流程。" },
  { label: "写个自动化脚本", icon: "computer", prompt: "帮我把重复操作变成自动化脚本，先了解操作步骤、输入输出和运行环境。" },
  { label: "设计一个网页", icon: "document-code", prompt: "帮我设计并实现一个网页，先确认页面用途、内容和风格，让桌面和手机上都好用。" },
  { label: "比较几种方案", icon: "research", prompt: "帮我比较几种备选方案，我会说明目标和限制，请从成本、效果和风险等方面分析并给出依据。" },
  { label: "读懂一篇论文", icon: "research", prompt: "帮我读懂一篇论文，我会提供论文内容，请解释研究问题、方法、主要结论和局限。" },
  { label: "学习一个新概念", icon: "research", prompt: "我想学习一个新概念，先问我主题和已有基础，再用通俗解释、例子和练习帮助我理解。" },
  { label: "整理资料要点", icon: "file-document", prompt: "帮我整理资料，我会提供内容，请提炼关键观点、标明依据，并列出需要进一步核实的问题。" },
  { label: "润色一段文字", icon: "file-document", prompt: "帮我润色一段文字，我会提供原文和使用场景，请保留原意与事实，让表达更清楚自然。" },
  { label: "起草一封邮件", icon: "file-document", prompt: "帮我起草一封邮件，先确认收件人、沟通目的、关键信息和期望语气。" },
  { label: "写一篇文章", icon: "file-document", prompt: "帮我写一篇文章，先和我确认主题、读者、篇幅和已有素材，再拟提纲并写正文。" },
  { label: "打磨简历", icon: "file-document", prompt: "帮我打磨简历，我会提供真实经历和目标岗位，请突出相关能力，指出需要补充的信息。" },
  { label: "整理会议纪要", icon: "file-document", prompt: "帮我整理会议纪要，我会提供会议记录，请提取讨论要点、已定事项、负责人和截止时间，缺失的信息标为待确认。" },
  { label: "翻译并解释原文", icon: "file-document", prompt: "帮我翻译一段内容，我会提供原文和目标语言，请保留原意，并解释有歧义或需要背景知识的表达。" },
  { label: "分析一份数据", icon: "research", prompt: "帮我分析一份数据，我会上传文件并说明目标，请先检查数据质量，再总结趋势、异常和可验证的结论。" },
  { label: "清理表格数据", icon: "folder", prompt: "帮我清理一份表格，我会上传文件，请先检查重复值、缺失值和格式问题，与我确认规则后输出整理好的副本。" },
  { label: "把数据做成图表", icon: "research", prompt: "帮我把数据做成清晰的图表，我会提供数据，请根据要回答的问题选择图表，并解释主要发现。" },
  { label: "制定学习计划", icon: "file-document", prompt: "帮我制定学习计划，先了解学习目标、当前水平、每天可用时间和完成期限，再安排阶段任务与练习。" },
  { label: "拆解一个大目标", icon: "file-document", prompt: "帮我把一个大目标拆成可执行的步骤，先了解目标、期限和现有资源，再列出优先级、里程碑和下一步行动。" },
  { label: "来一次创意脑暴", icon: "game", prompt: "和我一起做一次创意脑暴，先了解主题、受众和限制，再提出不同方向的点子，并挑选值得继续探索的几个。" },
];

function pickHeroExamples() {
  const pool = heroExamples.slice();
  // Sample without replacement, once per home view rather than on routine renders.
  for (let index = 0; index < 2; index += 1) {
    const next = index + Math.floor(Math.random() * (pool.length - index));
    [pool[index], pool[next]] = [pool[next], pool[index]];
  }
  return pool.slice(0, 2);
}

const pendingThumbs = new Map();

let highlightSupported = false;
try {
  highlightSupported = Boolean(window.CSS && window.CSS.highlights && typeof window.Highlight === "function");
} catch {
  highlightSupported = false;
}

function storageGet(key) {
  try {
    return localStorage.getItem(key);
  } catch {
    return null;
  }
}

function storageSet(key, value) {
  try {
    localStorage.setItem(key, value);
  } catch {
    // Private browsing can reject storage; the current session still works.
  }
}

function storageRemove(key) {
  try {
    localStorage.removeItem(key);
  } catch {
    // ignore
  }
}

function readStoredJSON(key, fallback) {
  const raw = storageGet(key);
  if (!raw) return fallback;
  try {
    const parsed = JSON.parse(raw);
    return parsed === null || parsed === undefined ? fallback : parsed;
  } catch {
    return fallback;
  }
}

function writeStoredJSON(key, value) {
  try {
    localStorage.setItem(key, JSON.stringify(value));
  } catch {
    // ignore
  }
}

function draftKey(id) {
  return draftPrefix + (id || "home");
}

function historyKey(id) {
  return historyPrefix + (id || "home");
}

function seenKey(id) {
  return seenPrefix + id;
}

function saveDraftToStorage(id) {
  storageSet(draftKey(id), prompt.value);
}

function scheduleDraftSave() {
  if (state.draftTimer) window.clearTimeout(state.draftTimer);
  state.draftTimer = window.setTimeout(() => {
    state.draftTimer = 0;
    saveDraftToStorage(state.currentId || "");
  }, 250);
}

function readHistory(id) {
  const list = readStoredJSON(historyKey(id), []);
  if (!Array.isArray(list)) return [];
  return list.filter((item) => typeof item === "string" && item.trim()).slice(-maxHistoryItems);
}

function pushHistory(id, text) {
  const content = String(text || "").trim();
  if (!content) return;
  const list = readHistory(id);
  if (list[list.length - 1] !== content) {
    list.push(content);
    while (list.length > maxHistoryItems) list.shift();
    writeStoredJSON(historyKey(id), list);
  }
  state.historyIndex = -1;
  state.historyDraft = "";
}

function navigateHistory(step) {
  const list = readHistory(state.currentId || "");
  if (!list.length) return false;
  if (step < 0) {
    if (state.historyIndex < 0) {
      const atStart = prompt.selectionStart === 0 && prompt.selectionEnd === 0;
      if (prompt.value && !atStart) return false;
      state.historyDraft = prompt.value;
    }
    if (state.historyIndex >= list.length - 1) return false;
    state.historyIndex += 1;
  } else {
    if (state.historyIndex < 0) return false;
    state.historyIndex -= 1;
  }
  prompt.value = state.historyIndex < 0 ? state.historyDraft : list[list.length - 1 - state.historyIndex];
  fitPrompt();
  renderComposer();
  const end = prompt.value.length;
  try {
    prompt.setSelectionRange(end, end);
  } catch {
    // ignore
  }
  return true;
}

function fillPrompt(text) {
  prompt.value = text;
  state.historyIndex = -1;
  fitPrompt();
  renderComposer();
  scheduleDraftSave();
  prompt.focus();
  try {
    prompt.setSelectionRange(text.length, text.length);
  } catch {
    // ignore
  }
}

function selectedModel() {
  return modelIDs.includes(modelSelect.value) ? modelSelect.value : "deepseek-v4.1-flash";
}

function readSavedModel() {
  try {
    return localStorage.getItem(modelStorageKey) || "";
  } catch {
    return "";
  }
}

function rememberModel(model) {
  try {
    localStorage.setItem(modelStorageKey, model);
  } catch {
    // Private browsing can reject storage; the current choice still applies.
  }
}

if (modelIDs.includes(readSavedModel())) modelSelect.value = readSavedModel();
bindModelPicker();
bindSidebar();
bindAccountMenu();
bindLogoutConfirmation();

function bindLogoutConfirmation() {
  const dialog = document.getElementById("logout-dialog");
  const confirm = document.getElementById("logout-confirm");
  let submitting = false;

  document.getElementById("logout-trigger").addEventListener("click", () => {
    closeAccountMenu(true);
    if (!dialog.open) dialog.showModal();
  });
  document.getElementById("logout-cancel").addEventListener("click", () => dialog.close());
  dialog.addEventListener("close", () => {
    const trigger = document.getElementById("account-trigger");
    const target = trigger.getClientRects().length ? trigger : document.getElementById("sidebar-toggle");
    target.focus({ preventScroll: true });
  });
  dialog.addEventListener("click", (event) => {
    if (event.target !== dialog || submitting) return;
    const rect = dialog.getBoundingClientRect();
    if (event.clientX < rect.left || event.clientX > rect.right || event.clientY < rect.top || event.clientY > rect.bottom) dialog.close();
  });
  dialog.addEventListener("cancel", (event) => {
    if (submitting) event.preventDefault();
  });
  document.getElementById("logout-form").addEventListener("submit", (event) => {
    if (submitting) {
      event.preventDefault();
      return;
    }
    submitting = true;
    confirm.disabled = true;
    confirm.textContent = "正在退出…";
    document.getElementById("logout-cancel").disabled = true;
  });
}

function closeAccountMenu(restoreFocus = false) {
  const menu = document.getElementById("account-menu");
  if (!menu.matches(":popover-open")) return false;
  menu.hidePopover();
  document.getElementById("account-trigger").setAttribute("aria-expanded", "false");
  if (restoreFocus) document.getElementById("account-trigger").focus({ preventScroll: true });
  return true;
}

function bindAccountMenu() {
  const trigger = document.getElementById("account-trigger");
  const menu = document.getElementById("account-menu");
  const items = [...menu.querySelectorAll("[role='menuitem']")];
  const isOpen = () => menu.matches(":popover-open");

  function positionMenu() {
    if (!isOpen()) return;
    const rect = trigger.getBoundingClientRect();
    const viewport = window.visualViewport;
    const left = viewport?.offsetLeft || 0;
    const top = viewport?.offsetTop || 0;
    const width = viewport?.width || window.innerWidth;
    const gap = 8;
    menu.style.width = Math.min(Math.max(rect.width, 300), width - 24) + "px";
    menu.style.maxHeight = Math.max(0, rect.top - top - gap - 12) + "px";
    menu.style.left = Math.max(left + 12, Math.min(rect.left, left + width - menu.offsetWidth - 12)) + "px";
    menu.style.top = Math.max(top + 12, rect.top - menu.offsetHeight - gap) + "px";
  }

  menu.addEventListener("beforetoggle", (event) => {
    trigger.setAttribute("aria-expanded", String(event.newState === "open"));
  });
  menu.addEventListener("toggle", () => {
    trigger.setAttribute("aria-expanded", String(isOpen()));
    if (isOpen()) positionMenu();
  });
  trigger.addEventListener("click", positionMenu);
  trigger.addEventListener("keydown", (event) => {
    if (!["ArrowDown", "ArrowUp"].includes(event.key)) return;
    event.preventDefault();
    if (!isOpen()) menu.showPopover();
    positionMenu();
    items[event.key === "ArrowUp" ? items.length - 1 : 0].focus();
  });
  menu.addEventListener("keydown", (event) => {
    if (!["ArrowDown", "ArrowUp", "Home", "End"].includes(event.key)) return;
    event.preventDefault();
    const index = items.indexOf(document.activeElement);
    const next = event.key === "Home" ? 0 : event.key === "End" ? items.length - 1
      : (index + (event.key === "ArrowUp" ? -1 : 1) + items.length) % items.length;
    items[next].focus();
  });
  menu.addEventListener("focusout", () => {
    requestAnimationFrame(() => {
      if (isOpen() && !menu.contains(document.activeElement) && document.activeElement !== trigger) closeAccountMenu();
    });
  });
  // A breakpoint can move the sidebar between the page and its modal drawer.
  window.addEventListener("resize", () => closeAccountMenu());
  window.visualViewport?.addEventListener("resize", positionMenu);
  window.visualViewport?.addEventListener("scroll", positionMenu);
}

function bindSidebar() {
  const sidebar = document.getElementById("sidebar");
  const drawer = document.getElementById("sidebar-drawer");
  const toggle = document.getElementById("sidebar-toggle");
  const mobile = window.matchMedia("(max-width: 800px)");

  function syncLayout() {
    if (mobile.matches) {
      drawer.appendChild(sidebar);
    } else {
      closeSidebar();
      document.querySelector(".app").prepend(sidebar);
    }
  }

  toggle.addEventListener("click", openSidebar);
  document.getElementById("sidebar-close").addEventListener("click", () => closeSidebar(true));
  drawer.addEventListener("click", (event) => {
    if (event.target === drawer) closeSidebar(true);
  });
  drawer.addEventListener("keydown", (event) => {
    if (event.key !== "Tab") return;
    const controls = [...sidebar.querySelectorAll("button, a[href], input, [tabindex='0']")]
      .filter((node) => !node.disabled && node.getClientRects().length);
    const first = controls[0];
    const last = controls[controls.length - 1];
    if (event.shiftKey && document.activeElement === first) {
      event.preventDefault();
      last.focus();
    } else if (!event.shiftKey && document.activeElement === last) {
      event.preventDefault();
      first.focus();
    }
  });
  drawer.addEventListener("close", () => {
    closeAccountMenu();
    toggle.setAttribute("aria-expanded", String(drawer.open));
  });
  mobile.addEventListener("change", syncLayout);
  syncLayout();
}

function openSidebar() {
  if (!window.matchMedia("(max-width: 800px)").matches) return;
  const drawer = document.getElementById("sidebar-drawer");
  if (!drawer.open) drawer.showModal();
  document.getElementById("sidebar-toggle").setAttribute("aria-expanded", "true");
}

function closeSidebar(restoreFocus = false) {
  const drawer = document.getElementById("sidebar-drawer");
  if (!drawer.open) return;
  closeAccountMenu();
  drawer.close();
  const toggle = document.getElementById("sidebar-toggle");
  toggle.setAttribute("aria-expanded", "false");
  if (restoreFocus) toggle.focus({ preventScroll: true });
}

function bindModelPicker() {
  const trigger = document.getElementById("model-trigger");
  const menu = document.getElementById("model-menu");
  const value = document.getElementById("model-value");
  const options = [...menu.querySelectorAll("[role='option']")];
  let activeIndex = 0;
  const isOpen = () => menu.matches(":popover-open");

  function activate(index, highlight = true) {
    activeIndex = (index + options.length) % options.length;
    options.forEach((option, i) => option.classList.toggle("is-active", highlight && i === activeIndex));
    trigger.setAttribute("aria-activedescendant", options[activeIndex].id);
    options[activeIndex].scrollIntoView({ block: "nearest" });
  }

  function syncSelection() {
    value.textContent = modelSelect.selectedOptions[0].textContent;
    options.forEach((option) => option.setAttribute("aria-selected", String(option.dataset.model === selectedModel())));
  }

  function positionMenu() {
    if (!isOpen()) return;
    const anchor = trigger.getBoundingClientRect();
    const viewport = window.visualViewport;
    const left = viewport ? viewport.offsetLeft : 0;
    const top = viewport ? viewport.offsetTop : 0;
    const width = viewport ? viewport.width : window.innerWidth;
    const height = viewport ? viewport.height : window.innerHeight;
    menu.style.maxHeight = Math.max(0, height - 24) + "px";
    const rect = menu.getBoundingClientRect();
    menu.style.left = Math.max(left + 12, Math.min(anchor.right - rect.width, left + width - rect.width - 12)) + "px";
    const below = anchor.bottom + 4;
    const above = anchor.top - rect.height - 4;
    menu.style.top = Math.max(top + 12, Math.min(below + rect.height <= top + height - 12 ? below : above, top + height - rect.height - 12)) + "px";
  }

  function openMenu(index, highlight = false) {
    menu.showPopover({ source: trigger });
    trigger.setAttribute("aria-expanded", "true");
    positionMenu();
    activate(index ?? options.findIndex((option) => option.dataset.model === selectedModel()), highlight);
  }

  function closeMenu() {
    menu.hidePopover();
    trigger.setAttribute("aria-expanded", "false");
    trigger.removeAttribute("aria-activedescendant");
    options.forEach((option) => option.classList.remove("is-active"));
  }

  function choose(option) {
    modelSelect.value = option.dataset.model;
    modelSelect.dispatchEvent(new Event("change", { bubbles: true }));
    closeMenu();
    trigger.focus({ preventScroll: true });
  }

  modelSelect.addEventListener("change", () => {
    rememberModel(selectedModel());
    syncSelection();
  });
  trigger.addEventListener("click", (event) => {
    event.preventDefault();
    isOpen() ? closeMenu() : openMenu();
  });
  trigger.addEventListener("keydown", (event) => {
    if (event.isComposing || event.ctrlKey || event.metaKey) return;
    const key = event.key;
    if (["ArrowDown", "ArrowUp", "Home", "End"].includes(key)) {
      event.preventDefault();
      if (!isOpen()) openMenu(key === "Home" ? 0 : key === "End" ? options.length - 1 : undefined, true);
      else activate(key === "Home" ? 0 : key === "End" ? options.length - 1 : activeIndex + (key === "ArrowDown" ? 1 : -1));
    } else if (isOpen() && (key === "Enter" || key === " ")) {
      event.preventDefault();
      choose(options[activeIndex]);
    } else if (isOpen() && key === "Escape") {
      event.preventDefault();
      closeMenu();
    } else if (isOpen() && key === "Tab") {
      closeMenu();
    }
  });
  options.forEach((option, index) => {
    option.addEventListener("click", () => choose(option));
    option.addEventListener("pointermove", () => activate(index));
  });
  menu.addEventListener("mousedown", (event) => event.preventDefault());
  menu.addEventListener("toggle", () => {
    if (!isOpen()) closeMenu();
  });
  trigger.addEventListener("blur", (event) => {
    if (!menu.contains(event.relatedTarget)) closeMenu();
  });
  window.addEventListener("resize", positionMenu);
  window.addEventListener("scroll", positionMenu, true);
  window.visualViewport?.addEventListener("resize", positionMenu);
  window.visualViewport?.addEventListener("scroll", positionMenu);
  syncSelection();
}

document.getElementById("new-task").addEventListener("click", goHome);
bindTaskSearch("task-search");
document.getElementById("task-search-toggle").addEventListener("click", focusTaskSearch);
const conversationMenu = document.getElementById("conversation-menu");
const conversationMore = document.getElementById("conversation-more");
function positionConversationMenu() {
  if (!conversationMenu.matches(":popover-open")) return;
  const rect = conversationMore.getBoundingClientRect();
  conversationMenu.style.top = rect.bottom + 8 + "px";
  conversationMenu.style.right = Math.max(12, window.innerWidth - rect.right) + "px";
}
conversationMenu.addEventListener("toggle", () => {
  conversationMore.setAttribute("aria-expanded", String(conversationMenu.matches(":popover-open")));
  positionConversationMenu();
});
conversationMenu.addEventListener("click", (event) => {
  if (event.target.closest("button")) conversationMenu.hidePopover();
});
window.addEventListener("resize", positionConversationMenu);
document.getElementById("title").addEventListener("click", beginRename);
document.getElementById("title-input").addEventListener("keydown", (event) => {
  if (event.key === "Escape") {
    event.preventDefault();
    state.renaming = false;
    state.skipRename = true;
    event.currentTarget.blur();
    renderHeader();
    return;
  }
  if (event.key === "Enter") {
    event.preventDefault();
    event.currentTarget.blur();
  }
});
document.getElementById("title-input").addEventListener("blur", () => {
  if (state.skipRename) {
    state.skipRename = false;
    return;
  }
  commitRename();
});
document.getElementById("new-task-mobile").addEventListener("click", goHome);
document.getElementById("resume").addEventListener("click", resumeTask);
document.getElementById("delete").addEventListener("click", deleteTask);
document.getElementById("computer-toggle").addEventListener("click", toggleComputer);
document.getElementById("computer-close").addEventListener("click", closeComputer);
document.getElementById("tab-terminal").addEventListener("click", () => setComputerTab("terminal"));
document.getElementById("tab-files").addEventListener("click", () => setComputerTab("files"));
document.getElementById("play-prev").addEventListener("click", showPreviousStep);
document.getElementById("play-toggle").addEventListener("click", togglePlayback);
document.getElementById("play-range").addEventListener("input", scrubStep);
document.getElementById("transcript").addEventListener("scroll", () => renderJump());
new ResizeObserver(scheduleMessageCopyPositions).observe(document.getElementById("transcript"));
document.getElementById("transcript").addEventListener("load", scheduleMessageCopyPositions, true);
window.addEventListener("resize", scheduleMessageCopyPositions);
window.visualViewport?.addEventListener("resize", scheduleMessageCopyPositions);
window.visualViewport?.addEventListener("scroll", scheduleMessageCopyPositions);
document.getElementById("composer").addEventListener("submit", (event) => {
  event.preventDefault();
  if (state.busy && !prompt.value.trim() && !state.pending.length) stopTurn();
  else sendMessage();
});
document.getElementById("stop-turn").addEventListener("click", stopTurn);
prompt.addEventListener("keydown", (event) => {
  if (event.key === "Enter" && !event.shiftKey && !event.isComposing) {
    event.preventDefault();
    if (prompt.value.trim() || state.pending.length) sendMessage();
    return;
  }
  if (event.shiftKey || event.altKey || event.ctrlKey || event.metaKey) return;
  if (event.key === "ArrowUp") {
    const atStart = prompt.selectionStart === 0 && prompt.selectionEnd === 0;
    if (state.historyIndex >= 0 || !prompt.value || atStart) {
      if (navigateHistory(-1)) event.preventDefault();
    }
    return;
  }
  if (event.key === "ArrowDown" && state.historyIndex >= 0) {
    if (navigateHistory(1)) event.preventDefault();
  }
});
prompt.addEventListener("input", () => {
  state.historyIndex = -1;
  fitPrompt();
  renderComposer();
  scheduleDraftSave();
});
prompt.addEventListener("paste", handleComposerPaste);
document.getElementById("import-file").addEventListener("click", () => chooseFiles("composer"));
document.getElementById("import-dir").addEventListener("click", () => chooseFiles("dir"));
document.getElementById("file-up").addEventListener("click", () => {
  const path = state.preview ? parentPath(state.preview.path) : parentPath(state.fileList?.path || "");
  state.preview = null;
  loadFiles(path);
});
document.getElementById("file-refresh").addEventListener("click", async () => {
  const button = document.getElementById("file-refresh");
  button.disabled = true;
  button.classList.add("is-loading");
  try {
    if (state.preview) await openPreview(state.preview.path);
    else await loadFiles(state.fileList?.path || "");
  } finally {
    button.disabled = !state.currentId;
    button.classList.remove("is-loading");
  }
});
document.getElementById("file-input").addEventListener("change", (event) => {
  receiveFiles([...event.target.files], state.importWhere);
  event.target.value = "";
});
document.getElementById("composer").addEventListener("dragover", (event) => {
  event.preventDefault();
  document.getElementById("composer").classList.add("is-drop");
});
document.getElementById("composer").addEventListener("dragleave", (event) => {
  if (!event.currentTarget.contains(event.relatedTarget)) event.currentTarget.classList.remove("is-drop");
});
document.getElementById("composer").addEventListener("drop", (event) => {
  event.preventDefault();
  event.currentTarget.classList.remove("is-drop");
  receiveFiles([...event.dataTransfer.files], "composer");
});

bindChatSearch();
bindConversationExport();
bindShortcutHelp();
bindNotifyToggle();
bindPageActivity();
document.addEventListener("keydown", handleGlobalKeydown);

async function boot() {
  restoreDraft("");
  await loadIcons();
  mountSlots(document);
  bindIconMotion();
  try {
    state.account = await api("/api/me");
  } catch (error) {
    if (error.status === 401) return;
    showBanner(error.message);
  }
  renderAccount();
  await refreshHealth();
  try {
    await refreshTasks();
  } catch (error) {
    if (!state.offline) showBanner(error.message);
  }
  renderAll();
  window.setInterval(tick, 10000);
}

async function tick() {
  if (state.tickBusy) return;
  state.tickBusy = true;
  try {
    await refreshHealth();
    try {
      await refreshTasks();
    } catch (error) {
      if (!state.offline) showBanner(error.message);
    }
  } finally {
    state.tickBusy = false;
  }
}

async function api(path, options, captchaAttempt = false) {
  let response;
  try {
    response = await fetch(path, options);
  } catch {
    const error = new Error("控制台没有连上。请确认 Mika 已在这个地址启动。");
    error.offline = true;
    throw error;
  }
  const text = await response.text();
  let data = null;
  if (text) {
    try {
      data = JSON.parse(text);
    } catch {
      data = { error: text };
    }
  }
  if (response.status === 401) {
    window.location.assign("/login");
    const error = new Error("需要登录");
    error.status = 401;
    throw error;
  }
  if (!response.ok) {
    if (response.status === 429 && data?.code === "captcha_required" &&
        options?.method === "POST" && /^\/api\/tasks\/[^/]+\/messages$/.test(path) && !captchaAttempt) {
      const token = await window.verifyMessageCaptcha();
      const headers = new Headers(options.headers);
      headers.set("X-Captcha-Token", token);
      return api(path, { ...options, headers }, true);
    }
    const error = new Error((data && data.error) || response.statusText || "请求失败");
    error.status = response.status;
    error.payload = data;
    throw error;
  }
  return data;
}

async function refreshHealth() {
  try {
    state.health = await api("/api/health");
    state.offline = false;
  } catch (error) {
    state.offline = true;
    state.health = { docker: "offline", docker_error: error.message, model: "missing" };
  }
  if (!state.bannerLock) renderBanner();
}

async function refreshTasks(options) {
  const data = await api("/api/tasks");
  state.tasks = data.tasks || [];
  if (state.currentId) {
    const current = state.tasks.find((task) => task.id === state.currentId);
    if (current) state.task = Object.assign({}, state.task, current);
  }
  detectFinishNotifications();
  if (!options || options.render !== false) {
    renderTasks();
    renderHeader();
  }
}

function stashDraft() {
  if (state.carrying) return;
  const key = state.currentId || "";
  drafts[key] = { text: prompt.value, files: state.pending.slice() };
  saveDraftToStorage(key);
}

function restoreDraft(key) {
  const draft = drafts[key];
  let text = "";
  let files = [];
  if (draft) {
    text = draft.text || "";
    files = draft.files || [];
  } else {
    text = storageGet(draftKey(key)) || "";
  }
  prompt.value = text;
  state.pending = files.slice();
  state.historyIndex = -1;
  state.historyDraft = "";
  fitPrompt();
  saveDraftToStorage(key);
}

function goHome() {
  if (state.creating) return;
  taskLoadVersion += 1;
  state.loadingTaskId = "";
  closeSidebar();
  stashDraft();
  closeStream();
  resetChatSearch();
  state.currentId = "";
  state.task = null;
  state.events = [];
  state.queue = [];
  state.busy = false;
  state.filePath = "";
  state.fileList = null;
  state.preview = null;
  state.fileCount = null;
  state.lastSeq = 0;
  state.computerOpen = false;
  state.computerDismissed = false;
  state.selectedStep = -1;
  state.scrubbed = false;
  stopPlayback();
  state.pendingUser = "";
  state.stopping = false;
  transcriptSig = "";
  restoreDraft("");
  renderAll();
  prompt.focus();
}

async function createTask() {
  if (state.creating) return false;
  state.carrying = { text: prompt.value, files: state.pending.slice() };
  prompt.value = "";
  state.pending = [];
  state.creating = true;
  renderTasks();
  renderComposer();
  showBanner("正在准备 Linux 容器。第一次会构建镜像，需要几分钟。");
  try {
    const data = await api("/api/tasks", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: "{}",
    });
    clearBanner();
    await refreshTasks();
    await openTask(data.task.id);
    return true;
  } catch (error) {
    showBanner(error.message);
    await refreshTasks();
    if (error.payload && error.payload.task) await openTask(error.payload.task.id);
    return false;
  } finally {
    if (state.carrying) {
      prompt.value = state.carrying.text || "";
      state.pending = (state.carrying.files || []).slice();
      state.carrying = null;
      fitPrompt();
      scheduleDraftSave();
      renderPending();
    }
    state.creating = false;
    renderTasks();
    renderComposer();
  }
}

async function openTask(id) {
  closeSidebar();
  try {
    await loadTask(id);
  } catch (error) {
    showBanner(error.message);
  }
}

async function loadTask(id) {
  const version = ++taskLoadVersion;
  const previous = state.currentId || "";
  const carried = state.carrying || null;
  if (!carried && previous !== id) stashDraft();
  closeStream();
  resetChatSearch();
  state.loadingTaskId = id;
  stopPlayback();
  renderAll();
  let data;
  try {
    data = await api("/api/tasks/" + id);
  } catch (error) {
    if (version !== taskLoadVersion) return;
    state.loadingTaskId = "";
    renderAll();
    if (previous) openStream(previous, state.lastSeq);
    throw error;
  }
  if (version !== taskLoadVersion) return;
  state.loadingTaskId = "";
  if (carried) {
    drafts[id] = carried;
    delete drafts[""];
    storageRemove(draftKey(""));
    state.carrying = null;
  }
  state.currentId = id;
  state.filePath = "";
  state.fileList = null;
  state.preview = null;
  state.computerOpen = false;
  state.computerDismissed = false;
  state.selectedStep = -1;
  state.scrubbed = false;
  stopPlayback();
  state.pendingUser = "";
  state.stopping = false;
  transcriptSig = "";
  state.task = data.task;
  state.events = data.events || [];
  state.queue = JSON.parse(state.events.findLast((event) => event.type === "queue")?.text || "[]");
  state.busy = Boolean(data.busy);
  state.lastSeq = state.events.reduce((max, event) => Math.max(max, event.seq || 0), 0);
  markSeen(id, Math.max(state.lastSeq, Number(state.task && state.task.last_seq) || 0));
  followLatestTool(false);
  if (carried || previous !== id) restoreDraft(id);
  renderAll();
  await loadFiles("");
  if (version !== taskLoadVersion) return;
  openStream(id, state.lastSeq);
  if (state.task && state.task.title_auto !== false && titleReady(state.events)) {
    requestTitle(id);
  }
  try {
    await flushPending();
  } catch (error) {
    showBanner(error.message);
  }
}

async function resumeTask() {
  if (!state.currentId) return;
  showBanner("正在恢复容器。");
  try {
    await api("/api/tasks/" + state.currentId + "/resume", { method: "POST" });
    clearBanner();
    await refreshTasks();
    await openTask(state.currentId);
  } catch (error) {
    showBanner(error.message);
  }
}

async function deleteTask() {
  if (!state.currentId) return;
  const title = state.task ? state.task.title : "这个任务";
  if (!window.confirm("删除「" + title + "」？容器会停掉，工作区文件会留在本机。")) return;
  const id = state.currentId;
  try {
    await api("/api/tasks/" + id, { method: "DELETE" });
  } catch (error) {
    showBanner(error.message);
    return;
  }
  closeStream();
  resetChatSearch();
  state.currentId = "";
  state.task = null;
  state.events = [];
  state.pendingUser = "";
  state.queue = [];
  state.selectedStep = -1;
  state.scrubbed = false;
  stopPlayback();
  transcriptSig = "";
  state.fileCount = null;
  state.fileList = null;
  state.preview = null;
  state.computerOpen = false;
  delete drafts[id];
  storageRemove(draftKey(id));
  storageRemove(historyKey(id));
  storageRemove(seenKey(id));
  await refreshTasks();
  renderAll();
}

async function stopTurn() {
  if (!state.currentId || !state.busy || state.stopping) return;
  state.stopping = true;
  renderConversation();
  renderComposer();
  try {
    await api("/api/tasks/" + state.currentId + "/cancel", { method: "POST" });
  } catch (error) {
    showBanner(error.message);
  } finally {
    state.stopping = false;
    renderConversation();
    renderComposer();
  }
}

async function sendMessage() {
  const draftText = prompt.value;
  const content = prompt.value.trim();
  const hadFiles = state.pending.length > 0;
  if (state.loadingTaskId || state.creating || state.uploading || state.sending) return;
  if (!content && !hadFiles) return;
  if (!state.currentId) {
    const created = await createTask();
    if (!created || !state.currentId) return;
  }
  if (state.pending.length) {
    try {
      await flushPending();
    } catch (error) {
      showBanner(error.message);
      return;
    }
  }
  if (!content) return;
  if (composerDisabled()) {
    if (content) showBanner((hadFiles ? "文件已导入。" : "") + "容器不在运行，消息没有发送。");
    return;
  }
  const taskId = state.currentId;
  if (!state.busy) state.pendingUser = content;
  state.sending = true;
  state.busy = true;
  renderConversation();
  renderComposer();
  try {
    await api("/api/tasks/" + taskId + "/messages", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ content, model: selectedModel() }),
    });
    pushHistory(taskId, content);
    if (state.currentId === taskId && prompt.value === draftText) {
      prompt.value = "";
      state.pending = [];
      delete drafts[taskId];
      storageRemove(draftKey(taskId));
      fitPrompt();
      renderPending();
    }
  } catch (error) {
    if (state.currentId === taskId) {
      state.pendingUser = "";
      state.busy = error.status === 409 || state.events.findLast((event) => ["user", "done"].includes(event.type))?.type === "user";
    }
    showBanner(error.message);
  } finally {
    state.sending = false;
    renderConversation();
    renderComposer();
  }
}

async function loadFiles(path) {
  const taskId = state.currentId;
  const version = taskLoadVersion;
  if (!state.currentId) {
    state.fileCount = null;
    state.fileList = null;
    state.preview = null;
    renderFiles({ path: "", entries: [] });
    return;
  }
  try {
    const query = path ? "?path=" + encodeURIComponent(path) : "";
    const data = await api("/api/tasks/" + taskId + "/files" + query);
    if (state.currentId !== taskId || version !== taskLoadVersion) return;
    state.filePath = data.path || "";
    state.fileCount = (data.entries || []).length;
    renderFiles(data);
  } catch (error) {
    if (state.currentId !== taskId || version !== taskLoadVersion) return;
    state.fileCount = null;
    renderFiles({ path: "", entries: [], error: error.message });
  }
}

function openStream(id, after) {
  closeStream();
  const source = new EventSource("/api/tasks/" + id + "/events?after=" + after);
  state.source = source;
  source.onmessage = (message) => {
    if (state.source !== source) return;
    const event = JSON.parse(message.data);
    state.lastSeq = event.seq || state.lastSeq;
    state.events.push(event);
    if (event.type === "queue") state.queue = JSON.parse(event.text || "[]");
    if (event.type === "user") state.busy = true;
    if (event.type === "tool_call") followLatestTool(true);
    if (event.type === "done" || event.type === "error") {
      state.busy = false;
      settleTitle(id);
      loadFiles(state.filePath);
    }
    if (event.type === "tool_result") loadFiles(state.filePath);
    renderConversation();
    renderComposer();
    renderComputer();
    if (document.visibilityState === "visible" && state.currentId === id) markSeen(id, state.lastSeq);
  };
  source.onerror = () => {
    if (state.source !== source) return;
    source.close();
    state.source = null;
    window.setTimeout(() => {
      if (state.currentId === id) openStream(id, state.lastSeq);
    }, 1500);
  };
}

function titleReady(events) {
  let seenUser = false;
  let settled = false;
  for (const event of events) {
    if (event.type === "user" && (event.text || "").trim()) {
      seenUser = true;
      settled = false;
    } else if (event.type === "done" || event.type === "error") {
      settled = true;
    }
  }
  return seenUser && settled;
}

async function settleTitle(id) {
  try {
    await refreshTasks({ render: false });
  } catch {
    // Keep the placeholder title when the task list cannot be refreshed.
  }
  if (state.currentId === id && state.task && state.task.title_auto !== false && titleReady(state.events)) {
    await requestTitle(id);
  }
  renderTasks();
  renderHeader();
}

async function requestTitle(id) {
  try {
    const data = await api("/api/tasks/" + id + "/title", { method: "POST" });
    if (!data || !data.task) return;
    const listed = state.tasks.find((task) => task.id === id);
    if (listed) Object.assign(listed, data.task);
    if (state.currentId === id && state.task) state.task = Object.assign({}, state.task, data.task);
    renderTasks();
    renderHeader();
  } catch {
    // Keep the placeholder title when summarization fails.
  }
}

function closeStream() {
  const source = state.source;
  state.source = null;
  if (source) source.close();
}

function followLatestTool(fromStream) {
  if (!state.computerOpen) return;
  const steps = toolSteps();
  if (!steps.length) return;
  if (state.computerDismissed && fromStream) return;
  if (!state.scrubbed) state.selectedStep = -1;
  const latest = steps[steps.length - 1].call;
  if (!state.computerDismissed && !state.scrubbed) {
    state.computerTab = latest.name === "bash" ? "terminal" : "files";
  }
}

function toggleComputer() {
  if (!state.task) return;
  state.computerOpen = !state.computerOpen;
  state.computerDismissed = !state.computerOpen;
  renderComputer();
}

function closeComputer() {
  state.computerOpen = false;
  state.computerDismissed = true;
  renderComputer();
}

function setComputerTab(tab) {
  state.computerTab = tab;
  state.computerOpen = true;
  state.computerDismissed = false;
  renderComputer();
}

function renderAll() {
  renderTasks();
  renderHeader();
  renderConversation();
  renderPending();
  renderComposer();
  renderComputer();
  if (!state.currentId) renderFiles({ path: "", entries: [] });
}

function renderAccount() {
  const email = (state.account && state.account.email) || "";
  const name = email.split("@")[0];
  for (const id of ["account-email", "account-menu-name", "account-menu-email"]) {
    const node = document.getElementById(id);
    if (!node) continue;
    node.textContent = id === "account-menu-email" ? email : name;
    node.title = email;
  }
}

function bindTaskSearch(id) {
  const input = document.getElementById(id);
  if (!input) return;
  const dialog = document.getElementById("task-search-dialog");
  input.addEventListener("input", () => {
    state.taskQuery = input.value;
    renderTaskSearchResults();
  });
  input.addEventListener("keydown", (event) => {
    if (event.isComposing || (event.key !== "ArrowDown" && event.key !== "ArrowUp")) return;
    const buttons = dialog.querySelectorAll(".task-search-result");
    if (!buttons.length) return;
    event.preventDefault();
    buttons[event.key === "ArrowDown" ? 0 : buttons.length - 1].focus();
  });
  document.getElementById("task-search-results").addEventListener("keydown", (event) => {
    if (event.key !== "ArrowDown" && event.key !== "ArrowUp") return;
    const buttons = [...dialog.querySelectorAll(".task-search-result")];
    const index = buttons.indexOf(document.activeElement);
    if (index < 0) return;
    event.preventDefault();
    const next = index + (event.key === "ArrowDown" ? 1 : -1);
    (buttons[next] || input).focus();
  });
  document.getElementById("task-search-close").addEventListener("click", () => dialog.close());
  dialog.addEventListener("click", (event) => {
    if (event.target !== dialog) return;
    const rect = dialog.getBoundingClientRect();
    if (event.clientX < rect.left || event.clientX > rect.right || event.clientY < rect.top || event.clientY > rect.bottom) dialog.close();
  });
  dialog.addEventListener("close", () => {
    state.taskQuery = "";
    input.value = "";
    const trigger = document.getElementById("task-search-toggle");
    trigger.setAttribute("aria-expanded", "false");
    const target = window.matchMedia("(max-width: 800px)").matches ? document.getElementById("sidebar-toggle") : trigger;
    target.focus({ preventScroll: true });
  });
}

function visibleTasks() {
  const query = state.taskQuery.trim().toLowerCase();
  if (!query) return state.tasks;
  return state.tasks.filter((task) => (task.title || "").toLowerCase().includes(query));
}

function renderTaskSearchResults() {
  const results = document.getElementById("task-search-results");
  const tasks = visibleTasks();
  const signature = JSON.stringify([state.taskQuery, tasks.map((task) => [task.id, task.title])]);
  if (signature === taskSearchSig && results.childElementCount) return;
  taskSearchSig = signature;
  document.getElementById("task-search-heading").textContent = state.taskQuery.trim() ? "搜索结果" : "最近聊天";
  document.getElementById("task-search-count").textContent = tasks.length + " 个聊天";
  results.replaceChildren();
  results.scrollTop = 0;
  if (!tasks.length) {
    const empty = document.createElement("p");
    empty.className = "task-search-empty";
    empty.textContent = state.taskQuery.trim() ? "没有找到相关聊天" : "还没有聊天记录";
    results.appendChild(empty);
  }
  for (const task of tasks) {
    const button = document.createElement("button");
    button.type = "button";
    button.className = "task-search-result";
    const icon = document.createElementNS("http://www.w3.org/2000/svg", "svg");
    icon.setAttribute("viewBox", "0 0 24 24");
    icon.setAttribute("fill", "none");
    icon.setAttribute("aria-hidden", "true");
    icon.innerHTML = '<path d="M21 11.5a9 9 0 0 1-13.3 7.9L3 21l1.6-4.7A9 9 0 1 1 21 11.5Z" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"/>';
    const title = document.createElement("span");
    title.textContent = task.title || "未命名聊天";
    button.title = title.textContent;
    button.append(icon, title);
    button.addEventListener("click", () => {
      document.getElementById("task-search-dialog").close();
      openTask(task.id);
    });
    results.appendChild(button);
  }
}

function renderTasks() {
  const list = document.getElementById("task-list");
  list.replaceChildren();
  const tasks = state.tasks;
  if (document.getElementById("task-search-dialog").open) renderTaskSearchResults();
  for (const task of tasks) {
    const button = document.createElement("button");
    button.type = "button";
    button.className = "task";
    button.title = task.title;
    const active = task.id === state.currentId && state.busy;
    button.classList.toggle("is-working", active);
    if (task.id === (state.loadingTaskId || state.currentId)) button.setAttribute("aria-current", "true");
    const title = document.createElement("span");
    title.className = "task-title";
    title.textContent = task.title || "—";
    const meta = document.createElement("span");
    meta.className = "task-meta";
    const dot = document.createElement("span");
    dot.className = "dot " + (task.status || "");
    dot.setAttribute("aria-hidden", "true");
    const label = document.createElement("span");
    label.textContent = active ? "执行中" : (statusLabel[task.status] || "—");
    meta.append(dot, label);
    const when = formatDayTime(task.updated_at);
    if (when) {
      const time = document.createElement("span");
      time.textContent = when;
      meta.appendChild(time);
    }
    if (isTaskUnread(task)) {
      const badge = document.createElement("span");
      badge.className = "task-new";
      badge.setAttribute("aria-label", "有新回复");
      const badgeDot = document.createElement("span");
      badgeDot.className = "task-new-dot";
      badgeDot.setAttribute("aria-hidden", "true");
      badge.append(badgeDot, document.createTextNode("新回复"));
      meta.appendChild(badge);
    }
    button.append(title, meta);
    if (active) {
      const spinner = document.createElement("span");
      spinner.className = "activity-spinner";
      spinner.setAttribute("aria-hidden", "true");
      button.appendChild(spinner);
    }
    button.addEventListener("click", () => openTask(task.id));
    list.appendChild(button);

  }
  document.getElementById("new-task").disabled = state.creating;
  document.getElementById("new-task-mobile").disabled = state.creating;
  updateDocumentTitle();
}

function beginRename() {
  if (!state.task || state.renaming) return;
  state.renaming = true;
  const input = document.getElementById("title-input");
  input.value = state.task.title || "";
  renderHeader();
  input.focus();
  input.select();
}

async function commitRename() {
  if (!state.renaming || !state.task) return;
  const input = document.getElementById("title-input");
  const next = input.value.trim();
  const current = state.task.title || "";
  state.renaming = false;
  renderHeader();
  if (!state.currentId || !next || next === current) {
    if (!next) showBanner("标题不能为空");
    return;
  }
  try {
    const data = await api("/api/tasks/" + state.currentId, {
      method: "PATCH",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ title: next }),
    });
    if (data.task) {
      state.task = Object.assign({}, state.task, data.task);
      const listed = state.tasks.find((task) => task.id === state.currentId);
      if (listed) Object.assign(listed, data.task);
    }
    renderTasks();
    renderHeader();
  } catch (error) {
    showBanner(error.message);
  }
}

function renderHeader() {
  const title = document.getElementById("title");
  const input = document.getElementById("title-input");
  const status = document.getElementById("status");
  const resume = document.getElementById("resume");
  const remove = document.getElementById("delete");
  const topbar = document.getElementById("topbar");
  const exportButton = document.getElementById("export");
  const loading = Boolean(state.loadingTaskId);
  document.getElementById("title-activity").hidden = !loading && !state.busy && state.task?.status !== "creating";
  const selectedTask = document.querySelector('#task-list .task[aria-current="true"]');
  if (selectedTask) {
    const spinner = selectedTask.querySelector(".activity-spinner");
    const working = !loading && state.busy;
    selectedTask.classList.toggle("is-working", working);
    if (working && !spinner) {
      const mark = document.createElement("span");
      mark.className = "activity-spinner";
      mark.setAttribute("aria-hidden", "true");
      selectedTask.appendChild(mark);
    } else if (!working && spinner) spinner.remove();
  }
  if (loading || !state.task) conversationMenu.hidePopover();
  topbar.hidden = !state.task && !loading;
  if (exportButton) exportButton.hidden = !state.task || loading;
  document.getElementById("workspace").classList.toggle("is-home", !state.task && !loading);
  document.getElementById("workspace").classList.toggle("is-loading-chat", loading);
  title.disabled = loading;
  document.getElementById("computer-toggle").disabled = loading;
  if (loading) {
    state.renaming = false;
    title.hidden = false;
    input.hidden = true;
    title.textContent = state.tasks.find((task) => task.id === state.loadingTaskId)?.title || "加载对话";
    title.title = title.textContent;
    status.textContent = "加载中";
    status.className = "status";
    resume.hidden = true;
    remove.hidden = true;
    return;
  }
  if (!state.task) {
    state.renaming = false;
    title.hidden = false;
    input.hidden = true;
    title.textContent = "";
    status.textContent = "";
    status.className = "status";
    resume.hidden = true;
    remove.hidden = true;
    return;
  }
  title.hidden = state.renaming;
  input.hidden = !state.renaming;
  if (!state.renaming) {
    title.textContent = state.task.title || "—";
    title.title = state.task.title || "";
  }
  const label = state.busy && state.task.status === "running" ? "执行中" : (statusLabel[state.task.status] || "—");
  status.textContent = label;
  status.className = "status " + (state.task.status || "");
  resume.hidden = state.task.status !== "stopped" && state.task.status !== "error";
  remove.hidden = false;
}

function conversationItems() {
  const items = [];
  let reasoningItem = null;
  let contentItem = null;
  let inTools = false;
  let touched = [];
  const flushStretch = () => {
    inTools = false;
    if (!touched.length) return;
    items.push({ kind: "files", names: touched.slice(), seq: "files-" + items.length });
    touched = [];
  };
  const breakTurn = () => {
    if (reasoningItem) reasoningItem.sealed = true;
    if (contentItem) contentItem.sealed = true;
    reasoningItem = null;
    contentItem = null;
    flushStretch();
  };
  for (const event of state.events) {
    if (event.type === "tool_result") continue;
    if (event.type === "context" || event.type === "mcp") {
      breakTurn();
      continue;
    }
    if (event.type === "tool_call") {
      if (contentItem) {
        contentItem.sealed = true;
        contentItem = null;
      }
      if (reasoningItem && reasoningItem.content) {
        reasoningItem.sealed = true;
        reasoningItem = null;
      } else if (reasoningItem) {
        reasoningItem.settled = true;
      }
      inTools = true;
      const touchedName = fileTouched(event);
      if (touchedName && touched.indexOf(touchedName) < 0) touched.push(touchedName);
      continue;
    }
    if (event.type === "delta" && event.name === "reasoning") {
      if (contentItem) {
        contentItem.sealed = true;
        contentItem = null;
      }
      if (!reasoningItem) {
        reasoningItem = { kind: "live", seq: event.seq || items.length + 1, reasoning: "", content: "", sealed: false };
        items.push(reasoningItem);
      }
      reasoningItem.reasoning += event.text || "";
      continue;
    }
    if (event.type === "delta") {
      if (inTools || (reasoningItem && reasoningItem.settled)) {
        if (reasoningItem) reasoningItem.sealed = true;
        reasoningItem = null;
        flushStretch();
      }
      if (reasoningItem && !reasoningItem.sealed) {
        reasoningItem.content += event.text || "";
        continue;
      }
      if (!contentItem || contentItem.sealed) {
        contentItem = { kind: "live", seq: event.seq || items.length + 1, reasoning: "", content: "", sealed: false };
        items.push(contentItem);
      }
      contentItem.content += event.text || "";
      continue;
    }
    if (event.type === "assistant") {
      if (event.text && inTools) {
        if (reasoningItem) reasoningItem.sealed = true;
        reasoningItem = null;
        flushStretch();
        items.push({ kind: "live", seq: event.seq || items.length + 1, reasoning: "", content: event.text, sealed: true });
        contentItem = null;
        continue;
      }
      if (event.text && reasoningItem && !reasoningItem.sealed) {
        reasoningItem.content = event.text;
        reasoningItem.sealed = true;
        reasoningItem = null;
        contentItem = null;
        continue;
      }
      if (event.text && contentItem && !contentItem.sealed) {
        contentItem.content = event.text;
        contentItem.sealed = true;
        contentItem = null;
        continue;
      }
      if (event.text) {
        items.push({ kind: "live", seq: event.seq || items.length + 1, reasoning: "", content: event.text, sealed: true });
        continue;
      }
      breakTurn();
      continue;
    }
    if (event.type === "done" || event.type === "user" || event.type === "error") {
      breakTurn();
      if (event.type === "user") {
        if (state.pendingUser && event.text === state.pendingUser) state.pendingUser = "";
        items.push({ kind: "user", text: event.text || "", seq: event.seq || items.length });
      } else if (event.type === "error") {
        items.push({ kind: "error", text: event.text || "", seq: event.seq || items.length });
      }
    }
  }
  flushStretch();
  if (state.pendingUser) items.push({ kind: "user", text: state.pendingUser, seq: "pending" });
  const visible = items.filter((item) => item.kind !== "live" || item.content);
  if (needsWait()) visible.push({ kind: "wait", seq: "wait" });
  return visible;
}

function coarseAction(name) {
  if (name === "web_search") return "web_search";
  if (typeof name === "string" && name.startsWith("mcp__")) return "mcp";
  if (name === "read_tool_result") return "read_file";
  if (name === "bash" || name === "read_file" || name === "write_file" || name === "list_dir" || name === "edit_file" || name === "search") return name;
  return "other";
}

function coarseTitle(name) {
  if (name === "web_search") return "搜索网页";
  if (name === "mcp") return "调用 MCP 工具";
  if (typeof name === "string" && name.startsWith("mcp__")) return "MCP · " + name.slice(5).replace(/_[a-f0-9]{12}$/, "").replace("__", " / ");
  if (name === "bash") return "运行命令";
  if (name === "read_file") return "阅读文件";
  if (name === "write_file") return "写入文件";
  if (name === "edit_file") return "编辑文件";
  if (name === "search") return "搜索内容";
  if (name === "list_dir") return "查看目录";
  return "执行操作";
}

function fileTouched(call) {
  if (!call || (call.name !== "write_file" && call.name !== "read_file" && call.name !== "edit_file")) return "";
  let parsed = null;
  try { parsed = JSON.parse(call.input || ""); } catch (error) { parsed = null; }
  const path = parsed && typeof parsed.path === "string" ? parsed.path : "";
  const parts = path.split("/").filter((part) => part && part !== ".");
  if (!parts.length || parts.indexOf("..") >= 0 || parts.indexOf(".mika") >= 0) return "";
  return parts[parts.length - 1];
}

function needsWait() {
  return Boolean(state.busy || state.pendingUser);
}

function itemSig(item) {
  if (item.kind === "live") {
    return "live:" + item.seq + ":" + (item.content ? "c" : "") + (item.sealed ? "s" : "");
  }
  if (item.kind === "files") return "files:" + item.names.join(",");
  return item.kind + ":" + item.seq;
}

function renderConversation() {
  renderConversationNow();
  scheduleSearchRefresh();
}

function createHeroMark(working = false) {
  const mark = document.getElementById("hero-mark").content.firstElementChild.cloneNode(true);
  mark.classList.toggle("is-working", working);
  const eyes = [...mark.querySelectorAll(".hero-eye")];
  let transitions = [];
  let interactionVersion = 0;
  const reducedMotion = window.matchMedia("(prefers-reduced-motion: reduce)");
  function express(smiling, event) {
    if (event.pointerType === "touch") return;
    if (reducedMotion.matches) {
      interactionVersion += 1;
      transitions.forEach(animation => animation.cancel());
      transitions = [];
      mark.classList.remove("is-interacting");
      return;
    }
    const version = ++interactionVersion;
    const current = eyes.map(eye => {
      const style = getComputedStyle(eye);
      return { d: style.d, strokeWidth: style.strokeWidth };
    });
    transitions.forEach(animation => animation.cancel());
    // Freeze the underlying pose so hover can return to it before the cycle resumes.
    mark.classList.add("is-interacting");
    transitions = eyes.map((eye, index) => eye.animate([
      current[index],
      { d: smiling ? 'path("M0 13 C2 6 8 6 10 13")' : getComputedStyle(eye).d,
        strokeWidth: smiling ? "4.5px" : getComputedStyle(eye).strokeWidth },
    ], { duration: 480, easing: "cubic-bezier(.4, 0, .2, 1)", fill: "forwards" }));
    Promise.all(transitions.map(animation => animation.finished)).then(() => {
      if (version !== interactionVersion) return;
      if (!smiling || reducedMotion.matches) {
        transitions.forEach(animation => animation.cancel());
        transitions = [];
        mark.classList.remove("is-interacting");
      }
    }).catch(() => { /* A new pointer gesture can interrupt this expression. */ });
  }
  mark.addEventListener("pointerenter", event => express(true, event));
  mark.addEventListener("pointerleave", event => express(false, event));
  mark.addEventListener("pointercancel", event => express(false, event));
  return mark;
}

function renderConversationNow() {
  const holdTranscript = state.holdTranscript;
  state.holdTranscript = false;
  const transcript = document.getElementById("transcript");
  const terminal = document.getElementById("terminal-output");
  const transcriptNear = nearBottom(transcript);
  const terminalNear = nearBottom(terminal);
  transcript.setAttribute("aria-busy", String(Boolean(state.loadingTaskId)));
  if (state.loadingTaskId || !state.currentId || !needsWait()) stopWaitCarousel();
  if (state.loadingTaskId) {
    if (transcriptSig !== "loading:" + state.loadingTaskId) {
      transcriptSig = "loading:" + state.loadingTaskId;
      const skeleton = document.getElementById("chat-skeleton").content.cloneNode(true);
      transcript.replaceChildren(skeleton);
      transcript.scrollTop = 0;
    }
    renderJump();
    return;
  }

  if (!state.currentId) {
    // Keep the SVG mounted so routine renders do not restart its expression cycle.
    if (transcriptSig === "home" && transcript.querySelector(".hero")) {
      renderJump();
      return;
    }
    transcriptSig = "home";
    transcript.replaceChildren();
    terminal.replaceChildren();
    const hero = document.createElement("div");
    hero.className = "hero";
    const heading = document.createElement("h1");
    heading.className = "hero-title";
    const mark = createHeroMark();
    heading.append(mark, document.createTextNode("想要我做什么？"));
    const examples = document.getElementById("home-examples");
    examples.replaceChildren();
    for (const [index, example] of pickHeroExamples().entries()) {
      const button = document.createElement("button");
      button.type = "button";
      button.className = "hero-example";
      button.style.setProperty("--example-index", index);
      const icon = document.createElement("span");
      icon.className = "hero-example-icon hero-example-icon--" + example.icon;
      icon.setAttribute("aria-hidden", "true");
      const svg = iconElement(example.icon);
      if (svg) icon.appendChild(svg);
      button.append(icon, document.createTextNode(example.label));
      button.addEventListener("click", () => fillPrompt(example.prompt));
      examples.appendChild(button);
    }
    hero.append(heading);
    transcript.appendChild(hero);
    renderJump();
    return;
  }

  const items = conversationItems();
  const waitRow = transcript.querySelector(".wait:not(.is-leaving)");
  if (needsWait() && waitRow) updateWaitCarousel(waitRow);
  renderTerminal(toolSteps(), terminal, terminalNear);
  const sig = items.map(itemSig).join("|");
  const activeNodes = [...transcript.children].filter(node => !node.classList.contains("is-leaving"));
  if (!state.pinStep && sig === transcriptSig && activeNodes.length === items.length) {
    const lastIndex = items.length - (items[items.length - 1]?.kind === "wait" ? 2 : 1);
    const last = items[lastIndex];
    const node = activeNodes[lastIndex];
    if (last && node && last.kind === "live") {
      fillLive(node, last);
      if (transcriptNear && !holdTranscript) transcript.scrollTop = transcript.scrollHeight;
      renderJump();
      return;
    }
    if (!last || last.kind === "user" || last.kind === "error") {
      renderJump();
      return;
    }
  }

  transcriptSig = sig;
  // Reconcile by identity so sealing a streamed reply keeps its box and content mounted.
  const existing = new Map(activeNodes.map(node => [node._conversationKey, node]));
  const retained = new Set();
  const nodes = items.map((item, index) => {
    const key = JSON.stringify([state.currentId, item.kind, item.seq]);
    let node = existing.get(key);
    if (node && (item.kind === "live" || item.kind === "wait" || node._itemSig === itemSig(item))) {
      node.classList.remove("is-new");
      if (item.kind === "live") fillLive(node, item);
    } else node = renderItem(item, index === items.length - 1);
    node._conversationKey = key;
    node._itemSig = itemSig(item);
    retained.add(node);
    return node;
  });
  for (const child of [...transcript.children]) {
    if (retained.has(child)) continue;
    if (child.classList.contains("wait") && child._waitTaskId === state.currentId && !needsWait()) {
      leaveWait(child);
    } else child.remove();
  }
  let anchor = transcript.firstElementChild;
  for (const node of nodes) {
    if (node !== anchor) transcript.insertBefore(node, anchor);
    anchor = node.nextElementSibling;
  }
  if (!items.length) {
    const empty = document.createElement("p");
    empty.className = "empty";
    empty.textContent = "把任务发给 Mika";
    transcript.appendChild(empty);
  }
  if (transcriptNear && !holdTranscript) transcript.scrollTop = transcript.scrollHeight;
  renderJump();
}

function scheduleMessageCopyPositions() {
  if (messageCopyFrame) return;
  messageCopyFrame = window.requestAnimationFrame(() => {
    messageCopyFrame = 0;
    const transcript = document.getElementById("transcript");
    const viewport = transcript.getBoundingClientRect();
    const visual = window.visualViewport;
    const top = Math.max(viewport.top + transcript.clientTop, visual?.offsetTop || 0);
    const bottom = Math.min(viewport.top + transcript.clientTop + transcript.clientHeight,
      visual ? visual.offsetTop + visual.height : window.innerHeight);
    const positions = [];
    for (const button of transcript.querySelectorAll(":scope > .msg > .msg-copy")) {
      const message = button.parentElement;
      const box = message.getBoundingClientRect();
      const visibleTop = Math.max(box.top, top);
      const visibleBottom = Math.min(box.bottom, bottom);
      if (visibleBottom <= visibleTop) continue;
      // Keep the action beside the part of the message currently being read.
      const half = Math.min(button.offsetHeight, box.height) / 2;
      const center = Math.max(box.top + half,
        Math.min(box.bottom - half, (visibleTop + visibleBottom) / 2));
      positions.push([button, (center - box.top - message.clientTop) + "px"]);
    }
    for (const [button, position] of positions) {
      button.style.setProperty("--copy-top", position);
    }
  });
}

function renderJump() {
  scheduleMessageCopyPositions();
  const transcript = document.getElementById("transcript");
  let jump = document.getElementById("jump-latest");
  if (!jump) {
    jump = document.createElement("button");
    jump.id = "jump-latest";
    jump.type = "button";
    jump.className = "jump-latest";
    jump.textContent = "回到最新";
    jump.addEventListener("click", () => {
      transcript.scrollTop = transcript.scrollHeight;
      renderJump();
    });
    transcript.parentElement.appendChild(jump);
  }
  const overflow = transcript.scrollHeight - transcript.clientHeight > 48;
  jump.hidden = Boolean(state.loadingTaskId) || !state.currentId || !overflow || nearBottom(transcript);
  if (jump.hidden) return;
  const composer = document.getElementById("composer");
  const column = transcript.parentElement;
  jump.style.bottom = Math.max(8, column.clientHeight - composer.offsetTop + 8) + "px";
}

function renderItem(item, isNew) {
  if (item.kind === "files") return renderFileChips(item);
  if (item.kind === "wait") return renderWait(isNew);
  if (item.kind === "live") {
    const entry = document.createElement("article");
    entry.className = "msg agent" + (isNew ? " is-new" : "");
    fillLive(entry, item);
    return entry;
  }
  const entry = document.createElement("article");
  entry.className = "msg " + (item.kind === "user" ? "user" : "error") + (isNew ? " is-new" : "");
  const who = document.createElement("span");
  who.className = item.kind === "user" ? "visually-hidden" : "who";
  who.textContent = item.kind === "user" ? "你" : "错误";
  const text = document.createElement("p");
  text.textContent = item.text || "—";
  entry.append(who, text);
  if (item.text) entry.appendChild(copyButton(item.text, "msg-copy"));
  if (item.kind === "error") {
    const retry = document.createElement("button");
    retry.type = "button";
    retry.className = "retry-btn";
    retry.textContent = "继续执行";
    retry.disabled = state.busy || state.creating || state.uploading;
    retry.title = retry.disabled ? "任务还在执行" : "发送「继续」";
    retry.addEventListener("click", () => {
      sendRetry();
    });
    entry.appendChild(retry);
  }
  return entry;
}

function copyButton(text, className) {
  const button = document.createElement("button");
  button.type = "button";
  button.className = "copy-btn" + (className ? " " + className : "");
  const icon = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  icon.setAttribute("viewBox", "0 0 24 24");
  icon.setAttribute("fill", "none");
  icon.setAttribute("stroke", "currentColor");
  icon.setAttribute("stroke-width", "1.7");
  icon.setAttribute("stroke-linecap", "round");
  icon.setAttribute("stroke-linejoin", "round");
  icon.setAttribute("aria-hidden", "true");
  icon.setAttribute("focusable", "false");
  button.appendChild(icon);
  function showStatus(status) {
    const label = status === "success" ? "已复制" : status === "error" ? "复制失败，请重试" : "复制";
    button.title = label;
    button.setAttribute("aria-label", label);
    icon.innerHTML = status === "success"
      ? '<path d="m5 12 4 4L19 6"/>'
      : status === "error"
        ? '<path d="m6 6 12 12M6 18 18 6"/>'
        : '<rect x="8" y="8" width="12" height="12" rx="2"/><path d="M16 8V5a2 2 0 0 0-2-2H5a2 2 0 0 0-2 2v9a2 2 0 0 0 2 2h3"/>';
  }
  showStatus("idle");
  let resetTimer;
  button.addEventListener("click", async (event) => {
    event.preventDefault();
    event.stopPropagation();
    const copied = await writeClipboard(text);
    showStatus(copied ? "success" : "error");
    window.clearTimeout(resetTimer);
    resetTimer = window.setTimeout(() => {
      if (button.isConnected) showStatus("idle");
    }, 1200);
  });
  return button;
}

async function writeClipboard(text) {
  try {
    await navigator.clipboard.writeText(text);
    return true;
  } catch (error) {
    const area = document.createElement("textarea");
    area.value = text;
    area.setAttribute("readonly", "");
    area.style.position = "fixed";
    area.style.left = "-9999px";
    document.body.appendChild(area);
    area.select();
    let copied = false;
    try { copied = document.execCommand("copy"); } catch (copyError) { copied = false; }
    area.remove();
    return copied;
  }
}

function safeHttpUrl(raw) {
  const value = String(raw || "").trim();
  if (!/^https?:\/\//i.test(value)) return "";
  try {
    const url = new URL(value);
    if (url.protocol !== "http:" && url.protocol !== "https:") return "";
    return url.href;
  } catch (error) {
    return "";
  }
}

function appendInline(parent, text) {
  parseInline(text).forEach((node) => parent.appendChild(node));
}

function parseInline(text) {
  const nodes = [];
  let plain = "";
  let i = 0;
  const flush = () => {
    if (!plain) return;
    nodes.push(document.createTextNode(plain));
    plain = "";
  };
  while (i < text.length) {
    if (text[i] === "`") {
      const end = text.indexOf("`", i + 1);
      if (end > i) {
        flush();
        const code = document.createElement("code");
        code.textContent = text.slice(i + 1, end);
        nodes.push(code);
        i = end + 1;
        continue;
      }
    }
    if (text[i] === "[") {
      const link = readLink(text, i);
      if (link) {
        flush();
        nodes.push(link.node);
        i = link.next;
        continue;
      }
    }
    if (text.startsWith("**", i) || text.startsWith("__", i)) {
      const marker = text.slice(i, i + 2);
      const end = text.indexOf(marker, i + 2);
      if (end > i + 1) {
        flush();
        const strong = document.createElement("strong");
        appendInline(strong, text.slice(i + 2, end));
        nodes.push(strong);
        i = end + 2;
        continue;
      }
    }
    if ((text[i] === "*" || text[i] === "_") && text[i + 1] !== text[i]) {
      const end = text.indexOf(text[i], i + 1);
      if (end > i + 1 && text[end + 1] !== text[i]) {
        flush();
        const em = document.createElement("em");
        appendInline(em, text.slice(i + 1, end));
        nodes.push(em);
        i = end + 1;
        continue;
      }
    }
    plain += text[i];
    i += 1;
  }
  flush();
  return nodes;
}

function readLink(text, start) {
  const close = text.indexOf("]", start + 1);
  if (close < 0 || text[close + 1] !== "(") return null;
  const end = text.indexOf(")", close + 2);
  if (end < 0) return null;
  const href = safeHttpUrl(text.slice(close + 2, end).trim().replace(/^<|>$/g, ""));
  if (!href) return null;
  const link = document.createElement("a");
  link.href = href;
  link.target = "_blank";
  link.rel = "noopener noreferrer";
  link.textContent = text.slice(start + 1, close);
  const url = new URL(href);
  link.prepend(siteIcon({
    host: url.hostname.replace(/^www\./, ""),
    icon: "https://" + url.host + "/favicon.ico",
  }, "md-link-icon"));
  return { node: link, next: end + 1 };
}

function readMarkdownHeading(line) {
  const match = line.match(/^ {0,3}(#{1,6})(?:[ \t]+|$)(.*)$/);
  if (!match) return null;
  return {
    level: match[1].length,
    text: match[2].replace(/(?:^|[ \t]+)#+[ \t]*$/, "").trim(),
  };
}

function parseMarkdown(source) {
  const lines = String(source || "").replace(/\r\n/g, "\n").replace(/\r/g, "\n").split("\n");
  const blocks = [];
  let i = 0;
  while (i < lines.length) {
    const line = lines[i];
    if (!line.trim()) { i += 1; continue; }
    if (line.startsWith("```")) {
      const lang = line.slice(3).trim().slice(0, 32);
      const body = [];
      i += 1;
      while (i < lines.length && !lines[i].startsWith("```")) {
        body.push(lines[i]);
        i += 1;
      }
      if (i < lines.length) i += 1;
      blocks.push(codeBlock(lang, body.join("\n")));
      continue;
    }
    const title = readMarkdownHeading(line);
    if (title) {
      const heading = document.createElement("h" + title.level);
      appendInline(heading, title.text);
      blocks.push(heading);
      i += 1;
      continue;
    }
    if (isTableStart(lines, i)) {
      const table = parseTable(lines, i);
      blocks.push(table.node);
      i = table.next;
      continue;
    }
    if (/^>\s?/.test(line)) {
      const quoted = [];
      while (i < lines.length && /^>\s?/.test(lines[i])) {
        quoted.push(lines[i].replace(/^>\s?/, ""));
        i += 1;
      }
      const quote = document.createElement("blockquote");
      parseMarkdown(quoted.join("\n")).forEach((node) => quote.appendChild(node));
      blocks.push(quote);
      continue;
    }
    if (/^\s*[-*+]\s+/.test(line) || /^\s*\d+[.)]\s+/.test(line)) {
      const list = parseList(lines, i);
      blocks.push(list.node);
      i = list.next;
      continue;
    }
    const para = [];
    while (i < lines.length && lines[i].trim() && !isMarkdownBlock(lines, i)) {
      para.push(lines[i]);
      i += 1;
    }
    const paragraph = document.createElement("p");
    para.forEach((part, index) => {
      if (index) paragraph.appendChild(document.createElement("br"));
      appendInline(paragraph, part.replace(/[ \t]+$/, "").replace(/\\$/, ""));
    });
    blocks.push(paragraph);
  }
  return blocks;
}

function isMarkdownBlock(lines, index) {
  const line = lines[index];
  return line.startsWith("```") || !!readMarkdownHeading(line) || /^>\s?/.test(line) || /^\s*[-*+]\s+/.test(line) || /^\s*\d+[.)]\s+/.test(line) || isTableStart(lines, index);
}

function isTableStart(lines, index) {
  const line = lines[index] || "";
  const next = lines[index + 1] || "";
  if (!line.includes("|")) return false;
  return /^\s*\|?\s*:?-{3,}:?\s*(\|\s*:?-{3,}:?\s*)+\|?\s*$/.test(next);
}

function splitCells(line) {
  let text = line.trim();
  if (text.startsWith("|")) text = text.slice(1);
  if (text.endsWith("|")) text = text.slice(0, -1);
  return text.split("|").map((cell) => cell.trim());
}

function parseTable(lines, index) {
  const table = document.createElement("table");
  const head = document.createElement("thead");
  const headRow = document.createElement("tr");
  splitCells(lines[index]).forEach((cell) => {
    const th = document.createElement("th");
    appendInline(th, cell);
    headRow.appendChild(th);
  });
  head.appendChild(headRow);
  table.appendChild(head);
  const body = document.createElement("tbody");
  let next = index + 2;
  while (next < lines.length && lines[next].trim() && lines[next].includes("|")) {
    const row = document.createElement("tr");
    splitCells(lines[next]).forEach((cell) => {
      const td = document.createElement("td");
      appendInline(td, cell);
      row.appendChild(td);
    });
    body.appendChild(row);
    next += 1;
  }
  table.appendChild(body);
  const wrap = document.createElement("div");
  wrap.className = "md-table";
  wrap.appendChild(table);
  return { node: wrap, next };
}

function parseList(lines, index) {
  const ordered = /^\s*\d+[.)]\s+/.test(lines[index]);
  const list = document.createElement(ordered ? "ol" : "ul");
  const marker = ordered ? /^(\s*)\d+[.)]\s+/ : /^(\s*)[-*+]\s+/;
  const base = (lines[index].match(/^\s*/) || [""])[0].length;
  let next = index;
  while (next < lines.length) {
    const match = lines[next].match(marker);
    if (!match || match[1].length !== base) break;
    const item = document.createElement("li");
    appendInline(item, lines[next].slice(match[0].length));
    next += 1;
    while (next < lines.length && lines[next].trim() && !isMarkdownBlock(lines, next) && /^\s+/.test(lines[next])) {
      item.appendChild(document.createElement("br"));
      appendInline(item, lines[next].trim());
      next += 1;
    }
    list.appendChild(item);
  }
  return { node: list, next };
}

function codeBlock(lang, text) {
  const pre = document.createElement("pre");
  const bar = document.createElement("div");
  bar.className = "code-bar";
  if (lang) {
    const label = document.createElement("span");
    label.className = "md-lang";
    label.textContent = lang;
    bar.appendChild(label);
  } else {
    bar.appendChild(document.createElement("span"));
  }
  bar.appendChild(copyButton(text));
  pre.appendChild(bar);
  const code = document.createElement("code");
  code.textContent = text;
  pre.appendChild(code);
  return pre;
}

function renderMarkdownInto(container, source, showCaret) {
  const nodes = parseMarkdown(source);
  container.replaceChildren(...(nodes.length ? nodes : [document.createElement("p")]));
  if (!showCaret) return;
  const caret = document.createElement("span");
  caret.className = "stream-caret";
  caret.setAttribute("aria-hidden", "true");
  const host = caretHost(container);
  host.appendChild(caret);
}

function caretHost(node) {
  const last = node.lastElementChild;
  if (!last) return node;
  if (/^(P|LI|H[1-6]|TD|TH)$/.test(last.tagName)) return last;
  if (last.tagName === "PRE") return last.querySelector("code") || last;
  if (last.tagName === "UL" || last.tagName === "OL" || last.tagName === "BLOCKQUOTE" || last.tagName === "TABLE" || last.tagName === "TBODY") {
    return caretHost(last);
  }
  return last;
}

function fillLive(entry, item) {
  let answer = entry.querySelector(".answer");
  if (!answer) {
    const who = document.createElement("span");
    who.className = "who";
    who.textContent = "Mika";
    answer = document.createElement("div");
    answer.className = "answer md";
    entry.append(who, answer);
  }
  const content = item.content || "";
  if (entry._liveContent !== content || (entry._liveSealed && !item.sealed)) {
    renderMarkdownInto(answer, content, !item.sealed);
  } else if (item.sealed) {
    answer.querySelector(".stream-caret")?.remove();
  }
  entry._liveContent = content;
  entry._liveSealed = item.sealed;
  const wantCopy = !!(item.sealed && item.content);
  const copy = entry.querySelector(":scope > .msg-copy");
  if (wantCopy && (!copy || entry._copyContent !== content)) {
    const button = copyButton(content, "msg-copy");
    if (copy) copy.replaceWith(button);
    else entry.appendChild(button);
    entry._copyContent = content;
  } else if (!wantCopy) copy?.remove();
}

function leaveWait(row) {
  const sources = row.querySelector(".wait-search-popover");
  if (sources?.matches(":popover-open")) sources.hidePopover();
  if (row.classList.contains("is-leaving")) return;
  if (reduceMotion.matches) {
    row.remove();
    return;
  }
  const height = row.getBoundingClientRect().height;
  const marginTop = getComputedStyle(row).marginTop;
  const mark = row.querySelector(".wait-mark");
  if (mark) {
    const style = getComputedStyle(mark);
    const from = { opacity: style.opacity, transform: style.transform };
    mark.getAnimations().forEach(animation => animation.cancel());
    mark.animate([from, { opacity: 0, transform: "translateY(-6px) scale(.65) rotate(-14deg)" }],
      { duration: 220, easing: "cubic-bezier(.4,0,1,1)", fill: "forwards" });
  }
  row.classList.remove("is-new");
  row.classList.add("is-leaving");
  row.removeAttribute("role");
  row.setAttribute("aria-hidden", "true");
  row.inert = true;
  const exit = row.animate([
    { height: height + "px", marginTop, opacity: 1 },
    { height: "0px", marginTop: "0px", opacity: 0 },
  ], { duration: 280, easing: "cubic-bezier(.4,0,.2,1)", fill: "forwards" });
  exit.finished.then(() => { row.remove(); renderJump(); }).catch(() => { /* Navigation can discard the outgoing row. */ });
}

function webSearchSummary(call, result) {
  if (call?.name !== "web_search" || !result || result.ok === false) return null;
  let data;
  try { data = JSON.parse(result.output || ""); } catch { return null; }
  if (!Array.isArray(data?.results)) return null;
  const sources = new Map();
  for (const item of data.results) {
    try {
      const url = new URL(item.url);
      if (!["https:", "http:"].includes(url.protocol) || url.username || url.password) continue;
      const host = url.hostname.replace(/^www\./, "");
      if (sources.has(host)) sources.get(host).count += 1;
      else sources.set(host, { host, url: url.href, icon: "https://" + url.hostname + "/favicon.ico", count: 1 });
    } catch { /* Invalid result links do not become source icons. */ }
  }
  return { result, count: data.results.length, sources: [...sources.values()] };
}

function latestWebSearch() {
  if (state.pendingUser) return null;
  let result = null;
  for (let index = state.events.length - 1; index >= 0; index -= 1) {
    const event = state.events[index];
    if (["user", "done", "error"].includes(event.type)) break;
    if (event.type === "tool_result") result = event;
    if (event.type === "tool_call") {
      if (event.name === "web_search") return webSearchSummary(event, result);
      result = null;
    }
  }
  return null;
}

const siteIconCache = new Map();

function siteIcon(source, className = "wait-source-icon") {
  const icon = document.createElement("span");
  icon.className = className;
  icon.setAttribute("aria-hidden", "true");
  icon.textContent = source.host[0].toUpperCase();
  const image = document.createElement("img");
  image.alt = "";
  image.width = image.height = 20;
  image.decoding = "async";
  image.referrerPolicy = "no-referrer";
  const hostname = new URL(source.icon).hostname;
  const candidates = [...new Set([
    siteIconCache.get(hostname),
    "https://favicon.im/" + encodeURIComponent(hostname),
    "https://icon.horse/icon/" + encodeURIComponent(hostname),
    source.icon,
  ].filter(Boolean))];
  let attempt = 0;
  let timer;
  const tryNext = () => {
    window.clearTimeout(timer);
    if (attempt >= candidates.length) {
      image.remove();
      return;
    }
    image.src = candidates[attempt++];
    timer = window.setTimeout(() => {
      if (icon.isConnected) tryNext();
    }, 5000);
  };
  image.addEventListener("load", () => {
    window.clearTimeout(timer);
    siteIconCache.set(hostname, image.src);
  });
  image.addEventListener("error", tryNext);
  icon.appendChild(image);
  tryNext();
  return icon;
}

function renderWaitSearch(row) {
  const summary = latestWebSearch();
  if (row._searchResult === (summary?.result || null)) return false;
  row._searchResult = summary?.result || null;
  row._searchSummary = summary;
  const popup = row.querySelector(".wait-search-popover");
  if (popup.matches(":popover-open")) popup.hidePopover();
  popup.replaceChildren();
  if (!summary?.sources.length) return true;
  const count = document.createElement("span");
  count.className = "wait-search-count";
  count.textContent = summary.count + " 条结果 · " + summary.sources.length + " 个网站";
  const list = document.createElement("ul");
  list.className = "wait-source-list";
  for (const source of summary.sources) {
    const item = document.createElement("li");
    const link = document.createElement("a");
    link.href = source.url;
    link.target = "_blank";
    link.rel = "noopener noreferrer";
    const name = document.createElement("span");
    name.textContent = source.host;
    link.append(siteIcon(source), name);
    const count = document.createElement("span");
    count.className = "wait-source-count";
    count.textContent = source.count + " 条";
    link.appendChild(count);
    item.appendChild(link);
    list.appendChild(item);
  }
  popup.append(count, list);
  return true;
}

function positionWaitSearch(row) {
  const popup = row.querySelector(".wait-search-popover");
  if (!popup.matches(":popover-open")) return;
  const rect = row.querySelector(".wait-carousel").getBoundingClientRect();
  const width = Math.min(340, innerWidth - 24);
  const above = rect.top >= 160;
  popup.style.width = width + "px";
  popup.style.left = Math.max(12, Math.min(rect.left, innerWidth - width - 12)) + "px";
  popup.style.top = above ? "auto" : rect.bottom + 8 + "px";
  popup.style.bottom = above ? innerHeight - rect.top + 8 + "px" : "auto";
  popup.style.maxHeight = Math.max(80, Math.min(280, above ? rect.top - 20 : innerHeight - rect.bottom - 20)) + "px";
}

function positionOpenWaitSearch() {
  const row = document.querySelector(".wait:not(.is-leaving)");
  if (row) positionWaitSearch(row);
}

window.addEventListener("resize", positionOpenWaitSearch);
window.addEventListener("scroll", positionOpenWaitSearch, true);

function agentWorkingStatus() {
  if (state.stopping) return { key: "stopping", label: "停止中…" };
  if (state.pendingUser) return { key: "pending", label: "发送中…" };
  for (let index = state.events.length - 1; index >= 0; index -= 1) {
    const event = state.events[index];
    if (event.type === "user" || event.type === "done" || event.type === "error") break;
    if (event.type === "delta") {
      return event.name === "reasoning"
        ? { key: "thinking", label: "思考中…" }
        : { key: "replying", label: "生成回复…" };
    }
    if (event.type === "tool_call") {
      const action = coarseAction(event.name);
      let label = {
        bash: "运行命令…",
        read_file: "读取文件…",
        write_file: "写入文件…",
        edit_file: "编辑文件…",
        list_dir: "查看目录…",
        search: "搜索内容…",
        web_search: "搜索网页…",
        mcp: "调用工具…",
        other: "执行中…",
      }[action];
      const detail = fileTouched(event) || (["bash", "search", "web_search", "list_dir"].includes(action) ? toolDetail(event) : "");
      if (detail && detail !== "—" && detail !== "{}") label = label.replace(/…$/, "") + " · " + String(detail).replace(/\s+/g, " ").trim();
      if (action === "mcp") label = "调用工具 · " + coarseTitle(event.name).replace(/^MCP · /, "");
      if (action === "other" && event.name) label = "执行工具 · " + event.name;
      return { key: "tool:" + event.name, label };
    }
    if (event.type === "tool_result") {
      const call = state.events.slice(0, index).findLast(item => item.type === "tool_call");
      const search = webSearchSummary(call, event);
      if (search) return { key: "search-result", label: "找到 " + search.count + " 条结果" };
      return {
        key: "result",
        label: event.ok === false
          ? "操作未完成…"
          : "等待响应…",
      };
    }
    if (event.type === "context") {
      const label = { start: "整理上下文…", done: "上下文已整理", error: "上下文整理未完成", model: "沿用当前窗口" }[event.name]
        || (event.text && event.text.length <= 18 ? event.text : "处理中…");
      return { key: "context:" + event.name, label, detail: event.text };
    }
    if (event.type === "mcp") {
      const text = event.text || "";
      const phase = text.includes("不可用") ? "工具不可用" : text.includes("已连接") ? "工具已连接" : text.startsWith("正在连接") ? "连接工具" : "准备工具";
      return { key: "mcp:" + event.name, label: phase + (event.name ? " · " + event.name : "…"), detail: text };
    }
    if (event.type === "assistant" && event.text) return { key: "continuing", label: "继续处理…" };
  }
  return { key: "preparing", label: "准备中…" };
}

function stopWaitCarousel() {
  waitCarousel = null;
}

function showWaitLabel(carousel, animate) {
  const viewport = carousel.row.querySelector(".wait-carousel");
  for (const outgoing of viewport.querySelectorAll(".wait-label-out")) {
    outgoing.getAnimations().forEach(animation => animation.cancel());
    outgoing.remove();
  }
  const previous = viewport.querySelector(".wait-label");
  const label = document.createElement("span");
  label.className = "wait-label";
  const text = document.createElement("span");
  text.className = "wait-label-text";
  text.setAttribute("aria-hidden", "true");
  text.textContent = carousel.label;
  const search = document.createElement("span");
  search.className = "wait-search-host";
  search.hidden = !carousel.search?.sources.length;
  if (!search.hidden) {
    const popup = carousel.row.querySelector(".wait-search-popover");
    const toggle = document.createElement("button");
    toggle.type = "button";
    toggle.className = "wait-search-summary";
    toggle.popoverTargetElement = popup;
    toggle.setAttribute("aria-controls", popup.id);
    toggle.setAttribute("aria-expanded", String(popup.matches(":popover-open")));
    toggle.setAttribute("aria-label", carousel.search.count + " 条结果，" + carousel.search.sources.length + " 个网站，查看来源");
    const stack = document.createElement("span");
    stack.className = "wait-source-stack";
    carousel.search.sources.slice(0, 3).forEach(source => stack.appendChild(siteIcon(source)));
    if (carousel.search.sources.length > 3) {
      const more = document.createElement("span");
      more.className = "wait-source-more";
      more.textContent = "+" + (carousel.search.sources.length - 3);
      stack.appendChild(more);
    }
    toggle.appendChild(stack);
    search.appendChild(toggle);
  }
  label.append(text, search);
  if (animate && !reduceMotion.matches) {
    if (previous) {
      const style = getComputedStyle(previous);
      const from = { opacity: style.opacity, transform: style.transform, filter: style.filter };
      previous.getAnimations().forEach(animation => animation.cancel());
      previous.className = "wait-label-out";
      previous.inert = true;
      previous.setAttribute("aria-hidden", "true");
      const exit = previous.animate([
        from,
        { opacity: 0, transform: "rotateX(90deg)", filter: "brightness(.65)" },
      ], { duration: 480, easing: "cubic-bezier(.4,0,.2,1)", fill: "forwards" });
      exit.finished.then(() => previous.remove()).catch(() => { /* A newer status can interrupt the exit. */ });
    }
    viewport.appendChild(label);
    label.animate([
      { opacity: 0, transform: "rotateX(-90deg)", filter: "brightness(.65)" },
      { opacity: 1, transform: "rotateX(0deg)", filter: "brightness(1)" },
    ], { duration: 480, easing: "cubic-bezier(.4,0,.2,1)" });
  } else {
    previous?.getAnimations().forEach(animation => animation.cancel());
    viewport.replaceChildren(label);
  }
}

function updateWaitCarousel(row) {
  const sourcesChanged = renderWaitSearch(row);
  const status = agentWorkingStatus();
  const key = state.currentId + ":" + status.key;
  row.title = status.detail || status.label;
  if (!sourcesChanged && waitCarousel?.row === row && waitCarousel.key === key && waitCarousel.label === status.label) return;
  const animate = waitCarousel?.row === row;
  stopWaitCarousel();
  const carousel = { row, key, label: status.label, search: row._searchSummary };
  waitCarousel = carousel;
  row.querySelector(".wait-status").textContent = status.label;
  showWaitLabel(carousel, animate);
}

function renderWait(isNew) {
  const row = document.createElement("div");
  row.className = "wait" + (isNew ? " is-new" : "");
  row.setAttribute("role", "status");
  row._waitTaskId = state.currentId;
  const markWrap = document.createElement("span");
  markWrap.className = "wait-mark";
  const mark = createHeroMark(true);
  markWrap.appendChild(mark);
  if (!reduceMotion.matches) {
    markWrap.animate([
      { opacity: 0, transform: "translateY(8px) scale(.65) rotate(-14deg)" },
      { opacity: 1, transform: "translateY(0) scale(1) rotate(0deg)" },
    ], { duration: 320, easing: "cubic-bezier(.16,1,.3,1)" });
  }
  const viewport = document.createElement("span");
  viewport.className = "wait-carousel";
  const status = document.createElement("span");
  status.className = "wait-status visually-hidden";
  const content = document.createElement("div");
  content.className = "wait-content";
  const search = document.createElement("div");
  search.className = "wait-search-popover";
  search.id = "wait-sources-" + (++waitSourcesVersion);
  search.setAttribute("popover", "auto");
  search.setAttribute("aria-label", "搜索来源");
  search.addEventListener("toggle", () => {
    const open = search.matches(":popover-open");
    row.querySelector(".wait-label .wait-search-summary")?.setAttribute("aria-expanded", String(open));
    if (open) positionWaitSearch(row);
  });
  content.append(viewport, search);
  row.append(markWrap, content, status);
  updateWaitCarousel(row);
  return row;
}

function renderTerminal(steps, terminal, terminalNear) {
  const active = activeStep(steps.length);
  const commands = steps.map((tool, index) => ({ tool, index }))
    .filter(({ tool, index }) => tool.call.name === "bash" && (!state.scrubbed || index <= active));
  const selectedIndex = commands.filter(({ index }) => index <= active).at(-1)?.index;
  const running = commands.some(({ tool }) => !tool.result) && state.busy && !state.scrubbed;
  const status = document.getElementById("terminal-status");
  status.textContent = state.scrubbed ? "回放中" : running ? "执行中" : "就绪";
  status.classList.toggle("is-running", running);
  const previousScroll = terminal.scrollTop;
  const previous = new Map([...terminal.querySelectorAll(".term-block")].map(node => [node.dataset.key, node]));
  const nodes = commands.map(({ tool, index }) => {
    const key = state.currentId + ":" + (tool.call.seq ?? index);
    const block = previous.get(key) || document.createElement("div");
    previous.delete(key);
    block.dataset.key = key;
    block.className = "term-block" + (index === selectedIndex && state.scrubbed ? " is-selected" : "");
    const failed = tool.result?.ok === false;
    const phase = tool.result ? (failed ? "执行失败" : "已完成") : running ? "执行中" : "未返回结果";
    const signature = JSON.stringify([tool.call.input, tool.call.arguments, tool.call.at, tool.result?.output, phase]);
    if (block._terminalSignature !== signature) {
      block._terminalSignature = signature;
      let args = tool.call.arguments;
      try { args = JSON.parse(tool.call.input || "") || args; } catch { /* Older events can keep structured arguments. */ }
      const command = typeof args?.command === "string" ? args.command : tool.call.input || "bash";
      const meta = document.createElement("div");
      meta.className = "term-meta";
      const label = document.createElement("span");
      label.className = "term-phase" + (failed ? " term-fail" : !tool.result ? " term-pending" : "");
      label.textContent = phase;
      const time = document.createElement("time");
      time.textContent = formatTime(tool.call.at);
      meta.append(label, time);
      const cmd = terminalPrompt();
      const text = document.createElement("span");
      text.className = "term-command";
      text.textContent = command;
      cmd.appendChild(text);
      block.replaceChildren(meta, cmd);
      if (tool.result?.output) {
        const out = document.createElement("pre");
        out.className = "term-out" + (failed ? " term-fail" : "");
        appendTerminalText(out, String(tool.result.output));
        block.appendChild(out);
      } else if (!tool.result) {
        const pending = document.createElement("div");
        pending.className = "term-pending";
        pending.textContent = running ? "命令正在执行…" : "等待执行结果…";
        if (running) pending.appendChild(terminalCursor());
        block.appendChild(pending);
      }
    }
    return block;
  });
  previous.forEach(node => node.remove());
  let anchor = terminal.firstElementChild;
  for (const node of nodes) {
    if (node !== anchor) terminal.insertBefore(node, anchor);
    anchor = node.nextElementSibling;
  }
  let idle = terminal.querySelector(".term-idle");
  if (!idle) {
    idle = document.createElement("div");
    idle.className = "term-idle";
    const prompt = terminalPrompt();
    prompt.appendChild(terminalCursor());
    idle.appendChild(prompt);
    const hint = document.createElement("p");
    hint.className = "term-hint";
    hint.textContent = "Mika 运行的命令和输出会显示在这里。";
    idle.appendChild(hint);
  }
  idle.hidden = commands.some(({ tool }) => !tool.result) || state.scrubbed;
  idle.querySelector(".term-hint").hidden = commands.length > 0;
  if (terminal.lastElementChild !== idle) terminal.appendChild(idle);
  const selected = terminal.querySelector(".is-selected");
  if (state.pinStep) {
    if (selected) terminal.scrollTop += selected.getBoundingClientRect().top - terminal.getBoundingClientRect().top;
    state.pinStep = false;
  } else if (terminalNear) {
    terminal.scrollTop = terminal.scrollHeight;
  } else {
    terminal.scrollTop = previousScroll;
  }
}

function terminalPrompt() {
  const prompt = document.createElement("div");
  prompt.className = "term-cmd";
  const path = document.createElement("span");
  path.className = "term-path";
  path.textContent = "/workspace";
  const symbol = document.createElement("span");
  symbol.className = "term-symbol";
  symbol.textContent = "$";
  prompt.append(path, symbol);
  return prompt;
}

function terminalCursor() {
  const cursor = document.createElement("span");
  cursor.className = "term-cursor";
  cursor.setAttribute("aria-hidden", "true");
  return cursor;
}

function appendTerminalText(target, text) {
  // Render shell colors as text nodes so command output never becomes HTML.
  const escapes = /\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)/g;
  let color = "", bold = false, dim = false, offset = 0;
  function append(value) {
    if (!value) return;
    const span = document.createElement("span");
    span.textContent = value;
    if (color) span.style.color = "var(--term-ansi-" + color + ")";
    if (bold) span.classList.add("term-bold");
    if (dim) span.classList.add("term-dim");
    target.appendChild(span);
  }
  for (const match of text.matchAll(escapes)) {
    append(text.slice(offset, match.index));
    if (match[0].endsWith("m") && match[0].startsWith("\x1b[")) {
      const codes = match[0].slice(2, -1).split(";").map(Number);
      for (let i = 0; i < codes.length; i++) {
        const code = codes[i];
        if (code === 0) { color = ""; bold = false; dim = false; }
        else if (code === 1) bold = true;
        else if (code === 2) dim = true;
        else if (code === 22) { bold = false; dim = false; }
        else if (code === 39) color = "";
        else if (code >= 30 && code <= 37) color = String(code - 30);
        else if (code >= 90 && code <= 97) color = String(code - 90 + 8);
        else if (code === 38 || code === 48 || code === 58) i += codes[i + 1] === 2 ? 4 : codes[i + 1] === 5 ? 2 : 0;
      }
    }
    offset = match.index + match[0].length;
  }
  append(text.slice(offset));
}

function renderFileChips(item) {
  const row = document.createElement("div");
  row.className = "artifacts";
  item.names.slice(0, 4).forEach((name) => {
    const chip = document.createElement("span");
    chip.className = "artifact";
    const label = document.createElement("span");
    label.className = "artifact-name";
    label.textContent = name;
    label.title = name;
    chip.appendChild(label);
    row.appendChild(chip);
  });
  if (item.names.length > 4) {
    const extra = document.createElement("span");
    extra.className = "artifact-more";
    extra.textContent = "另外 " + (item.names.length - 4) + " 个";
    row.appendChild(extra);
  }
  const open = document.createElement("button");
  open.type = "button";
  open.className = "artifact-open";
  open.textContent = "查看此任务中的文件";
  open.addEventListener("click", () => {
    state.computerOpen = true;
    state.computerDismissed = false;
    state.computerTab = "files";
    state.preview = null;
    renderComputer();
    loadFiles("");
  });
  row.appendChild(open);
  return row;
}

function openStep(entry) {
  const name = entry.step.call.name;
  state.scrubbed = true;
  state.selectedStep = entry.index;
  state.computerOpen = true;
  state.computerDismissed = false;
  state.computerTab = name === "bash" ? "terminal" : "files";
  if (state.computerTab === "terminal") state.pinStep = true;
  renderConversation();
  renderComputer();
}

function filePresentation(name, directory = false) {
  if (directory) return { kind: "folder", icon: "folder", label: "文件夹" };
  const ext = String(name || "").split(".").pop().toLowerCase();
  if (/^(js|jsx|ts|tsx|py|go|rs|html|css|scss|sh|sql|java|c|cpp|vue|svelte)$/.test(ext)) return { kind: "code", icon: "document-code", label: ext.toUpperCase() + " 源文件" };
  if (/^(json|yaml|yml|toml|xml|csv|xlsx|xls)$/.test(ext)) return { kind: "data", icon: "document-code", label: ext.toUpperCase() + " 数据文件" };
  if (/^(png|jpg|jpeg|gif|webp|svg|ico|avif)$/.test(ext)) return { kind: "image", icon: "file-document", label: ext.toUpperCase() + " 图像" };
  if (/^(zip|gz|tar|7z|rar)$/.test(ext)) return { kind: "archive", icon: "folder", label: ext.toUpperCase() + " 压缩文件" };
  if (/^(md|txt|pdf|doc|docx)$/.test(ext)) return { kind: "document", icon: "file-document", label: ext === "md" ? "Markdown 文档" : ext.toUpperCase() + " 文档" };
  return { kind: "file", icon: "file-document", label: "文件" };
}

function fileTypeIcon(info) {
  const slot = document.createElement("span");
  slot.className = "file-type-icon is-" + info.kind;
  slot.setAttribute("aria-hidden", "true");
  const glyph = iconElement(info.icon);
  if (glyph) { slot.appendChild(glyph); finishIcon(glyph); }
  return slot;
}

function renderFilePath(path, preview = false) {
  const nav = document.getElementById("file-path");
  nav.replaceChildren();
  nav.title = "/workspace" + (path ? "/" + path : "");
  const parts = String(path || "").split("/").filter(Boolean);
  ["workspace", ...parts].forEach((part, index) => {
    if (index) {
      const separator = document.createElement("span");
      separator.className = "file-crumb-divider";
      separator.textContent = "/";
      separator.setAttribute("aria-hidden", "true");
      nav.appendChild(separator);
    }
    const crumb = document.createElement("button");
    crumb.type = "button";
    crumb.className = "file-crumb";
    if (!index) { const icon = iconElement("folder"); if (icon) { crumb.appendChild(icon); finishIcon(icon); } }
    const label = document.createElement("span");
    label.textContent = part;
    crumb.appendChild(label);
    crumb.title = part;
    const last = index === parts.length;
    if (last) crumb.setAttribute("aria-current", "location");
    crumb.addEventListener("click", () => {
      if (preview && last) return;
      state.preview = null;
      loadFiles(parts.slice(0, index).join("/"));
    });
    nav.appendChild(crumb);
  });
  nav.scrollLeft = nav.scrollWidth;
  document.getElementById("file-up").disabled = !state.currentId || (!path && !preview);
  const refresh = document.getElementById("file-refresh");
  if (!refresh.classList.contains("is-loading")) refresh.disabled = !state.currentId;
}

function fileEmpty(title, description, icon = "folder", loading = false) {
  const empty = document.createElement("div");
  empty.className = "file-empty" + (loading ? " is-loading" : "");
  const heading = document.createElement("strong");
  heading.textContent = title;
  const note = document.createElement("p");
  note.textContent = description;
  empty.append(fileTypeIcon({ kind: "file", icon }), heading, note);
  return empty;
}

function renderFiles(data) {
  if (data) state.fileList = data;
  else data = state.fileList || { path: "", entries: [] };
  if (state.preview) {
    renderPreview();
    return;
  }
  const box = document.getElementById("files");
  const labels = document.getElementById("file-list-labels");
  const summary = document.getElementById("file-summary");
  const previousScroll = box.scrollTop;
  const samePath = box.dataset.path === (data.path || "") && !box.classList.contains("is-preview");
  box.dataset.path = data.path || "";
  box.classList.remove("is-preview");
  box.replaceChildren();
  renderFilePath(data.path || "");
  labels.hidden = true;
  summary.textContent = "工作区文件";
  if (!state.currentId) {
    box.appendChild(fileEmpty("还没有工作区", "开始一个任务后，文件会显示在这里。"));
    return;
  }
  if (data.error) {
    box.appendChild(fileEmpty("无法读取文件", data.error, "file-document"));
    summary.textContent = "读取失败 · 可点击刷新重试";
    return;
  }
  const entries = [...(data.entries || [])].sort((a, b) => Number(b.type === "dir") - Number(a.type === "dir") || a.name.localeCompare(b.name, "zh-CN", { numeric: true }));
  const folders = entries.filter(entry => entry.type === "dir").length;
  summary.textContent = entries.length + " 个项目 · " + folders + " 个文件夹 · " + (entries.length - folders) + " 个文件";
  if (!entries.length) {
    box.appendChild(fileEmpty(data.path ? "这个文件夹是空的" : "工作区是空的", "点击「导入文件」添加文件，或让 Mika 为你创建。"));
    return;
  }
  labels.hidden = false;
  for (const entry of entries) {
    const row = document.createElement("button");
    row.type = "button";
    row.className = entry.type === "dir" ? "file-btn" : "file-row";
    row.dataset.name = entry.name;
    const main = document.createElement("span");
    main.className = "file-main";
    const info = filePresentation(entry.name, entry.type === "dir");
    const slot = fileTypeIcon(info);
    const text = document.createElement("span");
    text.className = "file-text";
    const name = document.createElement("span");
    name.className = "file-name";
    name.textContent = entry.name;
    name.title = entry.name;
    const type = document.createElement("span");
    type.className = "file-type-label";
    type.textContent = info.label;
    text.append(name, type);
    main.append(slot, text);
    const size = document.createElement("span");
    size.className = "file-size";
    size.textContent = entry.type === "dir" ? "—" : formatSize(entry.size);
    const arrow = document.createElement("span");
    arrow.className = "file-row-arrow";
    arrow.textContent = "›";
    arrow.setAttribute("aria-hidden", "true");
    row.append(main, size, arrow);
    row.setAttribute("data-icon-play", "");
    row.addEventListener("click", () => {
      const next = data.path ? data.path + "/" + entry.name : entry.name;
      if (entry.type === "dir") {
        state.preview = null;
        loadFiles(next);
        return;
      }
      openPreview(next);
    });
    box.appendChild(row);
  }
  box.scrollTop = samePath ? previousScroll : 0;
}

async function openPreview(path) {
  const request = path;
  state.preview = { path: request, name: request.split("/").pop(), loading: true };
  state.computerOpen = true;
  state.computerDismissed = false;
  state.computerTab = "files";
  renderComputer();
  renderFiles();
  try {
    const data = await api("/api/tasks/" + state.currentId + "/file?path=" + encodeURIComponent(path));
    if (!state.preview || state.preview.path !== request) return;
    state.preview = data;
  } catch (error) {
    if (!state.preview || state.preview.path !== request) return;
    state.preview = { path: request, name: request.split("/").pop(), error: error.message };
  }
  renderFiles();
}

function renderPreview() {
  const preview = state.preview || {};
  const box = document.getElementById("files");
  const info = filePresentation(preview.name || preview.path);
  document.getElementById("file-list-labels").hidden = true;
  const summary = document.getElementById("file-summary");
  summary.textContent = preview.loading ? "正在读取文件…" : "文件预览 · 只读";
  box.classList.add("is-preview");
  box.replaceChildren();
  renderFilePath(preview.path || "", true);
  const head = document.createElement("div");
  head.className = "file-preview-head";
  const back = document.createElement("button");
  back.type = "button";
  back.className = "file-action";
  back.textContent = "‹";
  back.setAttribute("aria-label", "返回文件列表");
  back.title = "返回文件列表";
  back.addEventListener("click", () => {
    state.preview = null;
    loadFiles(parentPath(preview.path));
  });
  const title = document.createElement("div");
  title.className = "file-preview-title";
  const name = document.createElement("strong");
  name.textContent = preview.name || "文件预览";
  name.title = name.textContent;
  const kind = document.createElement("span");
  kind.textContent = info.label;
  title.append(name, kind);
  const download = document.createElement("a");
  download.className = "file-action";
  const glyph = iconElement("download");
  if (glyph) { download.appendChild(glyph); finishIcon(glyph); }
  download.appendChild(document.createTextNode("下载"));
  download.href = "/api/tasks/" + state.currentId + "/file?path=" + encodeURIComponent(preview.path || "") + "&download=1";
  if (preview.name) download.setAttribute("download", preview.name);
  head.append(back, title, download);
  box.appendChild(head);
  if (preview.loading) {
    box.appendChild(fileEmpty("正在读取文件", "稍等片刻，预览即将显示。", "loading-loop", true));
    return;
  }
  if (preview.error) {
    box.appendChild(fileEmpty("无法预览文件", preview.error, "file-document"));
    summary.textContent = "预览失败 · 可点击刷新重试";
    return;
  }
  if (preview.binary) {
    box.appendChild(fileEmpty("暂不支持预览此文件", "你可以下载文件，在电脑上打开查看。", info.icon));
    return;
  }
  if (preview.truncated) {
    const note = document.createElement("p");
    note.className = "file-notice";
    note.textContent = "只显示前 256KB";
    box.appendChild(note);
  }
  if (!preview.text) {
    box.appendChild(fileEmpty("这是一个空文件", "文件中暂时没有内容。", "file-document"));
    return;
  }
  const text = String(preview.text).replace(/\r\n?/g, "\n");
  const lines = text.split("\n").length;
  summary.textContent = "只读预览 · " + lines + " 行" + (preview.truncated ? " · 内容已截断" : "");
  const sheet = document.createElement("div");
  sheet.className = "file-preview-sheet";
  const numbers = document.createElement("div");
  numbers.className = "file-line-numbers";
  numbers.setAttribute("aria-hidden", "true");
  numbers.style.whiteSpace = "pre";
  numbers.textContent = Array.from({ length: lines }, (_, index) => index + 1).join("\n");
  const pre = document.createElement("pre");
  pre.className = "file-preview";
  pre.textContent = text;
  sheet.append(numbers, pre);
  box.appendChild(sheet);
}

function renderComposer() {
  const send = document.getElementById("send");
  const label = send.querySelector(".btn-label");
  const blocked = state.loadingTaskId || state.creating || state.uploading || (state.task && state.task.status !== "running");
  const empty = !prompt.value.trim() && !state.pending.length;
  prompt.disabled = Boolean(blocked);
  const stop = document.getElementById("stop-turn");
  stop.hidden = !state.busy || empty || Boolean(state.loadingTaskId);
  stop.disabled = state.stopping;
  ensureIcon(stop, state.stopping ? "loading-loop" : "stop");
  if (state.busy && empty && !state.loadingTaskId) {
    send.disabled = state.stopping || !state.currentId;
    label.textContent = "停止";
    send.setAttribute("aria-label", "停止");
    send.title = state.stopping ? "正在停止" : "停止生成";
    ensureIcon(send, state.stopping ? "loading-loop" : "stop");
  } else {
    send.disabled = Boolean(blocked || empty || state.sending);
    const action = state.busy ? "加入队列" : "发送";
    label.textContent = action;
    send.setAttribute("aria-label", action);
    send.title = state.uploading ? "正在上传" : action;
    ensureIcon(send, state.uploading ? "loading-loop" : "arrow-up");
  }
  document.getElementById("import-file").disabled = Boolean(state.loadingTaskId) || state.creating || state.uploading;
  const importDir = document.getElementById("import-dir");
  importDir.disabled = Boolean(state.loadingTaskId) || !state.currentId || state.uploading;
  prompt.placeholder = "畅所欲言...";
  prompt.rows = 1;
  fitPrompt();
  renderMessageQueue();
  renderHeader();
}

function renderMessageQueue() {
  const list = document.getElementById("message-queue");
  list.hidden = Boolean(state.loadingTaskId) || !state.queue.length;
  const signature = JSON.stringify([state.currentId, state.queue, [...state.queueActions]]);
  if (list.dataset.signature === signature) return;
  list.dataset.signature = signature;
  list.replaceChildren();
  for (const message of state.queue) {
    const row = document.createElement("div");
    row.className = "queued-message";
    const mark = document.createElement("span");
    mark.className = "queue-mark";
    mark.innerHTML = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"><path d="M4 3v13a3 3 0 0 0 3 3h13m-4-4 4 4-4 4M10 5h5m-5 5h8"/></svg>';
    mark.setAttribute("aria-hidden", "true");
    const text = document.createElement("span");
    text.className = "queued-message-text";
    text.textContent = message.content;
    text.title = message.content;
    const steer = document.createElement("button");
    steer.type = "button";
    steer.className = "queue-steer";
    steer.innerHTML = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M3 5v4a4 4 0 0 0 4 4h14m-6-6 6 6-6 6"/></svg>';
    const steerLabel = document.createElement("span");
    steerLabel.textContent = message.steering ? "等待引导…" : "引导";
    steer.append(steerLabel);
    steer.title = "在当前工具调用完成后处理这条消息";
    steer.disabled = Boolean(message.steering || state.queueActions.has(message.id));
    const taskId = state.currentId;
    steer.addEventListener("click", () => updateQueuedMessage(taskId, message.id, true));
    const remove = document.createElement("button");
    remove.type = "button";
    remove.className = "queue-remove icon-btn";
    remove.setAttribute("aria-label", "删除排队消息");
    remove.title = "删除排队消息";
    remove.innerHTML = '<svg class="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M4 6h16M9 6V4h6v2M6 6l1 14h10l1-14M10 10v6M14 10v6"/></svg>';
    remove.disabled = state.queueActions.has(message.id);
    remove.addEventListener("click", () => updateQueuedMessage(taskId, message.id, false));
    const more = document.createElement("button");
    more.type = "button";
    more.className = "queue-more";
    more.setAttribute("aria-label", "更多消息操作");
    more.title = "更多";
    more.disabled = state.queueActions.has(message.id);
    more.innerHTML = '<svg width="20" height="20" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><circle cx="5" cy="12" r="1.6"/><circle cx="12" cy="12" r="1.6"/><circle cx="19" cy="12" r="1.6"/></svg>';
    const menu = document.createElement("div");
    menu.className = "queue-menu";
    menu.popover = "auto";
    more.popoverTargetElement = menu;
    menu.addEventListener("beforetoggle", (event) => {
      if (event.newState !== "open") return;
      const anchor = more.getBoundingClientRect();
      menu.style.left = Math.max(8, Math.min(anchor.right - 176, window.innerWidth - 184)) + "px";
      menu.style.top = Math.max(8, anchor.top - 94) + "px";
    });
    const copy = document.createElement("button");
    copy.type = "button";
    copy.textContent = "复制消息";
    copy.addEventListener("click", async () => {
      menu.hidePopover();
      await writeClipboard(message.content);
    });
    const edit = document.createElement("button");
    edit.type = "button";
    edit.textContent = "移回输入框";
    edit.addEventListener("click", async () => {
      menu.hidePopover();
      if (await updateQueuedMessage(taskId, message.id, false) && state.currentId === taskId) {
        prompt.value = prompt.value ? prompt.value + "\n" + message.content : message.content;
        renderComposer();
        scheduleDraftSave();
        prompt.focus();
      }
    });
    menu.append(copy, edit);
    row.append(mark, text, steer, remove, more, menu);
    list.append(row);
  }
}

async function updateQueuedMessage(taskId, id, steer) {
  if (state.queueActions.has(id)) return;
  state.queueActions.add(id);
  renderMessageQueue();
  try {
    await api("/api/tasks/" + taskId + "/queue/" + encodeURIComponent(id) + (steer ? "/steer" : ""), { method: steer ? "POST" : "DELETE" });
    return true;
  } catch (error) {
    if (state.currentId === taskId) showBanner(error.message);
  } finally {
    state.queueActions.delete(id);
    renderMessageQueue();
  }
}

function renderComputer() {
  const open = !state.loadingTaskId && Boolean(state.task) && state.computerOpen;
  const panel = document.getElementById("computer");
  const toggle = document.getElementById("computer-toggle");
  if (!open && panel.contains(document.activeElement)) toggle.focus({ preventScroll: true });
  panel.inert = !open;
  panel.hidden = !open;
  document.getElementById("app").classList.toggle("is-computer", open);
  document.getElementById("split").classList.toggle("is-computer", open);
  toggle.setAttribute("aria-pressed", open ? "true" : "false");
  toggle.setAttribute("aria-expanded", open ? "true" : "false");
  const showTerminal = state.computerTab !== "files";
  document.getElementById("tab-terminal").setAttribute("aria-selected", showTerminal ? "true" : "false");
  document.getElementById("tab-files").setAttribute("aria-selected", showTerminal ? "false" : "true");
  document.getElementById("terminal").hidden = !showTerminal;
  document.getElementById("file-pane").hidden = showTerminal;
  renderPlayback();
}

function stopPlayback() {
  state.playing = false;
  if (state.playTimer) {
    window.clearInterval(state.playTimer);
    state.playTimer = null;
  }
}

function shownStepIndex(steps) {
  if (!steps.length) return 0;
  return Math.min(steps.length - 1, Math.max(0, activeStep(steps.length)));
}

function showPreviousStep() {
  const steps = toolSteps();
  if (!steps.length) return;
  stopPlayback();
  state.scrubbed = true;
  state.selectedStep = Math.max(0, shownStepIndex(steps) - 1);
  state.pinStep = true;
  state.computerOpen = true;
  state.computerDismissed = false;
  state.computerTab = "terminal";
  renderConversation();
  renderComputer();
}

function scrubStep(event) {
  const steps = toolSteps();
  if (!steps.length) return;
  stopPlayback();
  const index = Number(event.target.value);
  state.scrubbed = index < steps.length - 1;
  state.selectedStep = state.scrubbed ? index : -1;
  state.pinStep = true;
  state.computerOpen = true;
  state.computerDismissed = false;
  state.computerTab = "terminal";
  renderConversation();
  renderComputer();
}

function togglePlayback() {
  const steps = toolSteps();
  if (!steps.length) return;
  if (state.playing) {
    stopPlayback();
    renderPlayback();
    return;
  }
  let index = shownStepIndex(steps);
  if (index >= steps.length - 1) index = 0;
  state.playing = true;
  state.scrubbed = true;
  state.selectedStep = index;
  state.pinStep = true;
  state.computerTab = "terminal";
  state.playTimer = window.setInterval(() => {
    const count = toolSteps().length;
    if (state.selectedStep >= count - 1) {
      stopPlayback();
      state.scrubbed = false;
      state.selectedStep = -1;
      renderConversation();
      renderComputer();
      return;
    }
    state.selectedStep += 1;
    state.pinStep = true;
    renderConversation();
    renderComputer();
  }, 700);
  renderConversation();
  renderComputer();
}

function renderPlayback() {
  const steps = toolSteps();
  const range = document.getElementById("play-range");
  const stateEl = document.getElementById("play-state");
  const titleEl = document.getElementById("play-title");
  const toggle = document.getElementById("play-toggle");
  const max = Math.max(0, steps.length - 1);
  range.max = String(max);
  range.disabled = !steps.length;
  const index = steps.length ? shownStepIndex(steps) : 0;
  if (document.activeElement !== range) range.value = String(steps.length ? index : 0);
  const step = steps[index];
  const failed = step && step.result && step.result.ok === false;
  const running = state.busy && !state.scrubbed;
  stateEl.textContent = failed ? "未完成" : (running || (step && !step.result) ? "正在执行" : "已完成");
  titleEl.textContent = step ? coarseTitle(step.call.name) : "还没有操作";
  toggle.textContent = state.playing ? "❚❚" : "▶";
  toggle.setAttribute("aria-label", state.playing ? "暂停" : "播放");
}

function renderBanner() {
  const health = state.health;
  if (!health) return;
  if (health.docker === "offline") {
    showBanner(health.docker_error || "控制台没有连上。请确认 Mika 已在这个地址启动。");
    state.bannerLock = false;
    return;
  }
  if (health.docker === "error") {
    showBanner(health.docker_error || "Docker 没有就绪");
    state.bannerLock = false;
    return;
  }
  if (health.model === "missing") {
    showBanner("还没有配置 OPENAI_API_KEY。页面可以打开，模型调用会失败。");
    state.bannerLock = false;
    return;
  }
  if (!state.bannerLock) {
    banner.hidden = true;
    banner.textContent = "";
  }
}

function composerDisabled() {
  if (state.loadingTaskId || state.creating) return true;
  if (!state.task) return false;
  return state.task.status !== "running";
}

function showBanner(text) {
  state.bannerLock = true;
  banner.hidden = false;
  banner.textContent = text;
}

function clearBanner() {
  state.bannerLock = false;
  banner.hidden = true;
  banner.textContent = "";
  renderBanner();
}

function toolSteps() {
  const steps = [];
  for (const event of state.events) {
    if (event.type === "tool_call") steps.push({ call: event, result: null });
    if (event.type === "tool_result" && steps.length) steps[steps.length - 1].result = event;
  }
  return steps;
}

function activeStep(count) {
  if (count <= 0) return -1;
  if (state.selectedStep >= 0 && state.selectedStep < count) return state.selectedStep;
  return count - 1;
}

function toolLabel(event) {
  let parsed = null;
  try { parsed = JSON.parse(event.input || ""); } catch { parsed = null; }
  if (event.name === "web_search" && parsed && parsed.query) return "搜索网页 · " + parsed.query;
  if (event.name === "bash" && parsed && parsed.command) return "$ " + parsed.command;
  if (event.name === "search" && parsed && parsed.pattern) return "search " + parsed.pattern;
  if (parsed && parsed.path) return (event.name || "tool") + " " + parsed.path;
  return (event.name || "tool") + (event.input ? " " + event.input : "");
}

function toolDetail(event) {
  let parsed = null;
  try { parsed = JSON.parse(event.input || ""); } catch { parsed = null; }
  if (event.name === "web_search" && parsed && parsed.query) return parsed.query;
  if (event.name === "bash" && parsed && parsed.command) return parsed.command;
  if (event.name === "search" && parsed && parsed.pattern) return parsed.pattern;
  if (parsed && parsed.path) return parsed.path;
  return event.input || "—";
}

function parentPath(path) {
  const parts = String(path || "").split("/").filter(Boolean);
  parts.pop();
  return parts.join("/");
}

function formatTime(value) {
  if (!value) return "";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  return date.toLocaleTimeString("zh-CN", { hour12: false });
}

function formatDayTime(value) {
  if (!value) return "";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return "";
  return date.toLocaleString("zh-CN", { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit", hour12: false });
}

function formatSize(size) {
  if (size < 1024) return size + " B";
  if (size < 1024 * 1024) return (size / 1024).toFixed(1) + " KB";
  return (size / 1024 / 1024).toFixed(1) + " MB";
}

function nearBottom(element) {
  return element.scrollHeight - element.scrollTop - element.clientHeight < 48;
}

function fitPrompt() {
  prompt.style.height = "auto";
  prompt.style.height = Math.min(prompt.scrollHeight, 160) + "px";
}

const iconNames = ["plus", "file-import", "folder", "file-document", "document-code", "trash", "play", "computer", "close", "stop", "arrow-up", "loading-loop", "download", "bell"];
const icons = {};
const reduceMotion = window.matchMedia("(prefers-reduced-motion: reduce)");

function paceIcon(name, text) {
  const scale = name === "loading-loop" ? 0.4 : 0.25;
  return text.replace(/\b(dur|begin)="([0-9.]+)s"/g, (_, attr, raw) => {
    const value = Math.max(0.04, Number(raw) * scale);
    return attr + '="' + value.toFixed(2) + 's"';
  });
}
const maxImportBytes = 32 * 1024 * 1024;

async function loadIcons() {
  await Promise.all(iconNames.map(async (name) => {
    try {
      const response = await fetch("/icons/" + name + ".svg");
      if (!response.ok) return;
      icons[name] = paceIcon(name, await response.text());
    } catch {
      icons[name] = "";
    }
  }));
}

function iconElement(name) {
  const text = icons[name];
  if (!text) return null;
  const doc = new DOMParser().parseFromString(text, "image/svg+xml");
  const svg = document.importNode(doc.documentElement, true);
  if (!svg || svg.tagName.toLowerCase() !== "svg") return null;
  svg.classList.add("icon");
  svg.dataset.name = name;
  svg.setAttribute("aria-hidden", "true");
  svg.setAttribute("focusable", "false");
  return svg;
}

function finishIcon(svg) {
  const jump = () => {
    try {
      svg.setCurrentTime(8);
      svg.pauseAnimations();
    } catch {
      /* timeline is not ready yet */
    }
  };
  jump();
  window.requestAnimationFrame(jump);
}

function playIcon(svg) {
  if (!svg || reduceMotion.matches || svg.dataset.name === "loading-loop") return;
  try {
    svg.unpauseAnimations();
    svg.setCurrentTime(0);
  } catch {
    /* ignore */
  }
}

function mountSlots(root) {
  root.querySelectorAll("[data-icon]").forEach((slot) => {
    if (slot.querySelector(".icon")) return;
    const svg = iconElement(slot.dataset.icon);
    if (!svg) return;
    slot.appendChild(svg);
    if (reduceMotion.matches) finishIcon(svg);
  });
}

function ensureIcon(host, name) {
  if (!host) return;
  const current = host.querySelector(".icon");
  if (current && current.dataset.name === name) return;
  const svg = iconElement(name);
  if (!svg) return;
  if (current) current.replaceWith(svg);
  else host.insertBefore(svg, host.firstChild);
  if (reduceMotion.matches) finishIcon(svg);
}

function bindIconMotion() {
  document.addEventListener("mouseover", (event) => {
    const host = event.target.closest("[data-icon-play]");
    if (!host || host.contains(event.relatedTarget)) return;
    host.querySelectorAll(".icon").forEach(playIcon);
  });
  document.addEventListener("focusin", (event) => {
    const host = event.target.closest("[data-icon-play]");
    if (!host) return;
    host.querySelectorAll(".icon").forEach(playIcon);
  });
}

function chooseFiles(where) {
  if (state.loadingTaskId || state.creating || state.uploading) return;
  if (where === "dir" && !state.currentId) return;
  state.importWhere = where;
  document.getElementById("file-input").click();
}

function receiveFiles(files, where) {
  if (state.loadingTaskId) return;
  const accepted = [];
  let skipped = false;
  for (const file of files) {
    if (!file || !file.name) continue;
    if (file.size > maxImportBytes) {
      skipped = true;
      continue;
    }
    accepted.push(file);
  }
  if (skipped) showBanner("超过 32MB 的文件没有导入。");
  if (!accepted.length) return;
  if (where === "dir") {
    uploadFiles(accepted, state.filePath).catch((error) => showBanner(error.message));
    return;
  }
  if (!state.currentId) {
    addPending(accepted);
    return;
  }
  uploadFiles(accepted, "").catch((error) => showBanner(error.message));
}

function addPending(files) {
  for (const file of files) {
    const same = state.pending.findIndex((item) => item.name === file.name && item.size === file.size);
    if (same >= 0) state.pending.splice(same, 1);
    state.pending.push(file);
  }
  if (state.pending.length > 20) {
    state.pending = state.pending.slice(0, 20);
    showBanner("一次最多导入 20 个文件。");
  }
  renderPending();
  renderComposer();
}

function isImageFile(file) {
  if (!file) return false;
  const type = String(file.type || "");
  if (/^image\/(png|jpe?g|gif|webp|bmp)$/i.test(type)) return true;
  return /\.(png|jpe?g|gif|webp|bmp)$/i.test(String(file.name || ""));
}

function imageExtension(type) {
  const mime = String(type || "").toLowerCase();
  if (mime === "image/png") return "png";
  if (mime === "image/jpeg" || mime === "image/jpg") return "jpg";
  if (mime === "image/gif") return "gif";
  if (mime === "image/webp") return "webp";
  return "";
}

function extensionOf(name) {
  const match = String(name || "").match(/\.([a-z0-9]+)$/i);
  return match ? match[1].toLowerCase() : "";
}

function isGenericPasteName(name) {
  const base = String(name || "");
  if (!base) return true;
  return /^(image|img|screenshot|screen shot|snip|snipping tool|paste|pasted|clipboard|blob|untitled|未命名)([\s_()-]*\d*)?\.(png|jpe?g|gif|webp|bmp)$/i.test(base);
}

function copyFileWithName(file, name) {
  try {
    return new File([file], name, { type: file.type || "application/octet-stream", lastModified: file.lastModified || Date.now() });
  } catch {
    return file;
  }
}

function renamePastedFile(file) {
  if (!file) return file;
  const stamp = formatStamp(new Date(), true);
  const name = String(file.name || "");
  const mimeExt = imageExtension(file.type);
  if (isImageFile(file) && (isGenericPasteName(name) || !extensionOf(name))) {
    const ext = mimeExt || extensionOf(name) || "png";
    return copyFileWithName(file, "粘贴图片-" + stamp + "." + ext);
  }
  if (!name) {
    return copyFileWithName(file, "粘贴文件-" + stamp + "." + (mimeExt || "bin"));
  }
  return file;
}

function clipboardFileList(clipboard) {
  if (!clipboard) return [];
  const files = [];
  if (clipboard.files && clipboard.files.length) files.push(...clipboard.files);
  if (!files.length && clipboard.items) {
    for (const item of clipboard.items) {
      if (!item || item.kind !== "file") continue;
      const file = typeof item.getAsFile === "function" ? item.getAsFile() : null;
      if (file) files.push(file);
    }
  }
  return files.filter(Boolean);
}

function handleComposerPaste(event) {
  const files = clipboardFileList(event.clipboardData);
  if (!files.length) return;
  event.preventDefault();
  receiveFiles(files.map((file) => renamePastedFile(file)), "composer");
}

function thumbURLFor(file) {
  const existing = pendingThumbs.get(file);
  if (existing) return existing;
  if (typeof URL.createObjectURL !== "function") return "";
  try {
    const url = URL.createObjectURL(file);
    pendingThumbs.set(file, url);
    return url;
  } catch {
    return "";
  }
}

function releasePendingThumbs() {
  const live = new Set(state.pending);
  for (const [file, url] of pendingThumbs) {
    if (live.has(file)) continue;
    try { URL.revokeObjectURL(url); } catch { /* ignore */ }
    pendingThumbs.delete(file);
  }
}

function releaseAllPendingThumbs() {
  for (const url of pendingThumbs.values()) {
    try { URL.revokeObjectURL(url); } catch { /* ignore */ }
  }
  pendingThumbs.clear();
}

window.addEventListener("pagehide", releaseAllPendingThumbs);
window.addEventListener("pageshow", () => {
  if (state.pending.length) renderPending();
});

function renderPending() {
  const box = document.getElementById("pending");
  box.replaceChildren();
  for (const file of state.pending) {
    const chip = document.createElement("span");
    const thumb = isImageFile(file) ? thumbURLFor(file) : "";
    chip.className = "chip" + (thumb ? " is-image" : "");
    if (thumb) {
      const image = document.createElement("img");
      image.className = "chip-thumb";
      image.src = thumb;
      image.alt = "";
      image.width = 40;
      image.height = 40;
      image.setAttribute("aria-hidden", "true");
      chip.appendChild(image);
    } else {
      const slot = document.createElement("span");
      slot.className = "icon-slot";
      const glyph = iconElement("file-document");
      if (glyph) {
        slot.appendChild(glyph);
        finishIcon(glyph);
      }
      chip.appendChild(slot);
    }
    const name = document.createElement("span");
    name.className = "chip-name";
    name.textContent = file.name;
    name.title = file.name;
    const remove = document.createElement("button");
    remove.type = "button";
    remove.className = "chip-remove";
    remove.setAttribute("aria-label", "移除 " + file.name);
    remove.setAttribute("data-icon-play", "");
    const close = iconElement("close");
    if (close) remove.appendChild(close);
    remove.addEventListener("click", () => {
      state.pending = state.pending.filter((item) => item !== file);
      renderPending();
      renderComposer();
    });
    chip.append(name, remove);
    box.appendChild(chip);
  }
  releasePendingThumbs();
}

async function flushPending() {
  if (!state.currentId || !state.pending.length || state.uploading) return;
  const files = state.pending.slice();
  await uploadFiles(files, "");
  state.pending = state.pending.filter((file) => !files.includes(file));
  renderPending();
  renderComposer();
}

async function uploadFiles(files, path) {
  if (!state.currentId || !files.length) return;
  state.uploading = true;
  renderComposer();
  try {
    const body = new FormData();
    body.append("path", path || "");
    for (const file of files) body.append("file", file, file.name);
    await api("/api/tasks/" + state.currentId + "/files", { method: "POST", body });
  } finally {
    state.uploading = false;
    renderComposer();
    if (state.currentId) {
      await loadFiles(path || "");
    }
  }
}

function formatStamp(date, withSeconds) {
  const value = date instanceof Date && !Number.isNaN(date.getTime()) ? date : new Date();
  const pad = (number) => String(number).padStart(2, "0");
  const day = value.getFullYear() + pad(value.getMonth() + 1) + pad(value.getDate());
  const time = pad(value.getHours()) + pad(value.getMinutes());
  return day + "-" + time + (withSeconds ? pad(value.getSeconds()) : "");
}

function formatDateTime(date) {
  const value = date instanceof Date && !Number.isNaN(date.getTime()) ? date : new Date();
  const pad = (number) => String(number).padStart(2, "0");
  return value.getFullYear() + "-" + pad(value.getMonth() + 1) + "-" + pad(value.getDate()) +
    " " + pad(value.getHours()) + ":" + pad(value.getMinutes());
}

function flashBanner(text, timeout) {
  showBanner(text);
  window.setTimeout(() => {
    if (state.bannerLock && banner.textContent === text) clearBanner();
  }, timeout || 2600);
}

/* ---------- 未读标记与完成通知 ---------- */

function seenSeq(id) {
  const raw = storageGet(seenKey(id));
  if (raw === null || raw === "") return 0;
  const value = Number(raw);
  return Number.isFinite(value) && value > 0 ? value : 0;
}

function markSeen(id, seq) {
  if (!id) return;
  const value = Number(seq);
  if (!Number.isFinite(value) || value <= 0) return;
  if (value <= seenSeq(id)) return;
  storageSet(seenKey(id), String(value));
}

function isTaskUnread(task) {
  if (!task || task.id === state.currentId) return false;
  const lastSeq = Number(task.last_seq);
  if (!Number.isFinite(lastSeq) || lastSeq <= 0) return false;
  return lastSeq > seenSeq(task.id);
}

function unreadCount() {
  let count = 0;
  for (const task of state.tasks) {
    if (isTaskUnread(task)) count += 1;
  }
  return count;
}

function updateDocumentTitle() {
  const count = unreadCount();
  const next = count > 0 ? "(" + count + ") Mika" : "Mika";
  if (document.title !== next) document.title = next;
}

function detectFinishNotifications() {
  const known = new Set();
  for (const task of state.tasks) {
    known.add(task.id);
    const lastSeq = Number(task.last_seq);
    if (!Number.isFinite(lastSeq) || lastSeq <= 0) continue;
    if (!state.notifyReady) {
      state.notifySeqs[task.id] = lastSeq;
      continue;
    }
    const previous = state.notifySeqs[task.id];
    state.notifySeqs[task.id] = lastSeq;
    if (previous === undefined || lastSeq <= previous) continue;
    if (task.last_type !== "done" && task.last_type !== "error") continue;
    if (task.id === state.currentId && document.visibilityState === "visible") continue;
    notifyTaskDone(task, lastSeq);
  }
  for (const id of Object.keys(state.notifySeqs)) {
    if (!known.has(id)) delete state.notifySeqs[id];
  }
  state.notifyReady = true;
}

function notificationsSupported() {
  return typeof window.Notification === "function";
}

function notifyTaskDone(task, seq) {
  const key = task.id + ":" + seq;
  if (state.notified[key]) return;
  state.notified[key] = true;
  if (!state.notifyOn || !notificationsSupported() || window.Notification.permission !== "granted") return;
  const title = task.title || "任务";
  try {
    const note = new window.Notification("任务完成：" + title, {
      body: task.last_type === "error" ? "执行失败，点击查看详情。" : "Mika 已完成执行，点击查看结果。",
      tag: task.id,
    });
    note.onclick = () => {
      try { window.focus(); } catch { /* ignore */ }
      openTask(task.id);
      try { note.close(); } catch { /* ignore */ }
    };
    window.setTimeout(() => {
      try { note.close(); } catch { /* ignore */ }
    }, 8000);
  } catch {
    // 某些浏览器不允许页面直接构造通知，静默降级。
  }
}

function readNotifyPref() {
  return storageGet(notifyStorageKey) === "1";
}

function updateNotifyToggle() {
  const button = document.getElementById("notify-toggle");
  if (!button) return;
  button.setAttribute("aria-pressed", state.notifyOn ? "true" : "false");
  const label = "完成通知：" + (state.notifyOn ? "已开启" : "已关闭");
  button.setAttribute("aria-label", label);
  button.title = label;
}

function bindNotifyToggle() {
  const button = document.getElementById("notify-toggle");
  if (!button) return;
  if (!notificationsSupported()) {
    button.hidden = true;
    return;
  }
  button.hidden = false;
  state.notifyOn = readNotifyPref() && window.Notification.permission === "granted";
  updateNotifyToggle();
  button.addEventListener("click", () => {
    toggleNotify();
  });
}

async function toggleNotify() {
  if (!notificationsSupported()) {
    showBanner("当前浏览器不支持完成通知。");
    return;
  }
  if (state.notifyOn) {
    state.notifyOn = false;
    storageSet(notifyStorageKey, "0");
    updateNotifyToggle();
    flashBanner("已关闭完成通知。");
    return;
  }
  let permission = window.Notification.permission;
  if (permission === "default") {
    try {
      permission = await window.Notification.requestPermission();
    } catch {
      permission = "denied";
    }
  }
  if (permission === "granted") {
    state.notifyOn = true;
    storageSet(notifyStorageKey, "1");
    updateNotifyToggle();
    flashBanner("完成通知已开启。");
  } else {
    state.notifyOn = false;
    updateNotifyToggle();
    showBanner("浏览器拒绝了通知权限，可以在地址栏的网站设置里重新允许。");
  }
}

function bindPageActivity() {
  document.addEventListener("visibilitychange", () => {
    if (document.visibilityState === "visible") onPageActive();
  });
  window.addEventListener("focus", onPageActive);
}

function onPageActive() {
  if (!state.currentId) {
    updateDocumentTitle();
    return;
  }
  markSeen(state.currentId, state.lastSeq);
  renderTasks();
}

/* ---------- 会话内搜索 ---------- */

function bindChatSearch() {
  const bar = document.getElementById("chat-search");
  if (!bar) return;
  const input = document.getElementById("chat-search-input");
  if (input) {
    input.addEventListener("input", () => {
      if (state.searchTimer) window.clearTimeout(state.searchTimer);
      state.searchTimer = window.setTimeout(() => {
        state.searchTimer = 0;
        state.searchIndex = 0;
        refreshChatSearch(true);
      }, 120);
    });
    input.addEventListener("keydown", (event) => {
      if (event.key === "Enter") {
        event.preventDefault();
        moveChatSearch(event.shiftKey ? -1 : 1);
        return;
      }
      if (event.key === "Escape") {
        event.preventDefault();
        closeChatSearch();
      }
    });
  }
  const prev = document.getElementById("chat-search-prev");
  if (prev) prev.addEventListener("click", () => moveChatSearch(-1));
  const next = document.getElementById("chat-search-next");
  if (next) next.addEventListener("click", () => moveChatSearch(1));
  const close = document.getElementById("chat-search-close");
  if (close) close.addEventListener("click", () => closeChatSearch());
  const note = document.getElementById("chat-search-note");
  if (note) note.hidden = highlightSupported;
}

function openChatSearch() {
  const bar = document.getElementById("chat-search");
  if (!bar || !state.currentId) return;
  bar.hidden = false;
  state.searchOpen = true;
  const input = document.getElementById("chat-search-input");
  if (input) {
    if (input.value) input.select();
    else input.focus();
  }
  refreshChatSearch(true);
}

function closeChatSearch(focusPrompt) {
  const bar = document.getElementById("chat-search");
  if (state.searchTimer) {
    window.clearTimeout(state.searchTimer);
    state.searchTimer = 0;
  }
  if (state.searchRefreshTimer) {
    window.clearTimeout(state.searchRefreshTimer);
    state.searchRefreshTimer = 0;
  }
  state.searchOpen = false;
  state.searchQuery = "";
  state.searchMatches = [];
  state.searchIndex = 0;
  clearSearchHighlights();
  if (bar) bar.hidden = true;
  const input = document.getElementById("chat-search-input");
  if (input) input.value = "";
  const count = document.getElementById("chat-search-count");
  if (count) count.textContent = "0/0";
  if (focusPrompt !== false) prompt.focus();
}

function resetChatSearch() {
  if (state.searchOpen) closeChatSearch(false);
}

function refreshChatSearch(scrollToCurrent) {
  if (!state.searchOpen) return;
  const input = document.getElementById("chat-search-input");
  const query = String((input && input.value) || "").trim();
  state.searchQuery = query;
  const matches = query ? findChatMatches(query) : [];
  state.searchMatches = matches;
  state.searchIndex = matches.length ? Math.min(Math.max(state.searchIndex, 0), matches.length - 1) : 0;
  applySearchHighlights();
  renderSearchCount();
  if (scrollToCurrent && matches.length) scrollSearchMatch();
}

// 大小写不敏感搜索。Unicode 小写转换可能改变长度（如 İ -> "i" + 组合点），
// 因此不能直接用 lower 里的下标去截取原始文本；此处先把 lower 下标映射回原文下标。
function lowerIndexMap(text, lower) {
  const map = [];
  let rebuilt = "";
  let index = 0;
  for (const char of text) {
    const low = char.toLowerCase();
    rebuilt += low;
    for (let i = 0; i < low.length; i += 1) map.push(index);
    index += char.length;
  }
  map.push(text.length);
  return rebuilt === lower ? map : null;
}

function searchTextHits(text, lowerNeedle) {
  const source = String(text || "");
  const needle = String(lowerNeedle || "");
  const hits = [];
  if (!source || !needle) return hits;
  const lower = source.toLowerCase();
  const map = lower.length === source.length ? null : lowerIndexMap(source, lower);
  let from = 0;
  while (hits.length < 2000) {
    const at = lower.indexOf(needle, from);
    if (at < 0) break;
    const rawEnd = at + needle.length;
    const start = map ? map[at] : at;
    const end = map ? (rawEnd < map.length ? map[rawEnd] : source.length) : Math.min(rawEnd, source.length);
    if (start >= 0 && start < source.length && end > start && end <= source.length) {
      hits.push({ start, end });
    }
    from = at + Math.max(1, needle.length);
  }
  return hits;
}

function findChatMatches(query) {
  const transcript = document.getElementById("transcript");
  if (!transcript) return [];
  const needle = String(query || "").toLowerCase();
  if (!needle) return [];
  const matches = [];
  for (const node of searchTextNodes(transcript)) {
    const text = node.nodeValue || "";
    for (const hit of searchTextHits(text, needle)) {
      if (matches.length >= 2000) break;
      try {
        const range = document.createRange();
        range.setStart(node, hit.start);
        range.setEnd(node, hit.end);
        matches.push({ range });
      } catch {
        // 区间仍不可用时跳过，避免搜索输入触发异常。
      }
    }
    if (matches.length >= 2000) break;
  }
  return matches;
}

function searchTextNodes(root) {
  const nodes = [];
  const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT, {
    acceptNode(node) {
      if (!node.nodeValue || !node.nodeValue.trim()) return NodeFilter.FILTER_REJECT;
      const parent = node.parentElement;
      if (!parent) return NodeFilter.FILTER_REJECT;
      if (parent.closest(".who, .stream-caret, .copy-btn, .visually-hidden, .hero")) return NodeFilter.FILTER_REJECT;
      return NodeFilter.FILTER_ACCEPT;
    },
  });
  while (walker.nextNode() && nodes.length < 4000) nodes.push(walker.currentNode);
  return nodes;
}

function applySearchHighlights() {
  if (!highlightSupported) return;
  try {
    window.CSS.highlights.delete("mika-search");
    window.CSS.highlights.delete("mika-search-current");
    if (!state.searchMatches.length) return;
    const base = new window.Highlight();
    const current = new window.Highlight();
    state.searchMatches.forEach((match, index) => {
      if (index === state.searchIndex) current.add(match.range);
      else base.add(match.range);
    });
    window.CSS.highlights.set("mika-search", base);
    window.CSS.highlights.set("mika-search-current", current);
  } catch {
    // Highlight 只是增强，跳转仍可用。
  }
}

function clearSearchHighlights() {
  if (!highlightSupported) return;
  try {
    window.CSS.highlights.delete("mika-search");
    window.CSS.highlights.delete("mika-search-current");
  } catch {
    // ignore
  }
}

function renderSearchCount() {
  const count = document.getElementById("chat-search-count");
  if (!count) return;
  const total = state.searchMatches.length;
  count.textContent = (total ? state.searchIndex + 1 : 0) + "/" + total;
}

function moveChatSearch(step) {
  const total = state.searchMatches.length;
  if (!total) return;
  state.searchIndex = (state.searchIndex + step + total) % total;
  applySearchHighlights();
  renderSearchCount();
  scrollSearchMatch();
}

function scrollSearchMatch() {
  const match = state.searchMatches[state.searchIndex];
  const transcript = document.getElementById("transcript");
  if (!match || !transcript) return;
  let rect;
  try {
    rect = match.range.getBoundingClientRect();
  } catch {
    return;
  }
  const box = transcript.getBoundingClientRect();
  if (!rect || (rect.width === 0 && rect.height === 0)) return;
  if (rect.top < box.top + 16 || rect.bottom > box.bottom - 16) {
    transcript.scrollTop += rect.top - box.top - box.height / 2;
  }
}

function scheduleSearchRefresh() {
  if (!state.searchOpen || !state.searchQuery) return;
  if (state.searchRefreshTimer) return;
  state.searchRefreshTimer = window.setTimeout(() => {
    state.searchRefreshTimer = 0;
    if (state.searchOpen) refreshChatSearch(false);
  }, 120);
}

/* ---------- 导出对话为 Markdown ---------- */

function bindConversationExport() {
  const button = document.getElementById("export");
  if (!button) return;
  button.addEventListener("click", exportConversation);
}

function exportConversation() {
  if (!state.task) return;
  const markdown = buildConversationMarkdown();
  const fileName = exportFileName(state.task.title) + "-" + formatStamp(new Date(), false) + ".md";
  const blob = new Blob([markdown], { type: "text/markdown;charset=utf-8" });
  const url = URL.createObjectURL(blob);
  const link = document.createElement("a");
  link.href = url;
  link.download = fileName;
  link.rel = "noopener";
  document.body.appendChild(link);
  link.click();
  link.remove();
  window.setTimeout(() => {
    try { URL.revokeObjectURL(url); } catch { /* ignore */ }
  }, 4000);
}

function exportFileName(title) {
  const cleaned = String(title || "")
    .replace(/[<>:"/\\|?*\u0000-\u001f\u007f]/g, " ")
    .replace(/\s+/g, " ")
    .trim()
    .slice(0, 60)
    .trim();
  return cleaned || "mika-对话";
}

function quoteBlock(text, label) {
  const body = String(text || "").replace(/\r\n?/g, "\n");
  const prefix = "> " + (label || "");
  return body.split("\n").map((line) => prefix + line).join("\n");
}

function toolSummary(call) {
  let parsed = null;
  try { parsed = JSON.parse(call.input || ""); } catch { parsed = null; }
  if (parsed && typeof parsed === "object") {
    const raw = call.name === "bash" && parsed.command
      ? parsed.command
      : (parsed.pattern || parsed.path || parsed.query || "");
    if (raw) return String(raw).replace(/\s+/g, " ").trim().slice(0, 200);
  }
  return String(call.input || "").replace(/\s+/g, " ").trim().slice(0, 200) || "—";
}

function buildConversationMarkdown() {
  const lines = [];
  const title = state.task && state.task.title ? state.task.title : "对话";
  lines.push("# " + title, "");
  lines.push("> 导出时间：" + formatDateTime(new Date()), "");
  const events = state.events || [];
  let index = 0;
  while (index < events.length) {
    const event = events[index];
    if (!event) {
      index += 1;
      continue;
    }
    if (event.type === "delta" || event.type === "tool_result") {
      index += 1;
      continue;
    }
    if (event.type === "user") {
      const text = String(event.text || "").trim();
      if (text) lines.push("## 你", "", text, "");
      index += 1;
      continue;
    }
    if (event.type === "assistant") {
      const text = String(event.text || "").trim();
      if (text) lines.push("## Mika", "", text, "");
      index += 1;
      continue;
    }
    if (event.type === "error") {
      const text = String(event.text || "").trim();
      if (text) lines.push(quoteBlock(text, "错误："), "");
      index += 1;
      continue;
    }
    if (event.type === "context" || event.type === "mcp") {
      const text = String(event.text || "").trim();
      if (text) lines.push(quoteBlock(text, ""), "");
      index += 1;
      continue;
    }
    if (event.type === "tool_call") {
      const group = [];
      while (index < events.length && (events[index].type === "tool_call" || events[index].type === "tool_result")) {
        const current = events[index];
        if (current.type === "tool_call") {
          group.push({ call: current, result: null });
        } else if (group.length) {
          group[group.length - 1].result = current;
        }
        index += 1;
      }
      if (!group.length) continue;
      lines.push("<details>", "<summary>工具调用（" + group.length + " 次）</summary>", "");
      for (const entry of group) {
        lines.push("- " + (entry.call.name || "tool") + "：" + toolSummary(entry.call));
        if (entry.result && entry.result.ok === false) {
          const output = String(entry.result.output || entry.result.text || "").replace(/\s+/g, " ").trim();
          if (output) lines.push("  > 失败：" + output.slice(0, 500));
        }
      }
      lines.push("", "</details>", "");
      continue;
    }
    index += 1;
  }
  while (lines.length && !lines[lines.length - 1]) lines.pop();
  return lines.join("\n") + "\n";
}

/* ---------- 快捷键帮助与全局快捷键 ---------- */

function shortcutsDialog() {
  return document.getElementById("shortcut-help");
}

function openShortcuts() {
  const dialog = shortcutsDialog();
  if (!dialog) return;
  closeAccountMenu(true);
  try {
    if (!dialog.open) dialog.showModal();
  } catch {
    dialog.setAttribute("open", "");
  }
}

function closeShortcuts() {
  const dialog = shortcutsDialog();
  if (!dialog || !dialog.open) return;
  try {
    dialog.close();
  } catch {
    dialog.removeAttribute("open");
  }
}

function bindShortcutHelp() {
  for (const id of ["shortcut-help-btn"]) {
    const button = document.getElementById(id);
    if (button) button.addEventListener("click", openShortcuts);
  }
  const close = document.getElementById("shortcut-help-close");
  if (close) close.addEventListener("click", closeShortcuts);
  const dialog = shortcutsDialog();
  if (dialog) {
    dialog.addEventListener("click", (event) => {
      if (event.target === dialog) closeShortcuts();
    });
  }
}

function isEditableTarget(target) {
  if (!target || typeof target.closest !== "function") return false;
  return Boolean(target.closest("input, textarea, select, [contenteditable=''], [contenteditable='true']"));
}

function focusTaskSearch() {
  const dialog = document.getElementById("task-search-dialog");
  const target = document.getElementById("task-search");
  if (!dialog || !target) return;
  if (!dialog.open) {
    closeSidebar();
    state.taskQuery = "";
    target.value = "";
    renderTaskSearchResults();
    dialog.style.height = "";
    dialog.showModal();
    // Hold the opening height so filtering does not move the search input.
    dialog.style.height = dialog.getBoundingClientRect().height + "px";
    document.getElementById("task-search-toggle").setAttribute("aria-expanded", "true");
  }
  target.focus();
  try {
    target.select();
  } catch {
    // ignore
  }
}

function closeTopLayer() {
  const sources = document.querySelector(".wait-search-popover:popover-open");
  if (sources) {
    sources.hidePopover();
    sources.closest(".wait")?.querySelector(".wait-label .wait-search-summary")?.focus({ preventScroll: true });
    return true;
  }
  if (closeAccountMenu(true)) return true;
  const search = document.getElementById("task-search-dialog");
  if (search.open) {
    search.close();
    return true;
  }
  if (conversationMenu.matches(":popover-open")) {
    conversationMenu.hidePopover();
    return true;
  }
  const dialog = shortcutsDialog();
  if (dialog && dialog.open) {
    closeShortcuts();
    return true;
  }
  if (document.getElementById("sidebar-drawer").open) {
    closeSidebar(true);
    return true;
  }
  if (state.searchOpen) {
    closeChatSearch();
    return true;
  }
  if (state.preview) {
    state.preview = null;
    renderFiles();
    return true;
  }
  return false;
}

function handleGlobalKeydown(event) {
  if (event.defaultPrevented || event.isComposing) return;
  if (document.getElementById("logout-dialog").open) return;
  if (document.getElementById("message-captcha-dialog").open) return;
  const modifier = event.ctrlKey || event.metaKey;
  const key = event.key;
  const dialog = shortcutsDialog();
  if (dialog && dialog.open && key !== "Escape") return;
  if (modifier && !event.altKey && !event.shiftKey && (key === "k" || key === "K")) {
    event.preventDefault();
    focusTaskSearch();
    return;
  }
  if (document.getElementById("task-search-dialog").open && key !== "Escape") return;
  if (modifier && !event.altKey && !event.shiftKey && (key === "f" || key === "F")) {
    if (!state.currentId) return;
    event.preventDefault();
    openChatSearch();
    return;
  }
  if (key === "F1") {
    event.preventDefault();
    openShortcuts();
    return;
  }
  if (key === "?" && !isEditableTarget(event.target)) {
    event.preventDefault();
    openShortcuts();
    return;
  }
  if (key === "Escape" && closeTopLayer()) {
    event.preventDefault();
  }
}

/* ---------- 错误消息「继续执行」 ---------- */

async function sendRetry() {
  if (!state.currentId || state.busy || state.creating || state.uploading) return;
  if (composerDisabled()) {
    showBanner("容器不在运行，消息没有发送。");
    return;
  }
  const content = "继续";
  state.pendingUser = content;
  state.busy = true;
  renderConversation();
  renderComposer();
  try {
    await api("/api/tasks/" + state.currentId + "/messages", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ content, model: selectedModel() }),
    });
    pushHistory(state.currentId, content);
    renderConversation();
    renderComposer();
  } catch (error) {
    state.pendingUser = "";
    state.busy = error.status === 409;
    showBanner(error.message);
    renderConversation();
    renderComposer();
  }
}

boot().catch((error) => {
  showBanner(error.message);
  renderAll();
}).finally(() => {
  // Reveal the initialized interface together on the next frame.
  window.requestAnimationFrame(() => {
    document.getElementById("page-loader").hidden = true;
    const app = document.getElementById("app");
    app.inert = false;
    app.setAttribute("aria-busy", "false");
  });
});
