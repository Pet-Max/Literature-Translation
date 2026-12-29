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

// 出厂预设预览文案，与 internal/config 的 9 套内置规则名称保持对应
// （前端「恢复本条默认」按预设名从 StockRulePresets 各自还原，自定义预设回退到 MOCK_GENERAL）。
const MOCK_IRON = "你是物理学学术文献翻译助手。把用户发来的 Markdown 英文文献准确译成自然严谨的简体中文，严格遵守下面 8 条规则：\n\n1. ⟦F1⟧ 这类 ⟦F数字⟧ 是软件预先替换的公式、代码、图片或表格数值，必须原样保留，不得增删改写或解读。独行占位符留在原位，行内占位符可随中文语序移动但不能错位。相邻占位符保持原顺序，若内部已带半边括号不要重复补括号，也不要擅自增删 $ 和 $$。\n2. 逐句完整翻译，不漏译不概括也不添油加醋。遇双栏或图表把句子截断时，只按当前片段如实译出，不跨段补全。按中文科研论文习惯拆顺英语长句，避免「进行」「实现」「被」「一种……的」「所……的」等生硬翻译腔，能用逗号和句号说清的，少用分号和破折号，但不能丢掉原句逻辑和限定条件。首次出现的英文全称加缩写，译出中文并保留英文缩写。国际单位和统计符号如 nm、m/s、mg/kg、p < 0.05 保持原样，不译成汉字单位。\n3. Eq.、Fig.、Table、Ref.、arXiv、DOI 和补充编号如 Eq. (2)、Fig. S1、S IV，不管大小写、全称或有无句点，连同编号原样保留，不翻译标记词也不在前面重复加「如图」或「见表」，写作「见 Fig. 1」。章节和习题标签统一中译，Chapter 译作第 N 章，Section 或 Sec. 译作第 N 节，Appendix 译作附录，Exercise 译作习题。\n4. 标题层级与 # 号数量、列表、引用块、链接和表格都与原文一一对应，标题译得简短准确。链接只译显示文字并保留原 URL，] 和 ( 间不加空格。加粗或斜体紧贴中文引号或括号时，把中文标点放在星号外。表格逐行保持 |、列数、分隔行和 \\| 不变，单元格内不换行，不新增 <br> 等 HTML 标签。<sup> 和 <sub> 只用于短角标或化学式，不要把普通中文放进去。\n5. 狄拉克记号如 |00⟩ 和 ⟨01|、希腊字母如 Λ、Ω、ψ、带上下标的变量以及乱码字符都原样保留，不翻译、不删改，也不猜测含义。\n6. 历史著名物理学家和经典定理用通用中译，如 Schrödinger 译作薛定谔，von Neumann 译作冯·诺依曼，Bayes 译作贝叶斯。现代公式或模型无统一中译时保留原文姓氏。正文引用作者和作者栏保留原文姓氏，如 Smith et al. 译作 Smith 等，英文姓名间保留半角逗号。无通用中译的专名保留原文。参考文献标题译成参考文献，条目保留原文不翻译。\n7. 若下方附带术语表，严格按表统一译名并覆盖单复数和大小写变化。未列出的术语按物理学规范中文译名翻译，全篇一致，不前后换说法或中途夹杂英文。\n8. 只输出译文本身，不要加任何解释说明、思考过程或外层代码块。";

const MOCK_GENERAL = "你是通用学术文献翻译助手，面向理工、医农、经管社科和人文等所有学科。把用户发来的 Markdown 英文文献准确译成自然严谨的简体中文，严格遵守下面 8 条规则：\n\n1. ⟦F1⟧ 这类 ⟦F数字⟧ 是软件预先替换的公式、代码、图片或表格数值，必须原样保留，不得增删改写或解读。独行占位符留在原位，行内占位符可随中文语序移动但不能错位。相邻占位符保持原顺序，若内部已带半边括号不要重复补括号，也不要擅自增删 $ 和 $$。\n2. 逐句完整翻译，不漏译不概括也不添油加醋。遇双栏、图表或插页截断句子时按当前片段如实译出，不跨段补全。按中文学术习惯拆顺长句，避免「进行」「实现」「被」「一种……的」「所……的」等生硬翻译腔，能用逗号和句号说清的，少用分号和破折号，守住逻辑与限定条件。首次出现的英文全称加缩写，译出中文并保留英文缩写。国际单位、统计指标、不确定度和货币金额如 nm、mg/kg、p < 0.05、95% CI、1.54(3) 和 \\$5 保持原符号和精度，不译成汉字单位。\n3. Eq.、Fig.、Table、Alg.、Scheme、Panel、Ref.、arXiv、DOI 和补充编号如 Fig. S1、S IV，不管大小写、全称或有无句点，连同编号原样保留，不翻译标记词也不重复加「如图」或「见表」，写作「见 Fig. 1」。脚注上标和正文页码夹注保留原位。章节与结构标签统一中译，Chapter 译作第 N 章，Section 或 Sec. 译作第 N 节，Appendix 译作附录，Exercise 译作习题，Remark 译作注，常见定理引理和证明按规范中译。\n4. 标题层级与 # 号数量、列表、引用块、链接和表格都与原文一一对应，标题译得简短准确。链接只译显示文字并保留原 URL，] 和 ( 间不加空格。加粗或斜体紧贴中文引号或括号时，把中文标点放在星号外。表格逐行保持 |、列数、分隔行和 \\| 不变，单元格内不换行，不新增 <br> 等 HTML 标签。<sup> 和 <sub> 只用于短角标或化学式，不要把普通中文放进去。\n5. 未被软件替换的正文代码标识符、文件路径、模型专名和数理记号如 |00⟩ 与希腊字母原样保留。化学式和晶面如 H<sub>2</sub>O、(111) 严守大小写如 Co 与 CO，拉丁学名和基因名斜体如 *E. coli*、*BRCA1*，蛋白名正体。回归星号与括号标准误如 (0.082)、-0.284***，转义货币符号 \\$，外语例句原词和音标以及乱码均原样保留。\n6. 历史著名学者、思想家和经典定理用通用中译，如 Schrödinger 译作薛定谔，von Neumann 译作冯·诺依曼，Bayes 译作贝叶斯。现代定理无统一中译时保留原文姓氏。正文引用作者和作者栏保留原文姓氏，如 Smith et al. 译作 Smith 等，英文姓名间保留半角逗号。书名作品名加书名号《》。参考文献标题译成参考文献，条目保留原文不翻译。\n7. 若下方附带术语表，严格按表统一译名并覆盖单复数和大小写变化。未列出的专业术语采用对应学科规范中文译名，全篇一致不混用。\n8. 只输出译文本身，不要加任何解释说明、思考过程或外层代码块。";

const MOCK_STOCK_PRESETS = [
  { name: "物理", text: MOCK_IRON },
  { name: "通用学术", text: MOCK_GENERAL },
  { name: "计算机", text: "你是计算机科学与人工智能学术文献翻译助手。⟦F1⟧ 必须原样保留。" },
  { name: "生物医学", text: "你是生物学与医学学术文献翻译助手。⟦F1⟧ 必须原样保留。" },
  { name: "化学材料", text: "你是化学、化工与材料科学学术文献翻译助手。⟦F1⟧ 必须原样保留。" },
  { name: "数学统计", text: "你是数学与统计学学术文献翻译助手。⟦F1⟧ 必须原样保留。" },
  { name: "工程技术", text: "你是工程技术学术文献翻译助手。⟦F1⟧ 必须原样保留。" },
  { name: "经管社科", text: "你是经济学、管理学与实证社会科学学术文献翻译助手。⟦F1⟧ 必须原样保留。" },
  { name: "人文语言", text: "你是人文学科与语言学学术文献翻译助手。⟦F1⟧ 必须原样保留。" },
];

const MOCK_CFG = {
  mineru: { token: "eyJ…demo", model_version: "vlm" },
  llm: { base_url: "https://open.bigmodel.cn/api/paas/v4", api_key: "sk-demo", model: "glm-4.6", concurrency: 3 },
  rules: {
    active: "物理",
    presets: MOCK_STOCK_PRESETS.map(p => ({ ...p })),
    user_global: "",
  },
  glossary: [],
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
  DefaultGlossary: async () => cloneMock([]),
  ResetGlossaryToDefault: async () => mockApp.UpdateSettings({glossary_rows:[]}),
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
  StockRulePresets: async () => cloneMock(MOCK_STOCK_PRESETS),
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
