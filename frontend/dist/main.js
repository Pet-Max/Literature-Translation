// main.js — Wails 绑定胶水：任务队列、设置表单、日志流、主题与模式开关
const App = window.go.app.App;
const rt = window.runtime;

let CFG = null;
let modelPicker;
let logFilter = "all";
let logLines = [];
const logPending = []; // log:line 事件到达太快时先排队

// ------------------------------------------------ 工具

const $ = (id) => document.getElementById(id);
const esc = (s) => String(s ?? "").replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
const escAttr = (s) => esc(s).replace(/"/g, "&quot;").replace(/'/g, "&#39;"); // 用于属性位（含单引号）
const LANG_LABELS = { zh: "中文", en: "英文", ja: "日文", ko: "韩文", scan: "扫描" };
function taskBadge(t) {
  const isPdf = t.kind === "pdf";
  const bottom = isPdf ? "PDF" : "MD";
  let top = LANG_LABELS[t.source_lang] || "";
  if (!top) top = isPdf ? "文献" : t.kind === "export" ? "中文" : "英文";
  let cls = isPdf ? "" : " md";
  if (isPdf && t.source_lang === "zh") cls = " warn";
  else if (!isPdf && t.source_lang === "zh") cls = " ok";
  return { top, bottom, cls };
}

// ------------------------------------------------ 视图切换

function bindNav() {
  document.querySelectorAll(".nav-item").forEach((btn) => {
    btn.addEventListener("click", async () => {
      if (!settingsRecoveryBlocked && !(await requireSettingsSaved())) return;
      document.querySelectorAll(".nav-item").forEach((b) => b.classList.remove("active"));
      btn.classList.add("active");
      document.querySelectorAll(".view").forEach((v) => v.classList.remove("active"));
      $("view-" + btn.dataset.view).classList.add("active");
      if (btn.dataset.view === "logs") renderLog();
      if (btn.dataset.view === "settings") syncOverflowFields();
    });
  });
}

function bindTitlebar() {
  const maxBtn = $("win-max");
  // Windows 惯例：最大化后按钮切「向下还原」❐ 图标并同步提示文案
  const setMaxIcon = (maxed) => {
    maxBtn.classList.toggle("restore", maxed);
    maxBtn.title = maxed ? "向下还原" : "最大化";
    maxBtn.setAttribute("aria-label", maxBtn.title);
  };
  const syncMaxState = async () => {
    try {
      setMaxIcon(await rt.WindowIsMaximised());
    } catch (e) {
      /* 壳缺失时保持默认 □ */
    }
  };
  const toggleMax = async () => {
    try {
      await rt.WindowToggleMaximise();
      await syncMaxState();
    } catch (e) {
      /* 忽略 */
    }
  };
  $("win-min").addEventListener("click", () => rt.WindowMinimise());
  maxBtn.addEventListener("click", toggleMax);
  $("win-close").addEventListener("click", closeWithSettings);
  // 双击标题栏最大化/还原（Windows 惯例）；右侧按钮区已是 no-drag，排除之
  $("titlebar").addEventListener("dblclick", (e) => {
    if (e.target.closest(".win-controls") || e.target.closest(".theme-btn")) return;
    toggleMax();
  });
  // 系统 Snap / Win+↑ 等非按钮触发也同步图标（防抖）
  let rzTimer = 0;
  window.addEventListener("resize", () => {
    clearTimeout(rzTimer);
    rzTimer = setTimeout(syncMaxState, 120);
  });
  syncMaxState();
}

// ------------------------------------------------ 任务队列

// 三种任务形态的步进器阶段表（按 kind 取用）。pdf 的"校准"= 拼写校准，
// 配置关闭或扫描件会跳过——该步会随后续阶段开始被标成 ✓（可接受的近似）。
const STAGES_BY_KIND = {
  pdf: ["解析", "校准", "翻译", "排版", "完成"],
  md: ["翻译", "排版", "完成"],
  export: ["排版", "完成"],
};
const STAGE_IDX_BY_KIND = {
  pdf: { "解析中": 0, "拼写校准": 1, "翻译中": 2, "排版中": 3, "完成": 4 },
  md: { "翻译中": 0, "排版中": 1, "完成": 2 },
  export: { "排版中": 0, "完成": 1 },
};
const stagesOf = (t) => STAGES_BY_KIND[t.kind] || STAGES_BY_KIND.md;
const stageIdxOf = (t) => STAGE_IDX_BY_KIND[t.kind] || STAGE_IDX_BY_KIND.md;
// 记录每张卡上次渲染到的阶段数：新出现的阶段带入场动画
const lastStageCount = {};
// 只在任务首次出现时播放入场动画（进度刷新不重播）
const cardSeen = {};
// 记录定位降级提示（按任务轮次、角色与目标路径绑定，避免误作精准定位成功或跨操作误清）
const openNotices = {};
// 最近一次队列快照、任务变更序号与清理中集合：用于拦截延迟返回的定位结果污染重跑/移除/清理中的卡片
const latestTasks = new Map();
const taskMutationSeq = {};
const clearingTaskIds = new Set();
let clearFinishedInFlight = false;
// 模块级定位/打开在途锁（覆盖队列卡片与设置页，避免队列刷新重建按钮后防连点失效）
let openPathInFlight = false;

function bumpTaskMutation(taskId) {
  if (!taskId) return;
  taskMutationSeq[taskId] = (taskMutationSeq[taskId] || 0) + 1;
}

function expectedPathForRole(t, role) {
  if (!t) return "";
  if (role === "out_pdf") return t.out_pdf || "";
  if (role === "archive") return t.work_dir || "";
  if (role === "source") return t.source_path || "";
  return "";
}

function noticeMatchesTask(notice, t) {
  if (!notice || !t) return false;
  return (
    notice.attempt === (t.attempt || 0) &&
    notice.status === t.status &&
    notice.targetPath === expectedPathForRole(t, notice.role)
  );
}

function visibleStages(t) {
  // 渐进显示：未到的阶段不存在。
  // 等待→只有第一枚；进行→当前+1；完成→全部；失败→停在失败那一步。
  // 定位优先用 stage（「拼写校准」这类子步骤只改 stage 不改 status）；
  // 「解析中（排队中）」这类形态映射不到时落到 status。
  const total = stagesOf(t).length;
  if (t.status === "等待") return 1;
  if (t.status === "完成") return total;
  const idx = stageIdxOf(t);
  const cur = idx[t.stage] ?? idx[t.status];
  if (t.status === "失败") return (cur === undefined ? 0 : cur) + 1;
  return cur === undefined ? 1 : Math.min(cur + 1, total);
}

function describeExportFormulaState(t) {
  if (!t || t.status !== "完成") {
    return { kind: "none", chipText: "", totalErrors: 0, fallbacks: 0, notes: [] };
  }
  const rep = t.export_report;
  if (!rep || typeof rep !== "object") {
    return { kind: "legacy", chipText: "", totalErrors: 0, fallbacks: 0, notes: [] };
  }
  const fallbacks = Math.max(0, Number(rep.typst?.formula_fallbacks || 0));
  const rawErrors = Math.max(0, Number(rep.formula_errors || 0));
  const totalErrors = Math.max(rawErrors, fallbacks);
  const known = typeof rep.formula_errors_known === "boolean"
    ? rep.formula_errors_known
    : totalErrors > 0;

  const notes = [];
  let hasBlocking = false;
  let hasContentRisk = false;
  const seenCodes = new Set();

  if (Array.isArray(rep.diagnostics)) {
    for (const d of rep.diagnostics) {
      if (!d || typeof d !== "object") continue;
      const sev = String(d.severity || "").toLowerCase();
      const code = String(d.code || "");
      let summary = String(d.summary || "").trim();
      if ((code === "table_math_small" || code === "table_math_size_unknown") && Number(d.count) > 0) {
        summary = Number(d.count) + " 处" + summary;
      }
      if (code) seenCodes.add(code);
      if (sev === "blocking") {
        hasBlocking = true;
        if (summary) notes.push(summary);
      } else if (sev === "warning") {
        hasContentRisk = true;
        if (summary) notes.push(summary);
      }
      // severity === "info" (e.g. table_landscape) 不将正常成品染橙
    }
  }
  // 向后兼容：若旧报告未写 diagnostics 但含 scientific 未解引用/未覆盖命令，仍须标为内容风险
  const sci = rep.scientific;
  if (sci && typeof sci === "object") {
    const unres = Math.max(0, Number(sci.unresolved_references || 0));
    const unb = Math.max(0, Number(sci.unbound_labels || 0));
    if ((unres > 0 || unb > 0) && !seenCodes.has("unresolved_reference")) {
      hasContentRisk = true;
      notes.push(`${unres} 处引用、${unb} 处标签无法唯一匹配显式编号，未猜测编号，请核对原文。`);
    }
    const dupNums = Math.max(0, Number(sci.duplicate_numbers || 0));
    if (dupNums > 0 && !seenCodes.has("duplicate_equation_number")) {
      hasContentRisk = true;
      notes.push(`检测到 ${dupNums} 处显式公式编号重复，请核对原文编号唯一性。`);
    }
    const unhand = Math.max(0, Number(sci.unhandled || 0));
    if (unhand > 0 && !seenCodes.has("unhandled_scientific")) {
      hasContentRisk = true;
      notes.push(`${unhand} 条公式含未覆盖专业命令，未强行改写，请核对原文。`);
    }
  }

  let hasFormulaWarn = false;
  let hasFormulaUnknown = false;
  if (!known) {
    if (totalErrors > 0) {
      hasFormulaWarn = true;
      const fbPart = fallbacks > 0 ? `（其中 ${fallbacks} 条未排版并保留源码）` : "";
      notes.push(`已检测到 ${totalErrors} 条公式异常${fbPart}，且公式错误统计未完整返回，请核对成品。`);
    } else {
      hasFormulaUnknown = true;
      notes.push("导出完成，但未能获取完整公式错误统计，请人工核对成品。");
    }
  } else if (totalErrors > 0) {
    hasFormulaWarn = true;
    if (fallbacks > 0 && fallbacks < totalErrors) {
      notes.push(`有 ${totalErrors} 条公式存在错误（其中 ${fallbacks} 条未排版，已用红色保留源码），请核对原文。`);
    } else if (fallbacks > 0) {
      notes.push(`有 ${totalErrors} 条公式未排版，已用红色保留源码，请核对原文。`);
    } else {
      notes.push(`有 ${totalErrors} 条公式显示错误提示，请核对原稿和成品。`);
    }
  }

  if (hasBlocking) {
    return { kind: "bad", chipText: "完成（完整性阻断）", totalErrors, fallbacks, notes };
  }
  if (hasContentRisk && hasFormulaWarn) {
    return { kind: "warn", chipText: "完成（含公式与内容风险）", totalErrors, fallbacks, notes };
  }
  if (hasContentRisk) {
    return { kind: "warn", chipText: "完成（含内容风险）", totalErrors, fallbacks, notes };
  }
  if (hasFormulaWarn) {
    return { kind: "warn", chipText: "完成（有公式错误）", totalErrors, fallbacks, notes };
  }
  if (hasFormulaUnknown) {
    return { kind: "unknown", chipText: "完成（统计未知）", totalErrors: 0, fallbacks: 0, notes };
  }
  return { kind: "ok", chipText: "", totalErrors: 0, fallbacks: 0, notes: [] };
}

function taskCard(t) {
  const badge = taskBadge(t);
  const fileName = t.source_path.split(/[\\/]/).pop();
  const isPaused = t.status === "等待" && /已暂停/.test(t.stage || "");
  // 区分三种暂停来源：解析暂停 / 翻译暂停（含 0 段起步暂停）/ 排版暂停（复用 pause_stage 或文案前缀）
  const isPausedParsing = isPaused && /^解析已暂停/.test(t.stage || "");
  const isPausedRendering = isPaused && (t.pause_stage === "排版中" || /^导出已暂停/.test(t.stage || ""));
  const isPausedTranslating = isPaused && !isPausedParsing && !isPausedRendering && (t.total > 0 || /^翻译已暂停/.test(t.stage || ""));
  const isPausedStep = isPausedParsing || isPausedRendering || isPausedTranslating;
  const formulaState = describeExportFormulaState(t);
  // chip 文案：拼写校准是解析的子步骤（Status 仍是枚举「解析中」），
  // 徽章按 stage 显示更精确一步；暂停态突出显示「已暂停」；完成但有公式错误或统计未知时不得显示绿色成功
  let chipText = isPaused ? "已暂停" : (t.status === "解析中" && t.stage === "拼写校准" ? "拼写校准" : t.status);
  let chipClass = isPaused ? "paused" : ({ "解析中": "run", "拼写校准": "run", "翻译中": "run", "排版中": "run", "完成": "ok", "失败": "bad" }[chipText] || "");
  if (t.status === "完成") {
    if (formulaState.kind === "bad") {
      chipText = formulaState.chipText || "完成（完整性阻断）";
      chipClass = "bad";
    } else if (formulaState.kind === "warn" || formulaState.kind === "unknown") {
      chipText = formulaState.chipText || "完成（有公式错误）";
      chipClass = "warn";
    }
  }

  // 步进器：只渲染已到达的阶段，成功一步亮一步；暂停态按暂停所处阶段高亮
  // cur 与 visibleStages 同口径用 stage 优先定位（拼写校准期间「解析」标 ✓）
  const idx = stageIdxOf(t);
  let pausedStep = 0;
  if (isPausedRendering) pausedStep = t.kind === "pdf" ? 3 : t.kind === "md" ? 1 : 0;
  else if (isPausedTranslating) pausedStep = t.kind === "pdf" ? 2 : 0;
  const vis = isPausedStep ? pausedStep + 1 : visibleStages(t);
  const cur = isPausedStep ? pausedStep : (idx[t.stage] ?? idx[t.status]);
  const prevVis = lastStageCount[t.id] ?? 1;
  let stages = "";
  for (let i = 0; i < vis; i++) {
    const name = stagesOf(t)[i];
    let st, dot = "";
    if (t.status === "完成") { st = "done"; dot = "✓"; }
    else if (t.status === "失败") {
      st = i === vis - 1 ? "fail" : "done";
      dot = st === "fail" ? "✕" : "✓";
    } else if (isPausedStep) {
      st = i < pausedStep ? "done" : "paused";
      dot = i < pausedStep ? "✓" : "⏸";
    } else if (t.status === "等待") { st = ""; } // 未开始：静态灰点，不脉冲
    else if (i < cur) { st = "done"; dot = "✓"; }
    else { st = "cur"; }
    const isNew = vis > prevVis && i === vis - 1;
    stages += `<span class="stp ${st}${isNew ? " new" : ""}"><span class="dot">${dot}</span>${name}</span>`;
    if (i < vis - 1) stages += `<span class="stp-line"></span>`;
  }
  lastStageCount[t.id] = vis;

  let progressHtml = "";
  if ((t.status === "翻译中" || isPausedTranslating) && t.total > 0) {
    // 分桶渲染（段数无关）：≤60 段一段一格——主题色=已完成、橙=已暂停、红=失败、灰=待翻；
    // 更多段时聚合为 60 桶，桶内含失败→红、全完成→主题色，其余灰。
    // done_idx/failed_idx 由引擎进度事件携带；缺少索引字段时退化为比例条。
    const CAP = 60;
    const cells = Math.min(t.total, CAP);
    const hasIdx = Array.isArray(t.done_idx) || Array.isArray(t.failed_idx);
    const doneSet = new Set(t.done_idx || []);
    const failSet = new Set(t.failed_idx || []);
    const fillCls = isPausedTranslating ? "paused" : "f";
    let bars = "";
    if (hasIdx && t.total <= CAP) {
      for (let i = 0; i < t.total; i++) {
        bars += `<i class="${failSet.has(i) ? "bad" : doneSet.has(i) ? fillCls : ""}"></i>`;
      }
    } else if (hasIdx) {
      const per = t.total / cells;
      for (let c = 0; c < cells; c++) {
        const lo = Math.floor(c * per);
        const hi = Math.min(t.total, Math.floor((c + 1) * per));
        let bad = false, allDone = hi > lo;
        for (let i = lo; i < hi; i++) {
          if (failSet.has(i)) bad = true;
          else if (!doneSet.has(i)) allDone = false;
        }
        bars += `<i class="${bad ? "bad" : allDone ? fillCls : ""}"></i>`;
      }
    } else {
      const filled = Math.round((t.done / t.total) * cells);
      for (let i = 0; i < cells; i++) {
        bars += `<i class="${i < filled ? fillCls : ""}"></i>`;
      }
    }
    const pct = Math.round((t.done / t.total) * 100);
    const rightCap = t.failed > 0 || t.sweeping
      ? `<span class="eta">失败 ${t.failed}${t.sweeping ? " · 补翻中" : ""}</span>`
      : `<span class="ok-hint">${pct}%${isPausedTranslating ? (t.checkpoint_uncertain ? " · 断点未完整保存" : " · 可从可用断点接续") : ""}</span>`;
    progressHtml = `
      <div class="seg-wrap">
        <div class="segbar" aria-label="翻译进度">${bars}</div>
        <div class="seg-cap"><span>第 ${t.done} / ${t.total} 段</span>${rightCap}</div>
      </div>`;
  }

  // 状态相关的 meta 文案（信息，不做装饰）；kind 与 source_lang 标注实际走的路径
  const langPrefix = LANG_LABELS[t.source_lang] || "";
  const kindLabel = t.kind === "pdf"
    ? `${langPrefix ? langPrefix + " " : ""}PDF · 完整流程`
    : t.kind === "export"
      ? `${langPrefix || "中文"} MD · 仅排版`
      : `${langPrefix || "英文"} MD · ${t.source_lang === "zh" ? "强制翻译+排版" : "翻译+排版"}`;
  let metaHtml;
  const splitLabel = t.status === "等待" ? `将自动分 ${t.parts} 片` : `分 ${t.parts} 片解析`;
  const splitTag = t.pages > 0 && t.parts > 1 && t.status !== "完成"
    ? `<span class="meta-tag">${t.pages} 页 · ${splitLabel}</span>` : "";
  const zhPdfTag = t.kind === "pdf" && t.source_lang === "zh" && t.status === "等待"
    ? `<span class="meta-tag warn">疑似中文文献 · 开始后将跳过翻译</span>` : "";
  if (t.status === "完成") {
    const failPart = t.failed > 0 && t.kind !== "export" ? ` · ${t.failed} 段失败保留英文` : "";
    const baseText = t.kind === "export" ? "排版完成" : `${Math.max(0, t.done - (t.refs_kept || 0))} 段译文${failPart}`;
    const refTag = t.refs_kept > 0 ? `<span class="meta-tag">参考文献 ${t.refs_kept} 条保留原文</span>` : "";
    metaHtml = `<span>${esc(baseText)}</span>${refTag}`;
  } else if (t.status === "失败") {
    // 引擎未就绪/建归档失败/语言预检被拒发生在解析之前——别误标"卡在「解析」"。
    // 「已开始」= 流程推进到过任一实际阶段（解析中/拼写校准/翻译中/排版中），
    // 或 MinerU 轮询已上报过状态（解析中（…）形态）。
    const stageKnown = stageIdxOf(t)[t.stage] !== undefined || /^解析中（/.test(t.stage || "");
    const started = t.done > 0 || t.total > 0 || stageKnown;
    const text = started ? `${kindLabel} · 卡在「${stagesOf(t)[vis - 1]}」这一步`
                         : `${kindLabel} · 未能开始（详见错误信息）`;
    metaHtml = `<span>${esc(text)}</span>${splitTag}`;
  } else {
    metaHtml = `<span>${esc(`${kindLabel} · ${t.stage || t.status}`)}</span>${splitTag}${zhPdfTag}`;
  }

  let sideActions = "";
  if (t.status === "完成") {
    const isOneShotRetry = Boolean(t.retry_only_export);
    const rerunBtn = isOneShotRetry
      ? `<button class="btn sm" disabled title="该任务为一次性 WebView2 重导，完成后快照已清理；如需再次导出请重新发起排版">重跑</button>`
      : `<button class="btn sm" data-retry="${t.id}">重跑</button>`;
    sideActions = `
      <div class="btn-rows">
        <button class="btn sm primary" data-open="${escAttr(t.out_pdf)}" data-open-kind="file" data-open-role="out_pdf" data-task-id="${escAttr(t.id)}" data-task-attempt="${t.attempt || 0}" data-task-status="${escAttr(t.status)}" data-fallback-dir="${escAttr(t.work_dir)}" title="在资源管理器中定位中文 PDF">中文 PDF</button>
        <button class="btn sm" data-open="${escAttr(t.work_dir)}" data-open-kind="dir" data-open-role="archive" data-task-id="${escAttr(t.id)}" data-task-attempt="${t.attempt || 0}" data-task-status="${escAttr(t.status)}">打开文件夹</button>
        ${rerunBtn}
        <button class="btn sm" data-remove="${t.id}" title="从队列移除这张卡片">移除</button>
      </div>`;
  } else if (t.status === "失败") {
    const failOpenBtn = t.work_dir
      ? `<button class="btn sm" data-open="${escAttr(t.work_dir)}" data-open-kind="dir" data-open-role="archive" data-task-id="${escAttr(t.id)}" data-task-attempt="${t.attempt || 0}" data-task-status="${escAttr(t.status)}" title="打开本次任务的归档目录">打开文件夹</button>`
      : `<button class="btn sm" data-open="${escAttr(t.source_path)}" data-open-kind="file" data-open-role="source" data-task-id="${escAttr(t.id)}" data-task-attempt="${t.attempt || 0}" data-task-status="${escAttr(t.status)}" title="在资源管理器中定位原始文献位置">打开源文件位置</button>`;
    const derivedActive = Boolean(t.retried_to_task_id && latestTasks.get(t.retried_to_task_id) && !["完成", "失败"].includes(latestTasks.get(t.retried_to_task_id).status));
    let wvRetryBtn = "";
    if (t.can_retry_webview2) {
      wvRetryBtn = `<button class="btn sm primary" data-retry-webview2="${escAttr(t.id)}" ${derivedActive ? "disabled" : ""} title="新建 WebView2 导出任务，沿用原任务字体、单栏与配色设置，不改动全局配置">用 WebView2 重新导出</button>`;
    } else if (t.export_engine === "typst" && t.export_report?.typst?.allow_manual_retry && t.retry_webview2_why) {
      wvRetryBtn = `<button class="btn sm" disabled title="${escAttr(t.retry_webview2_why)}">用 WebView2 重新导出</button>`;
    }
    sideActions = `
      <div class="btn-rows">
        ${wvRetryBtn}
        <button class="btn sm ${wvRetryBtn ? "" : "primary"}" data-retry="${t.id}">重试</button>
        ${failOpenBtn}
        <button class="btn sm" data-remove="${t.id}" title="从队列移除这张卡片">移除</button>
      </div>`;
  } else if (t.status === "等待") {
    sideActions = `<div class="btn-rows">
      <button class="btn sm primary" data-startone="${t.id}" title="只跑这一篇，跑完即暂停">${isPausedStep ? "继续" : "开始"}</button>
      <button class="btn sm" data-remove="${t.id}">取消排队</button>
    </div>`;
  } else {
    // 运行中重排会被后端拒绝并弹出错误提示，故仅保留「立即暂停」
    sideActions = `<div class="btn-rows"><button class="btn sm" data-pausenow="${t.id}" title="立即中断当前任务，下次从可用断点接续">立即暂停</button></div>`;
  }
  const failNote = t.status === "失败" && t.err
    ? `<div class="fail-note">${esc(t.err.slice(0, 240))}</div>` : "";
  const formulaNote = formulaState.notes && formulaState.notes.length > 0
    ? formulaState.notes.map((n) => `<div class="warn-note">${esc(n)}</div>`).join("") : "";
  const wvWhyNote = t.status === "失败" && t.export_engine === "typst" && !t.can_retry_webview2 && t.export_report?.typst?.allow_manual_retry && t.retry_webview2_why
    ? `<div class="warn-note">${esc(t.retry_webview2_why)}</div>` : "";
  // 仅重导出守卫未过的降级提示：告知为何这次从头执行（原因由后端给出）
  const resumeNote = t.resume_note
    ? `<div class="warn-note">${esc(t.resume_note)}</div>` : "";
  const partial = t.status === "完成" && t.failed > 0 && t.kind !== "export";
  const retryNote = t.checkpoint_uncertain
    ? "会复用已保存的进度，部分已翻译段可能需要重新翻译。"
    : "会复用已保存的译文，只重翻失败段。";
  const sweepNote = partial
    ? `<div class="warn-note">有 ${t.failed} 段经多轮重试仍未通过校验，成品对应位置保留英文原文。点「重跑」补翻：${retryNote}</div>` : "";
  const checkpointNote = t.checkpoint_uncertain && t.status !== "完成"
    ? `<div class="warn-note">本轮部分断点未能保存；暂停或退出后，接续时可能需要补翻。</div>` : "";
  const openNotice = openNotices[t.id];
  const openNote = noticeMatchesTask(openNotice, t)
    ? `<div class="warn-note">${esc(openNotice.text)}</div>` : "";
  const enterCls = cardSeen[t.id] ? "" : " enter";
  cardSeen[t.id] = true;
  return `
  <div class="task${enterCls}" id="task-${t.id}">
    <div class="codetile${badge.cls}" title="${escAttr(t.source_path)}">
      <div class="codetile-code">${esc(badge.top)}</div>
      <div class="codetile-kind">${badge.bottom}</div>
    </div>
    <div class="task-main">
      <div class="task-top">
        <div class="task-title-wrap">
          <div class="task-name" title="${escAttr(t.source_path)}">${esc(fileName)}</div>
          <div class="task-meta">${metaHtml}</div>
        </div>
        <span class="status-chip ${chipClass}">${esc(chipText)}</span>
      </div>
      ${progressHtml}
      ${failNote}
      ${wvWhyNote}
      ${formulaNote}
      ${resumeNote}
      ${sweepNote}${checkpointNote}${openNote}
      <div class="task-bottom">
        <div class="stepper">${stages}</div>
        ${sideActions}
      </div>
    </div>
  </div>`;
}

let QUEUE_STATE = { running: false, paused: true, pending: 0 };
// 刷新令牌：task:update 与 queue:change 几乎同时到达时会并发发起两次
// 刷新，先发出的慢响应后落地会把 UI 拉回旧状态——比对令牌丢弃过期响应
let queueReqSeq = 0;

function renderQueue() {
  const my = ++queueReqSeq;
  Promise.all([App.QueueList(), App.QueueState()]).then(([tasks, st]) => {
    if (my !== queueReqSeq) return; // 已有更新的刷新，本次结果作废
    QUEUE_STATE = st;
    latestTasks.clear();
    for (const t of tasks) latestTasks.set(t.id, t);
    for (const id of Object.keys(openNotices)) {
      if (!noticeMatchesTask(openNotices[id], latestTasks.get(id))) {
        delete openNotices[id];
      }
    }
    const list = $("queue-list");
    list.innerHTML = tasks.map(taskCard).join("");
    $("queue-count").textContent = tasks.length + " 个任务";
    $("nav-task-count").textContent = String(tasks.filter((t) => t.status !== "完成" && t.status !== "失败").length);
    $("queue-empty").style.display = tasks.length ? "none" : "block";
    const clearBtn = $("btn-clear-finished");
    if (clearBtn) clearBtn.disabled = !tasks.some((t) => t.status === "完成" || t.status === "失败");
    // 开始/暂停开关：跑着 → 暂停；停着且有等待任务 → 开始；否则隐藏
    const toggle = $("btn-queue-toggle");
    if (st.running) {
      toggle.style.display = "";
      toggle.textContent = st.paused ? "暂停中" : "暂停";
      toggle.className = "btn ghost-sm";
      toggle.title = st.paused ? "已暂停：当前任务完成后停止" : "当前任务完成后不再开始下一篇";
    } else if (st.pending > 0) {
      toggle.style.display = "";
      toggle.textContent = "开始";
      toggle.className = "btn primary";
      toggle.title = "按顺序处理队列中的等待任务";
    } else {
      toggle.style.display = "none";
    }
    bindCardButtons();
  }).catch((e) => console.error("QueueList", e));
}

let rqTimer = null;
function scheduleQueueRefresh() {
  // 合并短时间内的进度事件，再向后端读取最新的任务列表。
  if (rqTimer) clearTimeout(rqTimer);
  rqTimer = setTimeout(() => { rqTimer = null; renderQueue(); }, 250);
}

const OPEN_ROLE_COPY = {
  out_pdf: {
    missingTitle: "找不到成品 PDF",
    inaccessibleTitle: "无法访问成品 PDF",
    selectFailedTitle: "无法选中 PDF",
    failedTitle: "无法定位成品 PDF",
    fallbackSelectNote: "已打开所在文件夹，但未能选中 PDF（请从文件夹中手动查找）。",
    fallbackMissingNote: "原成品 PDF 不存在或无法访问，已改为打开所在文件夹。",
  },
  source: {
    missingTitle: "找不到源文件",
    inaccessibleTitle: "无法访问源文件",
    selectFailedTitle: "无法选中源文件",
    failedTitle: "无法定位源文件",
    fallbackSelectNote: "已打开源文件所在文件夹，但未能选中源文件。",
    fallbackMissingNote: "原源文件不存在或无法访问，已改为打开所在文件夹。",
  },
  archive: {
    missingTitle: "找不到归档文件夹",
    inaccessibleTitle: "无法访问归档文件夹",
    selectFailedTitle: "无法定位归档文件夹",
    failedTitle: "无法打开归档文件夹",
    fallbackSelectNote: "",
    fallbackMissingNote: "",
  },
};

function openCopyForRole(role, expectKind) {
  if (OPEN_ROLE_COPY[role]) return OPEN_ROLE_COPY[role];
  return expectKind === "dir" ? OPEN_ROLE_COPY.archive : OPEN_ROLE_COPY.out_pdf;
}

// captureOpenRequestContext 在发起路径定位前捕获任务快照，配合 isOpenRequestValid 隔离迟到回调。
function captureOpenRequestContext(btn, role, targetPath) {
  const taskId = btn.dataset.taskId || "";
  if (!taskId) return null;
  const cur = latestTasks.get(taskId);
  return {
    taskId,
    role,
    targetPath,
    attempt: cur ? (cur.attempt || 0) : Number(btn.dataset.taskAttempt || 0),
    status: cur ? cur.status : (btn.dataset.taskStatus || ""),
    mutationSeq: taskMutationSeq[taskId] || 0,
  };
}

// isOpenRequestValid 校验五项条件：任务未处于“清理已完成”在途集合、变更序号未递增、
// 任务仍存在于队列且轮次/状态/对应角色目标路径均未改变，防止旧操作弹窗或写入错误提示。
function isOpenRequestValid(ctx) {
  if (!ctx || !ctx.taskId) return false;
  if (clearingTaskIds.has(ctx.taskId)) return false;
  if ((taskMutationSeq[ctx.taskId] || 0) !== ctx.mutationSeq) return false;
  const cur = latestTasks.get(ctx.taskId);
  if (!cur) return false;
  return (
    (cur.attempt || 0) === ctx.attempt &&
    cur.status === ctx.status &&
    expectedPathForRole(cur, ctx.role) === ctx.targetPath
  );
}

async function openFallbackDir(fallbackDir, targetFile, reqCtx, fromSelectFailed) {
  const copy = openCopyForRole(reqCtx?.role, "file");
  try {
    let fb;
    if (typeof App.OpenFallbackDir === "function") {
      fb = await App.OpenFallbackDir(fallbackDir, targetFile);
    } else {
      await App.OpenPath(fallbackDir);
      fb = { status: "opened_folder_only", kind: "dir", path: fallbackDir, message: "已打开所在文件夹，但未能选中目标文件" };
    }
    if (fb && fb.status === "opened_folder_only") {
      localLog("warn", `已打开所在文件夹（${fb.path || fallbackDir}），但未能选中文件：${targetFile}`);
      const noteText = fromSelectFailed ? copy.fallbackSelectNote : copy.fallbackMissingNote;
      if (noteText && reqCtx && isOpenRequestValid(reqCtx)) {
        openNotices[reqCtx.taskId] = {
          text: noteText,
          role: reqCtx.role,
          targetPath: reqCtx.targetPath,
          attempt: reqCtx.attempt,
          status: reqCtx.status,
        };
        renderQueue();
      }
      return;
    }
    if (fb && (fb.status === "busy" || fb.status === "timeout")) {
      const title = fb.status === "busy" ? "上一次定位仍在进行中" : "资源管理器仍在处理中";
      const detail = fb.message || "系统资源管理器仍在处理上一次操作，请稍候后再试。";
      localLog("warn", `${title}（${fb.path || fallbackDir}）：${detail}`);
      if (reqCtx && !isOpenRequestValid(reqCtx)) return;
      await showModal({
        icon: "warn",
        title,
        body: `${fallbackDir ? `路径：<code>${esc(fb.path || fallbackDir)}</code><br>` : ""}${esc(detail)}`,
      });
      return;
    }
    const detail = fb?.message || "无法打开所在文件夹";
    localLog("error", `打开所在文件夹失败（${fallbackDir}）：${detail}`);
    if (reqCtx && !isOpenRequestValid(reqCtx)) return;
    await showModal({
      icon: "bad",
      title: "无法打开所在文件夹",
      body: `路径：<code>${esc(fb?.path || fallbackDir)}</code><br>${esc(detail)}`,
    });
  } catch (e) {
    const msg = String(e || "未知错误");
    localLog("error", `打开所在文件夹失败（${fallbackDir}）：${msg}`);
    if (reqCtx && !isOpenRequestValid(reqCtx)) return;
    await showModal({
      icon: "bad",
      title: "无法打开所在文件夹",
      body: `路径：<code>${esc(fallbackDir)}</code><br>${esc(msg)}`,
    });
  }
}

async function handleOpenPathIssue(res, rawTarget, expectKind, role, reqCtx) {
  const displayPath = res?.path || rawTarget || "";
  const copy = openCopyForRole(role, expectKind);
  const fallbackDir = res?.fallback_dir || "";

  if (res?.status === "busy" || res?.status === "timeout") {
    const isBusy = res.status === "busy";
    const title = isBusy ? "上一次定位仍在进行中" : "资源管理器仍在处理中";
    const detail = res.message || (isBusy
      ? "上一次资源管理器定位仍在进行中，请稍候后再试。"
      : "系统资源管理器响应较慢，操作仍在后台进行中且结果暂未确认，请稍候查看窗口或稍后再试。");
    localLog("warn", `${title}（${displayPath || "空路径"}）：${detail}`);
    await showModal({
      icon: "warn",
      title,
      body: `${!isBusy && displayPath ? `路径：<code>${esc(displayPath)}</code><br>` : ""}${esc(detail)}`,
    });
    return;
  }

  if (res?.status === "invalid_path") {
    const detail = res.message || "路径格式不正确，请使用完整绝对路径。";
    localLog("warn", `路径格式不正确（${displayPath || "空路径"}）：${detail}`);
    await showModal({
      icon: "warn",
      title: "路径格式不正确",
      body: `${displayPath ? `路径：<code>${esc(displayPath)}</code><br>` : ""}${esc(detail)}`,
    });
    return;
  }

  if (res?.status === "select_failed") {
    localLog("warn", `${copy.selectFailedTitle}（${displayPath}）：${res.message || "定位失败"}`);
    const buttons = fallbackDir
      ? [{ label: "打开所在文件夹" }, { label: "取消", kind: "ghost" }]
      : [{ label: "知道了" }];
    const body = `文件存在，但系统资源管理器未能直接定位并选中：` +
      `<br><code>${esc(displayPath)}</code>` +
      (res.message ? `<br>${esc(res.message)}` : "") +
      `<br><br>${fallbackDir ? `是否打开它所在的文件夹？<br><code>${esc(fallbackDir)}</code>` : "请根据上述路径在资源管理器中手动查看。"}`;
    const choice = await showModal({ icon: "warn", title: copy.selectFailedTitle, body, buttons });
    if (fallbackDir && choice === 0) {
      if (reqCtx && !isOpenRequestValid(reqCtx)) {
        localLog("info", `任务状态已变更，跳过打开旧所在文件夹（${fallbackDir}）`);
        return;
      }
      await openFallbackDir(fallbackDir, displayPath, reqCtx, true);
    }
    return;
  }

  if (res?.status === "missing" || res?.status === "inaccessible") {
    const isMissing = res.status === "missing";
    const title = isMissing ? copy.missingTitle : copy.inaccessibleTitle;
    localLog("warn", `${title}（${displayPath || "空路径"}）：${res.message || ""}`);
    const buttons = fallbackDir
      ? [{ label: "打开所在文件夹" }, { label: "取消", kind: "ghost" }]
      : [{ label: "知道了" }];
    const pathBlock = displayPath ? `路径：<code>${esc(displayPath)}</code><br>` : "";
    const fbBlock = fallbackDir ? `<br><br>所在文件夹仍可访问，是否打开？<br><code>${esc(fallbackDir)}</code>` : "";
    const choice = await showModal({
      icon: "warn",
      title,
      body: `${pathBlock}${esc(res.message || (isMissing ? "文件或目录不存在，可能已被移动或删除。" : "路径无法访问，请检查权限或磁盘状态。"))}${fbBlock}`,
      buttons,
    });
    if (fallbackDir && choice === 0) {
      if (reqCtx && !isOpenRequestValid(reqCtx)) {
        localLog("info", `任务状态已变更，跳过打开旧所在文件夹（${fallbackDir}）`);
        return;
      }
      await openFallbackDir(fallbackDir, displayPath, reqCtx, false);
    }
    return;
  }

  const title = copy.failedTitle;
  const detail = res?.message || "操作未能完成";
  localLog("error", `${title}（${displayPath}）：${detail}`);
  await showModal({
    icon: "bad",
    title,
    body: `${displayPath ? `路径：<code>${esc(displayPath)}</code><br>` : ""}${esc(detail)}`,
  });
}

async function openCardPath(btn) {
  if (openPathInFlight) return;
  const taskId = btn.dataset.taskId || "";
  if (taskId && (clearingTaskIds.has(taskId) || !latestTasks.has(taskId))) return;
  openPathInFlight = true;
  const target = btn.dataset.open || "";
  const kind = btn.dataset.openKind || "";
  const role = btn.dataset.openRole || (kind === "dir" ? "archive" : "out_pdf");
  const fallbackDir = btn.dataset.fallbackDir || "";
  const reqCtx = captureOpenRequestContext(btn, role, target);
  try {
    let res;
    if (typeof App.LocatePath === "function") {
      res = await App.LocatePath(target, kind, fallbackDir);
    } else {
      await App.OpenPath(target);
      res = { status: "ok", kind, path: target };
    }
    if (!res || res.status === "ok") {
      // 仅当同一任务同轮次的同一目标精准定位成功时，才清除对应降级提示；打开普通文件夹不得误清 PDF 警告。
      const existing = reqCtx?.taskId ? openNotices[reqCtx.taskId] : null;
      if (
        existing &&
        existing.role === role &&
        existing.targetPath === target &&
        isOpenRequestValid(reqCtx)
      ) {
        delete openNotices[reqCtx.taskId];
        renderQueue();
      }
      return;
    }
    if (reqCtx && !isOpenRequestValid(reqCtx)) {
      localLog("info", `忽略已失效任务的迟到定位结果 [${res.status}]（${res.path || target || "空路径"}）`);
      return;
    }
    await handleOpenPathIssue(res, target, kind, role, reqCtx);
  } catch (e) {
    const copy = openCopyForRole(role, kind);
    const msg = String(e || "未知错误");
    localLog("error", `打开路径失败（${target || "空路径"}）：${msg}`);
    if (reqCtx && !isOpenRequestValid(reqCtx)) return;
    await showModal({
      icon: "bad",
      title: copy.failedTitle,
      body: `${target ? `路径：<code>${esc(target)}</code><br>` : ""}${esc(msg)}`,
    });
  } finally {
    openPathInFlight = false;
  }
}

function bindCardButtons() {
  document.querySelectorAll("[data-open]").forEach((b) => {
    if (b.dataset.bound) return;
    b.dataset.bound = "1";
    b.addEventListener("click", () => openCardPath(b));
  });
  document.querySelectorAll("[data-retry-webview2]").forEach((b) => {
    if (b.dataset.bound) return;
    b.dataset.bound = "1";
    b.addEventListener("click", async () => {
      if (b.disabled) return;
      b.disabled = true;
      const id = b.dataset.retryWebview2;
      try {
        await App.QueueRetryWithWebView2(id);
        renderQueue();
      } catch (e) {
        b.disabled = false;
        await showModal({ icon: "warn", title: "无法用 WebView2 重新导出", body: esc(String(e)) });
      }
    });
  });
  document.querySelectorAll("[data-retry]").forEach((b) => {
    if (b.dataset.bound) return;
    b.dataset.bound = "1";
    b.addEventListener("click", async () => {
      const id = b.dataset.retry;
      bumpTaskMutation(id);
      try {
        await App.QueueRetry(id);
        // 重排后清除上一次的阶段动画状态；任务可能复用已保存的进度。
        delete lastStageCount[id];
        delete openNotices[id];
        renderQueue();
      } catch (e) {
        // 运行中的任务后端会拒绝重排队——弹窗说明，不再静默无反应
        await showModal({ icon: "warn", title: "无法重新排队", body: esc(String(e)) });
      }
    });
  });
  document.querySelectorAll("[data-pausenow]").forEach((b) => {
    if (b.dataset.bound) return;
    b.dataset.bound = "1";
    b.addEventListener("click", () => App.QueuePauseNow().then(() => renderQueue()).catch((e) => showModal({ icon: "warn", title: "无法暂停", body: esc(String(e)) })));
  });
  document.querySelectorAll("[data-remove]").forEach((b) => {
    if (b.dataset.bound) return;
    b.dataset.bound = "1";
    b.addEventListener("click", () => {
      const id = b.dataset.remove;
      bumpTaskMutation(id);
      App.QueueRemove(id).then(() => {
        // 卡片已移除：渲染缓存与提示同步清，防缓慢泄漏
        delete lastStageCount[id];
        delete cardSeen[id];
        delete openNotices[id];
        renderQueue();
      }).catch((e) => showModal({ icon: "warn", title: "无法移除", body: esc(String(e)) }));
    });
  });
  document.querySelectorAll("[data-startone]").forEach((b) => {
    if (b.dataset.bound) return;
    b.dataset.bound = "1";
    b.addEventListener("click", async () => {
      try {
        if (!(await requireSettingsSaved())) return;
        await App.QueueStartOne(b.dataset.startone);
        renderQueue();
      } catch (e) {
        await showModal({ icon: "warn", title: "开始失败", body: esc(String(e)) });
      }
    });
  });
}

function bindDrop() {
  const dz = $("dropzone");
  dz.addEventListener("click", pickFiles);
  dz.addEventListener("keydown", (e) => {
    if (e.key === "Enter" || e.key === " ") { e.preventDefault(); pickFiles(); }
  });
  rt.OnFileDrop((x, y, paths) => addPaths(paths));
}

function localLog(level, msg) {
  queueLog({ level, time: new Date().toLocaleTimeString(), msg });
}

async function pickFiles() {
  try {
    const sel = await App.PickFiles();
    if (sel && sel.length) addPaths(sel);
  } catch (e) {
    localLog("error", "打开文件选择框失败：" + e);
  }
}

// 入队模式（会话级，不落盘）：auto 自动路由 | translate 仅翻译（中文/双语 MD 入队前二次确认）| export 仅排版
let MODE = "auto";

// addChain 保证多次拖入/选档按顺序执行：前一批入队（含二次确认弹窗）完成后，后一批才开始
let addChain = Promise.resolve();

function addPaths(paths) {
  const run = () => _doAddPaths(paths);
  addChain = addChain.then(run, run);
  return addChain;
}

async function _doAddPaths(paths) {
  const pdfs = [], mds = [];
  for (const p of paths || []) {
    if (/\.pdf$/i.test(p)) pdfs.push(p);
    else if (/\.md$/i.test(p)) mds.push(p); // 自动/导出档由后端按语言路由；翻译档先经 InspectMDFiles 预检，中文/双语 MD 弹窗确认
  }
  const errors = [];
  // MD 与 PDF 各自 try/catch，互不影响（混合拖入时一方报错不跳过另一方）
  if (mds.length) {
    try {
      if (MODE === "translate" && typeof App.InspectMDFiles === "function") {
        const infos = (await App.InspectMDFiles(mds)) || [];
        const normalMds = infos.filter((x) => !x.is_chinese).map((x) => x.path);
        const zhInfos = infos.filter((x) => x.is_chinese);
        if (normalMds.length) await App.QueueAddMD(normalMds, "translate");
        if (zhInfos.length) {
          const listHtml = zhInfos.length === 1
            ? `「<b>${esc(zhInfos[0].name)}</b>」的中文占比较高（约 ${Math.round((zhInfos[0].cjk_ratio || 0) * 100)}%），疑似中文或双语对照 MD。`
            : `以下 ${zhInfos.length} 个文档的中文占比较高，疑似中文或双语对照 MD：<br>` +
              zhInfos.slice(0, 3).map((x) => `• <b>${esc(x.name)}</b>（约 ${Math.round((x.cjk_ratio || 0) * 100)}%）`).join("<br>") +
              (zhInfos.length > 3 ? `<br>等共 ${zhInfos.length} 个文件。` : "");
          const choice = await showModal({
            icon: "warn",
            title: "检测到中文或双语 MD",
            body: `${listHtml}<br><br>在「翻译」模式下继续可能会对已译内容重复翻译；建议改用「导出（仅排版）」，也可选择仍强制翻译。`,
            buttons: [
              { label: "改用导出（仅排版）" },
              { label: "仍强制翻译", kind: "ghost" },
              { label: "取消", kind: "ghost" },
            ],
          });
          const zhPaths = zhInfos.map((x) => x.path);
          if (choice === 0) await App.QueueAddMD(zhPaths, "export");
          else if (choice === 1) await App.QueueAddMD(zhPaths, "force_translate");
        }
      } else {
        await App.QueueAddMD(mds, MODE);
      }
    } catch (e) {
      localLog("error", "MD 入队失败：" + e);
      errors.push(e);
    }
  }
  if (pdfs.length) {
    try {
      if (MODE === "export") {
        localLog("warn", `导出模式仅支持 MD：已跳过 ${pdfs.length} 个 PDF`);
        await showModal({
          icon: "warn",
          title: "导出模式仅支持 MD 文件",
          body: `已跳过 <b>${pdfs.length} 个 PDF</b>。PDF 请用「自动」模式处理。`,
        });
      } else {
        await App.QueueAddPDF(pdfs, MODE);
      }
    } catch (e) {
      localLog("error", "PDF 入队失败：" + e);
      errors.push(e);
    }
  }
  if (errors.length) {
    await showModal({ icon: "warn", title: "任务入队失败", body: errors.map((e) => esc(String(e))).join("<br>") });
  }
  renderQueue(); // 部分文件可能已入队，失败路径同样要刷新
}

function positionModePill() {
  const pill = $("mode-pill");
  const active = document.querySelector(".mode-btn.active");
  if (!pill || !active) return;
  pill.style.width = active.offsetWidth + "px";
  pill.style.transform = `translateX(${active.offsetLeft - 3}px)`;
}

function bindQueueButtons() {
  const clear = $("btn-clear-finished");
  if (!clear.dataset.bound) {
    clear.dataset.bound = "1";
    clear.addEventListener("click", async () => {
      if (clearFinishedInFlight) return;
      clearFinishedInFlight = true;
      const targetIds = [];
      for (const [id, t] of latestTasks.entries()) {
        if (t.status === "完成" || t.status === "失败") {
          targetIds.push(id);
          clearingTaskIds.add(id);
          bumpTaskMutation(id);
        }
      }
      try {
        const kept = await App.QueueClearFinished();
        // 只清掉被移除任务的渲染缓存与前端任务快照，留下的卡片不重播入场动画；
        // 先使确实被删除的任务在前端失效，再解除清理保护，防止异步刷新落地前旧卡片被再次点击。
        const ids = new Set((kept || []).map((t) => t.id));
        for (const id of Object.keys(lastStageCount)) {
          if (!ids.has(id)) delete lastStageCount[id];
        }
        for (const id of Object.keys(cardSeen)) {
          if (!ids.has(id)) delete cardSeen[id];
        }
        for (const id of Object.keys(openNotices)) {
          if (!ids.has(id)) {
            bumpTaskMutation(id);
            delete openNotices[id];
          }
        }
        for (const id of Array.from(latestTasks.keys())) {
          if (!ids.has(id)) {
            bumpTaskMutation(id);
            latestTasks.delete(id);
          }
        }
        renderQueue();
      } catch (e) {
        localLog("error", "清理失败：" + e);
      } finally {
        for (const id of targetIds) clearingTaskIds.delete(id);
        clearFinishedInFlight = false;
      }
    });
  }
}

function bindModeSwitch() {
  const box = $("mode-switch");
  box.addEventListener("click", (e) => {
    const btn = e.target.closest(".mode-btn");
    if (!btn || btn.dataset.mode === MODE) return;
    MODE = btn.dataset.mode;
    box.querySelectorAll(".mode-btn").forEach((b) => b.classList.toggle("active", b === btn));
    positionModePill();
    localLog("info", "入队模式已切换为「" + btn.textContent + "」");
  });
  window.addEventListener("resize", positionModePill);
}

// ------------------------------------------------ 设置页

async function loadSettings(config = null) {
  CFG = config || await App.GetConfig();
  CFG.glossary = copySettings(CFG.glossary_rows ?? CFG.glossary ?? []);
  $("cfg-mineru-token").value = CFG.mineru?.token || "";
  $("cfg-mineru-mode").value = CFG.mineru?.model_version || "vlm";
  const modelURL = $("cfg-llm-url"), modelKey = $("cfg-llm-key");
  const url = CFG.llm?.base_url || "", key = CFG.llm?.api_key || "";
  const credentialsChanged = modelURL.value !== url || modelKey.value !== key;
  modelURL.value = url;
  modelKey.value = key;
  if (credentialsChanged) modelPicker.invalidate();
  $("cfg-llm-model").value = CFG.llm?.model || "";
  const concSel = $("cfg-llm-conc");
  const concurrency = String(CFG.llm?.concurrency || 3);
 concSel.value = concurrency;
  // 手改配置文件设了选项外的并发值（2/4 等）时补一个临时选项，避免下拉显示空白
  if (concSel.selectedIndex < 0) {
    const o = document.createElement("option");
    o.value = concurrency;
    o.textContent = concurrency;
    concSel.appendChild(o);
    concSel.value = o.value;
  }
  $("cfg-bilingual").checked = !!CFG.export?.bilingual;
  $("cfg-export-engine").value = CFG.export?.engine || "webview2";
  $("cfg-toc").checked = !!CFG.export?.toc;
  $("cfg-typst-formula-fallback").checked = !!CFG.export?.typst_formula_fallback;
  $("cfg-twocolumn").checked = !!CFG.export?.two_column;
  syncTwoColumnForEngine();
  $("cfg-skiprefs").checked = CFG.translate?.skip_references !== false;
  $("cfg-repair").checked = CFG.repair?.spelling !== false;
  $("cfg-repair-symbols").checked = CFG.repair?.symbols !== false;
  $("cfg-outdir").value = CFG.export?.output_dir || "";
  renderEnBg();
  renderZhBg();
  syncEnBgRow();
  DEFAULT_RULES_TEXT = await App.IronRules();
  GENERAL_RULES_TEXT = await App.GeneralRules();
  if (typeof App.StockRulePresets === "function") {
    try {
      const stock = await App.StockRulePresets();
      if (Array.isArray(stock) && stock.length) STOCK_RULE_PRESETS = stock;
    } catch {}
  }
  await loadFontSection();
  refreshTypstEngineHint();
  renderGlossary();
  renderRules();
  syncOverflowFields();
}

function syncGlossaryResetBtn() {
  const btn = $("g-reset");
  if (!btn) return;
  if (settingsRecoveryBlocked) {
    btn.disabled = true;
    return;
  }
  const list = CFG.glossary || [];
  if (list.length === 0) {
    btn.disabled = true;
    btn.title = "当前已是默认空术语表";
    return;
  }
  App.DefaultGlossary().then((def) => {
    if (settingsRecoveryBlocked) {
      btn.disabled = true;
      return;
    }
    const cur = CFG.glossary || [];
    const same = cur.length === def.length && def.every((d, i) => cur[i] && cur[i].en === d.en && cur[i].zh === d.zh);
    btn.disabled = same;
    btn.title = same ? "当前已是默认空术语表" : "清除全部术语，恢复为默认空术语表";
  }).catch(() => {});
}

function renderGlossary() {
  const cur = CFG.glossary || [];
  // 空表时渲染带 placeholder 的示例占位行；任意单元格输入非空内容后自动转正为正式术语行。
  const rows = cur.length > 0
    ? cur.map(
      (g, i) => `<div class="g-row">
      <input data-gi="${i}" data-gk="en" value="${escAttr(g.en)}" placeholder="原文术语">
      <input class="zh" data-gi="${i}" data-gk="zh" value="${escAttr(g.zh)}" placeholder="统一译名">
      <button class="g-del" data-gdel="${i}" aria-label="删除">✕</button></div>`
    ).join("")
    : `<div class="g-row" data-gexample="1">
      <input data-gi="0" data-gk="en" value="" placeholder="例如：Schrödinger equation">
      <input class="zh" data-gi="0" data-gk="zh" value="" placeholder="例如：薛定谔方程">
      <button class="g-del" data-gdel="0" aria-label="删除" disabled style="visibility:hidden">✕</button></div>`;
  $("glossary-box").innerHTML =
    `<div class="g-row head"><span>原文术语</span><span>统一译名</span><span></span></div>` + rows;
  bindGlossary();
  syncGlossaryResetBtn();
}

function bindGlossary() {
  document.querySelectorAll("#glossary-box [data-gi]").forEach((inp) => {
    const update = (delay) => {
      if (settingsComposing.has(inp)) return;
      const i = +inp.dataset.gi, k = inp.dataset.gk;
      if (!CFG.glossary) CFG.glossary = [];
      if (!CFG.glossary[i]) {
        if (!inp.value) return;
        CFG.glossary[i] = { en: "", zh: "" };
        const row = inp.closest(".g-row");
        if (row) {
          delete row.dataset.gexample;
          const del = row.querySelector("[data-gdel]");
          if (del) { del.disabled = false; del.style.visibility = ""; }
        }
        const resetBtn = $("g-reset");
        if (resetBtn) { resetBtn.disabled = false; resetBtn.title = "清除全部术语，恢复为默认空术语表"; }
      }
      CFG.glossary[i][k] = inp.value;
      saveGlossary(delay);
    };
    inp.addEventListener("compositionstart", () => settingsComposing.add(inp));
    inp.addEventListener("compositionend", () => { settingsComposing.delete(inp); update(600); });
    inp.addEventListener("input", () => update(600));
    inp.addEventListener("blur", () => update(0));
  });
  document.querySelectorAll("[data-gdel]").forEach((btn) => {
    btn.addEventListener("click", async () => {
      const i = +btn.dataset.gdel, g = CFG.glossary[i];
      if (!g) return;
      if ((await showModal({icon:"bad", title:"删除这条术语？", body:`<b>${esc(g.en)} → ${esc(g.zh)}</b> 将从术语表移除。`, buttons:[{label:"取消",kind:"ghost"},{label:"删除",kind:"danger"}]})) !== 1) return;
      const removed = copySettings(CFG.glossary.splice(i, 1)[0]);
      renderGlossary(); saveGlossary();
      showSettingsUndo("glossary", () => { CFG.glossary.splice(Math.min(i, CFG.glossary.length), 0, removed); renderGlossary(); saveGlossary(); });
    });
  });
}

// ------------------------------------------------ 规则预设（折叠卡片列表）

// 正文预设字体栈（与 Go internal/config/config.go fontPresets 保持逐项一致，由单元测试核对）。
const FONT_PRESETS = {
  lxgw:   { label: "霞鹜文楷", stack: '"Times New Roman", "LXGW WenKai", "Microsoft YaHei", serif', typst: false },
  songti: { label: "宋体", stack: '"Times New Roman", "SimSun", "Songti SC", "STSong", serif', typst: true },
  heiti:  { label: "黑体", stack: '"Arial", "SimHei", "Heiti SC", sans-serif', typst: true },
};

function currentExportEngine() {
  return $("cfg-export-engine")?.value || CFG.export?.engine || "webview2";
}

// 返回指定导出引擎对应的独立字体配置槽位键名与保存队列键。
function fontSlotForEngine(engine) {
  if (engine === "typst") {
    return {
      engine: "typst",
      presetKey: "font_preset_typst",
      userKey: "user_font_typst",
      defaultPreset: "songti",
      saveKey: "output-font-typst",
    };
  }
  return {
    engine: "webview2",
    presetKey: "font_preset",
    userKey: "user_font",
    defaultPreset: "lxgw",
    saveKey: "output-font-webview2",
  };
}

// 同步双栏开关与提示文案的显示态；自研（Typst）下置灰显示为关，但不改动已保存的 CFG.export.two_column。
function syncTwoColumnForEngine() {
  const isTypst = currentExportEngine() === "typst";
  const fRow = $("typst-formula-row");
  if (fRow) fRow.style.display = isTypst ? "" : "none";
  const chk = $("cfg-twocolumn");
  if (chk) {
    if (isTypst) {
      chk.checked = false;
      chk.disabled = true;
    } else {
      chk.disabled = typeof settingsRecoveryBlocked !== "undefined" ? settingsRecoveryBlocked : false;
      chk.checked = !!CFG.export?.two_column;
    }
  }
  const pvNote = $("font-preview-note");
  if (pvNote) pvNote.hidden = !isTypst;
}

// 异步查询自研（Typst）引擎及主字体状态；使用递增序号令牌丢弃过期响应，避免快速切换引擎后状态错乱。
let typstHintReqSeq = 0;
async function refreshTypstEngineHint() {
  const hint = $("typst-engine-hint");
  if (!hint) return;
  if (currentExportEngine() !== "typst") {
    hint.hidden = true;
    hint.textContent = "";
    return;
  }
  const my = ++typstHintReqSeq;
  if (typeof App.CheckTypstStatus !== "function") {
    hint.hidden = true;
    return;
  }
  try {
    const st = await App.CheckTypstStatus();
    if (my !== typstHintReqSeq || currentExportEngine() !== "typst") return;
    if (st && !st.ok && st.message) {
      hint.textContent = "Typst 提示：" + st.message;
      hint.hidden = false;
    } else {
      hint.textContent = "";
      hint.hidden = true;
    }
  } catch {
    if (my === typstHintReqSeq) { hint.hidden = true; hint.textContent = ""; }
  }
}

function onExportEngineChanged() {
  syncTwoColumnForEngine();
  renderFontOptionsForEngine(currentExportEngine());
  refreshTypstEngineHint();
}

// ------------------------------------------------ 中英底色配色（色板 + 实时预览）

// 英文引用块配色预设：键与后端 render.enQuoteCSS 对应，色值两侧保持一致。
// paper 为默认样式（后端 const css 即此值，无需覆盖注入）。
const ENBG_PRESETS = {
  paper: { label: "米白（默认）", bg: "#fafaf7", ink: "#555b55" },
  cool:  { label: "冷灰蓝（推荐）", bg: "#f0f4f7", ink: "#3e4c54" },
  teal:  { label: "青灰", bg: "#eef3f1", ink: "#2E5A57" },
  warm:  { label: "暖灰纸感", bg: "#f5f3ee", ink: "#4a4640" },
  none:  { label: "无底色", bg: "transparent", ink: "#555b55" },
};

// 中文正文纸色/墨色预设：键与后端 render.zhBodyCSS 对应。paper 为默认白纸黑墨
// （后端不注入覆盖）；四档彩色纸各配一组深墨，保证对比度且墨色彼此可辨。
const ZHBG_PRESETS = {
  paper: { label: "白色（默认）", bg: "#fff", ink: "#1e2320" },
  cream: { label: "米白", bg: "#fafaf7", ink: "#4a4436" },
  cool:  { label: "冷灰蓝", bg: "#f0f4f7", ink: "#33414e" },
  teal:  { label: "青灰", bg: "#eef3f1", ink: "#1f4a44" },
  warm:  { label: "暖灰纸感", bg: "#f5f3ee", ink: "#4e453a" },
};

function enbgKey() { return ENBG_PRESETS[CFG.export?.enbg] ? CFG.export.enbg : "paper"; }
function zhbgKey() { return ZHBG_PRESETS[CFG.export?.zhbg] ? CFG.export.zhbg : "paper"; }

// renderSwatches 重画色板选中态；kind 为 data 属性名（enbg/zhbg），
// chip 里的示例字形随语言变化（英文 Ag、中文 永）。「无底色/白色」芯片
// 统一用白底 + 虚线示意「无」——transparent 在深色面板上会使芯片隐形
function renderSwatches(box, presets, sel, kind, glyph) {
  box.innerHTML = Object.entries(presets).map(([k, p]) => {
    const empty = k === "none" || (kind === "zhbg" && k === "paper");
    return `<button type="button" class="swatch${k === sel ? " sel" : ""}" data-${kind}="${k}">` +
      `<span class="chip" style="background:${empty ? "#fff" : p.bg};color:${p.ink}` +
      `${empty ? ";border-style:dashed" : ""}">${glyph}</span>` +
      `<em>${p.label}</em></button>`;
  }).join("");
}

// 实时预览：纸 = 中文预设，纸上的引用块 = 英文预设——两行色板共用一块预览
function updateColorPreview() {
  const paper = document.querySelector("#enbg-paper");
  if (paper) { const z = ZHBG_PRESETS[zhbgKey()]; paper.style.background = z.bg; paper.style.color = z.ink; }
  const bq = document.querySelector("#enbg-paper blockquote");
  if (bq) { const e = ENBG_PRESETS[enbgKey()]; bq.style.background = e.bg; bq.style.color = e.ink; }
}

function renderEnBg() {
  const box = $("enbg-swatches");
  if (box) renderSwatches(box, ENBG_PRESETS, enbgKey(), "enbg", "Ag");
  updateColorPreview();
}

function renderZhBg() {
  const box = $("zhbg-swatches");
  if (box) renderSwatches(box, ZHBG_PRESETS, zhbgKey(), "zhbg", "永");
  updateColorPreview();
}

// 联动显隐：双语对照关闭时，英文底色行与预览中的英文引用块一并退场——
// 预览只展示成品里真实存在的内容（所见即所得），标题文案随态切换
function syncEnBgRow() {
  const on = $("cfg-bilingual").checked;
  const r = $("enbg-row");
  if (r) r.hidden = !on;
  const bq = document.querySelector("#enbg-paper blockquote");
  if (bq) bq.style.display = on ? "" : "none";
  const cap = $("enbg-preview-cap");
  if (cap) cap.textContent = on
    ? "实时预览：页面用「中文底色」，英文原文用「英文底色」"
    : "实时预览：当前为纯译文，开启双语后显示原文";
}

function bindSwatches() {
  $("enbg-swatches").addEventListener("click", (e) => {
    if (!settingsReady) return;
    const btn = e.target.closest("[data-enbg]");
    if (!btn || btn.classList.contains("sel")) return;
    CFG.export.enbg = btn.dataset.enbg;
    renderEnBg();
    queueSettings("layout", { export: { enbg: CFG.export.enbg } }, 0);
  });
  $("zhbg-swatches").addEventListener("click", (e) => {
    if (!settingsReady) return;
    const btn = e.target.closest("[data-zhbg]");
    if (!btn || btn.classList.contains("sel")) return;
    CFG.export.zhbg = btn.dataset.zhbg;
    renderZhBg();
    queueSettings("layout", { export: { zhbg: CFG.export.zhbg } }, 0);
  });
  $("cfg-bilingual").addEventListener("change", syncEnBgRow);
}

let DEFAULT_RULES_TEXT = ""; // 「物理」出厂文案（App.IronRules）
let GENERAL_RULES_TEXT = ""; // 「通用学术」出厂文案：自定义预设「恢复本条默认」的还原源、新建预设的初始底稿
let STOCK_RULE_PRESETS = []; // 全部 9 套出厂学科预设（App.StockRulePresets 单一真相源）
const RULES_MAX = 4000;
let ruleOpen = -1;       // 展开中的预设下标，-1 = 全部折叠
let ruleEditing = false; // 展开中的卡是否处于编辑态
let rulesExpanded = false; // 临时视图态：默认折叠只展示 2 套，不写盘
// 显式规则写入期间锁定规则区，启动和退出也要等待这次写入。
let ruleWritePending = false;
let lastRuleWrite = null;
let ruleRenderDeferred = false;
const canWriteRules = () => settingsReady && !settingsRecoveryBlocked && !ruleWritePending;

function defaultRulePresets() {
  const list = STOCK_RULE_PRESETS.length
    ? STOCK_RULE_PRESETS.map(p => ({name: p.name, text: p.text}))
    : [
      {name: "物理", text: DEFAULT_RULES_TEXT},
      {name: "通用学术", text: GENERAL_RULES_TEXT},
    ];
  return {active: list[0]?.name || "物理", presets: list};
}

// 计算当前应展示的预设真实下标列表：默认折叠仅展示 2 套（生效项在第 3–N 套时展示「生效中 + 通用学术」）。
function visibleRuleIndices(ps) {
  if (rulesExpanded || ps.length <= 2) return ps.map((_, i) => i);
  let activeIdx = ps.findIndex(p => p.name === CFG.rules?.active);
  if (activeIdx < 0) activeIdx = 0;
  if (activeIdx <= 1) return [0, 1];
  const genIdx = ps.findIndex(p => p.name === "通用学术");
  const second = (genIdx >= 0 && genIdx !== activeIdx) ? genIdx : 0;
  return [activeIdx, second];
}

function syncRuleToggleBtn() {
  const btn = $("btn-rule-toggle");
  if (!btn) return;
  const ps = presets();
  if (ps.length <= 2) {
    btn.hidden = true;
    return;
  }
  btn.hidden = false;
  if (rulesExpanded) {
    btn.textContent = "收起显示";
    btn.setAttribute("aria-expanded", "true");
    return;
  }
  const vis = new Set(visibleRuleIndices(ps));
  let hiddenDrafts = 0;
  for (let i = 0; i < ps.length; i++) {
    if (!vis.has(i) && ps[i].draft_text !== undefined) hiddenDrafts++;
  }
  btn.textContent = hiddenDrafts > 0
    ? `展开全部预设（共 ${ps.length} 套 · ${hiddenDrafts} 项有草稿）`
    : `展开全部预设（共 ${ps.length} 套）`;
  btn.setAttribute("aria-expanded", "false");
}

function toggleRulesExpanded() {
  if (rulesExpanded) {
    rulesExpanded = false;
    const vis = visibleRuleIndices(presets());
    if (ruleOpen >= 0 && !vis.includes(ruleOpen)) {
      ruleOpen = -1;
      ruleEditing = false;
    }
  } else {
    rulesExpanded = true;
  }
  renderRules();
}

function syncRuleControls() {
  const defaults = defaultRulePresets(), rules = CFG?.rules;
  const isDefault = rules?.active === defaults.active && rules.presets?.length === defaults.presets.length &&
    defaults.presets.every(({name, text}, i) => {
      const p = rules.presets[i];
      return p.name === name && p.text === text && p.draft_text === undefined;
    });
  const blocked = !canWriteRules();
  const toggleBtn = $("btn-rule-toggle");
  if (toggleBtn) toggleBtn.disabled = ruleWritePending;
  syncRuleToggleBtn();
  $("btn-rule-add").disabled = blocked;
  $("btn-rule-reset").disabled = blocked || !rules || isDefault;
  const list = $("rule-list"), undo = $("undo-rules");
  list.inert = ruleWritePending;
  if (undo) undo.querySelector("button").disabled = blocked;
  for (const el of list.querySelectorAll("[data-redit], [data-rsave], [data-rtext], .prename")) el.disabled = blocked;
  for (const btn of document.querySelectorAll("#save-rules button")) btn.disabled = blocked;
  const p = rules?.presets?.[ruleOpen];
  const apply = list.querySelector("[data-rapply]");
  if (p && apply) {
    apply.disabled = blocked || (rules.active === p.name && p.draft_text === undefined);
    list.querySelector("[data-rreset]").disabled = blocked || (p.draft_text ?? p.text) === restoreSourceFor(p.name).text;
    list.querySelector("[data-rdel]").disabled = blocked || rules.presets.length <= 1;
  }
}

async function withRuleWrite(write) {
  if (!canWriteRules()) throw new Error("请先恢复配置，或等待当前规则保存完成。");
  ruleWritePending = true;
  lastRuleWrite = Promise.resolve().then(write);
  syncRuleControls();
  try { return await lastRuleWrite; }
  finally {
    ruleWritePending = false;
    syncRuleControls();
  }
}

function presets() { return CFG.rules?.presets || (CFG.rules = { active: "", presets: [] }).presets; }

function renderRules() {
  const ps = presets();
  if (!CFG.rules.active && ps.length) CFG.rules.active = ps[0].name;
  if (ruleOpen >= ps.length) ruleOpen = -1;
  const vis = visibleRuleIndices(ps);
  if (ruleOpen >= 0 && !vis.includes(ruleOpen)) {
    ruleOpen = -1;
    ruleEditing = false;
  }
  $("rule-list").innerHTML = vis.map((i) => ruleCardHTML(ps[i], i)).join("");
  syncRuleControls();
  const ta = document.querySelector("#rule-list [data-rtext]");
  if (ta) updateRuleCount(ta);
}

// 合并外部变更时按名称保留展开的卡与当前输入；输入法组词期间延后重绘，避免销毁输入节点。
function updateRuleView(next) {
  const live = CFG.rules;
  const old = new Map(live.presets.map(p => [p.name, p]));
  const openName = live.presets[ruleOpen]?.name;
  const active = document.activeElement;
  const field = active?.matches("[data-rtext]") ? active : null;
  const rename = active?.matches(".prename") ? {
    name: live.presets[+active.closest(".rule-card")?.dataset.ri]?.name,
    value: active.value, start: active.selectionStart, end: active.selectionEnd,
  } : null;
  const composing = active && settingsComposing.has(active);
  next.presets = next.presets.map(p => sameRulePreset(old.get(p.name), p) ? old.get(p.name) : p);
  const changed = live.active !== next.active || live.presets.length !== next.presets.length ||
    live.presets.some((p, i) => p !== next.presets[i]);
  CFG.rules = next;
  if (!changed) return;
  ruleOpen = next.presets.findIndex(p => p.name === openName);
  if (ruleOpen < 0) ruleEditing = false;
  if (!rulesExpanded && ruleOpen >= 0 && !visibleRuleIndices(next.presets).includes(ruleOpen)) {
    if (ruleEditing || rename) rulesExpanded = true;
    else { ruleOpen = -1; ruleEditing = false; }
  }
  if (!rulesExpanded && rename?.name) {
    const renameIdx = next.presets.findIndex(p => p.name === rename.name);
    if (renameIdx >= 0 && !visibleRuleIndices(next.presets).includes(renameIdx)) rulesExpanded = true;
  }
  if (composing) {
    if (!ruleRenderDeferred) {
      ruleRenderDeferred = true;
      const targetName = rename?.name;
      active.addEventListener("compositionend", () => {
        if (!ruleRenderDeferred) return;
        ruleRenderDeferred = false;
        const val = active.value, start = active.selectionStart, end = active.selectionEnd;
        const openIdx = CFG.rules.presets.findIndex(p => p.name === openName);
        if (openIdx >= 0) ruleOpen = openIdx;
        else { ruleOpen = -1; ruleEditing = false; }
        if (!rulesExpanded && targetName) {
          const tIdx = CFG.rules.presets.findIndex(p => p.name === targetName);
          if (tIdx >= 0 && !visibleRuleIndices(CFG.rules.presets).includes(tIdx)) rulesExpanded = true;
        }
        if (active.matches(".prename")) active.dataset.rebuilding = "1";
        renderRules();
        if (targetName) {
          const idx = CFG.rules.presets.findIndex(p => p.name === targetName);
          if (idx >= 0 && canWriteRules()) {
            startRuleRename(idx);
            const inp = document.querySelector(`.rule-card[data-ri="${idx}"] .prename`);
            if (inp) { inp.value = val; inp.setSelectionRange(start, end); }
          }
        } else if (field && ruleEditing && !ruleWritePending) {
          const ta = document.querySelector("[data-rtext]");
          if (ta && !ta.disabled) { ta.focus(); ta.setSelectionRange(start, end); }
        }
      }, {once: true});
    }
    syncRuleControls();
    return;
  }
  ruleRenderDeferred = false;
  if (active?.matches(".prename")) active.dataset.rebuilding = "1";
  renderRules();
  if (rename?.name) {
    const idx = next.presets.findIndex(p => p.name === rename.name);
    if (idx >= 0 && canWriteRules()) {
      startRuleRename(idx);
      const inp = document.querySelector(`.rule-card[data-ri="${idx}"] .prename`);
      if (inp) { inp.value = rename.value; inp.setSelectionRange(rename.start, rename.end); }
    }
  } else if (field && ruleEditing && !ruleWritePending) {
    const ta = document.querySelector("[data-rtext]");
    if (ta && !ta.disabled) { ta.focus(); ta.setSelectionRange(field.selectionStart, field.selectionEnd); }
  }
}

function ruleCardHTML(p, i) {
  const live = CFG.rules.active === p.name;
  const open = i === ruleOpen;
  const peek = (p.text || "").split("\n").find((l) => l.trim()) || "（空）";
  let body = "";
  if (open && ruleEditing) {
    body = `
      <textarea class="in rules-edit" data-rtext rows="12" spellcheck="false" aria-label="规则正文" aria-describedby="rule-save-note">${esc(p.draft_text ?? p.text)}</textarea>
      <div class="rule-actions">
        <button class="btn primary" data-rsave="${i}">保存</button>
        <span class="rule-note" id="rule-save-note">保存后不会立即生效</span>
        <span class="rules-count" data-rcount></span>
      </div>`;
  } else if (open) {
    const hasDraft = p.draft_text !== undefined;
    body = `
      ${hasDraft ? '<div class="rule-note rule-preview-note">草稿预览 · 尚未用于翻译</div>' : ""}
      <div class="rule-preview">${esc(hasDraft ? p.draft_text || "（草稿为空）" : p.text)}</div>
      <div class="rule-actions">
        <button class="btn primary" data-rapply="${i}">应用到新任务</button>
        <button class="btn ghost-sm" data-redit="${i}">编辑</button>
        <button class="btn ghost-sm" data-rreset="${i}" title="${restoreSourceFor(p.name).tip}">恢复本条默认</button>
        <button class="btn ghost-sm danger" data-rdel="${i}">删除</button>
      </div>`;
  }
  return `
    <div class="rule-card ${live ? "live" : ""} ${open ? "open" : ""}" data-ri="${i}">
      <div class="rule-row" data-rrow="${i}" role="button" tabindex="0" aria-expanded="${open}" title="展开查看">
        <span class="r-dot"></span>
        <span class="r-name" data-rname="${i}" title="点击改名">${esc(p.name)}</span>
        ${live ? `<span class="r-live">生效中</span>` : ""}${p.draft_text !== undefined ? '<span class="r-draft">有未应用修改</span>' : ''}
        <span class="r-peek">${esc(peek)}</span>
        <svg class="r-chev" viewBox="0 0 12 12" aria-hidden="true"><path d="M2.6 4.2 L6 7.6 L9.4 4.2" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"/></svg>
      </div>
      ${body ? `<div class="rule-body">${body}</div>` : ""}
    </div>`;
}

// bindRulesStatic 用事件委托绑 #rule-list（卡片随渲染重建，容器只绑一次）。
function bindRulesStatic() {
  $("btn-rule-toggle")?.addEventListener("click", toggleRulesExpanded);
  $("btn-rule-add").addEventListener("click", addRulePreset);
  $("btn-rule-reset").addEventListener("click", resetRulePresets);
  const list = $("rule-list");
  list.addEventListener("click", onRuleListClick);
  list.addEventListener("input", (e) => {
    if (e.target.matches("[data-rtext]") && !e.isComposing) captureRuleDraft(e.target);
  });
  list.addEventListener("compositionend", (e) => { if (e.target.matches("[data-rtext]")) captureRuleDraft(e.target);
  });
  list.addEventListener("keydown", (e) => {
    if (canWriteRules() && e.target.matches(".rule-row") && (e.key === "Enter" || e.key === " ")) {
      e.preventDefault();
      toggleRuleCard(+e.target.dataset.rrow);
    }
  });
}

async function onRuleListClick(e) {
  if (!canWriteRules()) return;
  const nameEl = e.target.closest("[data-rname]");
  if (nameEl) {
    e.stopPropagation();
    startRuleRename(+nameEl.dataset.rname);
    return;
  }
  if (e.target.closest(".prename") || e.target.closest("[data-rtext]")) return;
  const m = (sel) => e.target.closest(`[${sel}]`);
  let hit;
  if ((hit = m("data-rsave"))) return saveRuleDraft(+hit.dataset.rsave);
  if ((hit = m("data-rapply"))) return applyRulePreset(+hit.dataset.rapply);
  if ((hit = m("data-rreset"))) return restoreRuleDraft(+hit.dataset.rreset);
  if ((hit = m("data-redit"))) {
    ruleEditing = true; ruleOpen = +hit.dataset.redit; renderRules();
    document.querySelector("#rule-list [data-rtext]")?.focus();
    return;
  }
  if ((hit = m("data-rdel"))) return deleteRulePreset(+hit.dataset.rdel);
  if ((hit = m("data-rrow"))) return toggleRuleCard(+hit.dataset.rrow);
}

function setRuleDraft(p, text) {
  if (text === p.text) delete p.draft_text; else p.draft_text = text;
}

function captureRuleDraft(ta) {
  if (!canWriteRules() || ruleOpen < 0 || !ta.isConnected) return;
  const p = presets()[ruleOpen];
  setRuleDraft(p, ta.value);
  updateRuleCount(ta); saveRulesDraft(600); syncRuleControls();
  const row = ta.closest(".rule-card").querySelector(".rule-row");
  row.querySelector(".r-draft")?.remove();
  if (p.draft_text !== undefined) { const b = document.createElement("span"); b.className = "r-draft"; b.textContent = "有未应用修改"; row.insertBefore(b, row.querySelector(".r-peek, .r-chev")); }
}
function toggleRuleCard(i) {
  if (ruleOpen === i) {
    ruleEditing = false;
    ruleOpen = -1;
    renderRules();
    return;
  }
  ruleEditing = false;
  ruleOpen = i;
  renderRules();
}

async function saveRuleDraft(i) {
  const ta = document.querySelector("#rule-list [data-rtext]");
  if (!ta || ruleOpen !== i || settingsComposing.has(ta)) return;
  const targetName = presets()[i]?.name || null;
  try { await withRuleWrite(() => persistRuleDraft(targetName)); }
  catch { document.querySelector("[data-rtext]")?.focus(); return; }
  ruleEditing = false;
  renderRules();
  document.querySelector(`[data-redit="${ruleOpen}"]`)?.focus();
}

function flashSaved(i) {
  const row = document.querySelector(`.rule-card[data-ri="${i}"] .rule-row`);
  if (!row) return;
  const s = document.createElement("span");
  s.className = "r-saved";
  s.textContent = "✓ 已应用";
  row.appendChild(s);
  setTimeout(() => s.remove(), 1800);
}

async function applyRulePreset(i) {
  const preset = presets()[i];
  if (!preset) return;
  const draft = preset.draft_text;
  if (draft === undefined && CFG.rules.active === preset.name) return;
  if (draft !== undefined) {
    if (!draft.trim() || [...draft].length > RULES_MAX) {
      await showModal({icon:"warn", title:"规则尚不能应用", body:`正文应为 1–${RULES_MAX} 个字符；草稿会保留，请修改后再应用。`}); return;
    }
    if (!draft.includes("⟦F")) {
      const choice = await showModal({
        icon: "warn",
        title: "规则未包含占位符说明",
        body: "当前正文未提及 <code>⟦F数字⟧</code> 占位符保留要求，可能导致含公式、代码或图片的段落频繁重试失败。确定仍要应用吗？",
        buttons: [{ label: "返回预览" }, { label: "仍要应用", kind: "ghost" }],
      });
      if (choice !== 1 || presets()[i] !== preset || preset.draft_text !== draft) return;
    }
  }
  const {name, text} = preset;
  const known = settingsConfirmed.rules.presets.some(p => p.name === name);
  const originName = rulePendingRenames.get(name) || null;
  try {
    await withRuleWrite(() => commitRuleSettings(before => {
      const current = before.presets.find(p => p.name === name);
      const origin = !current && originName ? before.presets.find(p => p.name === originName) : undefined;
      if ((known && !current) || (originName && !current && !origin) ||
          (draft !== undefined && (current || origin) && (current || origin).text !== text) ||
          ruleEditConflicts.has(name) || (originName && ruleEditConflicts.has(originName))) {
        throw ruleConflictError();
      }
      // 已保存且无草稿时只切换生效项；改名未落盘时原子删除旧名并插入新名，避免产生重复预设。
      const edits = origin ? [{before:origin}, {after:{name, text:draft ?? text}, position:i}]
        : !current || draft !== undefined ? [{before:current, after:{name, text:draft ?? text}, position:i}] : [];
      return {patch:{active:name, ...(edits.length ? {edits} : {})}, keepFrom:before, names:origin ? [name, origin.name] : [name], keepActive:false};
    }));
  } catch (e) {
    await showModal({icon:"warn", title:"无法应用规则", body:`当前生效规则和草稿已保留。<br>${esc(formatError(e))}`});
    return;
  }
  const index = presets().findIndex(p => p.name === name);
  flashSaved(index);
  document.querySelector(`[data-rrow="${index}"]`)?.focus();
}

// 按预设当前名称选用还原正文：9 套内置学科名各自还原为本学科出厂规则，自定义命名还原为「通用学术」。
function restoreSourceFor(name) {
  const stock = STOCK_RULE_PRESETS.find(p => p.name === name);
  if (stock) {
    return {
      text: stock.text,
      tip: `还原为「${stock.name}」出厂规则`,
    };
  }
  const physics = name === "物理";
  return {
    text: physics ? DEFAULT_RULES_TEXT : GENERAL_RULES_TEXT,
    tip: physics ? "还原为「物理」出厂规则" : "还原为「通用学术」出厂规则",
  };
}

async function restoreRuleDraft(i) {
  const p = presets()[i];
  if (!p) return;
  const {text} = restoreSourceFor(p.name);
  const draft = p.draft_text;
  if ((draft ?? p.text) === text) return;
  if (draft !== undefined) {
    const choice = await showModal({
      icon: "warn",
      title: "恢复本条默认？",
      body: "这将替换当前草稿，不会改变正在使用的规则。",
      buttons: [{label:"取消", kind:"ghost"}, {label:"恢复", kind:"danger"}],
      focusIndex: 0,
    });
    if (choice !== 1 || presets()[i] !== p || p.draft_text !== draft) return;
  }
  if (!canWriteRules()) {
    await showModal({icon:"warn",title:"无法恢复本条默认",body:"请先恢复配置，或等待当前规则保存完成，再还原本条规则。"});
    return;
  }
  const next = {...p}; setRuleDraft(next, text);
  const known = settingsConfirmed.rules.presets.some(row => row.name === next.name);
  const originName = rulePendingRenames.get(next.name) || null;
  try {
    await withRuleWrite(() => commitRuleSettings(before => {
      const current = before.presets.find(row => row.name === next.name);
      const origin = !current && originName ? before.presets.find(row => row.name === originName) : undefined;
      if ((known && !current) || (originName && !current && !origin) ||
          ((current || origin) && (current || origin).text !== p.text) ||
          ruleEditConflicts.has(next.name) || (originName && ruleEditConflicts.has(originName))) {
        throw ruleConflictError();
      }
      const edits = origin ? [{before:origin}, {after:next, position:i}] : [{before:current, after:next, position:i}];
      const active = origin && before.active === origin.name && CFG.rules.active === next.name ? next.name : undefined;
      return {patch:{...(active ? {active} : {}), edits}, keepFrom:before, names:origin ? [next.name, origin.name] : [next.name], keepActive:!active};
    }));
  } catch (e) {
    await showModal({icon:"warn",title:"无法恢复本条默认",body:`原规则和草稿已保留。<br>${esc(formatError(e))}`});
    return;
  }
  document.querySelector(`[data-redit="${ruleOpen}"]`)?.focus();
}

// 重置为内置学科预设列表并激活首项（写入列表直接取自 defaultRulePresets，与弹框计数同源）。
async function resetRulePresets() {
  const defaults = defaultRulePresets();
  const stockCount = defaults.presets.length;
  const choice = await showModal({
    icon: "warn",
    title: "恢复默认预设？",
    body: `将还原为内置的 ${stockCount} 套学科预设，并启用「${esc(defaults.active)}」。自建预设将被清除。`,
    buttons: [{label: "取消", kind: "ghost"}, {label: "确认", kind: "danger"}],
    focusIndex: 0,
  });
  if (choice !== 1) return;
  try { await withRuleWrite(() => commitRuleSettings(() => ({patch:defaults}))); }
  catch (e) {
    await showModal({icon: "warn", title: "无法恢复默认预设", body: `当前预设和草稿已保留。<br>${esc(formatError(e))}`});
    return;
  }
  ruleOpen = -1;
  ruleEditing = false;
  rulesExpanded = false;
  $("undo-rules")?.remove();
  renderRules();
}

// 重新读取磁盘中最新的翻译规则，并清除当前规则冲突与未保存草稿。
async function reloadRuleSettings() {
  if (!canWriteRules()) return;
  const hasUnsaved = ruleEditConflicts.size > 0 || !!changedSettings({rules: CFG.rules}, settingsConfirmed).rules;
  if (hasUnsaved) {
    const choice = await showModal({
      icon: "warn",
      title: "重新读取翻译规则？",
      body: "将读取磁盘上最新的翻译规则，未保存的规则草稿会被放弃。",
      buttons: [{label: "取消", kind: "ghost"}, {label: "重新读取", kind: "danger"}],
      focusIndex: 0,
    });
    if (choice !== 1 || !canWriteRules()) return;
  }
  try {
    await withRuleWrite(() => commitRuleAction(async () => {
      const latest = await App.RecoverConfig("reload");
      adoptSavedRules(latest.rules, null);
      return latest.rules;
    }));
  } catch (e) {
    await showModal({icon: "warn", title: "无法重新读取规则", body: esc(formatError(e))});
    return;
  }
  ruleEditing = false;
  $("undo-rules")?.remove();
  renderRules();
}

async function deleteRulePreset(i) {
  const ps = presets();
  const target = ps[i];
  if (!target || ps.length <= 1) return;
  const removed = copySettings(target);
  if ((await showModal({
    icon: "bad",
    title: `删除预设「${target.name}」？`,
    body: "删除后 10 秒内可撤销。",
    buttons: [{ label: "取消", kind: "ghost" }, { label: "删除", kind: "danger" }],
  })) !== 1) return;
  if (!canWriteRules()) {
    await showModal({icon:"warn",title:"无法删除预设",body:"请先恢复配置，或等待当前规则保存完成，再删除预设。"});
    return;
  }
  const current = presets();
  if (current[i] !== target || current.length <= 1) return;
  const oldActive = CFG.rules.active;
  const removedOrigin = rulePendingRenames.get(target.name) || null;
  rulePendingRenames.delete(target.name);
  current.splice(i, 1);
  if (!current.some((p) => p.name === CFG.rules.active)) CFG.rules.active = current[0].name;
  ruleEditing = false;
  if (ruleOpen === i) ruleOpen = -1;
  else if (ruleOpen > i) ruleOpen -= 1;
  renderRules(); saveRulesDraft();
  showSettingsUndo("rules", () => {
    if (!canWriteRules()) return false;
    if (presets().some(p => p.name === removed.name)) { showModal({icon:"warn",title:"无法撤销",body:"已有同名预设，请先改名后再撤销。"}); return false; }
    presets().splice(Math.min(i, presets().length), 0, removed);
    if (removedOrigin && settingsConfirmed.rules.presets.some(p => p.name === removedOrigin) && !presets().some(p => p.name === removedOrigin)) {
      rulePendingRenames.set(removed.name, removedOrigin);
    }
    if (oldActive === removed.name) CFG.rules.active = removed.name;
    const restoredIdx = presets().findIndex(p => p.name === removed.name);
    if (!rulesExpanded && restoredIdx >= 0 && !visibleRuleIndices(presets()).includes(restoredIdx)) {
      rulesExpanded = true;
    }
    renderRules(); saveRulesDraft();
  });
  syncRuleControls();
}

function addRulePreset() {
  if (!canWriteRules()) return;
  const ps = presets();
  const names = new Set(ps.map((p) => p.name));
  let n = ps.length + 1;
  while (names.has(`预设${n}`)) n++;
  // 新建以「通用学术」为底稿：普适基线，与「恢复本条默认」的兜底源一致
  ps.push({ name: `预设${n}`, text: GENERAL_RULES_TEXT });
  rulesExpanded = true;
  ruleEditing = true;
  ruleOpen = ps.length - 1;
  renderRules(); saveRulesDraft();
  const ta = document.querySelector("#rule-list [data-rtext]");
  if (ta) { ta.focus(); ta.setSelectionRange(0, 0); }
}

function updateRuleCount(ta) {
  const el = document.querySelector("#rule-list [data-rcount]");
  if (!el) return;
  const n = [...ta.value].length;
  el.textContent = `${n} / ${RULES_MAX}`;
  el.classList.toggle("over", n >= RULES_MAX);
}

// 改名后提交到设置保存队列；正文草稿不变。
function startRuleRename(i) {
  if (ruleEditing) {
    // 编辑器内的输入改动已通过 input 事件即时存入草稿。
    ruleEditing = false; ruleOpen = -1; renderRules();
  }
  const nameEl = document.querySelector(`.rule-card[data-ri="${i}"] .r-name`);
  if (!nameEl) return;
  const p = presets()[i];
  nameEl.innerHTML = `<input class="prename" value="${escAttr(p.name)}" maxlength="20">`;
  const input = nameEl.querySelector("input");
  input.focus();
  input.select();
  input.addEventListener("click", (e) => e.stopPropagation());
  input.addEventListener("keydown", (e) => {
    if (e.isComposing) return;
    if (e.key === "Enter") input.blur();
    if (e.key === "Escape") { input.dataset.cancel = "1"; input.blur(); }
  });
  input.addEventListener("blur", () => {
    if (!input.isConnected || input.dataset.rebuilding) return;
    if (!canWriteRules() || presets()[i] !== p) { renderRules(); return; }
    const name = input.dataset.cancel ? "" : input.value.trim().slice(0, 20);
    if (!name || name === p.name) { renderRules(); return; }
    if (presets().some((q, j) => q.name === name && j !== i)) {
      localLog("warn", `已存在名为「${name}」的预设，换一个名字吧`);
      renderRules();
      return;
    }
    const oldName = p.name;
    const origin = rulePendingRenames.get(oldName) ?? oldName;
    rulePendingRenames.delete(oldName);
    if (origin !== name && settingsConfirmed.rules.presets.some(q => q.name === origin)) {
      rulePendingRenames.set(name, origin);
    }
    if (CFG.rules.active === oldName) CFG.rules.active = name;
    p.name = name;
    renderRules(); saveRulesDraft();
  });
}

function syncFontRemoveBtn() {
  const sel = $("cfg-font");
  const rem = $("font-remove");
  if (rem && sel) rem.hidden = FONT_PRESETS[sel.value] !== undefined || !sel.value;
}

function renderFontOptionsForEngine(engine) {
  const slot = fontSlotForEngine(engine);
  const sel = $("cfg-font");
  if (!sel) return;
  const list = CFG.user_fonts || [];
  const builtinEntries = Object.entries(FONT_PRESETS).filter(([, p]) => slot.engine !== "typst" || p.typst);
  sel.innerHTML = builtinEntries
    .map(([k, p]) => `<option value="${k}">${p.label}</option>`).join("") +
    list.map((uf) => `<option value="${esc(uf.internal_name)}">${esc(uf.display_name)}（导入）</option>`).join("");
  const want = CFG.export?.[slot.userKey] || CFG.export?.[slot.presetKey] || slot.defaultPreset;
  sel.value = want;
  if (sel.selectedIndex < 0) sel.value = slot.defaultPreset;
  syncFontRemoveBtn();
  updatePreview();
}

async function loadFontSection() {
  // || []：绑定层万一返回 null（Go nil 切片序列化形态）时不崩，空列表处理
  const list = (await App.FontList()) || [];
  CFG.user_fonts = copySettings(list);
  renderFontOptionsForEngine(currentExportEngine());
  const sel = $("cfg-font");
  const imp = $("font-import");
  const rem = $("font-remove");
  if (rem && !rem.dataset.bound) {
    rem.dataset.bound = "1";
    rem.addEventListener("click", async () => {
      const target = sel.value;
      if (!target || FONT_PRESETS[target]) return;
      const uf = (CFG.user_fonts || []).find((u) => u.internal_name === target);
      const expectedFile = uf?.file_name || "";
      const label = uf ? uf.display_name : target;
      if ((await showModal({
        icon: "bad",
        title: `删除字体「${label}」？`,
        body: "将从共用字体库移除该导入字体，并把引用它的导出路线恢复为各自默认字体。",
        buttons: [{ label: "取消", kind: "ghost" }, { label: "删除", kind: "danger" }],
      })) !== 1) return;
      rem.disabled = imp.disabled = sel.disabled = true;
      // 携带预期物理文件名交后端同事务核对身份；删除后同步更新两槽状态与保存基线。
      queueSettingsAction("output-font-remove", async () => {
        try {
          const next = typeof App.FontRemoveChecked === "function"
            ? await App.FontRemoveChecked(target, expectedFile)
            : await App.FontRemove(target);
          const persistedExport = {
            font_preset: next.export?.font_preset || "lxgw",
            user_font: next.export?.user_font || "",
            font_preset_typst: next.export?.font_preset_typst || "songti",
            user_font_typst: next.export?.user_font_typst || "",
          };
          CFG.user_fonts = copySettings(next.user_fonts || []);
          // 先清理指向已删除字体的槽位任务，再按槽位仅刷新无未保存草稿的字段，保留另一槽位的待保存草稿。
          for (const [sec, presetKey, userKey] of [
            ["output-font-webview2", "font_preset", "user_font"],
            ["output-font-typst", "font_preset_typst", "user_font_typst"],
          ]) {
            const stale = settingsJobs.get(sec);
            const targetUser = stale?.patch?.export ? stale.patch.export[userKey] : stale?.userFont;
            if (stale && targetUser === target) {
              clearTimeout(stale.timer);
              settingsJobs.delete(sec);
              settingsState(sec, "idle");
            }
            if (!settingsJobs.has(sec)) {
              CFG.export[presetKey] = persistedExport[presetKey];
              CFG.export[userKey] = persistedExport[userKey];
            }
          }
          renderFontOptionsForEngine(currentExportEngine());
          refreshTypstEngineHint();
          localLog("info", `已删除字体：${label}`);
          // 返回后端实际落盘的基线（不含仍挂在待保存队列中的另一槽位草稿），确保后续 flushSettings 能提交草稿。
          return { export: persistedExport };
        } finally {
          rem.disabled = imp.disabled = sel.disabled = Boolean(typeof settingsRecoveryBlocked !== "undefined" && settingsRecoveryBlocked);
        }
      });
    });
  }
  if (imp.dataset.bound) return;
  imp.dataset.bound = "1";
  imp.addEventListener("click", async () => {
    // 在打开文件选择框之前先锁定目标槽位，防止选择期间切换引擎写错槽位。
    const targetSlot = fontSlotForEngine(currentExportEngine());
    let f = "";
    try {
      f = await App.PickFontFile();
    } catch (e) {
      localLog("error", "打开字体选择框失败：" + e);
      return;
    }
    if (!f) return;
    imp.disabled = sel.disabled = true;
    if (rem) rem.disabled = true;
    let uf = null;
    queueSettingsAction(targetSlot.saveKey, async () => {
      try {
        if (uf && !((await App.FontList()) || []).some(item => item.internal_name === uf.internal_name && item.file_name === uf.file_name)) uf = null;
        uf ||= await App.FontAdd(f);
        if (settingsActiveJob?.section === targetSlot.saveKey) settingsActiveJob.userFont = uf.internal_name;
        const next = typeof App.SetFontPresetForEngine === "function"
          ? await App.SetFontPresetForEngine(targetSlot.engine, "custom", uf.internal_name, uf.file_name)
          : (await App.SetFontPreset("custom", uf.internal_name), null);
        if (next && next.user_fonts) CFG.user_fonts = copySettings(next.user_fonts);
        else CFG.user_fonts = copySettings((await App.FontList()) || []);
        if (!settingsJobs.has(targetSlot.saveKey)) {
          CFG.export[targetSlot.presetKey] = "custom";
          CFG.export[targetSlot.userKey] = uf.internal_name;
        }
        renderFontOptionsForEngine(currentExportEngine());
        refreshTypstEngineHint();
        localLog("info", `已导入字体：${uf.display_name}`);
        return { export: { [targetSlot.presetKey]: "custom", [targetSlot.userKey]: uf.internal_name } };
      } finally {
        const blocked = Boolean(typeof settingsRecoveryBlocked !== "undefined" && settingsRecoveryBlocked);
        imp.disabled = sel.disabled = blocked;
        if (rem) rem.disabled = blocked;
      }
    });
  });
  sel.addEventListener("change", async () => {
    const slot = fontSlotForEngine(currentExportEngine());
    const v = sel.value;
    try {
      const preset = FONT_PRESETS[v] ? v : "custom", user = FONT_PRESETS[v] ? "" : v;
      const expectedFile = user ? ((CFG.user_fonts || []).find((u) => u.internal_name === user)?.file_name || "") : "";
      CFG.export[slot.presetKey] = preset;
      CFG.export[slot.userKey] = user;
      syncFontRemoveBtn();
      updatePreview();
      const patch = { export: { [slot.presetKey]: preset, [slot.userKey]: user } };
      queueSettingsAction(slot.saveKey, async () => {
        if (typeof App.SetFontPresetForEngine === "function") {
          await App.SetFontPresetForEngine(slot.engine, preset, user, expectedFile);
        } else {
          await App.SetFontPreset(preset, user);
        }
        refreshTypstEngineHint();
        return patch;
      }, patch);
    } catch (e) {
      localLog("error", "切换字体失败：" + e);
    }
  });
}

// 预览块公式：KaTeX 就绪后逐个渲染（katex.render 自带清空重绘）
function renderPreviewKatex() {
  if (!window.katex) return;
  document.querySelectorAll("#font-preview .tex").forEach((el) => {
    if (el.dataset.done) return; // 只渲染一次：公式用 KaTeX 自带数学字体，不随正文字体变
    katex.render(el.dataset.tex, el, { throwOnError: false });
    el.dataset.done = "1";
  });
}

let previewVersion = 0;
const previewFaces = new Map();
async function updatePreview() {
  const mine = ++previewVersion;
  const v = $("cfg-font").value, hint = $("font-preview-status");
  const slot = fontSlotForEngine(currentExportEngine());
  const fallback = (FONT_PRESETS[slot.defaultPreset] || FONT_PRESETS.lxgw).stack;
  hint.textContent = "";
  if (FONT_PRESETS[v]) {
    $("font-preview").style.fontFamily = FONT_PRESETS[v].stack;
  } else {
    $("font-preview").style.fontFamily = fallback;
    const uf = (CFG.user_fonts || []).find(u => u.internal_name === v);
    try {
      if (!uf || !uf.file_name) throw new Error("字体未注册");
      let load = previewFaces.get(uf.file_name);
      if (!load) {
        const family = "ImportedPreview" + (previewFaces.size + 1);
        load = (async () => {
          const face = await new FontFace(family, `url("/userfonts/${encodeURIComponent(uf.file_name)}")`).load();
          document.fonts.add(face);
          await document.fonts.load(`16px "${family}"`, $("font-preview").textContent);
          return family;
        })();
        previewFaces.set(uf.file_name, load);
        load.catch(() => previewFaces.delete(uf.file_name));
      }
      const family = await load;
      if (mine !== previewVersion) return;
      $("font-preview").style.fontFamily = `"${family}",${fallback}`;
    } catch {
      if (mine !== previewVersion) return;
      hint.textContent = "字体加载失败，已使用默认字体预览";
    }
  }
  if (mine === previewVersion) renderPreviewKatex();
}

// ------------------------------------------------ 日志

function bindLog() {
  document.querySelectorAll(".log-filter").forEach((btn) => {
    btn.addEventListener("click", () => {
      document.querySelectorAll(".log-filter").forEach((b) => b.classList.remove("on"));
      btn.classList.add("on");
      logFilter = btn.dataset.lv;
      renderLog();
    });
  });
  let copyResetTimer = 0;
  const ICON_COPY = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><rect x="9" y="9" width="12" height="12" rx="2"/><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"/></svg>';
  $("btn-copy-log").innerHTML = ICON_COPY; // 图标单源：HTML 静态副本已移除，此处注入
  const ICON_CHECK = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M4 12.5l5 5L20 6.5"/></svg>';
  const ICON_FAIL = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="M6 6l12 12M18 6L6 18"/></svg>';
  $("btn-copy-log").addEventListener("click", async () => {
    const text = logLines
      .filter((l) => logFilter === "all" || l.level === logFilter)
      .map((l) => `${l.time} ${l.level.toUpperCase().padEnd(5)} ${l.msg}`)
      .join("\n");
    if (!text) return;
    let ok = false;
    try {
      await navigator.clipboard.writeText(text);
      ok = true;
    } catch {
      // WebView2 剪贴板权限兜底：隐藏选区 + execCommand
      const ta = document.createElement("textarea");
      ta.value = text;
      ta.style.position = "fixed";
      ta.style.opacity = "0";
      document.body.appendChild(ta);
      ta.select();
      ok = document.execCommand("copy");
      ta.remove();
    }
    const btn = $("btn-copy-log");
    btn.innerHTML = ok ? ICON_CHECK : ICON_FAIL;
    btn.classList.toggle("log-copy-done", ok);
    btn.classList.toggle("log-copy-fail", !ok);
    clearTimeout(copyResetTimer);
    copyResetTimer = setTimeout(() => {
      btn.innerHTML = ICON_COPY;
      btn.classList.remove("log-copy-done", "log-copy-fail");
    }, 1500);
  });
  $("btn-clear-log").addEventListener("click", async () => {
    try {
      await App.ClearLog();
      logLines = [];
      renderLog();
    } catch (e) {
      await showModal({ icon: "warn", title: "操作失败", body: esc(String(e)) });
    }
  });
}

function flushPending() {
  for (const l of logPending.splice(0)) {
    if (logFilter === "all" || l.level === logFilter) appendLogLine(l);
  }
}

let pendingFlushTimer = null;
function queueLog(line) {
  logLines.push(line);
  if (logLines.length > 2000) logLines.splice(0, logLines.length - 2000); // 硬上限
  logPending.push(line);
  if (!pendingFlushTimer) {
    pendingFlushTimer = setTimeout(() => { pendingFlushTimer = null; flushPending(); }, 150);
  }
}

function appendLogLine(line) {
  const panel = $("log-panel");
  if (!panel) return;
  const div = document.createElement("div");
  div.dataset.lv = line.level;
  // 尾随空格：CSS margin 不进复制文本，选中复制时需要真实分隔
  div.innerHTML = `<span class="t">${esc(line.time)} </span><span class="lv lv-${esc(line.level)}">${esc(line.level)} </span>${esc(line.msg)}`;
  panel.appendChild(div);
  panel.scrollTop = panel.scrollHeight;
  if (panel.children.length > 500) panel.removeChild(panel.firstChild);
}

function renderLog() {
  const panel = $("log-panel");
  panel.innerHTML = "";
  const arr = logLines.filter((l) => logFilter === "all" || l.level === logFilter);
  if (!arr.length) {
    panel.innerHTML = `<div class="log-empty">暂无日志</div>`;
    return;
  }
  for (const line of arr) appendLogLine(line);
}

// 覆盖 appendLog：高频日志节流合并
function appendLog(line) {
  queueLog(line);
}

// ------------------------------------------------ 启动

// 自绘模态框：替代原生 confirm/alert（原生弹窗会显示 wails.localhost 来源）。
// showModal({icon:'warn'|'bad', title, body, buttons:[{label, kind}], focusIndex}) → Promise<按钮下标>；
// Esc = -1；焦点在弹窗外时 Enter = 首个按钮（下标 0），焦点已在按钮上时触发对应按钮。样式走主题令牌，深浅自适应。
function showModal(opt) {
  return new Promise((resolve) => {
    const scrim = $("modal-scrim");
    if (!scrim.hidden) {
      // 防重入：已有模态时不再叠加（旧实例的键盘监听会把两个 promise
      // 一起 resolve 并提前隐藏遮罩）。-1 = Esc 语义，调用方按取消处理
      resolve(-1);
      return;
    }
    const box = $("modal-box"), ico = $("modal-ico"), title = $("modal-title"), body = $("modal-body"), btns = $("modal-btns");
    const prevFocus = document.activeElement;
    box.setAttribute("aria-labelledby", "modal-title");
    box.setAttribute("aria-describedby", "modal-body");
    ico.className = "m-ico " + (opt.icon === "bad" ? "bad" : "warn");
    ico.textContent = opt.icon === "bad" ? "\u2715" : "!";
    title.textContent = opt.title || "";
    body.innerHTML = opt.body || "";
    btns.innerHTML = "";
    (opt.buttons || [{ label: "知道了" }]).forEach((b, i) => {
      const el = document.createElement("button");
      el.className = "btn " + (b.kind === "danger" ? "danger" : b.kind === "ghost" ? "ghost" : "primary");
      el.textContent = b.label;
      el.addEventListener("click", () => close(i));
      btns.appendChild(el);
    });
    let done = false;
    const onKey = (e) => {
      if (e.key === "Escape") { e.preventDefault(); close(-1); return; }
      if (e.key === "Enter" && !e.target.closest("#modal-btns button")) { e.preventDefault(); close(0); return; }
      if (e.key === "Tab") {
        const focusable = [...btns.querySelectorAll("button:not(:disabled)")];
        if (!focusable.length) return;
        const idx = focusable.indexOf(document.activeElement);
        e.preventDefault();
        const next = e.shiftKey
          ? focusable[(idx <= 0 ? focusable.length : idx) - 1]
          : focusable[(idx + 1) % focusable.length];
        next.focus();
      }
    };
    function close(v) {
      if (done) return;
      done = true;
      document.removeEventListener("keydown", onKey);
      scrim.hidden = true;
      if (prevFocus && prevFocus.isConnected && typeof prevFocus.focus === "function") {
        prevFocus.focus();
      }
      resolve(v);
    }
    scrim.hidden = false;
    document.addEventListener("keydown", onKey);
    scrim.addEventListener("pointerdown", (e) => { if (e.target === scrim) close(-1); }, { once: true });
    (btns.children[opt.focusIndex] || btns.querySelector(".btn.primary,.btn.danger") || btns.querySelector(".btn"))?.focus();
  });
}

// 空闲态图标：心电图（存活检测隐喻）；结果态沿用 ◌/✓/ⓘ/!/✕ 字形与配色
const ECG_ICON = '<svg class="ecg" viewBox="0 0 20 20" aria-hidden="true"><path d="M1.5 10H5.9L7.5 6.4L10.1 13.9L11.7 10H18.5"/></svg>';
// 测试始终读取当前输入值，并忽略已过期输入对应的迟到响应。
function bindConnTests() {
  document.querySelectorAll(".conn-dot").forEach((dot) => {
    const kind = dot.dataset.conn;
    const ids = kind === "llm" ? ["cfg-llm-url", "cfg-llm-key", "cfg-llm-model"] : ["cfg-mineru-token"];
    let version = 0;
    const message = document.createElement("div"); message.className = "conn-message";
    message.setAttribute("role", "status"); message.setAttribute("aria-live", "polite");
    const wrap = dot.parentElement, host = document.createElement("div");
    wrap.replaceWith(host); host.append(wrap, message);
    const set = (cls, label = "测试连接") => {
      dot.className = "conn-dot " + cls;
      dot.innerHTML = cls === "idle" ? ECG_ICON : cls === "spin" ? "◌" : cls === "ok" ? "✓" : cls === "info" ? "ⓘ" : cls === "bad" ? "✕" : "!";
      dot.title = label; dot.setAttribute("aria-label", label);
      message.textContent = cls === "idle" ? "" : label;
    };
    dot.addEventListener("click", async () => {
      if (dot.classList.contains("spin")) return;
      const mine = ++version;
      const values = ids.map(id => $(id).value);
      set("spin", "测试中…");
      try {
        const r = kind === "llm" ? await App.TestLLMWithConfig(values[0], values[1]) : await App.TestMinerUWithConfig(values[0]);
        if (mine !== version || values.some((v,i) => v !== $(ids[i]).value)) return;
        set(r.status === "ok" ? "ok" : r.status === "info" ? "info" : r.status === "warning" ? "warning" : "bad", r.message);
        localLog(r.status === "ok" || r.status === "info" ? "info" : "warn", (kind === "llm" ? "LLM：" : "MinerU：") + r.message);
      } catch {
        if (mine === version) set("bad", "连接检测未完成，请重试");
      }
    });
    ids.forEach(id => $(id).addEventListener("input", () => { ++version; set("idle"); }));
  });
}

// bindCheckUpdate 设置页「关于与更新」卡：手动检查 GitHub 最新版本，
// 状态机与连接测试同款（空闲→检查中→结果）；Release 页外链走系统浏览器。
function bindCheckUpdate() {
  const btn = $("btn-check-update");
  const out = $("update-result");
  const status = $("about-status");
  let releaseUrl = "";
  // 短状态行内展示（紧跟版本号）；「有新版本」可点击直达 Release 页
  status.addEventListener("click", () => {
    if (status.classList.contains("new") && releaseUrl) rt.BrowserOpenURL(releaseUrl);
  });
  btn.addEventListener("click", async () => {
    if (btn.disabled) return;
    btn.disabled = true;
    btn.textContent = "检查中…";
    status.hidden = true;
    out.hidden = true; // 清掉上一轮可能残留的失败提示（失败→成功切换场景）
    out.classList.remove("bad");
    try {
      const info = await App.CheckUpdate();
      releaseUrl = info.url || "";
      if (info.has_update) {
        // 有新版本：仅行内短状态（可点击直达 Release 页），无独立结果行
        status.className = "about-status new";
        status.hidden = false;
        status.textContent = `🆕 有新版本 ${info.latest}`;
        localLog("info", `发现新版本 ${info.latest}`);
      } else {
        // 已是最新：一行短状态收尾
        status.className = "about-status ok";
        status.hidden = false;
        status.textContent = "✓ 已是最新";
        localLog("info", "已是最新版本");
      }
    } catch (e) {
      const raw = String(e);
      // 界面只显示用户可读的前缀（如「无法连接 GitHub（检查网络后重试）」）；
      // 约定：带细节的报错以「）: 」分隔可读部分与原始信息，完整细节进日志便于排查
      const sep = raw.indexOf("）: ");
      status.hidden = true;
      out.hidden = false;
      out.classList.add("bad");
      out.textContent = "检查失败：" + (sep >= 0 ? raw.slice(0, sep + 1) : raw);
      localLog("warn", "检查更新失败：" + raw);
    } finally {
      btn.disabled = false;
      btn.textContent = "检查更新";
    }
  });
  $("release-link").addEventListener("click", (e) => {
    e.preventDefault();
    rt.BrowserOpenURL(e.currentTarget.getAttribute("href"));
  });
}

// 模型名用于保存配置；弹层内的搜索词只筛选已拉取的模型，互不回写。
function bindFetchModels() {
  const btn = $("btn-fetch-models");
  const url = $("cfg-llm-url"), key = $("cfg-llm-key");
  const input = $("cfg-llm-model");
  const pop = $("model-pop");
  const search = $("model-search");
  const list = $("model-options");
  const count = pop.querySelector(".mp-count");
  const clear = pop.querySelector(".mp-clear");
  const empty = pop.querySelector(".mp-empty");
  const idleText = btn.textContent;
  let models = [];
  let pending = null;
  let recoveryBlocked = false;
  let feedbackTimer;
  let returningFocus = false;
  let activeOption = null;

  function highlight(option) {
    activeOption?.classList.remove("active");
    activeOption = option;
    if (!option) { search.removeAttribute("aria-activedescendant"); return; }
    option.classList.add("active");
    search.setAttribute("aria-activedescendant", option.id);
    option.scrollIntoView({block: "nearest"});
  }
  function renderResults() {
    const filter = search.value.trim().toLowerCase();
    const loading = pending !== null;
    const hits = loading ? [] : models.filter(m => !filter || m.toLowerCase().includes(filter));
    const current = input.value.trim();
    highlight(null);
    list.innerHTML = hits.map((m, i) => {
      const chosen = m === current;
      return `<div class="mp-item${chosen ? " cur" : ""}" id="model-option-${i}" role="option" aria-selected="${chosen}" data-m="${escAttr(m)}" title="${escAttr(m)}">
        <span class="mp-name">${esc(m)}</span>${chosen ? '<span class="mp-check" aria-hidden="true">✓</span>' : ""}</div>`;
    }).join("");
    list.scrollTop = 0;
    clear.hidden = search.value === "";
    count.textContent = loading ? "正在拉取模型…" : `${filter ? `找到 ${hits.length} 个 · ` : ""}共 ${models.length} 个模型`;
    empty.hidden = loading || hits.length !== 0;
  }
  function openPop(focusSearch = false) {
    search.value = "";
    pop.hidden = false;
    btn.setAttribute("aria-expanded", "true");
    search.setAttribute("aria-expanded", "true");
    renderResults();
    if (focusSearch) search.focus({preventScroll: true});
  }
  function closePop(returnFocus = false) {
    if (pop.hidden) return;
    if (pending) pending.autoOpen = false;
    pop.hidden = true;
    btn.setAttribute("aria-expanded", "false");
    search.setAttribute("aria-expanded", "false");
    highlight(null);
    if (returnFocus) {
      returningFocus = true;
      input.focus({preventScroll: true});
      returningFocus = false;
    }
  }
  function selectModel(option) {
    input.value = option.dataset.m;
    closePop(true);
    input.dispatchEvent(new Event("input", {bubbles: true}));
  }

  function syncButton() {
    btn.disabled = recoveryBlocked || pending !== null;
  }
  function invalidate() {
    // 作废的是本地等待状态；旧请求即使晚到也不会再更新界面。
    pending = null;
    models = [];
    closePop();
    list.replaceChildren();
    clearTimeout(feedbackTimer);
    btn.textContent = idleText;
    syncButton();
  }
  function setRecoveryBlocked(blocked) {
    if (blocked === recoveryBlocked) return;
    recoveryBlocked = blocked;
    if (blocked) invalidate();
    else syncButton();
  }

  btn.addEventListener("click", async () => {
    if (recoveryBlocked || pending) return;
    if (!pop.hidden) { closePop(); return; }
    clearTimeout(feedbackTimer);
    const request = { url: url.value, key: key.value, autoOpen: true };
    pending = request;
    syncButton();
    btn.textContent = "拉取中…";
    let fetched, failure = null;
    try {
      fetched = await App.FetchModelsWithConfig(request.url, request.key);
    } catch (e) {
      failure = String(e);
    }
    if (pending !== request) return;
    if (request.url !== url.value || request.key !== key.value) { invalidate(); return; }
    pending = null;
    syncButton();
    const focused = document.activeElement;
    if (failure !== null) {
      models = [];
      closePop(pop.contains(focused));
      btn.textContent = "拉取失败";
      localLog("error", "拉取模型失败：" + failure);
      feedbackTimer = setTimeout(() => { btn.textContent = idleText; }, 1600);
      return;
    }
    models = fetched;
    localLog("info", `已拉取 ${models.length} 个上游模型`);
    btn.textContent = `✓ ${models.length} 个`;
    feedbackTimer = setTimeout(() => { btn.textContent = idleText; }, 1800);
    if (!pop.hidden) {
      // 弹层已打开时只刷新结果，保留搜索词与焦点。
      renderResults();
    } else if (request.autoOpen && $("view-settings").classList.contains("active") &&
        (focused === btn || focused === document.body || focused === input)) {
      openPop(focused !== input);
    }
  });
  [url, key].forEach(el => el.addEventListener("input", invalidate));
  input.addEventListener("focus", () => { if (!returningFocus && models.length && pop.hidden) openPop(); });
  input.addEventListener("input", () => closePop());
  input.addEventListener("keydown", e => {
    if (e.key !== "ArrowDown" || e.isComposing || e.keyCode === 229 || !models.length) return;
    e.preventDefault();
    if (pop.hidden) openPop(true);
    else search.focus({preventScroll: true});
  });
  search.addEventListener("input", renderResults);
  search.addEventListener("keydown", e => {
    if (e.isComposing || e.keyCode === 229) return;
    if (e.key === "Enter" && activeOption) {
      e.preventDefault();
      selectModel(activeOption);
    } else if ((e.key === "ArrowDown" || e.key === "ArrowUp") && list.childElementCount) {
      e.preventDefault();
      const down = e.key === "ArrowDown";
      highlight((down ? activeOption?.nextElementSibling : activeOption?.previousElementSibling)
        || (down ? list.firstElementChild : list.lastElementChild));
    }
  });
  clear.addEventListener("click", () => {
    search.value = "";
    search.focus({preventScroll: true});
    renderResults();
  });
  pop.querySelector(".mp-close").addEventListener("click", () => closePop(true));
  list.addEventListener("click", e => {
    const option = e.target.closest(".mp-item");
    if (option) selectModel(option);
  });
  function dismissOutside(e) {
    if (!pop.hidden && !pop.contains(e.target) && e.target !== input && !btn.contains(e.target)) closePop();
  }
  document.addEventListener("pointerdown", dismissOutside);
  document.addEventListener("focusin", dismissOutside);
  document.addEventListener("keydown", e => {
    if (e.key !== "Escape" || pop.hidden || e.isComposing || e.keyCode === 229) return;
    e.preventDefault();
    closePop(pop.contains(document.activeElement));
  });
  return { invalidate, setRecoveryBlocked };
}

// 主题：默认浅色（light），选择存 localStorage；切换平滑过渡
function applyTheme(t) {
  document.documentElement.dataset.theme = t;
  const tip = t === "light" ? "切换为深色" : "切换为浅色";
  $("btn-theme").title = tip;
  $("btn-theme").setAttribute("aria-label", tip);
  try { localStorage.setItem("literature-theme", t); } catch (e) { /* 忽略 */ }
}
function bindTheme() {
  applyTheme(localStorage.getItem("literature-theme") || "light");
  $("btn-theme").addEventListener("click", () => {
    applyTheme(document.documentElement.dataset.theme === "light" ? "dark" : "light");
  });
}

const EYE_SHOW_SVG = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M2 12s3.5-6 10-6 10 6 10 6-3.5 6-10 6-10-6-10-6Z"/><circle cx="12" cy="12" r="2.8"/></svg>';
const EYE_HIDE_SVG = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M3 3l18 18"/><path d="M10.6 10.6a2.8 2.8 0 0 0 3.8 3.8"/><path d="M9.9 5.2A10.7 10.7 0 0 1 12 5c6.5 0 10 7 10 7a17.5 17.5 0 0 1-3.2 4.3"/><path d="M6.6 6.6A17.7 17.7 0 0 0 2 12s3.5 7 10 7a10.4 10.4 0 0 0 4.5-1"/></svg>';

// bindPasswordToggles 为凭据输入框绑定明文/掩码切换按钮（不改动输入值与自动保存逻辑）。
function bindPasswordToggles() {
  document.querySelectorAll("[data-toggle-pw]").forEach((btn) => {
    btn.innerHTML = EYE_SHOW_SVG;
    btn.addEventListener("click", () => {
      const inp = $(btn.dataset.togglePw);
      if (!inp) return;
      const show = inp.type === "password";
      inp.type = show ? "text" : "password";
      syncFieldOverflow(inp);
      btn.innerHTML = show ? EYE_HIDE_SVG : EYE_SHOW_SVG;
      btn.setAttribute("aria-pressed", String(show));
    });
  });
}

// bindOutputDirActions 绑定归档目录的选择与资源管理器打开按钮；输入框留空时回查后端当前默认目录。
function bindOutputDirActions() {
  const pick = $("btn-outdir-pick");
  if (pick) {
    pick.addEventListener("click", async () => {
      try {
        const dir = await App.PickDirectory();
        if (!dir) return;
        const inp = $("cfg-outdir");
        inp.value = dir;
        inp.dispatchEvent(new Event("input", { bubbles: true }));
        inp.dispatchEvent(new Event("blur", { bubbles: true }));
      } catch (e) {
        localLog("error", "选择目录失败：" + e);
      }
    });
  }
  const open = $("btn-outdir-open");
  if (open) {
    open.addEventListener("click", async () => {
      if (openPathInFlight) return;
      openPathInFlight = true;
      try {
        let dir = ($("cfg-outdir").value || CFG.export?.output_dir || "").trim();
        if (!dir) {
          try { dir = ((await App.GetConfig())?.export?.output_dir || "").trim(); } catch {}
        }
        if (!dir) {
          await showModal({ icon: "warn", title: "暂无可打开的目录", body: "请先通过「选择目录」指定归档位置。" });
          return;
        }
        if (typeof App.LocatePath === "function") {
          const res = await App.LocatePath(dir, "dir", "");
          if (res && res.status !== "ok") {
            const shown = res.path || dir;
            if (res.status === "invalid_path") {
              localLog("warn", `归档路径格式不正确（${shown}）：${res.message || ""}`);
              await showModal({
                icon: "warn",
                title: "归档路径格式不正确",
                body: `路径 <code>${esc(shown)}</code> 不是完整的绝对路径。请填写完整路径（例如 <code>D:\\Literature Library</code>）或通过「选择目录」选取。`,
              });
            } else if (res.status === "missing") {
              localLog("warn", `归档目录尚未创建（${shown}）：${res.message || ""}`);
              await showModal({
                icon: "warn",
                title: "目录尚未创建",
                body: `路径 <code>${esc(shown)}</code> 当前不存在（默认归档目录会在首次处理文献时自动建立）。`,
              });
            } else if (res.status === "busy" || res.status === "timeout") {
              const title = res.status === "busy" ? "上一次定位仍在进行中" : "资源管理器仍在处理中";
              const detail = res.message || "系统资源管理器仍在处理上一次操作，请稍候后再试。";
              localLog("warn", `${title}（${shown}）：${detail}`);
              await showModal({
                icon: "warn",
                title,
                body: `${res.status === "timeout" ? `路径：<code>${esc(shown)}</code><br>` : ""}${esc(detail)}`,
              });
            } else {
              const detail = res.message || "目录不可访问或打开失败";
              localLog("warn", `无法打开归档目录（${shown}）：${detail}`);
              await showModal({
                icon: "warn",
                title: "无法打开归档目录",
                body: `路径 <code>${esc(shown)}</code> 无法访问或打开失败。<br>${esc(detail)}`,
              });
            }
          }
        } else {
          await App.OpenPath(dir);
        }
      } catch (e) {
        const msg = String(e || "未知错误");
        localLog("error", `打开归档目录失败：${msg}`);
        await showModal({
          icon: "bad",
          title: "无法打开归档目录",
          body: `${esc(msg)}`,
        });
      } finally {
        openPathInFlight = false;
      }
    });
  }
}

// bindSidebarStatusClick 在配置未完成或保存失败时，支持点击侧栏状态跳转至设置页顶部。
function bindSidebarStatusClick() {
  const sb = $("sidebar-status");
  if (!sb) return;
  const openSettings = () => {
    if (!sb.classList.contains("needs-setup")) return;
    document.querySelector('.nav-item[data-view="settings"]')?.click();
    const main = document.querySelector(".main");
    if (main) main.scrollTop = 0;
  };
  sb.addEventListener("click", openSettings);
  sb.addEventListener("keydown", (e) => {
    if (e.key === "Enter" || e.key === " ") { e.preventDefault(); openSettings(); }
  });
}

const INFO_ICON_SVG = '<svg viewBox="0 0 20 20" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="10" cy="10" r="7.5"/><path d="M10 9.2v4.3"/><circle cx="10" cy="6.5" r=".8" fill="currentColor" stroke="none"/></svg>';

// bindInfoTips 为设置页的 (i) 说明图标注入统一矢量图标并挂载悬停/聚焦/点击提示浮层。
function bindInfoTips() {
  const tipEl = $("ui-tooltip");
  if (!tipEl) return;
  const mainEl = document.querySelector(".main");
  const visibleTop = () => (mainEl ? mainEl.getBoundingClientRect().top : 0);
  let activeBtn = null;
  let pinnedBtn = null;
  let hoverTimer = 0;

  function positionTip(btn) {
    const rect = btn.getBoundingClientRect();
    tipEl.style.left = "0px";
    tipEl.style.top = "0px";
    const tw = tipEl.offsetWidth;
    const th = tipEl.offsetHeight;
    const pad = 10;
    const topPad = Math.max(pad, visibleTop() + 6);
    let left = rect.left + rect.width / 2 - tw / 2;
    left = Math.max(pad, Math.min(window.innerWidth - tw - pad, left));
    let top = rect.top - th - 8;
    if (top < topPad) top = Math.min(window.innerHeight - th - pad, rect.bottom + 8);
    tipEl.style.left = Math.round(left) + "px";
    tipEl.style.top = Math.round(top) + "px";
  }

  function showTip(btn, pin = false) {
    clearTimeout(hoverTimer);
    const text = btn?.dataset.tip;
    if (!text) return;
    if (activeBtn && activeBtn !== btn) {
      activeBtn.classList.remove("open");
      activeBtn.setAttribute("aria-expanded", "false");
      activeBtn.removeAttribute("aria-describedby");
    }
    activeBtn = btn;
    // 同一图标的悬停或聚焦不能撤销点击固定；只有关闭或切换图标才清除。
    pinnedBtn = pin || pinnedBtn === btn ? btn : null;
    btn.classList.add("open");
    btn.setAttribute("aria-expanded", "true");
    btn.setAttribute("aria-describedby", "ui-tooltip");
    tipEl.textContent = text;
    tipEl.hidden = false;
    positionTip(btn);
  }

  function hideTip(force = false) {
    clearTimeout(hoverTimer);
    if (!force && pinnedBtn && activeBtn === pinnedBtn) return;
    if (activeBtn) {
      activeBtn.classList.remove("open");
      activeBtn.setAttribute("aria-expanded", "false");
      activeBtn.removeAttribute("aria-describedby");
    }
    activeBtn = null;
    pinnedBtn = null;
    tipEl.hidden = true;
  }

  document.querySelectorAll(".info-tip").forEach((btn) => {
    btn.innerHTML = INFO_ICON_SVG;
    btn.setAttribute("aria-expanded", "false");
    btn.addEventListener("mouseenter", () => {
      if (pinnedBtn) return;
      clearTimeout(hoverTimer);
      hoverTimer = setTimeout(() => showTip(btn, false), 90);
    });
    btn.addEventListener("mouseleave", () => {
      clearTimeout(hoverTimer);
      if (pinnedBtn !== btn) hideTip(false);
    });
    btn.addEventListener("focus", () => showTip(btn, false));
    btn.addEventListener("blur", () => {
      if (pinnedBtn === btn) pinnedBtn = null;
      hideTip(true);
    });
    btn.addEventListener("click", (e) => {
      e.preventDefault();
      e.stopPropagation();
      if (pinnedBtn === btn) hideTip(true);
      else showTip(btn, true);
    });
  });

  document.addEventListener("pointerdown", (e) => {
    if (pinnedBtn && !e.target.closest(".info-tip")) hideTip(true);
  });
  document.addEventListener("keydown", (e) => {
    if (e.key === "Escape" && activeBtn) hideTip(true);
  });
  mainEl?.addEventListener("scroll", () => {
    if (!activeBtn || tipEl.hidden) return;
    const r = activeBtn.getBoundingClientRect();
    // 滚动取整与小数布局可相差半像素，上沿留 1px 余量，避免误清除点击固定。
    const topTolerance = 1;
    // 图标滚入标题栏遮挡区（高于 .main 可视顶边）或超出视口底部时立即收起，防浮层悬停在标题栏上
    if (r.top < visibleTop() - topTolerance || r.top > window.innerHeight) {
      hideTip(true);
      return;
    }
    positionTip(activeBtn);
  }, { passive: true });
  window.addEventListener("resize", () => {
    if (activeBtn && !tipEl.hidden) positionTip(activeBtn);
  });
}

const OVERFLOW_PREVIEW_IDS = new Set(["cfg-llm-url", "cfg-llm-model", "cfg-outdir"]);

function syncFieldOverflow(el) {
  const overflows = !!el.value && el.scrollWidth > el.clientWidth + 1;
  el.classList.toggle("is-overflowing", overflows);
  // 凭据不生成悬停提示，包括以明文显示时。
  if (overflows && OVERFLOW_PREVIEW_IDS.has(el.id)) el.title = el.value;
  else el.removeAttribute("title");
}

function syncOverflowFields() {
  document.querySelectorAll(".overflow-field > input").forEach(syncFieldOverflow);
}

// 隐藏视图宽度为 0，故同时在切入设置页、加载配置及尺寸改变时重算。
function bindOverflowFields() {
  for (const el of document.querySelectorAll(".overflow-field > input")) {
    const sync = () => syncFieldOverflow(el);
    for (const event of ["input", "mouseenter", "focus", "blur"]) el.addEventListener(event, sync);
  }
  window.addEventListener("resize", syncOverflowFields);
}

window.addEventListener("DOMContentLoaded", async () => {
  try {
    bindTheme();
    bindPasswordToggles();
    bindInfoTips();
    bindOverflowFields();
    bindOutputDirActions();
    bindSidebarStatusClick();
    modelPicker = bindFetchModels();
    bindConnTests();
    bindCheckUpdate();
    bindTitlebar();
    bindNav();
    bindDrop();
    bindModeSwitch();
    bindQueueButtons();
    bindAutosave();
    bindSwatches();
    bindLog();
    bindRulesStatic();
    // 侧栏底部 GitHub 入口：走系统默认浏览器（WebView 内不能开外链）
    $("repo-link").addEventListener("click", (e) => {
      e.preventDefault();
      rt.BrowserOpenURL(e.currentTarget.getAttribute("href"));
    });
    // MinerU API 管理直达
    $("mineru-link").addEventListener("click", (e) => {
      e.preventDefault();
      rt.BrowserOpenURL(e.currentTarget.getAttribute("href"));
    });
    // 队列开始/暂停开关
    $("btn-queue-toggle").addEventListener("click", async () => {
      try {
        if (QUEUE_STATE.running) await App.QueuePause();
        else { if (!(await requireSettingsSaved())) return; await App.QueueStart(); }
        renderQueue();
      } catch (e) {
        localLog("error", "队列操作失败：" + e);
        await showModal({ icon: "warn", title: "队列操作失败", body: esc(String(e)) });
      }
    });
    rt.EventsOn("task:update", scheduleQueueRefresh);
    rt.EventsOn("queue:change", () => renderQueue());
    rt.EventsOn("log:line", (line) => appendLog(line));
    await loadSettings();
    initSettingsBaseline();
    await checkConfigRecovery();
    settingsReady = !settingsRecoveryBlocked; syncRuleControls(); syncGlossaryResetBtn();
    if (App.FrontendReady) await App.FrontendReady();
    renderQueue();
    const tail = await App.GetLogTail();
    logLines = tail.slice();
    renderLog();
    positionModePill();
    // 版本号单一来源：Go 侧 internal/version 经绑定给出；壳缺失时退化为 ?
    let VER = "?";
    try { VER = await App.Version(); } catch (e) { /* 无绑定时显示 ? */ }
    $("about-version").textContent = VER;
    sidebarVersion = VER;
    renderSidebarStatus();
  } catch (e) {
    // 初始化链断裂时状态栏会永远停在 index.html 的占位文案「引擎启动中…」，
    // 这里把真实错误亮出来，避免启动故障伪装成正常状态
    console.error("初始化失败", e);
    $("sidebar-status").innerHTML =
      `<span style="color:var(--bad)">●</span> 启动异常：` + esc(String(e)).slice(0, 120);
  }
});
