// 全部设置项的单一串行写入器；编辑草稿保留在 CFG/DOM 中，不被异步响应覆盖。
const settingsJobs = new Map();
let settingsRunning = null;
let settingsActiveJob = null;
// 用户确认的规则操作不进入普通重试队列，但与其他设置共用串行写入器。
let pendingRuleCommit = null;
const ruleEditConflicts = new Set();
// 记录尚未落盘的改名映射（本地新名 -> 已确认原名），避免显式提交提前执行时产生重复预设。
const rulePendingRenames = new Map();
const formatError = (e) => e instanceof Error ? e.message : String(e);
const isRuleConflictError = (e) => /其他窗口|已存在|已不存在|重新读取/.test(formatError(e));
let settingsConfirmed = null;
let sidebarVersion = null;
let sidebarServiceConfig = null;
let sidebarServiceState = "idle";
const settingsStatusTimers = new Map();
const outputSaveStates = new Map();
let settingsReady = false;
let closingSettings = false;
const settingsComposing = new Set();
const settingsFields = {
  "cfg-export-engine": ["layout", "export.engine"],
  "cfg-mineru-token": ["service", "mineru.token"], "cfg-mineru-mode": ["service", "mineru.model_version"],
  "cfg-llm-url": ["service", "llm.base_url"], "cfg-llm-key": ["service", "llm.api_key"],
  "cfg-llm-model": ["service", "llm.model"], "cfg-llm-conc": ["service", "llm.concurrency"],
  "cfg-bilingual": ["layout", "export.bilingual"], "cfg-toc": ["layout", "export.toc"],
  "cfg-typst-formula-fallback": ["layout", "export.typst_formula_fallback"],
  "cfg-twocolumn": ["layout", "export.two_column"], "cfg-skiprefs": ["layout", "translate.skip_references"],
  "cfg-repair": ["layout", "repair.spelling"], "cfg-repair-symbols": ["layout", "repair.symbols"],
  "cfg-outdir": ["output", "export.output_dir"],
};
const copySettings = (v) => JSON.parse(JSON.stringify(v));
const equalSettings = (a, b) => JSON.stringify(a) === JSON.stringify(b);
function mergeSettings(a, b) {
  const out = { ...a };
  for (const [k, v] of Object.entries(b)) out[k] = v && typeof v === "object" && !Array.isArray(v)
    ? mergeSettings(a?.[k] || {}, v) : v;
  return out;
}
// 将待提交值与最后一次已落盘快照对比，而非与当前编辑态 CFG 对比。
function changedSettings(patch, base) {
  const out = {};
  for (const [k, v] of Object.entries(patch)) {
    if (v && typeof v === "object" && !Array.isArray(v)) {
      const changed = changedSettings(v, base?.[k]);
      if (Object.keys(changed).length) out[k] = changed;
    } else if (!equalSettings(v, base?.[k])) out[k] = v;
  }
  return out;
}
function settingsFieldValue(id) {
  const el = $(id);
  if (el.type === "checkbox") return el.checked;
  if (id === "cfg-llm-conc") return Number(el.value);
  return el.value;
}
function initSettingsBaseline() {
  ruleEditConflicts.clear();
  rulePendingRenames.clear();
  sidebarServiceConfig = copySettings({mineru: CFG.mineru, llm: CFG.llm});
  settingsConfirmed = copySettings(CFG);
  settingsConfirmed.glossary_rows = copySettings(CFG.glossary);
  const curEngine = CFG.export?.engine || "webview2";
  for (const [id, [, path]] of Object.entries(settingsFields)) {
    // 自研（Typst）下双栏开关强制显示为关并置灰，禁止从 DOM 回写覆盖真实基线。
    if (id === "cfg-twocolumn" && curEngine === "typst") continue;
    const [group, key] = path.split(".");
    settingsConfirmed[group][key] = settingsFieldValue(id);
  }
  settingsConfirmed.export.two_column = !!CFG.export?.two_column;
  // 按两个字体槽位分别登记基线，避免把当前下拉误写入 WebView2 槽位。
  settingsConfirmed.export.font_preset = CFG.export?.font_preset || "lxgw";
  settingsConfirmed.export.user_font = CFG.export?.user_font || "";
  settingsConfirmed.export.font_preset_typst = CFG.export?.font_preset_typst || "songti";
  settingsConfirmed.export.user_font_typst = CFG.export?.user_font_typst || "";
  // 英文/中文底色走色板手动保存（不在 settingsFields 通用绑定里），基线仍需登记以去重
  settingsConfirmed.export.enbg = CFG.export?.enbg || "paper";
  settingsConfirmed.export.zhbg = CFG.export?.zhbg || "paper";
}
function renderSidebarStatus() {
  if (sidebarVersion === null || !sidebarServiceConfig) return;
 if (settingsRecoveryBlocked) { $("sidebar-status").textContent = `${sidebarVersion} 配置待恢复`; return; }
  const c = sidebarServiceConfig;
  const missing = [];
  const text = value => String(value ?? "").trim();
  if (!text(c.mineru?.token)) missing.push("MinerU Token");
  if (!text(c.llm?.api_key)) missing.push("模型 API Key");
  if (!text(c.llm?.model)) missing.push("模型名");
  if (!text(c.llm?.base_url)) missing.push("模型 API 地址");
  else {
    try {
      const url = new URL(text(c.llm.base_url));
      if (!/^https?:\/\//i.test(text(c.llm.base_url)) || !["http:", "https:"].includes(url.protocol) || !url.hostname) missing.push("有效的 HTTP 或 HTTPS 模型 API 地址");
    } catch { missing.push("有效的 HTTP 或 HTTPS 模型 API 地址"); }
  }
  let label = missing.length ? "待配置" : "已配置";
  let color = missing.length ? "var(--warn)" : "var(--ok)";
  let detail = missing.length ? "请补全：" + missing.join("、") : "必要配置已保存；服务连接与实际任务是否可用仍需验证。";
  if (sidebarServiceState === "saving") {
    label = "保存中"; color = "var(--accent)"; detail = "服务配置正在保存，请稍候。";
  } else if (sidebarServiceState === "error") {
    label = "配置未保存"; color = "var(--bad)"; detail = "服务配置保存失败，请在设置页重试。";
  }
  const sb = $("sidebar-status");
  const clickable = Boolean(missing.length || sidebarServiceState === "error");
  sb.classList.toggle("needs-setup", clickable);
  sb.tabIndex = clickable ? 0 : -1;
  sb.textContent = `${sidebarVersion} `;
  sb.title = clickable ? `${detail}（点击前往设置）` : detail;
  sb.setAttribute("aria-label", `${sidebarVersion}，${label}。${detail}`);
  const dot = document.createElement("span");
  dot.className = "dot"; dot.textContent = "●"; dot.style.color = color;
  dot.setAttribute("aria-hidden", "true");
  sb.append(dot, document.createTextNode(" " + label));
}
function isOutputFontSection(section) {
  return section === "output-font" || section.startsWith("output-font-");
}
function outputSectionLabel(section) {
  if (section === "output-font-typst") return "Typst 字体";
  if (section === "output-font-remove") return "删除字体";
  if (isOutputFontSection(section)) return "字体";
  return "归档目录";
}
function settingsState(section, state, message = "") {
  const card = isOutputFontSection(section) ? "output" : section;
  const el = $("save-" + card);
  if (!el) return;
  // 若当前卡片内仍有输入法组合输入未上屏，完成态写入不立即弹出「已保存」提示。
  const composing = [...settingsComposing].some(input => input.closest(".set-card[data-section]")?.dataset.section === card);
  if (["saved", "fading"].includes(state) && composing) state = "idle";
  if (section === "service" && state !== "fading") { sidebarServiceState = state; renderSidebarStatus(); }
  clearTimeout(settingsStatusTimers.get(section));
  settingsStatusTimers.delete(section);
  if (state === "saved") settingsStatusTimers.set(section, setTimeout(() => settingsState(section, "fading"), 1000));
  else if (state === "fading") settingsStatusTimers.set(section, setTimeout(() => settingsState(section, "idle"), 500));
  let states = [{section, state, message}];
  if (card === "output") {
    // 字体（两槽独立键）与归档目录各自独立落盘，在输出卡片右上角共享同一处状态指示。
    outputSaveStates.set(section, states[0]);
    states = [...outputSaveStates.values()];
  }
  let display = ["error", "saving", "saved", "fading"].find(value => states.some(s => s.state === value)) || "idle";
  if (["saved", "fading"].includes(display) && composing) display = "idle";
  const failures = states.filter(s => s.state === "error");
  const errorText = failures.map(s => (card === "output" ? outputSectionLabel(s.section) + "：" : "") + s.message).join("；");
  el.className = "autosave-state " + display;
  const label = display === "error" ? "! 保存失败：" + errorText : display === "saving" ? "◌ 保存中…" : ["saved", "fading"].includes(display) ? "✓ 已保存" : "";
  if (el.textContent !== label) el.replaceChildren(document.createTextNode(label));
  for (const failure of failures) {
    const b = document.createElement("button"); b.className = "btn ghost-sm";
    b.disabled = settingsRecoveryBlocked || (failure.section === "rules" && ruleWritePending);
    b.textContent = failures.length > 1 ? "重试" + outputSectionLabel(failure.section) : "重试";
    b.addEventListener("click", () => { if (b.disabled || settingsRecoveryBlocked || (failure.section === "rules" && ruleWritePending)) return; const j = settingsJobs.get(failure.section); if (j) { j.error = null; j.ready = true; settingsState(failure.section, "saving"); drainSettings(); } });
    el.appendChild(b);
    if (failure.section === "rules" && (ruleEditConflicts.size > 0 || isRuleConflictError(failure.message))) {
      const reload = document.createElement("button"); reload.className = "btn ghost-sm";
      reload.dataset.rulesReload = "1";
      reload.disabled = settingsRecoveryBlocked || ruleWritePending;
      reload.textContent = "重新读取";
      reload.addEventListener("click", () => { if (!reload.disabled) reloadRuleSettings(); });
      el.appendChild(reload);
    }
  }
}
function queueSettings(section, patch, delay = 0, run = null) {
  if (!settingsReady) return;
  const old = settingsJobs.get(section);
  // 在途请求可能随后刷新已确认快照；若改回旧值仍需入队等待落盘校验。
  const expected = mergeSettings(settingsConfirmed, settingsActiveJob?.patch || {});
  const changed = changedSettings(mergeSettings(old?.patch || {}, copySettings(patch)), expected);
  if (!Object.keys(changed).length) {
    if (old?.timer) clearTimeout(old.timer);
    if (old) {
      settingsJobs.delete(section);
      if (settingsActiveJob?.section !== section) settingsState(section, "idle");
    }
    return;
  }
  if (old && equalSettings(old.patch, changed)) {
    // 失焦时可立即冲刷待发防抖修改，但不自动重试已失败的任务。
    if (!delay && !old.error) {
      if (old.timer) clearTimeout(old.timer);
      old.timer = null; old.ready = true; drainSettings();
    }
    return;
  }
  if (old?.timer) clearTimeout(old.timer);
  const job = { section, patch: changed, run, ready: !delay, error: null };
  settingsJobs.set(section, job);
  settingsState(section, "saving");
  if (delay) job.timer = setTimeout(() => { job.timer = null; job.ready = true; drainSettings(); }, delay);
  else drainSettings();
}
function queueSettingsAction(section, run, patch = null) {
  if (!settingsReady) return;
  if (patch) { queueSettings(section, patch, 0, run); return; }
  settingsJobs.set(section, { section, run, ready: true, error: null });
  settingsState(section, "saving"); drainSettings();
}
function drainSettings() {
  if (settingsRunning) return settingsRunning;
  settingsRunning = Promise.resolve().then(async () => {
    for (;;) {
      if (pendingRuleCommit) {
        const action = pendingRuleCommit;
        pendingRuleCommit = null;
        await runRuleCommit(action);
        continue;
      }
      if (settingsRecoveryBlocked) break;
      const job = [...settingsJobs.values()].find(j => j.ready && !j.error);
      if (!job) break;
      settingsJobs.delete(job.section);
      if (job.patch) {
        job.patch = changedSettings(job.patch, settingsConfirmed);
        if (!Object.keys(job.patch).length) { settingsState(job.section, "idle"); continue; }
      }
      settingsActiveJob = job;
      try {
        const applied = job.section === "rules" ? await saveQueuedRules(job.patch.rules)
          : job.run ? await job.run() : await App.UpdateSettings(job.patch);
        if (job.section !== "rules") settingsConfirmed = mergeSettings(settingsConfirmed, job.patch || applied || {});
        // 仅用已落盘的服务配置刷新侧栏状态，不回写实时表单内容。
        if (job.section === "service") sidebarServiceConfig = copySettings({mineru: applied.mineru, llm: applied.llm});
        if (job.section !== "rules" || !pendingRuleCommit) {
          settingsState(job.section, settingsJobs.has(job.section) ? "saving" : "saved");
        }
      } catch (e) {
        await checkConfigRecovery();
        const newer = settingsJobs.get(job.section);
        if (newer?.timer) clearTimeout(newer.timer);
        if (newer?.run && !newer.patch) {
          // 较新的自定义写入替换此前失败的局部补丁；规则显式操作使用独立的队列项。
          job.patch = null; job.run = newer.run;
        } else if (newer) {
          job.patch = mergeSettings(job.patch || {}, newer.patch || {});
          if (newer.run) job.run = newer.run;
        }
        if (job.section === "rules") {
          job.patch = changedSettings({rules: CFG.rules}, settingsConfirmed);
          if (!Object.keys(job.patch).length) {
            settingsJobs.delete(job.section); settingsState(job.section, "idle"); continue;
          }
        } else if (job.patch) {
          job.patch = changedSettings(job.patch, settingsConfirmed);
          if (!Object.keys(job.patch).length) {
            settingsJobs.delete(job.section); settingsState(job.section, "idle"); continue;
          }
        }
        const msg = formatError(e);
        job.error = msg; job.ready = false; job.timer = null;
        settingsJobs.set(job.section, job);
        settingsState(job.section, "error", msg);
        localLog("error", "设置保存失败（" + job.section + "）：" + msg);
      } finally { settingsActiveJob = null; }
    }
  }).finally(() => {
    settingsRunning = null;
    if (pendingRuleCommit || (!settingsRecoveryBlocked && [...settingsJobs.values()].some(j => j.ready && !j.error))) drainSettings();
  });
  return settingsRunning;
}
class RuleWriteInterrupted extends Error {}

async function flushSettings(retry = false) {
  // 忽略冲刷前已结束的操作；冲刷期间开始的规则写入也必须检查结果。
  let checkedRuleWrite = ruleWritePending ? null : lastRuleWrite;
  document.activeElement?.blur();
  for (;;) {
    if (settingsRecoveryBlocked && (settingsJobs.size || settingsActiveJob)) throw new Error("请先恢复配置，再重试保存未保存的修改");
    for (const job of settingsJobs.values()) {
      if (job.timer) clearTimeout(job.timer);
      job.timer = null;
      if (retry) job.error = null;
      if (!job.error) job.ready = true;
    }
    await drainSettings();
    if (lastRuleWrite !== checkedRuleWrite) {
      checkedRuleWrite = lastRuleWrite;
      try { await checkedRuleWrite; }
      catch { throw new RuleWriteInterrupted(); }
      if (lastRuleWrite !== checkedRuleWrite) continue;
    }
    // 冲刷上一次落盘等待期间新增的输入及其防抖定时器。
    if (![...settingsJobs.values()].some(j => !j.error)) break;
    retry = false;
  }
  if (settingsJobs.size) throw new Error("仍有设置未保存，请在设置页重试");
}
function noteRuleInterrupt(title, body, addendum) {
  if (!$("modal-scrim").hidden) {
    const el = $("modal-body");
    if (el && !el.textContent.includes(addendum)) el.insertAdjacentHTML("beforeend", `<br>${esc(addendum)}`);
    return Promise.resolve();
  }
  return showModal({icon:"warn", title, body});
}
async function requireSettingsSaved() {
 if (settingsRecoveryBlocked) { await showModal({icon:"warn",title:"配置需要恢复",body:"请先在设置页重新读取或恢复配置，再启动任务。"}); return false; }
  let retry = false;
  for (;;) {
    try { await flushSettings(retry); return true; }
    catch (e) {
      if (e instanceof RuleWriteInterrupted) {
        await noteRuleInterrupt("规则操作未完成", "请在设置中检查当前生效的规则，确认后重试。", "未启动任务，请在设置中确认生效规则后再试。");
        return false;
      }
      const choice = await showModal({ icon: "warn", title: "设置尚未保存", body: "请重试保存，或继续编辑并检查卡片中的错误提示。", buttons: [{ label: "重试" }, { label: "继续编辑", kind: "ghost" }] });
      if (choice !== 0) return false;
      retry = true;
    }
  }
}
async function closeWithSettings() {
  if (closingSettings) return;
  closingSettings = true;
  let retry = false;
  let discardSettings = false;
  try {
    for (;;) {
      try { await flushSettings(retry); break; }
      catch (e) {
        if (e instanceof RuleWriteInterrupted) {
          await noteRuleInterrupt("规则操作未完成", "本次未退出。请检查翻译规则或草稿，再关闭窗口。", "本次未退出，请确认翻译规则后再关闭窗口。");
          return;
        }
        const choice = await showModal({ icon: "warn", title: "退出前保存失败", body: "输入仍保留在当前页面，可以重试或继续编辑。放弃并退出会丢失尚未保存的修改。", buttons: [{ label: "重试" }, { label: "继续编辑", kind: "ghost" }, { label: "放弃未保存修改并退出", kind: "danger" }] });
        if (choice === 2) { discardSettings = true; break; }
        if (choice !== 0) return;
        retry = true;
      }
    }
    let discardQueue = false;
    for (;;) {
      try {
        await App.FinishSettingsClose(discardQueue);
        // 退出确认后才清除草稿；如果队列保存失败而用户选择留下，仍可重试保存设置。
        if (discardSettings) settingsJobs.clear();
        return;
      }
      catch (e) {
        const choice = await showModal({ icon: "warn", title: "退出前无法保存任务列表", body: `${esc(String(e))}<br>可重试或留在应用；不保存就退出，重启后将读取上次保存的队列。`, buttons: [{ label: "重试" }, { label: "留在应用", kind: "ghost" }, { label: "不保存队列并退出", kind: "danger" }] });
        if (choice !== 0 && choice !== 2) return;
        discardQueue = choice === 2;
      }
    }
  } finally { closingSettings = false; }
}
function bindAutosave() {
  document.addEventListener("compositionstart", (e) => {
    // 仅跟踪写入设置的控件；临时搜索不影响设置保存状态。
    if (!Object.hasOwn(settingsFields, e.target.id) &&
        !e.target.matches("#glossary-box input[data-gi], #rule-list textarea[data-rtext], #rule-list input.prename")) return;
    const section = e.target.closest(".set-card[data-section]")?.dataset.section;
    if (!section) return;
    settingsComposing.add(e.target);
    if ($("save-" + section)?.matches(".saved,.fading")) settingsState(section, "idle");
  });
  document.addEventListener("compositionend", (e) => settingsComposing.delete(e.target));
  for (const card of document.querySelectorAll(".set-card[data-section]")) {
    const section = card.dataset.section;
    const status = document.createElement("span"); status.id = "save-" + section; status.className = "autosave-state";
    status.setAttribute("role", "status"); status.setAttribute("aria-live", "polite");
    card.querySelector("h3").appendChild(status);
  }
  for (const [id, [section, path]] of Object.entries(settingsFields)) {
    const el = $(id);
    const text = el.tagName === "INPUT" && el.type !== "checkbox";
    const update = (immediate = false) => {
      if (!settingsReady || settingsComposing.has(el)) return;
      // 自研（Typst）下双栏置灰且不参与写盘，避免误把显示态 false 写进配置或补丁。
      if (id === "cfg-twocolumn" && (el.disabled || (CFG.export?.engine || "webview2") === "typst")) return;
      const value = settingsFieldValue(id);
      const [group, key] = path.split(".");
      CFG[group][key] = value;
      queueSettings(section, { [group]: { [key]: value } }, text && !immediate ? 600 : 0);
      if (id === "cfg-export-engine" && typeof onExportEngineChanged === "function") {
        onExportEngineChanged();
      }
    };
    if (text) {
      el.addEventListener("compositionstart", () => settingsComposing.add(el));
      el.addEventListener("compositionend", () => { settingsComposing.delete(el); update(); });
      el.addEventListener("input", () => update());
      el.addEventListener("blur", () => update(true));
    } else el.addEventListener("change", () => update(true));
  }
  $("g-add").addEventListener("click", () => {
    const idx = CFG.glossary.length;
    CFG.glossary.push({en:"",zh:""});
    renderGlossary();
    saveGlossary();
    document.querySelector(`#glossary-box input[data-gi="${idx}"][data-gk="en"]`)?.focus();
  });
  // 恢复默认：后端已落盘，本地同步状态并挂撤销（误操作可一键还原自定义术语）
  $("g-reset").addEventListener("click", async () => {
    // 只统计两端填全的行（与后端下发引擎的过滤一致），空行视为草稿不计入
    const n = (CFG.glossary || []).filter((g) => g.en.trim() && g.zh.trim()).length;
    const body = n > 0
      ? `将清除当前 ${n} 条术语，恢复为默认空术语表。术语表变化会使任务指纹改变，进行中任务的断点随之失效。`
      : "将清除当前未填完的草稿行，恢复为默认空术语表。";
    if ((await showModal({icon:"warn", title:"恢复默认术语表？", body, buttons:[{label:"取消",kind:"ghost"},{label:"恢复默认",kind:"danger"}]})) !== 1) return;
    const prev = copySettings(CFG.glossary);
    try {
      const saved = await App.ResetGlossaryToDefault();
      CFG.glossary_rows = copySettings(saved.glossary_rows ?? saved.glossary);
      CFG.glossary = copySettings(CFG.glossary_rows);
      renderGlossary(); saveGlossary();
      showSettingsUndo("glossary", () => { CFG.glossary = prev; renderGlossary(); saveGlossary(); });
    } catch (e) {
      showModal({icon:"warn", title:"无法恢复默认", body:esc(String(e))});
    }
  });
  rt.EventsOn("settings:before-close", closeWithSettings);
}
function saveGlossary(delay = 0) { queueSettings("glossary", {glossary_rows: CFG.glossary}, delay); }
function sameRulePreset(a, b) {
  return a === b || (a && b && a.name === b.name && a.text === b.text && a.draft_text === b.draft_text);
}

function rulePresetEdits(before, after) {
  const old = new Map(before.presets.map(p => [p.name, p]));
  const next = new Map(after.presets.map(p => [p.name, p]));
  return [
    ...before.presets.filter(p => !sameRulePreset(p, next.get(p.name))).map(p => ({before:p, after:next.get(p.name)})),
    ...after.presets.flatMap((p, position) => old.has(p.name) ? [] : [{after:p, position}]),
  ];
}

const ruleConflictError = () => new Error("这条预设已被其他窗口修改或删除，请重新读取规则后再修改。");

function applyLocalRuleEdits(base, edits, active) {
  const next = copySettings(base);
  for (const {before: old, after, position = 0} of edits) {
    const i = next.presets.findIndex(p => p.name === (old ?? after).name);
    if (old && i >= 0) next.presets.splice(i, 1, ...(after ? [copySettings(after)] : []));
    else if (!old && after) next.presets.splice(Math.max(0, Math.min(position, next.presets.length)), 0, copySettings(after));
  }
  if (active !== undefined) next.active = active;
  return next;
}

// 计算单条预设增量补丁；skipConflicts 为 true 时仅提交无冲突条目，不因单条冲突阻塞其他预设保存。
function ruleSettingsPatch(before, after, {skipConflicts = false, targetName = null} = {}) {
  const edits = rulePresetEdits(before, after);
  const conflicted = edits.filter(e => ruleEditConflicts.has((e.before ?? e.after).name));
  if (targetName && ruleEditConflicts.has(targetName)) throw ruleConflictError();
  if (!skipConflicts) {
    if (conflicted.length) throw ruleConflictError();
    return {
      patch: {...(before.active !== after.active ? {active:after.active} : {}), ...(edits.length ? {edits} : {})},
      safeEdits: edits,
      safeActive: before.active !== after.active,
      hasConflicts: false,
    };
  }
  const safeEdits = edits.filter(e => !ruleEditConflicts.has((e.before ?? e.after).name));
  const safeActive = before.active !== after.active && !ruleEditConflicts.has(after.active);
  if (!safeEdits.length && !safeActive) {
    if (conflicted.length) throw ruleConflictError();
    return {patch: {}, safeEdits: [], safeActive: false, hasConflicts: false};
  }
  return {
    patch: {...(safeActive ? {active:after.active} : {}), ...(safeEdits.length ? {edits:safeEdits} : {})},
    safeEdits,
    safeActive,
    hasConflicts: conflicted.length > 0,
  };
}

// 只叠加未提交的本地预设改动，不把旧列表覆盖到新基准上。
function rebaseRuleSettings(saved, before, live, {name, names, keepActive = true, protectConflicts = true} = {}) {
  const result = copySettings(saved);
  const skip = new Set(names || (name ? [name] : []));
  if (before) {
    for (const {before:old, after:next, position} of rulePresetEdits(before, live)) {
      const key = (old ?? next).name;
      if (skip.has(key)) continue;
      const index = result.presets.findIndex(p => p.name === key);
      const persisted = result.presets[index];
      if (sameRulePreset(persisted, next)) { ruleEditConflicts.delete(key); continue; }
      // 保留本地输入，但不允许普通重试覆盖刚发现的其他窗口改动。
      if (protectConflicts && !sameRulePreset(persisted, old)) ruleEditConflicts.add(key);
      if (index >= 0) {
        if (!next && result.presets.length <= 1) {
          if (protectConflicts) ruleEditConflicts.add(key);
          continue;
        }
        result.presets.splice(index, 1, ...(next ? [next] : []));
      } else if (next) result.presets.splice(position ?? live.presets.indexOf(next), 0, next);
    }
    if (keepActive && before.active !== live.active && result.presets.some(p => p.name === live.active)) result.active = live.active;
  } else {
    ruleEditConflicts.clear();
    rulePendingRenames.clear();
  }
  if (result.presets.length && !result.presets.some(p => p.name === result.active)) {
    result.active = result.presets[0].name;
  }
  const localEdits = new Set(rulePresetEdits(saved, result).map(e => (e.before ?? e.after).name));
  for (const key of ruleEditConflicts) if (!localEdits.has(key)) ruleEditConflicts.delete(key);
  return result;
}

function adoptSavedRules(saved, before, options) {
  const result = rebaseRuleSettings(saved, before, CFG.rules, options);
  settingsConfirmed = {...settingsConfirmed, rules:copySettings(saved)};
  updateRuleView(result);
  for (const [newName, origin] of rulePendingRenames) {
    if (saved.presets.some(p => p.name === newName) || !saved.presets.some(p => p.name === origin) ||
        !CFG.rules.presets.some(p => p.name === newName)) {
      rulePendingRenames.delete(newName);
    }
  }
  const patch = changedSettings({rules:CFG.rules}, settingsConfirmed);
  const pending = settingsJobs.get("rules");
  if (pending) {
    if (patch.rules) pending.patch = copySettings(patch);
    else { clearTimeout(pending.timer); settingsJobs.delete("rules"); }
  }
}

async function saveQueuedRules(rules) {
  const before = settingsConfirmed.rules;
  const after = mergeSettings(before, rules);
  const {patch, safeEdits, safeActive, hasConflicts} = ruleSettingsPatch(before, after, {skipConflicts: true});
  if (!Object.keys(patch).length) return;
  const saved = await App.UpdateSettings({rules:patch});
  const submitted = applyLocalRuleEdits(before, safeEdits, safeActive ? after.active : undefined);
  adoptSavedRules(saved.rules, submitted);
  if (hasConflicts) throw ruleConflictError();
}

function saveRulesDraft(delay = 0) { queueSettings("rules", {rules:CFG.rules}, delay); }

// 显式保存独立尝试当前草稿；失败后仍可通过普通保存重试本地输入。
function persistRuleDraft(targetName = null) {
  return commitRuleSettings(before => {
    const {patch, safeEdits, safeActive, hasConflicts} = ruleSettingsPatch(before, CFG.rules, {skipConflicts: true, targetName});
    const keepFrom = applyLocalRuleEdits(before, safeEdits, safeActive ? CFG.rules.active : undefined);
    return {patch, keepFrom, conflictAfter: hasConflicts ? ruleConflictError() : null};
  }, true);
}

function commitRuleSettings(build, retryDraft = false) {
  if (!settingsReady || settingsRecoveryBlocked) return Promise.reject(new Error("请先恢复配置，再保存规则。"));
  return new Promise((resolve, reject) => {
    pendingRuleCommit = {build, retryDraft, resolve, reject};
    drainSettings();
  });
}

function commitRuleAction(run) {
  if (!settingsReady || settingsRecoveryBlocked) return Promise.reject(new Error("请先恢复配置，再操作规则。"));
  return new Promise((resolve, reject) => {
    pendingRuleCommit = {run, retryDraft: false, resolve, reject};
    drainSettings();
  });
}

async function runRuleCommit(action) {
  try {
    if (!settingsReady || settingsRecoveryBlocked) throw new Error("请先恢复配置，再保存规则。");
    if (action.run) {
      settingsState("rules", "saving");
      const saved = await action.run();
      updateRuleSaveStatus("idle");
      action.resolve(saved);
      return;
    }
    const {patch, keepFrom, name, names, keepActive, conflictAfter} = action.build(settingsConfirmed.rules);
    const wrote = Object.keys(patch).length > 0;
    if (wrote) settingsState("rules", "saving");
    const saved = wrote ? (await App.UpdateSettings({rules:patch})).rules : settingsConfirmed.rules;
    adoptSavedRules(saved, keepFrom, {name, names, keepActive});
    if (conflictAfter) {
      const rest = changedSettings({rules:CFG.rules}, settingsConfirmed);
      if (rest.rules) {
        clearTimeout(settingsJobs.get("rules")?.timer);
        settingsJobs.set("rules", {section:"rules", patch:copySettings(rest), ready:false, error:formatError(conflictAfter)});
      }
    }
    updateRuleSaveStatus(wrote ? "saved" : "idle");
    action.resolve(saved);
  } catch (e) {
    await checkConfigRecovery();
    const existing = settingsJobs.get("rules");
    // 目标冲突不连带打断其他预设健康的防抖草稿，也不覆盖已有草稿报错。
    if (action.retryDraft || settingsRecoveryBlocked || (existing && !existing.error && !isRuleConflictError(e))) {
      const patch = changedSettings({rules:CFG.rules}, settingsConfirmed);
      if (patch.rules) {
        clearTimeout(existing?.timer);
        settingsJobs.set("rules", {section:"rules", patch:copySettings(patch), ready:false, error:formatError(e)});
      }
    }
    updateRuleSaveStatus("idle");
    action.reject(e);
  }
}

function updateRuleSaveStatus(fallback) {
  const pending = settingsJobs.get("rules");
  settingsState("rules", pending?.error ? "error" : pending ? "saving" : fallback, pending?.error);
}

function showSettingsUndo(section, restore) {
  const id = "undo-" + section;
  $(id)?.remove();
  const box = document.createElement("div"); box.id = id; box.className = "settings-undo";
  box.appendChild(document.createTextNode("已删除 · "));
  const button = document.createElement("button"); button.className = "btn ghost-sm"; button.textContent = "撤销";
  button.addEventListener("click", () => { if (restore() === false) return; clearTimeout(timer); box.remove(); });
  box.appendChild(button); document.querySelector(`.set-card[data-section="${section}"]`).appendChild(box);
  const timer = setTimeout(() => box.remove(), 10000);
}

let settingsRecoveryBlocked = false;
async function checkConfigRecovery() {
  const state = await App.GetConfigLoadState();
  settingsRecoveryBlocked = !state.ready;
  if (settingsRecoveryBlocked) settingsReady = false;
  const panel = $("config-recovery");
  panel.hidden = state.ready;
  $("config-recovery-message").textContent = state.message || "";
  for (const el of document.querySelectorAll('.set-card[data-section] input,.set-card[data-section] textarea,.set-card[data-section] select,.set-card[data-section] button:not(.info-tip, #btn-fetch-models, [data-gexample="1"] .g-del)')) el.disabled = settingsRecoveryBlocked;
  if (typeof syncTwoColumnForEngine === "function") syncTwoColumnForEngine();
  if (typeof syncGlossaryResetBtn === "function") syncGlossaryResetBtn();
  syncRuleControls();
  modelPicker.setRecoveryBlocked(settingsRecoveryBlocked);
  panel.querySelector('[data-recover="restore_backup"]').disabled = !state.has_backup;
  if (settingsRecoveryBlocked) {
    for (const job of settingsJobs.values()) {
      clearTimeout(job.timer); job.timer = null; job.ready = false;
      job.error ||= "配置需要恢复，输入已保留";
      settingsState(job.section, "error", job.error);
    }
    $("sidebar-status").textContent = "配置待恢复";
  }
  for (const button of panel.querySelectorAll("[data-recover]")) {
    if (button.dataset.bound) continue;
    button.dataset.bound = "1";
    button.addEventListener("click", async () => {
      const action = button.dataset.recover;
      if (action === "reset") {
        const choice = await showModal({icon:"warn",title:"备份并重建配置",body:"将先保留当前配置文件，再建立默认配置。已有有效备份仍会保留。",buttons:[{label:"备份并重建",kind:"danger"},{label:"取消",kind:"ghost"}]});
        if (choice !== 0) return;
      }
      button.disabled = true;
      let recoveryError = "";
      try {
        await settingsRunning;
        const previousRules = settingsConfirmed.rules;
        await App.RecoverConfig(action);
        await loadSettings(); initSettingsBaseline();
        ruleEditConflicts.clear();
        // 仅将尚未提交的字段改动合并回已恢复的配置基准上。
        let pending = {};
        for (const job of settingsJobs.values()) pending = mergeSettings(pending, job.patch || {});
        if (pending.rules) {
          pending.rules = rebaseRuleSettings(CFG.rules, previousRules, mergeSettings(previousRules, pending.rules), {protectConflicts:false});
          settingsJobs.get("rules").patch = {rules:pending.rules};
        }
        await loadSettings(mergeSettings(CFG, pending));
        await checkConfigRecovery(); settingsReady = !settingsRecoveryBlocked; syncRuleControls();
        for (const [section, job] of settingsJobs) {
          if (job.patch) job.patch = changedSettings(job.patch, settingsConfirmed);
          if (job.patch && !Object.keys(job.patch).length && !job.run) {
            settingsJobs.delete(section); settingsState(section, "idle"); continue;
          }
          job.error = "配置已恢复，请重试保存未保存的修改"; job.ready = false;
          settingsState(section, "error", job.error);
        }
        renderSidebarStatus();
      } catch (e) {
        recoveryError = "恢复失败：" + formatError(e);
      } finally {
        await checkConfigRecovery();
        if (recoveryError) $("config-recovery-message").textContent = recoveryError;
      }
    });
  }
}
