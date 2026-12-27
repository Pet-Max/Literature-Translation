// GUI 预览模拟壳：在不启动 Wails 运行时的情况下渲染真实前端（视觉验收用）
window.__MOCK = true;
const _bs = String.fromCharCode(92);

// ?empty：空队列演示态（README 预览图用）
const EMPTY = new URLSearchParams(location.search).has("empty");
// ?fontnull：FontList 返回 null（Go nil 切片的 JSON 形态），回归 FontList 返回 null 时的前端兼容
const FONTNULL = new URLSearchParams(location.search).has("fontnull");
// ?updatefail：CheckUpdate 抛错（reject），覆盖检查更新失败路径
const UPDATEFAIL = new URLSearchParams(location.search).has("updatefail");
// MOCK_VERSION 由 overlay_server.mjs 从 internal/version/version.go 动态注入；孤立打开时回退占位
const MOCK_VERSION = window.__APP_VERSION__ || "v0.0.0";

const MOCK_TASKS = [
  {
    id: "T0", code: "K003", kind: "md", source_lang: "en",
    source_path: "D:" + _bs + "Demo" + _bs + "Library" + _bs + "K003_example.md",
    status: "等待", stage: "等待处理",
    done: 0, total: 0, failed: 0, refs_kept: 0,
    out_pdf: "", zh_md: "", work_dir: "", err: "",
  },
  {
    id: "T1", code: "L044", kind: "md", source_lang: "en",
    source_path: "D:" + _bs + "Demo" + _bs + "Library" + _bs + "L044_example.md",
    status: "翻译中", stage: "翻译中",
    done: 12, total: 34, failed: 0, refs_kept: 0,
    out_pdf: "", zh_md: "", work_dir: "", err: "",
  },
  {
    id: "T2", code: "L001", kind: "pdf", source_lang: "en",
    source_path: "D:" + _bs + "Demo" + _bs + "Library" + _bs + "L001_example.pdf",
    status: "完成", stage: "完成",
    done: 37, total: 37, failed: 0, refs_kept: 26,
    out_pdf: "D:" + _bs + "Demo" + _bs + "Library" + _bs + "L001" + _bs + "L001_zh.pdf",
    zh_md: "D:" + _bs + "Demo" + _bs + "Library" + _bs + "L001" + _bs + "L001_zh.md",
    work_dir: "D:" + _bs + "Demo" + _bs + "Library" + _bs + "L001", err: "",
  },
  {
    id: "T3", code: "L016", kind: "pdf", source_lang: "en",
    source_path: "D:" + _bs + "Demo" + _bs + "Library" + _bs + "L016_example.pdf",
    status: "失败", stage: "解析中",
    done: 0, total: 0, failed: 0, refs_kept: 0,
    out_pdf: "", zh_md: "", work_dir: "",
    err: "MinerU Token 无效（请到 mineru.net「API 管理」页重新生成并核对）",
  },
];

const TASKS = EMPTY ? [] : MOCK_TASKS;

const MOCK_LOGS = [
  { time: "10:41:02", level: "info", msg: "MinerU 精准解析（vlm 模式）…" },
  { time: "10:42:37", level: "info", msg: "解析完成，用时 88 秒" },
  { time: "10:44:12", level: "warn", msg: "第 7 段 $ 配对数 8 ≠ 10，已将错误反馈模型（第 1 次）" },
  { time: "10:44:19", level: "info", msg: "第 7 段重试通过 ✓" },
  { time: "10:46:03", level: "error", msg: "第 21 段连续 3 次校验失败，已标记待人工处理" },
  { time: "10:47:55", level: "info", msg: "译文 33/34 段完成，等待失败段处理后统一排版" },
];

// 出厂双预设文案与 internal/config 的 DefaultRules / GeneralRules 保持同源
// （前端「恢复本条默认」按预设名区分还原源：物理→MOCK_IRON，其余→MOCK_GENERAL）。
const MOCK_IRON = "你是一名物理学/学术文献翻译引擎。将用户消息中的 Markdown 学术文本完整、准确地翻译为流畅严谨的简体中文，严格遵守：\n\n1. 占位符与公式：⟦F1⟧、⟦F2⟧ 这类 ⟦F数字⟧ 占位符（代表公式、代码块、图片）必须原样保留，不得增删、改写或解读；独立成段的占位符保持原段落位置，行内占位符可随中文语序自然调整但须保持准确对应。不要擅自增删 $ / $$ 公式定界符。\n2. 忠实与单位：逐句完整翻译，不遗漏、不概括、不增补；按中文学术习惯合理调整长难句语序。首次出现的「全称（缩写）」保留英文缩写；数值后的国际单位与统计记号（如 nm、m/s、mg/kg、p < 0.05）保持原符号，不译成汉字单位。\n3. 引用与结构标签：Eq./Equation、Fig./FIG./Figure、Table/TABLE、Ref.、arXiv/DOI 及附录编号（如 Fig. S1、S IV）等交叉引用标记连同编号保留原样，不翻译标记词，也不在前面重复加「如图/见表」（写作「见 Fig. 1」而非「如图 Fig. 1」）；章节与习题标签统一中译（Chapter→第 N 章、Section/Sec.→第 N 节、Exercise→习题）。\n4. Markdown 与表格：保持标题层级（# 数量）、列表、引用块、链接、表格与原文一一对应；标题译文简洁忠实。链接仅译显示文字，URL 保持原样且 ] 与 ( 间不加空格；加粗/斜体紧贴中文引号或括号时将全角标点置于标记外侧。表格逐行保持竖线 |、列数、分隔行及单元格内 \\| 不变，单元格内不换行，不新增 <br> 等 HTML 标签；<sup>/<sub> 仅用于短角标或化学式，切勿将普通中文词句放入 <sup>/<sub> 内。\n5. 物理记号与代码：狄拉克记号（|00⟩、⟨01|）、希腊字母（Λ、Ω、ψ）、上下标变量、行内代码（反引号 `...`），以及无法识别的乱码字符均原样保留，不翻译、不删除、不猜测含义、不改写。\n6. 人名与专名：历史著名学者与定名概念统一采用学界通用中译（如 Schrödinger→薛定谔、von Neumann→冯·诺依曼、Bayes→贝叶斯）；正文引用的论文作者与作者栏保留原文姓氏（如 Smith et al.→Smith 等），英文姓名间保留半角逗号；无通用中译的专名保留原文。若遇参考文献条目，保留原文不译。\n7. 术语统一：若下方提供术语表，严格按表统一译名（含单复数与大小写变体）；未列出的专业术语采用该学科规范中文译名并保持全篇前后一致，不随意混用不同译法或中途夹杂英文原词。\n8. 只输出译文本身。不要任何解释、前言、结语、思考过程或外层代码围栏包裹。";

const MOCK_GENERAL = "你是一名学术文献翻译引擎。将用户消息中的 Markdown 学术文本完整、准确地翻译为流畅严谨的简体中文，严格遵守：\n\n1. 占位符与公式：⟦F1⟧、⟦F2⟧ 这类 ⟦F数字⟧ 占位符（代表公式、代码块、图片）必须原样保留，不得增删、改写或解读；独立成段的占位符保持原段落位置，行内占位符可随中文语序自然调整但须保持准确对应。不要擅自增删 $ / $$ 公式定界符。\n2. 忠实与单位：逐句完整翻译，不遗漏、不概括、不增补；按中文学术习惯合理调整长难句语序。首次出现的「全称（缩写）」保留英文缩写；数值后的国际单位与统计记号（如 nm、m/s、mg/kg、p < 0.05）保持原符号，不译成汉字单位。\n3. 引用与结构标签：Eq./Equation、Fig./FIG./Figure、Table/TABLE、Ref.、arXiv/DOI 及附录编号（如 Fig. S1、S IV）等交叉引用标记连同编号保留原样，不翻译标记词，也不在前面重复加「如图/见表」（写作「见 Fig. 1」而非「如图 Fig. 1」）；章节与习题标签统一中译（Chapter→第 N 章、Section/Sec.→第 N 节、Exercise→习题）。\n4. Markdown 与表格：保持标题层级（# 数量）、列表、引用块、链接、表格与原文一一对应；标题译文简洁忠实。链接仅译显示文字，URL 保持原样且 ] 与 ( 间不加空格；加粗/斜体紧贴中文引号或括号时将全角标点置于标记外侧。表格逐行保持竖线 |、列数、分隔行及单元格内 \\| 不变，单元格内不换行，不新增 <br> 等 HTML 标签；<sup>/<sub> 仅用于短角标或化学式，切勿将普通中文词句放入 <sup>/<sub> 内。\n5. 学科记号与代码：行内代码（反引号 `...`）、代码标识符与文件路径、数学/物理记号（|00⟩、⟨01|、希腊字母、上下标变量）、化学式（H<sub>2</sub>O）、生物拉丁学名与基因名斜体（*E. coli*、*BRCA1*），以及无法识别的乱码字符均原样保留，不翻译、不删除、不猜测含义、不改写。\n6. 人名与专名：历史著名学者与定名概念统一采用学界通用中译（如 Schrödinger→薛定谔、von Neumann→冯·诺依曼、Bayes→贝叶斯）；正文引用的论文作者与作者栏保留原文姓氏（如 Smith et al.→Smith 等），英文姓名间保留半角逗号；无通用中译的专名保留原文。若遇参考文献条目，保留原文不译。\n7. 术语统一：若下方提供术语表，严格按表统一译名（含单复数与大小写变体）；未列出的专业术语采用该学科规范中文译名并保持全篇前后一致，不随意混用不同译法或中途夹杂英文原词。\n8. 只输出译文本身。不要任何解释、前言、结语、思考过程或外层代码围栏包裹。";

const MOCK_CFG = {
  mineru: { token: "eyJ…demo", model_version: "vlm" },
  llm: { base_url: "https://open.bigmodel.cn/api/paas/v4", api_key: "sk-demo", model: "glm-4.6", concurrency: 3 },
  rules: {
    active: "物理",
    presets: [
      { name: "物理", text: MOCK_IRON },
      { name: "通用学术", text: MOCK_GENERAL },
    ],
    user_global: "",
  },
  glossary: [
    { en: "Schrödinger equation", zh: "薛定谔方程" },
  ],
  export: {
    engine: "webview2", bilingual: false, toc: false, typst_formula_fallback: false, two_column: false,
    font_preset: "lxgw", user_font: "",
    font_preset_typst: "songti", user_font_typst: "",
    output_dir: "",
  },
  translate: { skip_references: true },
  repair: { spelling: true, symbols: true },
  user_fonts: [],
};

// 将模拟配置持久化在当前会话中，并支持注入保存失败与延迟。
const cloneMock = v => JSON.parse(JSON.stringify(v));
const savedMock = sessionStorage.getItem("literature-settings-mock");
if (savedMock) Object.assign(MOCK_CFG, JSON.parse(savedMock));
window.__settingsMock = {failSaves:false, delay:0, calls:[], closed:false, ready:false};
const mockState = window.__settingsMock;
 mockState.corrupt = new URLSearchParams(location.search).has("corrupt");
 mockState.hasBackup = true;
const mergeMock = (a,b) => { const out = {...a}; for (const [k,v] of Object.entries(b)) out[k] = v && typeof v === "object" && !Array.isArray(v) ? mergeMock(a[k] || {},v) : v; return out; };
const waitMock = () => new Promise(r => setTimeout(r,mockState.delay));
const cleanMock = s => String(s || "").trim().replace(/^"|"$/g, "").replace(/^bearer\s+/i, "").trim();
const mockApp = {
  QueueList: async () => {
    if (typeof mockState.queueList === "function") {
      return cloneMock(await mockState.queueList());
    }
    return TASKS;
  },
  QueueAddPDF: async (paths, mode) => {
    if (mode === "export") throw new Error("导出模式仅支持 MD 文件");
    if (mode === "translate") throw new Error("翻译模式跳过解析，仅收 MD；PDF 请用自动档");
    for (const p of paths || []) {
      TASKS.push({id:"T"+Date.now()+Math.random(),code:"X002",kind:"pdf",mode:"auto",source_lang:"en",source_path:p,status:"等待",stage:"待开始",done:0,total:0,failed:0,refs_kept:0,out_pdf:"",zh_md:"",work_dir:"",err:""});
    }
    return [];
  },
  InspectMDFiles: async (paths) => (paths || []).map((p) => {
    const zh = /中文|_zh/.test(p);
    return { path: p, name: p.split(/[\\/]/).pop(), is_chinese: zh, cjk_ratio: zh ? 0.45 : 0.0 };
  }),
  QueueAddMD: async (paths, mode) => {
    for (const p of paths || []) {
      const zh = /中文|_zh/.test(p);
      const kind = mode === "export" ? "export" : mode === "force_translate" ? "md" : (zh && mode !== "translate" ? "export" : "md");
      if (mode === "translate" && zh) throw new Error("翻译模式仅收英文 MD；中文 MD 请用导出");
      const taskMode = mode === "force_translate" ? "translate" : (mode || "auto");
      TASKS.push({id:"T"+Date.now()+Math.random(),code:"X001",kind,mode:taskMode,source_lang:zh?"zh":"en",source_path:p,status:"等待",stage:"待开始",done:0,total:0,failed:0,refs_kept:0,out_pdf:"",zh_md:"",work_dir:"",err:""});
    }
    return [];
  },
  QueueRetry: async (id) => {
    mockState.calls.push({method:"retry",id});
    const t = TASKS.find((x) => x.id === id);
    if (!t) return null;
    const isDedicated = Boolean(t.retry_only_export);
    if (isDedicated && !t.retry_override) {
      throw new Error("专用重导任务缺少原有效导出选项快照，无法重新排队，不会重新触发解析和翻译");
    }
    if (isDedicated && t.status === "完成" && !t.retry_snapshot) {
      throw new Error("该 WebView2 重导任务已完成且快照已清理，如需再次导出请重新发起排版");
    }
    t.status = "等待";
    t.stage = isDedicated ? "重新排队（WebView2 重导）" : "重新排队";
    t.err = "";
    t.done = 0;
    t.total = 0;
    t.failed = 0;
    t.out_pdf = "";
    t.zh_md = "";
    t.export_report = undefined;
    t.can_retry_webview2 = false;
    t.retry_webview2_why = "";
    t.retried_to_task_id = "";
    if (isDedicated) {
      t.export_engine = "webview2";
      t.retry_override = {...cloneMock(t.retry_override), engine: "webview2"};
    } else {
      t.work_dir = "";
      t.export_engine = "";
      t.export_options = undefined;
      t.retry_override = undefined;
      t.retry_only_export = false;
    }
    t.attempt = (t.attempt || 0) + 1;
    return cloneMock(t);
  },
  QueueRetryWithWebView2: async (id) => {
    mockState.calls.push({method:"retry-webview2",id});
    await waitMock();
    if (mockState.corrupt) throw new Error("请先恢复配置，再发起重导");
    if (mockState.webview2Unavailable) throw new Error("当前系统缺少可用的 WebView2 Runtime，无法用 WebView2 重新导出");
    const src = TASKS.find((x) => x.id === id);
    if (!src) throw new Error("未找到失败任务 " + id);
    if (src.status !== "失败" || !src.can_retry_webview2) {
      throw new Error(src.retry_webview2_why || "该任务当前不满足用 WebView2 重新导出的条件");
    }
    if (src.retried_to_task_id) {
      const existing = TASKS.find((x) => x.id === src.retried_to_task_id);
      if (existing && existing.status !== "完成" && existing.status !== "失败") {
        throw new Error("已存在进行中或排队中的 WebView2 重导任务，请勿重复点击");
      }
    }
    const ov = cloneMock(src.export_options || { engine: "typst", font_preset: "songti", two_column: false });
    ov.engine = "webview2";
    const created = {
      id: "TWV" + Date.now() + "_" + TASKS.length,
      code: src.code,
      kind: src.kind,
      mode: src.mode || "export",
      source_lang: src.source_lang || "zh",
      source_path: src.source_path,
      work_dir: src.work_dir || "",
      status: "等待",
      stage: "待开始（WebView2 重导）",
      done: 0, total: 0, failed: 0, refs_kept: 0,
      out_pdf: "", zh_md: "", err: "",
      export_engine: "webview2",
      retry_from_task_id: src.id,
      retry_override: ov,
      retry_only_export: true,
    };
    src.retried_to_task_id = created.id;
    TASKS.push(created);
    return cloneMock(created);
  },
  QueueRemove: async (id) => {
    const idx = TASKS.findIndex((t) => t.id === id);
    if (idx >= 0) TASKS.splice(idx, 1);
  },
  QueueClearFinished: async () => {
    mockState.calls.push({method:"clear-finished"});
    if (typeof mockState.clearFinished === "function") {
      return cloneMock(await mockState.clearFinished());
    }
    const kept = TASKS.filter((t) => t.status !== "完成" && t.status !== "失败");
    TASKS.splice(0, TASKS.length, ...kept);
    return cloneMock(TASKS);
  },
  GetConfig: async () => cloneMock(MOCK_CFG),
  GetConfigLoadState: async () => ({ready:!mockState.corrupt,message:mockState.corrupt ? "配置读取失败，原文件已保留" : "",has_backup:!!mockState.hasBackup}),
  RecoverConfig: async action => {
    mockState.calls.push({method:"recover",action});
    if (mockState.recoveryFails || (action==="reload" && mockState.corrupt)) throw new Error("模拟恢复失败");
    if(action==="restore_backup" && !mockState.hasBackup) throw new Error("没有有效备份");
    if (mockState.recoveryConfig) Object.assign(MOCK_CFG,cloneMock(mockState.recoveryConfig));
    mockState.corrupt=false;
    sessionStorage.setItem("literature-settings-mock",JSON.stringify(MOCK_CFG));
    return cloneMock(MOCK_CFG);
  },
  UpdateSettings: async patch => {
    const captured = cloneMock(patch); mockState.calls.push({method:"save",patch:cloneMock(captured)});
    await waitMock();
    if (mockState.failSaves || mockState.corrupt) throw new Error("模拟磁盘写入失败");
    const rules = captured.rules, edits = rules?.edits || [];
    if (rules) delete rules.edits;
    const next = mergeMock(MOCK_CFG,captured);
    if (rules) {
      if (rules.presets && edits.length) throw new Error("不能同时替换整组预设和修改单条预设");
      next.rules = cloneMock(next.rules);
      for (const {before, after, position = 0} of edits) {
        const i = next.rules.presets.findIndex(p => p.name === (before ?? after).name);
        const old = next.rules.presets[i];
        if (before ? (!old || old.text !== before.text || old.draft_text !== before.draft_text) : i !== -1) throw new Error("预设已被其他窗口修改或删除，请重新读取规则后再修改");
        const pos = Math.max(0, Math.min(position, next.rules.presets.length));
        next.rules.presets.splice(before ? i : pos, before ? 1 : 0, ...(after ? [cloneMock(after)] : []));
      }
      if (!next.rules.presets.length) throw new Error("至少保留一套规则预设");
      const seen = new Set();
      for (const p of next.rules.presets) {
        const name = String(p.name || "").replace(/\n/g, " ").trim();
        if (!name || [...name].length > 20 || seen.has(name)) throw new Error("预设名称应唯一，且为 1–20 个字符");
        seen.add(name);
      }
      if (!next.rules.presets.some(p => p.name === next.rules.active)) {
        if (rules.active !== undefined) throw new Error("目标预设已不存在，请重新读取规则后再应用");
        next.rules.active = next.rules.presets[0].name;
      }
    }
    if (next.glossary_rows) next.glossary = next.glossary_rows.filter(g=>g.en.trim() && g.zh.trim()).map(g=>({en:g.en.trim(),zh:g.zh.trim()}));
    next.mineru.token = cleanMock(next.mineru.token); next.llm.api_key = cleanMock(next.llm.api_key);
    next.llm.base_url = next.llm.base_url.trim().replace(/\/+$/, "");
    Object.assign(MOCK_CFG,next);
    sessionStorage.setItem("literature-settings-mock",JSON.stringify(MOCK_CFG));
    return cloneMock(MOCK_CFG);
  },
  TestLLMWithConfig: async (url,key) => {
    mockState.calls.push({method:"llm",url,key}); await waitMock();
    return {status:"ok",message:"模型列表接口连通 · 15 个模型",model_count:15};
  },
  TestMinerUWithConfig: async token => {
    const result=cloneMock(mockState.mineruResult || {status:"ok",message:"Token 有效，服务连通 · 解析功能待验证"});
    mockState.calls.push({method:"mineru",token}); await waitMock();
    return result;
  },
  DefaultGlossary: async () => cloneMock([{en:"Schrödinger equation",zh:"薛定谔方程"}]),
  ResetGlossaryToDefault: async () => mockApp.UpdateSettings({glossary_rows:[{en:"Schrödinger equation",zh:"薛定谔方程"}]}),
  FetchModelsWithConfig: async (url,key) => {
    const models=cloneMock(mockState.models || ["glm-4.6","glm-5.3-flash","glm-5.3","deepseek-v3"]);
    mockState.calls.push({method:"models",url,key}); await waitMock(); return models;
  },
  Version: async () => MOCK_VERSION,
  CheckUpdate: async () => UPDATEFAIL
    ? Promise.reject("无法连接 GitHub（检查网络后重试）: Get \"https://api.github.com/repos/Pet-Max/Literature-Translation/releases/latest\": dial tcp 203.0.113.9:443: i/o timeout")
    : {has_update:false,current:MOCK_VERSION,latest:MOCK_VERSION,url:""},
  IronRules: async () => MOCK_IRON,
  GeneralRules: async () => MOCK_GENERAL,
  PickFiles: async () => [],
  QueueState: async () => ({running:false,paused:true,pending:EMPTY ? 0:2}),
  QueueStart: async () => {
    if (mockState.queueStartError) throw new Error(mockState.queueStartError);
    mockState.calls.push({method:"start",config:cloneMock(MOCK_CFG)});
  },
  QueuePause: async () => true,
  QueuePauseNow: async () => { mockState.calls.push({method:"pauseNow"}); },
  QueueStartOne: async () => true,
  FontList: async () => FONTNULL ? null : cloneMock(MOCK_CFG.user_fonts),
  FontAdd: async (pickedPath) => {
    mockState.calls.push({method:"font-import", path: pickedPath}); await waitMock();
    if (mockState.failSaves) throw new Error("模拟字体写入失败");
    const seq = (MOCK_CFG.user_fonts || []).length;
    const uf = typeof mockState.nextFont === "function"
      ? cloneMock(mockState.nextFont(pickedPath, seq))
      : seq === 0
        ? {internal_name:"MockFont",display_name:"Mock Font",file_name:"mock.ttf"}
        : {internal_name:"MockFont" + (seq + 1),display_name:"Mock Font " + (seq + 1),file_name:"mock" + (seq + 1) + ".ttf"};
    MOCK_CFG.user_fonts.push(uf);
    sessionStorage.setItem("literature-settings-mock",JSON.stringify(MOCK_CFG));
    return cloneMock(uf);
  },
  SetFontPreset: async (preset,uf) => { await mockApp.SetFontPresetForEngine("webview2", preset, uf, ""); },
  SetFontPresetForEngine: async (engine, preset, uf, expectedFile) => {
    mockState.calls.push({method:"font-preset", engine, preset, uf, expectedFile});
    await waitMock();
    if (mockState.failSaves || mockState.corrupt) throw new Error("模拟字体保存失败");
    if (preset === "custom" && uf) {
      const live = (MOCK_CFG.user_fonts || []).find(f => f.internal_name === uf);
      if (!live) throw new Error("导入字体不存在：" + uf);
      if (expectedFile && live.file_name !== expectedFile) {
        throw new Error(`字体 ${uf} 的文件身份已变化（预期 ${expectedFile}，当前 ${live.file_name}）`);
      }
    }
    const patch = engine === "typst"
      ? {export:{font_preset_typst:preset, user_font_typst:uf}}
      : {export:{font_preset:preset, user_font:uf}};
    return await mockApp.UpdateSettings(patch);
  },
  CheckTypstStatus: async () => {
    mockState.calls.push({method:"check-typst"});
    if (typeof mockState.typstStatus === "function") return cloneMock(await mockState.typstStatus(cloneMock(MOCK_CFG)));
    return cloneMock(mockState.typstStatus || {ok:true, message:""});
  },
  FontRemove: async (internalName) => mockApp.FontRemoveChecked(internalName, ""),
  FontRemoveChecked: async (internalName, expectedFile) => {
    mockState.calls.push({method:"font-remove",internalName,expectedFile}); await waitMock();
    if (mockState.failSaves || mockState.corrupt) throw new Error("模拟删除字体失败");
    const live = (MOCK_CFG.user_fonts || []).find(f => f.internal_name === internalName);
    if (!live) throw new Error("未找到字体：" + internalName);
    if (expectedFile && live.file_name !== expectedFile) {
      throw new Error(`字体 ${internalName} 的文件身份已变化（预期 ${expectedFile}，当前 ${live.file_name}）`);
    }
    MOCK_CFG.user_fonts = (MOCK_CFG.user_fonts || []).filter(f => f.internal_name !== internalName);
    if (MOCK_CFG.export.user_font === internalName) {
      MOCK_CFG.export.user_font = "";
      MOCK_CFG.export.font_preset = "lxgw";
    }
    if (MOCK_CFG.export.user_font_typst === internalName) {
      MOCK_CFG.export.user_font_typst = "";
      MOCK_CFG.export.font_preset_typst = "songti";
    }
    sessionStorage.setItem("literature-settings-mock",JSON.stringify(MOCK_CFG));
    return cloneMock(MOCK_CFG);
  },
  PickFontFile: async () => typeof mockState.pickFontFile === "function" ? await mockState.pickFontFile() : "mock.ttf",
  PickDirectory: async () => mockState.pickedDir ?? "D:" + _bs + "Demo" + _bs + "CustomLibrary",
  FrontendReady: async () => {mockState.ready=true;},
  FinishSettingsClose: async (discardQueue) => {
    mockState.lastQueueDiscard = discardQueue;
    if (mockState.queueSaveError && !discardQueue) throw new Error(mockState.queueSaveError);
    mockState.closed = true;
  },
  GetLogTail: async () => MOCK_LOGS,
  ClearLog: async () => {MOCK_LOGS.splice(0);},
  OpenPath: async (target) => { mockState.calls.push({method:"open-path",target}); return true; },
  LocatePath: async (target, kind, fallbackDir) => {
    mockState.calls.push({method:"locate-path",target,kind,fallbackDir});
    if (mockState.locateResult) {
      const next = typeof mockState.locateResult === "function"
        ? await mockState.locateResult(target, kind, fallbackDir)
        : mockState.locateResult;
      if (next) return cloneMock(next);
    }
    return {status:"ok",kind:kind || "file",path:target};
  },
  OpenFallbackDir: async (dirPath, targetFile) => {
    mockState.calls.push({method:"open-fallback-dir",dirPath,targetFile});
    if (mockState.fallbackDirResult) {
      const next = typeof mockState.fallbackDirResult === "function"
        ? await mockState.fallbackDirResult(dirPath, targetFile)
        : mockState.fallbackDirResult;
      if (next) return cloneMock(next);
    }
    return {status:"opened_folder_only",kind:"dir",path:dirPath,message:"已打开所在文件夹，但未能选中目标文件"};
  },
};
window.go = {app:{App:mockApp}};
const rtState={maximised:false};
window.runtime={
  EventsOn:(name,cb)=>{(window.__evt=window.__evt || {})[name]=cb; if(name === "task:update" && !EMPTY) setTimeout(()=>{MOCK_TASKS[0].done=15;cb(MOCK_TASKS[0]);},1200);},
  OnFileDrop:()=>{},BrowserOpenURL:()=>{},WindowMinimise:()=>{},
  WindowToggleMaximise:()=>{rtState.maximised=!rtState.maximised;},WindowIsMaximised:async()=>rtState.maximised,
  Quit:()=>{ window.__evt?.["settings:before-close"]?.(); },
};
