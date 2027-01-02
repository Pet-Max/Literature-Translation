// 前端组件 E2E：用 Playwright 驱动真实前端（frontend/dist）+ gui_shim mock 壳。
// 服务器见 overlay_server.mjs（overlay 方式直供 dist 并注入 shim）。
// 运行：node tests/e2e_frontend.mjs   （可选 CHROME_PATH 指定浏览器可执行文件）
import { createRequire } from "node:module";
import fs from "node:fs";
import path from "node:path";
import { startOverlayServer, PREVIEW_PORT, readAppVersion } from "./overlay_server.mjs";
import { checkInlineWrapBounds } from "./katex_print_layout.mjs";

const APP_VERSION = readAppVersion();

const require = createRequire(import.meta.url);
const pw = require("playwright-core");

// ------------------------------------------------ 浏览器可执行文件探测
function findBrowser() {
  const cands = [
    process.env.CHROME_PATH,
    "C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe",
    "C:\\Program Files (x86)\\Google\\Chrome\\Application\\chrome.exe",
    path.join(process.env.LOCALAPPDATA || "", "Google\\Chrome\\Application\\chrome.exe"),
    "C:\\Program Files (x86)\\Microsoft\\Edge\\Application\\msedge.exe",
    "C:\\Program Files\\Microsoft\\Edge\\Application\\msedge.exe",
  ].filter(Boolean);
  for (const c of cands) { try { if (fs.existsSync(c)) return c; } catch { /* 忽略 */ } }
  return null;
}

// ------------------------------------------------ 断言助手
let passed = 0, failed = 0;
function ok(name, cond, detail) {
  if (cond) { passed++; console.log(`  ✓ ${name}`); }
  else { failed++; console.log(`  ✗ ${name}${detail ? " — " + detail : ""}`); }
}
async function until(fn, timeout = 5000, step = 100) {
  const t0 = Date.now();
  for (;;) {
    let v;
    try { v = await fn(); } catch { v = null; }
    if (v) return v;
    if (Date.now() - t0 > timeout) return null;
    await new Promise((r) => setTimeout(r, step));
  }
}

// ------------------------------------------------ 主流程
checkInlineWrapBounds(ok);
const server = await startOverlayServer(PREVIEW_PORT);
const browser = await pw.chromium.launch({
  executablePath: findBrowser() || undefined,
  headless: true,
});
const page = await browser.newPage({ viewport: { width: 1280, height: 800 } });
const pageErrors = [];
page.on("pageerror", (e) => pageErrors.push(String(e)));
// 每次导航前清空主题存档，保证首屏是默认浅色
await page.addInitScript(() => { try { localStorage.clear(); } catch {} });

const PAGE_URL = `http://127.0.0.1:${PREVIEW_PORT}/index.html`;
await page.goto(PAGE_URL, { waitUntil: "load" });

// ============ [1] 初始渲染 ============
console.log("\n[1] 初始渲染");
{
  ok("页面标题", (await page.title()) === "Literature Translation", await page.title());
  ok("品牌名 Literature Translation", (await page.locator(".brand-name").textContent()) === "Literature Translation");
  ok("品牌图标存在", await page.locator(".brand-ico").count() === 1);
  ok("拖放区可见", await page.locator("#dropzone").isVisible());
  ok("拖放区提示文案", (await page.locator("#dropzone .dz-hint").textContent()).includes("PDF 或 MD"));
  await until(() => page.locator("#queue-list .task").count().then((n) => n === 4));
  ok("队列渲染 4 张任务卡", (await page.locator("#queue-list .task").count()) === 4);
  const mockPaths = await page.evaluate(() => MOCK_TASKS.flatMap(task =>
    ["source_path", "out_pdf", "zh_md", "work_dir"].map(key => task[key]).filter(Boolean)));
  ok("模拟路径使用中性 Windows 目录", mockPaths.every(value => value.startsWith("D:\\Demo\\Library\\")));
  ok("模拟路径不含控制字符", mockPaths.every(value => !/[\u0000-\u001f]/.test(value)));
  ok("任务计数文案", (await page.locator("#queue-count").textContent()) === "4 个任务");
  ok("默认模式=自动", await page.locator('.mode-btn[data-mode="auto"]').evaluate((el) => el.classList.contains("active")));
  await until(() => page.locator("#sidebar-status").textContent().then((t) => t.includes(APP_VERSION)));
  ok("版本状态显示已配置", (await page.locator("#sidebar-status").textContent()).includes("已配置"));
}

// ============ [2] 双主题 ============
console.log("\n[2] 双主题");
{
  const lightBg = await page.locator("body").evaluate((el) => getComputedStyle(el).backgroundColor);
  ok("浅色背景 rgb(245,245,247)（默认）", lightBg === "rgb(245, 245, 247)", lightBg);
  ok("data-theme=light", (await page.locator("html").getAttribute("data-theme")) === "light");
  ok("浅色悬停提示·切换为深色", (await page.locator("#btn-theme").getAttribute("title")) === "切换为深色");
  await page.click("#btn-theme");
  await until(() => page.locator("body").evaluate((el) => getComputedStyle(el).backgroundColor).then((c) => c === "rgb(12, 14, 19)"));
  const darkBg = await page.locator("body").evaluate((el) => getComputedStyle(el).backgroundColor);
  ok("深色背景 rgb(12,14,19)", darkBg === "rgb(12, 14, 19)", darkBg);
  ok("主题持久化", (await page.evaluate(() => localStorage.getItem("literature-theme"))) === "dark");
  ok("深色悬停提示·切换为浅色", (await page.locator("#btn-theme").getAttribute("title")) === "切换为浅色"
    && (await page.locator("#btn-theme").getAttribute("aria-label")) === "切换为浅色");
  const sideBg = await page.locator(".sidebar").evaluate((el) => getComputedStyle(el).backgroundColor);
  ok("侧栏与主区背景区分", sideBg !== darkBg, `sidebar=${sideBg} body=${darkBg}`);
  await page.click("#btn-theme"); // 切回浅色，后续断言基线一致
  await until(() => page.locator("html").getAttribute("data-theme").then((t) => t === "light"));
  ok("切回浅色提示还原", (await page.locator("#btn-theme").getAttribute("title")) === "切换为深色");
}

// ============ [3] 设置视图 ============
console.log("\n[3] 设置视图");
{
  await page.click('.nav-item[data-view="settings"]');
  await until(() => page.locator("#view-settings").evaluate((el) => el.classList.contains("active")));
  ok("设置视图激活", await page.locator("#view-settings.active").count() === 1);
  ok("全局保存栏已移除", await page.locator("#btn-save-config,.save-bar").count() === 0);
  await page.locator("#cfg-bilingual").check({force:true});
  await until(() => page.locator("#save-layout").textContent().then(t=>t.includes("已保存")));
  ok("开关自动保存", await page.evaluate(()=>MOCK_CFG.export.bilingual) === true);

  ok("未指定导出方式时默认使用 WebView2", await page.locator("#cfg-export-engine").inputValue() === "webview2");
  ok("默认导出选项显示为 WebView2（推荐）", await page.locator('#cfg-export-engine option[value="webview2"]').textContent() === "WebView2（推荐）");
  ok("兼容选项显示清晰易懂", await page.locator('#cfg-export-engine option[value="legacy"]').textContent() === "Edge / Chrome 兼容");
  await page.selectOption("#cfg-export-engine", "legacy");
  await until(() => page.evaluate(() => MOCK_CFG.export.engine === "legacy"));
  ok("可手动切回兼容导出方式并保存", await page.evaluate(() => MOCK_CFG.export.engine) === "legacy");
  await page.reload({ waitUntil: "load" });
  await until(() => page.evaluate(() => window.__settingsMock.ready));
  await page.click('.nav-item[data-view="settings"]');
  ok("重载后保留明确选择的兼容导出方式", await page.locator("#cfg-export-engine").inputValue() === "legacy");
  await page.selectOption("#cfg-export-engine", "webview2");
  await until(() => page.evaluate(() => MOCK_CFG.export.engine === "webview2"));
  ok("WebView2 导出方式选择自动保存", await page.evaluate(() => MOCK_CFG.export.engine) === "webview2");
  await page.reload({ waitUntil: "load" });
  await until(() => page.evaluate(() => window.__settingsMock.ready));
  await page.click('.nav-item[data-view="settings"]');
  ok("重载后保留 WebView2 导出方式", await page.locator("#cfg-export-engine").inputValue() === "webview2");

  // 开关圆角：.switch i 有 6 个（6 个 toggle-row），取第一个断言（strict 模式下必须 first()）
  const sw = await page.locator(".switch i").first().evaluate((el) => getComputedStyle(el).borderRadius);
  ok("开关胶囊圆角 999px", sw === "999px", sw);

  // 中英底色色板：渲染、点击落盘、选中态、随双语开关的联动显隐
  ok("英文色板渲染 5 档", await page.locator("#enbg-swatches .swatch").count() === 5);
  ok("中文色板渲染 5 档", await page.locator("#zhbg-swatches .swatch").count() === 5);
  await page.click('#enbg-swatches [data-enbg="teal"]');
  await until(() => page.evaluate(()=>MOCK_CFG.export.enbg) === "teal");
  ok("英文色板点击自动保存", await page.evaluate(()=>MOCK_CFG.export.enbg) === "teal");
  await page.click('#zhbg-swatches [data-zhbg="warm"]');
  await until(() => page.evaluate(()=>MOCK_CFG.export.zhbg) === "warm");
  ok("中文色板点击自动保存", await page.evaluate(()=>MOCK_CFG.export.zhbg) === "warm");
  ok("色板选中态切换", await page.locator('#enbg-swatches .swatch.sel[data-enbg="teal"]').count() === 1
    && await page.locator('#zhbg-swatches .swatch.sel[data-zhbg="warm"]').count() === 1);
  await page.locator("#cfg-bilingual").uncheck({force:true});
  await until(() => page.locator("#enbg-row").evaluate(el=>el.hidden));
  ok("双语关：英文底色行隐藏", await page.locator("#enbg-row").evaluate(el=>el.hidden)
    && await page.locator("#enbg-paper blockquote").evaluate(el=>getComputedStyle(el).display==="none"));
  ok("双语关：预览标题切换", (await page.locator("#enbg-preview-cap").textContent()).includes("纯译文"));
  await page.locator("#cfg-bilingual").check({force:true});
  await until(() => page.locator("#enbg-paper blockquote").evaluate(el=>getComputedStyle(el).display!=="none"));
  ok("双语开：预览英文块恢复", await page.locator("#enbg-row").evaluate(el=>!el.hidden));

  // 连接测试小图标：点 → mock 立即返回 → ✓
  await page.click('.conn-dot[data-conn="llm"]');
  await until(() => page.locator('.conn-dot[data-conn="llm"]').getAttribute("class").then((c) => c.includes("ok")));
  ok("LLM 连接测试 ✓", (await page.locator('.conn-dot[data-conn="llm"]').textContent()) === "✓");
  ok("连通提示含模型数", (await page.locator('.conn-dot[data-conn="llm"]').getAttribute("title")).includes("15"));
  // 输入改动 → 状态重置空闲
  await page.fill("#cfg-llm-url", "https://example.com/v1");
  await until(() => page.locator('.conn-dot[data-conn="llm"]').getAttribute("class").then((c) => c.includes("idle")));
  ok("输入改动重置连接状态", (await page.locator('.conn-dot[data-conn="llm"]').getAttribute("class")).includes("idle")
    && (await page.locator('.conn-dot[data-conn="llm"] svg.ecg').count()) === 1);

  // 拉取模型弹层
  await page.click("#btn-fetch-models");
  await until(() => page.locator("#model-pop").evaluate((el) => !el.hidden));
  ok("模型弹层打开", await page.locator("#model-pop").isVisible());
  ok("弹层标题计数", (await page.locator("#model-pop .mp-head").textContent()).includes("共 4 个模型"));
  ok("模型条目 4 条", (await page.locator("#model-pop .mp-item").count()) === 4);
  await page.locator("#model-pop .mp-item").first().click();
  await until(() => page.locator("#model-pop").evaluate((el) => el.hidden));
  ok("选中后弹层收起", await page.locator("#model-pop").isHidden());
  ok("模型名回填", (await page.locator("#cfg-llm-model").inputValue()) === "glm-4.6");
  // 再次打开 → Esc 收起
  await page.click("#btn-fetch-models");
  await until(() => page.locator("#model-pop").evaluate((el) => !el.hidden));
  await page.keyboard.press("Escape");
  await until(() => page.locator("#model-pop").evaluate((el) => el.hidden));
  ok("Esc 收起弹层", await page.locator("#model-pop").isHidden());

  // 关于与更新卡
  ok("关于与更新卡按钮", await page.locator("#btn-check-update").isVisible());
  await page.click("#btn-check-update");
  await until(() => page.locator("#about-status").evaluate((el) => !el.hidden));
  ok("检查更新行内状态=已是最新", (await page.locator("#about-status").textContent())=== "✓ 已是最新");
  ok("检查成功时无独立结果行", await page.locator("#update-result").isHidden());
  ok("当前版本行填充", (await page.locator("#about-version").textContent()).includes(APP_VERSION));
}

// ============ [4] 日志视图 ============
console.log("\n[4] 日志视图");
{
  await page.click('.nav-item[data-view="logs"]');
  await until(() => page.locator("#view-logs").evaluate((el) => el.classList.contains("active")));
  ok("日志视图激活", await page.locator("#view-logs.active").count() === 1);
  const logCount0 = await until(() => page.locator("#log-panel > div[data-lv]").count().then((n) => (n >= 6 ? n : null)));
  ok("初始日志 ≥6 条（mock 6 条 + 设置页操作产生的本地日志）", (logCount0 || 0) >= 6, String(logCount0));
  await page.click('.log-filter[data-lv="warn"]');
  await until(() => page.locator("#log-panel > div[data-lv]").count().then((n) => n === 1));
  const warnLv = await page.locator("#log-panel > div[data-lv]").first().getAttribute("data-lv");
  ok("警告筛选只剩 1 条", warnLv === "warn", `data-lv=${warnLv}`);
  await page.click('.log-filter[data-lv="all"]');
  await page.click("#btn-clear-log");
  await until(() => page.locator("#log-panel .log-empty").count().then((n) => n === 1));
  ok("清空后显示暂无日志", (await page.locator("#log-panel .log-empty").textContent()).includes("暂无日志"));
}

// ============ [5] 自绘弹窗（删除术语确认 / Esc 关闭） ============
console.log("\n[5] 自绘弹窗与术语表灰色示例态");
{
  await page.click('.nav-item[data-view="settings"]');
  await until(() => page.locator("#view-settings").evaluate((el) => el.classList.contains("active")));
  const rows = () => page.locator("#glossary-box .g-row:not(.head)").count();
  ok("默认空态展示 1 行灰色示例", (await rows()) === 1);
  ok("示例行带 data-gexample 标记", (await page.locator('#glossary-box .g-row[data-gexample="1"]').count()) === 1);
  ok("示例行左列灰色 placeholder", (await page.locator('#glossary-box input[data-gi="0"][data-gk="en"]').getAttribute("placeholder")).includes("Schrödinger equation"));
  ok("示例行真实值为空", (await page.locator('#glossary-box input[data-gi="0"][data-gk="en"]').inputValue()) === "");
  ok("恢复默认按钮存在", (await page.locator("#g-reset").count()) === 1);
  await until(() => page.locator("#g-reset").isDisabled());
  ok("默认空态恢复按钮置灰", await page.locator("#g-reset").isDisabled());

  // 在灰色示例行直接输入 → 自动转正为正式术语，启用删除和恢复默认按钮
  await page.fill('#glossary-box input[data-gi="0"][data-gk="en"]', "Schrödinger equation");
  await page.fill('#glossary-box input[data-gi="0"][data-gk="zh"]', "薛定谔方程");
  await page.locator('#glossary-box input[data-gi="0"][data-gk="zh"]').blur();
  await until(() => page.locator("#g-reset").isEnabled());
  ok("输入后取消示例标记", (await page.locator('#glossary-box .g-row[data-gexample="1"]').count()) === 0);

  await page.locator(".g-del").first().click();
  await until(() => page.locator("#modal-scrim").evaluate((el) => !el.hidden));
  ok("弹窗出现", await page.locator("#modal-scrim").isVisible());
  ok("弹窗标题", (await page.locator("#modal-title").textContent()) === "删除这条术语？");
  ok("弹窗正文含术语", (await page.locator("#modal-body").textContent()).includes("Schrödinger equation"));
  ok("按钮为 取消/删除", (await page.locator("#modal-btns .btn").allTextContents()).join("/") === "取消/删除");

  await page.keyboard.press("Escape");
  await until(() => page.locator("#modal-scrim").evaluate((el) => el.hidden));
  ok("Esc 关闭弹窗", await page.locator("#modal-scrim").isHidden());
  ok("取消后行数不变", (await rows()) === 1);

  await page.locator(".g-del").first().click();
  await until(() => page.locator("#modal-scrim").evaluate((el) => !el.hidden));
  await page.locator('#modal-btns .btn.danger').click();
  await until(() => page.locator('#glossary-box .g-row[data-gexample="1"]').count().then((n) => n === 1));
  ok("确认删除后回到 1 行灰色示例", (await rows()) === 1);
  ok("删除后弹窗关闭", await page.locator("#modal-scrim").isHidden());

  // 添加 1 条术语 + 1 空行 → 弹窗按 1 条告知，确认后回到灰色示例态且按钮置灰
  await page.fill('#glossary-box input[data-gi="0"][data-gk="en"]', "Hamiltonian");
  await page.fill('#glossary-box input[data-gi="0"][data-gk="zh"]', "哈密顿量");
  await page.click("#g-add");
  await until(() => rows().then((n) => n === 2));
  await page.click("#g-reset");
  await until(() => page.locator("#modal-scrim").evaluate((el) => !el.hidden));
  ok("恢复弹窗标题", (await page.locator("#modal-title").textContent()) === "恢复默认术语表？");
  ok("恢复弹窗含断点提示", (await page.locator("#modal-body").textContent()).includes("断点随之失效"));
  ok("空行不计入术语数", (await page.locator("#modal-body").textContent()).includes("1 条术语"));
  await page.locator('#modal-btns .btn.danger').click();
  await until(() => page.locator('#glossary-box .g-row[data-gexample="1"]').count().then((n) => n === 1));
  ok("确认后清空并回到灰色示例", (await page.locator('#glossary-box input[data-gi="0"][data-gk="en"]').inputValue()) === "");
  await until(() => page.locator("#g-reset").isDisabled());
  ok("默认状态按钮置灰", await page.locator("#g-reset").isDisabled());
}

// ============ [6] 公式预览（KaTeX 幂等） ============
console.log("\n[6] 公式预览");
{
  const texCount = await page.locator("#font-preview .tex").count();
  ok("预览公式 3 个", texCount === 3, String(texCount));
  await until(() => page.locator("#font-preview .tex .katex").count().then((n) => n === 3));
  ok("KaTeX 全部渲染", (await page.locator("#font-preview .tex .katex").count()) === 3);
  const doneFlags = await page.locator("#font-preview .tex").evaluateAll((els) => els.map((e) => e.dataset.done));
  ok("幂等守卫标记", doneFlags.every((f) => f === "1"), doneFlags.join(","));

  // 切字体：预览字体栈变化，KaTeX 不重渲染（不增殖）
  const fontBefore = await page.locator("#font-preview").evaluate((el) => getComputedStyle(el).fontFamily);
  await page.selectOption("#cfg-font", "heiti");
  await page.waitForTimeout(200);
  const fontAfter = await page.locator("#font-preview").evaluate((el) => getComputedStyle(el).fontFamily);
  ok("切字体后字体栈变化", fontBefore !== fontAfter);
  ok("KaTeX 不增殖（仍 3 个）", (await page.locator("#font-preview .tex .katex").count()) === 3);
  await page.selectOption("#cfg-font", "lxgw"); // 还原默认
}

// ============ [7] 回任务视图 + 控制台错误 ============
console.log("\n[7] 回任务视图");
{
  await page.click('.nav-item[data-view="tasks"]');
  await until(() => page.locator("#view-tasks").evaluate((el) => el.classList.contains("active")));
  ok("任务视图激活", await page.locator("#view-tasks.active").count() === 1);
  ok("拖放区仍可见", await page.locator("#dropzone").isVisible());
  // 自绘标题栏：最大化按钮随窗口状态切换图标（Windows 惯例）
  ok("初始为最大化图标 □", (await page.locator("#win-max.restore").count()) === 0);
  await page.click("#win-max");
  const r1 = await until(() => page.locator("#win-max.restore").count().then((n) => (n === 1 ? n : null)));
  ok("最大化后切还原图标 ❐", r1 === 1);
  await page.click("#win-max");
  const r2 = await until(() => page.locator("#win-max.restore").count().then((n) => (n === 0 ? "cleared" : null)));
  ok("还原后切回 □", r2 === "cleared");
  ok("无 JS 运行时错误", pageErrors.length === 0, pageErrors.join(" | "));
}

// ============ [8] FontList→null 回归（Go nil 切片曾炸断整条初始化链） ============
console.log("\n[8] FontList→null 回归");
{
  const page2 = await browser.newPage({ viewport: { width: 1280, height: 800 } });
  const errors2 = [];
  page2.on("pageerror", (e) => errors2.push(String(e)));
  await page2.goto(PAGE_URL + "?fontnull", { waitUntil: "load" });
  // 修复后 null 按空列表处理：应用照常走完初始化链，状态栏到达「已配置」
  await until(() => page2.locator("#sidebar-status").textContent().then((t) => t.includes(APP_VERSION)));
  const st2 = await page2.locator("#sidebar-status").textContent();
  ok("null 字体列表下状态正常", st2.includes("已配置"), st2);
  ok("状态栏无「启动中/异常」残留", !st2.includes("启动中") && !st2.includes("异常"), st2);
  ok("规则卡仍渲染", (await page2.locator("#rule-list .rule-card").count()) === 2);
  ok("术语表仍渲染", (await page2.locator("#glossary-box .g-row:not(.head)").count()) === 1);
  ok("null 页无 JS 运行时错误", errors2.length === 0, errors2.join(" | "));
  await page2.close();
}

// ============ [9] 检查更新失败路径（?updatefail：CheckUpdate reject） ============
console.log("\n[9] 检查更新失败路径");
{
  const page3 = await browser.newPage({ viewport: { width: 1280, height: 800 } });
  await page3.addInitScript(() => { try { localStorage.clear(); } catch {} });
  await page3.goto(PAGE_URL + "?updatefail", { waitUntil: "load" });
  await until(() => page3.locator("#sidebar-status").textContent().then((t) => t.includes(APP_VERSION)));
  await page3.click('.nav-item[data-view="settings"]');
  await until(() => page3.locator("#view-settings").evaluate((el) => el.classList.contains("active")));
  await page3.click("#btn-check-update");
  await until(() => page3.locator("#update-result").evaluate((el) => !el.hidden));
  ok("失败时行内状态不出现", await page3.locator("#about-status").isHidden());
  const errText = await page3.locator("#update-result").textContent();
  ok("失败提示只含可读前缀（无 IP/URL 细节）", errText.includes("无法连接 GitHub") && !errText.includes("dial tcp") && !errText.includes("https://"), errText.trim());
  // 失败→成功切换：换到正常壳页面点击成功后，上一轮残留的错误行必须消失
  const page4 = await browser.newPage({ viewport: { width: 1280, height: 800 } });
  await page4.addInitScript(() => { try { localStorage.clear(); } catch {} });
  await page4.goto(PAGE_URL, { waitUntil: "load" });
  await until(() => page4.locator("#sidebar-status").textContent().then((t) => t.includes(APP_VERSION)));
  await page4.click('.nav-item[data-view="settings"]');
  await until(() => page4.locator("#view-settings").evaluate((el) => el.classList.contains("active")));
  // 先人为暴露一个"上轮失败残留"，再点成功，验证 stale 清理
  await page4.evaluate(() => {
    const out = document.querySelector("#update-result");
    out.hidden = false;
    out.textContent = "检查失败：无法连接 GitHub（检查网络后重试）";
  });
  await page4.click("#btn-check-update");
  await until(() => page4.locator("#about-status").evaluate((el) => !el.hidden));
  ok("失败→成功后错误行被清除", await page4.locator("#update-result").isHidden());
  ok("成功后行内状态=已是最新", (await page4.locator("#about-status").textContent())=== "✓ 已是最新");
  await page3.close();
  await page4.close();
}

// ============ [10] 自动保存、草稿、时序与退出回归 ============
console.log("\n[10] 设置持久化与时序回归");
{
  const p = await browser.newPage({viewport:{width:1280,height:900}});
  const errors = []; p.on("pageerror",e=>errors.push(String(e)));
  await p.goto(PAGE_URL,{waitUntil:"load"});
  await until(()=>p.evaluate(()=>window.__settingsMock.ready));
  await p.click('.nav-item[data-view="settings"]');
  await p.fill("#cfg-mineru-token","CURRENT-TOKEN");
  await p.click('.conn-dot[data-conn="mineru"]');
  await until(()=>p.locator('.conn-dot[data-conn="mineru"]').getAttribute("class").then(t=>t.includes("ok")));
  ok("MinerU 使用当前输入且准确说明验证范围", await p.evaluate(()=>window.__settingsMock.calls.some(c=>c.method==="mineru" && c.token==="CURRENT-TOKEN")) && (await p.locator(".conn-message").first().textContent())==="Token 有效，服务连通 · 解析功能待验证");
  await p.evaluate(()=>window.__settingsMock.delay=180);
  await p.fill("#cfg-llm-key","KEY-BEFORE");
  await p.click('.conn-dot[data-conn="llm"]');
  await p.fill("#cfg-llm-key","KEY-AFTER");
  await p.waitForTimeout(300);
  ok("旧连接结果不覆盖新 Key", (await p.locator('.conn-dot[data-conn="llm"]').getAttribute("class")).includes("idle"));
  await p.click("#btn-fetch-models");
  await p.fill("#cfg-llm-url","https://changed.invalid/v1");
  await p.waitForTimeout(300);
  ok("旧模型列表不回填", await p.locator("#model-pop").isHidden());
  await p.evaluate(async()=>{window.__settingsMock.delay=0;await flushSettings();});
  await p.evaluate(()=>{
    const el=document.querySelector("#cfg-mineru-token");el.dispatchEvent(new CompositionEvent("compositionstart",{bubbles:true}));
    el.value="IME-DRAFT";el.dispatchEvent(new InputEvent("input",{bubbles:true,isComposing:true}));
  });
  await p.waitForTimeout(700);
  ok("组合输入期间不落盘", await p.evaluate(()=>MOCK_CFG.mineru.token === "CURRENT-TOKEN"));
  await p.evaluate(()=>document.querySelector("#cfg-mineru-token").dispatchEvent(new CompositionEvent("compositionend",{bubbles:true})));
  await until(()=>p.evaluate(()=>MOCK_CFG.mineru.token === "IME-DRAFT"));
  ok("组合输入完成后自动保存", await p.evaluate(()=>MOCK_CFG.mineru.token === "IME-DRAFT"));

  await p.evaluate(()=>window.__settingsMock.delay=160);
  await p.fill("#cfg-llm-model","WRITE-IN-FLIGHT");
  await p.locator("#cfg-llm-model").blur();
  await p.fill("#cfg-llm-model","EDIT-WHILE-WRITING");
  await p.check("#cfg-toc",{force:true});
  await p.evaluate(()=>flushSettings());
  ok("保存期间的新输入和其他区域均写入",await p.evaluate(()=>MOCK_CFG.llm.model==="EDIT-WHILE-WRITING" && MOCK_CFG.export.toc));
  await p.evaluate(()=>window.__settingsMock.delay=0);

  const applied=await p.evaluate(()=>MOCK_CFG.rules.presets[0].text);
  await p.click('[data-rrow="0"]');await p.click('[data-redit="0"]');
  await p.fill("[data-rtext]","DRAFT-ONLY");
  await p.evaluate(()=>flushSettings());
  ok("草稿不覆盖应用版本", await p.evaluate(old=>MOCK_CFG.rules.presets[0].text===old && MOCK_CFG.rules.presets[0].draft_text==="DRAFT-ONLY",applied));
  await p.reload({waitUntil:"load"});await until(()=>p.evaluate(()=>window.__settingsMock.ready));
  await p.click('.nav-item[data-view="settings"]');await p.click('[data-rrow="0"]');
  const applyPhysics = p.locator('[data-rapply="0"]');
  const editPhysics = p.locator('[data-redit="0"]');
  const saveDraft = async () => {
    await p.locator("[data-rsave]").click();
    await p.locator("[data-rapply]").waitFor();
  };
  ok("展开后显示四个操作，删除单独靠右", await p.locator("#rule-list .rule-actions").evaluate(el=>{
    const buttons = [...el.querySelectorAll("button")];
    return buttons.map(b=>b.textContent).join("|") === "应用到新任务|编辑|恢复本条默认|删除" &&
      buttons[3].getBoundingClientRect().right >= el.getBoundingClientRect().right - 1;
  }));
  ok("重载后可预览草稿，且明确标记未生效", await p.locator(".rule-preview").textContent()==="DRAFT-ONLY" &&
    (await p.locator(".rule-preview-note").textContent()).includes("尚未用于翻译") &&
    (await p.locator(".r-draft").textContent()) === "有未应用修改");
  await editPhysics.click();
  ok("编辑区只有保存按钮，且恢复上次草稿", await p.locator("#rule-list .rule-actions button").allTextContents().then(t=>t.join() === "保存") &&
    await p.locator("[data-rtext]").inputValue()==="DRAFT-ONLY");
  const beforeNoopSave = await p.evaluate(()=>__settingsMock.calls.length);
  await saveDraft();
  ok("未改文字时点保存只返回预览，不重复写入", await p.evaluate(n=>__settingsMock.calls.length===n,beforeNoopSave));
  await editPhysics.click();
  await p.fill("[data-rtext]","x".repeat(4001));await saveDraft();
  ok("保存只落盘草稿并回到预览，不替换正在用的规则", await p.evaluate(old=>MOCK_CFG.rules.presets[0].text===old &&
    MOCK_CFG.rules.presets[0].draft_text.length===4001,applied) && await p.locator(".rule-preview-note").isVisible());
  await applyPhysics.click();
  await until(()=>p.locator("#modal-scrim").isVisible());
  ok("超限规则禁止应用",(await p.locator("#modal-title").textContent())==="规则尚不能应用");
  await p.keyboard.press("Escape");

  await editPhysics.click();
  await p.evaluate(()=>{__settingsMock.failSaves=true;});
  await p.fill("[data-rtext]","APPLIED-WITH-⟦F1⟧");await p.locator('[data-rsave="0"]').click();
  await until(()=>p.locator("#save-rules").textContent().then(t=>t.includes("保存失败")));
  ok("保存草稿失败留在编辑界面，保留输入和原生效正文", await p.locator("[data-rtext]").inputValue()==="APPLIED-WITH-⟦F1⟧" &&
    await p.evaluate(old=>MOCK_CFG.rules.presets[0].text===old,applied));
  await p.evaluate(()=>{__settingsMock.failSaves=false;});
  await saveDraft();
  await p.evaluate(()=>{__settingsMock.failSaves=true;});
  await applyPhysics.click();
  await until(()=>p.locator("#modal-title").textContent().then(t=>t === "无法应用规则"));
  ok("应用保存失败保留原生效正文和可重试的草稿", await p.locator("#modal-title").textContent() === "无法应用规则" &&
    await p.evaluate(old=>CFG.rules.presets[0].text===old && MOCK_CFG.rules.presets[0].text===old &&
      CFG.rules.presets[0].draft_text==="APPLIED-WITH-⟦F1⟧" && MOCK_CFG.rules.presets[0].draft_text==="APPLIED-WITH-⟦F1⟧",applied));
  await p.getByRole("button", {name:"知道了", exact:true}).click();
  await p.evaluate(()=>{__settingsMock.failSaves=false;});
  await applyPhysics.click();
  await until(()=>p.evaluate(()=>!ruleWritePending && MOCK_CFG.rules.presets[0].text==="APPLIED-WITH-⟦F1⟧"));
  ok("含占位符规则直接应用，已生效且无草稿时不能重复应用", await p.locator("#modal-scrim").isHidden() && await applyPhysics.isDisabled() &&
    await p.evaluate(()=>MOCK_CFG.rules.presets[0].text==="APPLIED-WITH-⟦F1⟧" && MOCK_CFG.rules.presets[0].draft_text===undefined));
  await editPhysics.click();
  await p.fill("[data-rtext]","APPLIED-NEW");await saveDraft();
  await applyPhysics.click();
  await until(()=>p.locator("#modal-scrim").isVisible());
  ok("无占位符规则弹出二次确认",(await p.locator("#modal-title").textContent())==="规则未包含占位符说明");
  await p.locator("#modal-btns button").first().click();
  await until(()=>p.locator("#modal-scrim").isHidden());
  ok("取消应用确认时保留预览中的草稿与原已应用规则",await p.locator(".rule-preview").textContent()==="APPLIED-NEW" &&
    await p.evaluate(()=>MOCK_CFG.rules.presets[0].text==="APPLIED-WITH-⟦F1⟧" && MOCK_CFG.rules.presets[0].draft_text==="APPLIED-NEW"));
  await applyPhysics.click();
  await p.locator("#modal-btns button").nth(1).click();
  await until(()=>p.evaluate(()=>!ruleWritePending && MOCK_CFG.rules.presets[0].text==="APPLIED-NEW"));
  ok("显式确认后可应用规则",await p.evaluate(()=>MOCK_CFG.rules.presets[0].text==="APPLIED-NEW" && MOCK_CFG.rules.presets[0].draft_text===undefined));
  await p.click("#btn-rule-add");await p.evaluate(()=>flushSettings());
  await p.fill("[data-rtext]","SECOND-DRAFT");await saveDraft();
  await p.click('[data-rdel="9"]');await p.click("#modal-btns .danger");
  await until(()=>p.locator("#undo-rules button").isVisible());await p.click("#undo-rules button");await p.evaluate(()=>flushSettings());
  ok("删除规则可撤销且草稿保留",await p.evaluate(()=>MOCK_CFG.rules.presets.length===10 && MOCK_CFG.rules.presets[9].draft_text==="SECOND-DRAFT"));
  await p.evaluate(()=>window.__settingsMock.failSaves=true);
  await p.click('[data-rrow="9"]');await p.click('[data-rdel="9"]');await p.click("#modal-btns .danger");
  await until(()=>p.locator("#save-rules").textContent().then(t=>t.includes("保存失败")));
  ok("规则删除保存失败后编辑区仍与本地状态一致",(await p.locator("#rule-list .rule-card").count())===9 && (await p.locator("#undo-rules button").isVisible()));
  await p.evaluate(()=>window.__settingsMock.failSaves=false);
  await p.click("#undo-rules button");await p.evaluate(()=>flushSettings());
  ok("规则删除失败可撤销并恢复保存",await p.evaluate(()=>MOCK_CFG.rules.presets.length===10 && MOCK_CFG.rules.presets[9].draft_text==="SECOND-DRAFT"));
  await p.click('[data-rrow="1"]');await p.click('[data-rapply="1"]');
  await until(()=>p.locator('[data-ri="1"]').evaluate(el=>el.classList.contains("live")));
  ok("应用没有草稿的预设会直接启用它，不会应用其他预设的草稿", await p.evaluate(()=>MOCK_CFG.rules.active==="通用学术" &&
    MOCK_CFG.rules.presets[9].draft_text==="SECOND-DRAFT"));
  await p.click('[data-rrow="9"]');await p.click('[data-rapply="9"]');
  await p.getByRole("button", {name:"仍要应用", exact:true}).click();
  await until(()=>p.locator('[data-ri="9"]').evaluate(el=>el.classList.contains("live")));
  ok("应用未启用预设的草稿会同时更新正文和生效项", await p.evaluate(()=>MOCK_CFG.rules.active===MOCK_CFG.rules.presets[9].name &&
    MOCK_CFG.rules.presets[9].text==="SECOND-DRAFT" && MOCK_CFG.rules.presets[9].draft_text===undefined));
  await p.click('[data-rreset="9"]');
  await p.evaluate(()=>flushSettings());
  ok("自建预设按通用学术还原草稿，不改变它的名称或已生效正文", await p.evaluate(()=>MOCK_CFG.rules.active===MOCK_CFG.rules.presets[9].name &&
    MOCK_CFG.rules.presets[9].text==="SECOND-DRAFT" && MOCK_CFG.rules.presets[9].draft_text===MOCK_GENERAL));

  await p.click('[data-rrow="0"]');await editPhysics.click();
  await p.fill("[data-rtext]","KEEP-MY-DRAFT");await saveDraft();
  await p.click('[data-rreset="0"]');
  ok("恢复本条默认会先确认是否替换已有草稿", await p.locator("#modal-title").textContent()==="恢复本条默认？");
  await p.getByRole("button", {name:"取消", exact:true}).click();
  ok("取消还原不清除草稿", await p.locator(".rule-preview").textContent()==="KEEP-MY-DRAFT");
  await p.click('[data-rreset="0"]');await p.getByRole("button", {name:"恢复", exact:true}).click();
  await p.evaluate(()=>flushSettings());
  ok("恢复本条默认只改当前草稿，不切换生效项",await p.evaluate(()=>MOCK_CFG.rules.presets[0].text==="APPLIED-NEW" &&
    MOCK_CFG.rules.presets[0].draft_text===MOCK_IRON && MOCK_CFG.rules.active===MOCK_CFG.rules.presets[9].name &&
    MOCK_CFG.rules.presets[9].draft_text===MOCK_GENERAL));
  await editPhysics.click();
  await p.click('[data-rname="0"]');await p.fill(".prename","改名后的预设");await p.locator(".prename").blur();
  await p.evaluate(()=>flushSettings());
  ok("编辑时改名保留草稿并自动保存",await p.evaluate(()=>MOCK_CFG.rules.presets[0].name==="改名后的预设" && MOCK_CFG.rules.presets[0].draft_text===MOCK_IRON));

  await p.click("#g-add");await p.fill('[data-gi="0"][data-gk="en"]',"UNFINISHED");
  await p.selectOption("#cfg-font","songti");await p.evaluate(()=>flushSettings());
  ok("切字体不丢未完成术语",await p.evaluate(()=>MOCK_CFG.glossary_rows.length===1 && MOCK_CFG.glossary_rows[0].en==="UNFINISHED" && MOCK_CFG.glossary.length===0));
  ok("未完成行不显示额外提示",!(await p.locator("#glossary-box").textContent()).includes("待补全"));
  await p.fill('[data-gi="0"][data-gk="zh"]',"完整译名");await p.evaluate(()=>flushSettings());
  ok("完整术语参与翻译",await p.evaluate(()=>MOCK_CFG.glossary.length===1));
  await p.locator(".g-del").last().click();await p.click("#modal-btns .danger");
  await until(()=>p.locator("#undo-glossary button").isVisible());await p.click("#undo-glossary button");await p.evaluate(()=>flushSettings());
  ok("术语删除可撤销",await p.evaluate(()=>MOCK_CFG.glossary.length===1));
  await p.fill('[data-gi="0"][data-gk="zh"]',"字体导入前的新译名");await p.click("#font-import");await p.evaluate(()=>flushSettings());
  ok("导入字体保留术语编辑",await p.evaluate(()=>MOCK_CFG.glossary[0].zh==="字体导入前的新译名" && MOCK_CFG.export.user_font==="MockFont"));

  await p.evaluate(()=>window.__settingsMock.failSaves=true);
  await p.check("#cfg-bilingual",{force:true});
  await until(()=>p.locator("#save-layout").textContent().then(t=>t.includes("保存失败")));
  ok("写入失败保留输入",await p.locator("#cfg-bilingual").isChecked() && !(await p.evaluate(()=>MOCK_CFG.export.bilingual)));
  await p.evaluate(()=>window.__settingsMock.failSaves=false);await p.click("#save-layout button");
  await until(()=>p.evaluate(()=>MOCK_CFG.export.bilingual));
  ok("失败重试成功",await p.evaluate(()=>MOCK_CFG.export.bilingual));
  await p.fill("#cfg-llm-model","LATEST-MODEL");await p.click('.nav-item[data-view="tasks"]');
  await p.click("#btn-queue-toggle");
  ok("启动前提交最后一次输入",await p.evaluate(()=>window.__settingsMock.calls.some(c=>c.method==="start" && c.config.llm.model==="LATEST-MODEL")));
  await p.click('.nav-item[data-view="settings"]');
  await p.evaluate(()=>window.__settingsMock.failSaves=true);await p.fill("#cfg-llm-model","BEFORE-CLOSE");
  await p.evaluate(()=>window.runtime.Quit());
  await until(()=>p.locator("#modal-title").textContent().then(t=>t==="退出前保存失败"));
  ok("系统关闭先等待保存",(await p.locator("#modal-title").textContent())==="退出前保存失败" && !(await p.evaluate(()=>window.__settingsMock.closed)));
  await p.locator("#modal-btns button").nth(1).click();
  ok("继续编辑不退出",!(await p.evaluate(()=>window.__settingsMock.closed)));
  await p.evaluate(()=>window.__settingsMock.failSaves=false);await p.click("#win-close");
  await until(()=>p.locator("#modal-title").textContent().then(t=>t==="退出前保存失败"));
  await p.locator("#modal-btns button").first().click();
  await until(()=>p.evaluate(()=>window.__settingsMock.closed));
  ok("重试保存后退出",await p.evaluate(()=>window.__settingsMock.closed && MOCK_CFG.llm.model==="BEFORE-CLOSE"));
  ok("设置回归无运行时错误",errors.length===0,errors.join(" | "));
  fs.mkdirSync("output/playwright",{recursive:true});
  await p.evaluate(()=>{applyTheme("light");document.querySelector(".main").scrollTop=0;});
  await p.waitForTimeout(250);
  await p.screenshot({path:"output/playwright/settings-autosave-light.png"});
  await p.evaluate(()=>applyTheme("dark"));await p.waitForTimeout(250);
  await p.screenshot({path:"output/playwright/settings-autosave-dark.png"});
  await p.close();

  const q=await browser.newPage({viewport:{width:1040,height:680}});
  await q.goto(PAGE_URL,{waitUntil:"load"});await until(()=>q.evaluate(()=>window.__settingsMock.ready));
  await q.click('.nav-item[data-view="settings"]');
  const previous=await q.evaluate(()=>MOCK_CFG.llm.model);
  await q.evaluate(()=>window.__settingsMock.failSaves=true);
  await q.fill("#cfg-llm-model","DISCARD-THIS-EDIT");await q.click("#win-close");
  await until(()=>q.locator("#modal-title").textContent().then(t=>t==="退出前保存失败"));
  await q.locator("#modal-btns button").nth(2).click();await until(()=>q.evaluate(()=>window.__settingsMock.closed));
  ok("放弃未保存修改并退出保留已存版本",await q.evaluate(old=>window.__settingsMock.closed && MOCK_CFG.llm.model===old,previous));
  await q.close();
}

// ============ [10a] 恢复默认规则预设 ============
console.log("\n[10a] 恢复默认规则预设");
{
  const p = await browser.newPage({viewport:{width:1280,height:900}});
  await p.goto(PAGE_URL, {waitUntil:"load"});
  await until(()=>p.evaluate(()=>window.__settingsMock.ready));
  await p.click('.nav-item[data-view="settings"]');
  const reset = p.locator("#btn-rule-reset"), confirm = p.getByRole("button", {name:"确认", exact:true});
  ok("出厂规则未变时恢复按钮置灰", await reset.isDisabled());
  await p.click('[data-rrow="0"]');
  await p.click('[data-redit="0"]');
  await p.fill('[data-rtext]', "PHYSICS-DRAFT");
  await p.evaluate(()=>flushSettings());
  ok("仅有草稿也可以恢复默认", await reset.isEnabled());
  await reset.click();
  ok("恢复确认使用指定文案，默认焦点在取消", await p.locator("#modal-title").textContent() === "恢复默认预设？" &&
    await p.locator("#modal-body").textContent() === "将还原为内置的 9 套学科预设，并启用「物理」。自建预设将被清除。" &&
    await p.getByRole("button", {name:"取消", exact:true}).evaluate(el=>el === document.activeElement));
  const savesBeforeCancel = await p.evaluate(()=>window.__settingsMock.calls.length);
  await p.keyboard.press("Enter");
  ok("按回车取消恢复，不清草稿也不发出写入", await p.locator("#modal-scrim").isHidden() &&
    await p.evaluate(n=>window.__settingsMock.calls.length === n && CFG.rules.presets[0].draft_text === "PHYSICS-DRAFT", savesBeforeCancel));

  await p.click("#btn-rule-add");
  await p.click('[data-rsave="9"]');
  await p.click('[data-rapply="9"]');
  await until(()=>p.locator('[data-ri="9"]').evaluate(el=>el.classList.contains("live")));
  await p.click('[data-redit="9"]');
  await p.evaluate(() => {
    __settingsMock.failSaves = true;
    const draft = document.querySelector("[data-rtext]");
    draft.value = "CUSTOM-DRAFT";
    draft.dispatchEvent(new Event("input", {bubbles:true}));
    document.getElementById("btn-rule-reset").click();
    document.querySelector("#modal-btns .danger").click();
  });
  await until(()=>p.locator("#modal-title").textContent().then(t=>t === "无法恢复默认预设"));
  ok("恢复保存失败时保留原预设、当前生效项和未保存草稿", await p.locator("#modal-title").textContent() === "无法恢复默认预设" &&
    await p.inputValue("[data-rtext]") === "CUSTOM-DRAFT" && await p.evaluate(()=>CFG.rules.active !== "物理" && MOCK_CFG.rules.presets.length === 10));
  await p.getByRole("button", {name:"知道了", exact:true}).click();
  await p.evaluate(()=>{__settingsMock.failSaves = false;});
  await p.locator("#save-rules button").click();
  await p.evaluate(()=>flushSettings());
  ok("普通保存重试只保存原草稿，不会偷偷恢复默认", await p.evaluate(()=>MOCK_CFG.rules.presets.length === 10 &&
    MOCK_CFG.rules.presets[9].draft_text === "CUSTOM-DRAFT"));

  await p.click("#btn-rule-add");
  await p.click('[data-rsave="10"]');
  await p.locator('[data-rapply="10"]').waitFor();
  await p.evaluate(()=>{__settingsMock.delay = 400;});
  await p.click('[data-rdel="10"]');
  await p.click("#modal-btns .danger");
  await reset.click();
  await confirm.click();
  ok("恢复写入期间不允许继续改规则", await p.locator("#btn-rule-add").isDisabled() &&
    await p.locator("#rule-list").evaluate(el=>el.inert));
  const restored = () => p.evaluate(()=>MOCK_CFG.rules.active === "物理" && MOCK_CFG.rules.presets.length === 9 &&
    MOCK_CFG.rules.presets[0].name === "物理" && MOCK_CFG.rules.presets[0].text === MOCK_IRON &&
    MOCK_CFG.rules.presets[1].name === "通用学术" && MOCK_CFG.rules.presets[1].text === MOCK_GENERAL &&
    MOCK_CFG.rules.presets.every(p=>p.draft_text === undefined));
  await until(async()=>await restored() && await p.locator("#rule-list .rule-card").count() === 2);
  ok("在途保存不会覆盖恢复结果，清除规则草稿和旧撤销入口并回到默认折叠2套", await restored() && await reset.isDisabled() &&
    await p.locator("#rule-list .r-draft, #undo-rules").count() === 0 &&
    (await p.locator("#btn-rule-toggle").textContent()).includes("展开全部预设（共 9 套）"));
  ok("恢复仅写入规则设置", await p.evaluate(()=>Object.keys(__settingsMock.calls.filter(c=>c.method === "save").at(-1).patch).join() === "rules"));
  await p.reload({waitUntil:"load"});
  await until(()=>p.evaluate(()=>window.__settingsMock.ready));
  await p.click('.nav-item[data-view="settings"]');
  ok("重新打开仍保持内置规则和生效状态", await restored() && await reset.isDisabled() && await p.locator(".rule-card.live .r-name").textContent() === "物理");

  await p.click('[data-rrow="0"]');
  await p.click('[data-redit="0"]');
  await p.fill('[data-rtext]', "ONLY-DRAFT");
  await p.evaluate(()=>{MOCK_CFG.rules.active = "通用学术";});
  await reset.click();
  await confirm.click();
  await until(async()=>await restored() && await reset.isDisabled());
  ok("恢复写入完整规则和生效项，不漏掉页面外修改过的生效项", await restored() && await p.evaluate(()=>{
    const {rules} = __settingsMock.calls.filter(c=>c.method === "save").at(-1).patch;
    return rules.active === "物理" && rules.presets.length === 9;
  }));

  // 折叠/展开 9 套预设 + 切换第 3-9 套后收起展示「生效中 + 通用学术」+ 隐藏草稿提示 + 按本学科恢复单条默认
  const toggleBtn = p.locator("#btn-rule-toggle");
  ok("默认折叠仅展示 2 张预设卡且显示展开按钮", await p.locator("#rule-list .rule-card").count() === 2 &&
    (await toggleBtn.textContent()) === "展开全部预设（共 9 套）");
  await toggleBtn.click();
  ok("点击展开后显示全部 9 张卡，按钮切换为收起显示", await p.locator("#rule-list .rule-card").count() === 9 &&
    (await toggleBtn.textContent()) === "收起显示");
  // 编辑「化学材料」(index 4) 存草稿，并应用「生物医学」(index 3)
  await p.click('[data-rrow="4"]');
  await p.click('[data-redit="4"]');
  await p.fill('[data-rtext]', "CHEM-DRAFT ⟦F1⟧");
  await p.click('[data-rsave="4"]');
  await p.click('[data-rrow="3"]');
  await p.click('[data-rapply="3"]');
  await until(() => p.evaluate(() => MOCK_CFG.rules.active === "生物医学"));
  await toggleBtn.click();
  ok("收起后仅显示「生物医学（生效中）+ 通用学术」且按钮提示 1 项隐藏草稿",
    await p.locator("#rule-list .rule-card").count() === 2 &&
    (await p.locator("#rule-list .rule-card").nth(0).locator(".r-name").textContent()) === "生物医学" &&
    (await p.locator("#rule-list .rule-card").nth(1).locator(".r-name").textContent()) === "通用学术" &&
    (await toggleBtn.textContent()) === "展开全部预设（共 9 套 · 1 项有草稿）");
  // 展开验证单条「恢复本条默认」仅还原「化学材料」自己的出厂正文，绝不动其他预设
  await toggleBtn.click();
  await p.click('[data-rrow="4"]');
  await p.click('[data-rreset="4"]');
  await p.getByRole("button", {name:"恢复", exact:true}).click();
  await until(() => p.evaluate(() => MOCK_CFG.rules.presets[4].draft_text === undefined));
  ok("单条恢复本条默认仅还原「化学材料」本学科出厂正文，不影响当前生效的「生物医学」",
    await p.evaluate(() => MOCK_CFG.rules.active === "生物医学" &&
      MOCK_CFG.rules.presets[4].text === MOCK_STOCK_PRESETS[4].text &&
      MOCK_CFG.rules.presets[4].draft_text === undefined));

  // 删到只剩最后 1 套验证删除按钮置灰且隐藏展开按钮
  await p.evaluate(() => {
    MOCK_CFG.rules.active = "物理";
    MOCK_CFG.rules.presets = MOCK_CFG.rules.presets.slice(0, 2);
    sessionStorage.setItem("literature-settings-mock", JSON.stringify(MOCK_CFG));
  });
  await p.reload({waitUntil:"load"});
  await until(()=>p.evaluate(()=>window.__settingsMock.ready));
  await p.click('.nav-item[data-view="settings"]');
  ok("预设 <= 2 套时自动隐藏展开/收起按钮", await p.locator("#btn-rule-toggle").isHidden());
  await p.click('[data-rrow="1"]');await p.click('[data-rdel="1"]');
  await p.locator("#modal-btns .danger").click();
  await p.click('[data-rrow="0"]');
  ok("最后一套预设保留删除按钮但不可删除", await p.locator('[data-rdel="0"]').isDisabled());
  await p.close();
}

// ============ [10b] 并行配置更改与显式规则提交 ============
console.log("\n[10b] 规则提交并发与恢复保护");
{
  const p = await browser.newPage({viewport:{width:1280,height:900}});
  const errors=[]; p.on("pageerror", e=>errors.push(String(e)));
  await p.goto(PAGE_URL,{waitUntil:"load"});
  await p.waitForFunction(()=>__settingsMock.ready);
  await p.click('.nav-item[data-view="settings"]');
  const row = i => p.locator(`[data-rrow="${i}"]`);
  const apply = i => p.locator(`[data-rapply="${i}"]`);
  const edit = i => p.locator(`[data-redit="${i}"]`);
  const modalOK = p.getByRole("button",{name:"知道了",exact:true});
  const holdNextSave = async () => {
    await p.evaluate(()=>{
      const update=App.UpdateSettings;
      App.UpdateSettings=async patch=>{
        App.UpdateSettings=update;
        const fail=await new Promise(resolve=>{window.finishRuleTestWrite=resolve;});
        if (fail) throw new Error("模拟前一笔写入失败");
        return update(patch);
      };
      delete window.finishRuleTestWrite;
    });
  };
  const finishSave = async () => {
    await p.waitForFunction(()=>window.finishRuleTestWrite);
    await p.evaluate(()=>window.finishRuleTestWrite(true));
  };

  await p.evaluate(()=>MOCK_CFG.rules.presets.push({name:"另一窗口新增",text:"保留外部预设"}));
  await row(0).click(); await edit(0).click();
  await holdNextSave();
  await p.fill("[data-rtext]","待保存的物理草稿 ⟦F1⟧");
  ok("输入时草稿标签不跳到箭头后", await p.locator(".r-draft").evaluate(el=>el.nextElementSibling?.matches(".r-chev, .r-peek")));
  await p.waitForFunction(()=>window.finishRuleTestWrite);
  await row(1).click(); await apply(1).click(); await finishSave();
  await p.waitForFunction(()=>!ruleWritePending && MOCK_CFG.rules.active === "通用学术");
  ok("旧草稿失败后仍尝试切换；另一条草稿与外部预设都保留", await p.evaluate(()=>{
    const last = __settingsMock.calls.filter(c=>c.method==="save").at(-1).patch.rules;
    return !last.presets && !last.edits && CFG.rules.presets.length === 10 && settingsConfirmed.rules.presets.length === 10 &&
      CFG.rules.presets[0].draft_text === "待保存的物理草稿 ⟦F1⟧" && settingsJobs.get("rules")?.error;
  }));
  await p.locator("#save-rules button").click(); await p.evaluate(()=>flushSettings());
  ok("重试只保存待存草稿，不会再切换规则或覆盖外部列表", await p.evaluate(()=>MOCK_CFG.rules.presets[0].draft_text === "待保存的物理草稿 ⟦F1⟧" &&
    MOCK_CFG.rules.presets[9].name === "另一窗口新增" && MOCK_CFG.rules.active === "通用学术"));

  await row(0).click(); await edit(0).click();
  await holdNextSave(); await p.fill("[data-rtext]","旧一笔 ⟦F1⟧");
  await p.waitForFunction(()=>window.finishRuleTestWrite);
  await p.fill("[data-rtext]","手动保存的新版 ⟦F1⟧"); await p.locator("[data-rsave]").click(); await finishSave();
  await apply(0).waitFor();
  ok("旧自动保存失败，不取消新的手动保存", await p.evaluate(()=>MOCK_CFG.rules.presets[0].draft_text === "手动保存的新版 ⟦F1⟧"));

  await edit(0).click(); await holdNextSave(); await p.fill("[data-rtext]","将直接应用 ⟦F1⟧");
  await p.waitForFunction(()=>window.finishRuleTestWrite);
  await row(0).click(); await row(0).click(); await apply(0).click(); await finishSave();
  await p.waitForFunction(()=>!ruleWritePending);
  ok("旧草稿未落盘时仍可原子应用选中的正文", await p.evaluate(()=>MOCK_CFG.rules.active === "物理" &&
    MOCK_CFG.rules.presets[0].text === "将直接应用 ⟦F1⟧" && !MOCK_CFG.rules.presets[0].draft_text && !settingsJobs.has("rules")));

  await row(1).click();
  for (const destination of ["task", "close"]) {
    await holdNextSave(); await apply(1).click();
    await p.waitForFunction(()=>window.finishRuleTestWrite);
    if (destination === "task") {
      // 导航本身也等待保存；直接触发任务按钮以独立覆盖任务入口的保护。
      await p.locator("#btn-queue-toggle").evaluate(el=>el.click());
    } else await p.locator("#win-close").click();
    await finishSave();
    await p.locator("#modal-scrim").waitFor();
    const abortMsg = await p.locator("#modal-body").textContent();
    ok(destination === "task" ? "在途应用失败并阻止启动时合并提示" : "在途应用失败并阻止退出时合并提示",
      !abortMsg.includes("Error:") && abortMsg.includes(destination === "task" ? "未启动任务" : "本次未退出"));
    await modalOK.click();
    ok(destination === "task" ? "应用在途失败，不用旧规则启动任务" : "应用在途失败，不误退出", await p.evaluate(()=>
      !__settingsMock.calls.some(c=>c.method==="start") && !__settingsMock.closed && MOCK_CFG.rules.active === "物理"));
    await p.click('.nav-item[data-view="settings"]');
  }

  await p.evaluate(()=>MOCK_CFG.rules.presets.splice(1,1));
  await apply(1).click(); await modalOK.click();
  ok("目标被其他窗口删除，应用显示失败且不切换", await p.evaluate(()=>MOCK_CFG.rules.active === "物理" && CFG.rules.active === "物理"));

  await edit(1).click(); await holdNextSave(); await p.fill("[data-rtext]","旧自动保存故障后的整组恢复");
  await p.waitForFunction(()=>window.finishRuleTestWrite);
  await p.locator("#btn-rule-reset").click();
  await p.getByRole("button",{name:"确认",exact:true}).click(); await finishSave();
  await p.waitForFunction(()=>!ruleWritePending);
  ok("旧自动保存失败，不取消用户确认的整组恢复", await p.evaluate(()=>
    MOCK_CFG.rules.presets.length===9 && MOCK_CFG.rules.active==="物理" && MOCK_CFG.rules.presets[0].text===MOCK_IRON && !settingsJobs.has("rules")));

  await row(0).click(); await edit(0).click(); await p.fill("[data-rtext]","恢复前保留的草稿 ⟦F1⟧");
  await p.locator("[data-rsave]").click(); await apply(0).waitFor();
  await p.evaluate(()=>{__settingsMock.failSaves=true;});
  await p.locator('[data-rreset="0"]').click();
  await p.getByRole("button",{name:"恢复",exact:true}).click(); await modalOK.click();
  ok("恢复本条默认写入失败时，原草稿和生效正文不变", await p.evaluate(()=>CFG.rules.presets[0].draft_text === "恢复前保留的草稿 ⟦F1⟧" &&
    MOCK_CFG.rules.presets[0].draft_text === CFG.rules.presets[0].draft_text && MOCK_CFG.rules.presets[0].text === MOCK_IRON));
  await p.evaluate(()=>{__settingsMock.failSaves=false;});

  const blockSaving = async (open, suffix) => {
    await holdNextSave(); await p.fill("#cfg-llm-model","触发配置恢复" + suffix);
    await p.waitForFunction(()=>window.finishRuleTestWrite);
    await open(); await p.evaluate(()=>{__settingsMock.corrupt=true;}); await finishSave();
    await p.waitForFunction(()=>settingsRecoveryBlocked);
  };
  const recover = async () => {
    await p.locator('[data-recover="restore_backup"]').click();
    await p.waitForFunction(()=>settingsReady && !settingsRecoveryBlocked);
    await p.evaluate(()=>flushSettings(true));
  };
  await blockSaving(()=>p.locator('[data-rreset="0"]').click(), "1");
  await p.getByRole("button",{name:"恢复",exact:true}).click(); await modalOK.click();
  ok("确认框打开期间进入恢复状态，不会抹掉原草稿", await p.evaluate(()=>CFG.rules.presets[0].draft_text === "恢复前保留的草稿 ⟦F1⟧" && !settingsJobs.has("rules")));
  await recover();
  await row(1).click();
  await blockSaving(()=>p.locator('[data-rdel="1"]').click(), "2");
  await p.locator("#modal-btns").getByRole("button",{name:"删除",exact:true}).click(); await modalOK.click();
  ok("确认删除时配置已经阻塞，保留预设且不出现撤销", await p.evaluate(()=>CFG.rules.presets.length===9 && !settingsJobs.has("rules") && !document.querySelector("#undo-rules")));
  await recover();
  await p.locator("#btn-rule-add").click(); await p.locator("[data-rsave]").click();
  await apply(9).waitFor(); await p.locator('[data-rdel="9"]').click();
  await p.locator("#modal-btns").getByRole("button",{name:"删除",exact:true}).click();
  await p.evaluate(()=>flushSettings());
  await blockSaving(()=>p.evaluate(()=>{ document.querySelector("[data-rname='0']").click(); document.querySelector(".prename").value="不应改名"; }), "3");
  await p.evaluate(()=>{ruleOpen=0; ruleEditing=true; renderRules();});
  ok("进入恢复状态不会提交失焦改名，重绘后仍禁止编辑、保存及撤销", await p.evaluate(()=>CFG.rules.presets[0].name === "物理") &&
    await p.locator("[data-rtext]").isDisabled() && await p.locator("[data-rsave]").isDisabled() && await p.locator("#undo-rules button").isDisabled());
  ok("规则并发回归无前端运行时错误", !errors.length, errors.join("; "));
  await p.close();
}

// ============ [10c] 规则改名原子提交、冲突隔离与重新读取 ============
console.log("\n[10c] 规则改名原子提交、冲突隔离与重新读取");
{
  const p = await browser.newPage({viewport:{width:1280,height:900}});
  const errors = []; p.on("pageerror", e => errors.push(String(e)));
  await p.goto(PAGE_URL, {waitUntil:"load"});
  await p.waitForFunction(() => __settingsMock.ready);
  await p.click('.nav-item[data-view="settings"]');
  const row = i => p.locator(`[data-rrow="${i}"]`);
  const apply = i => p.locator(`[data-rapply="${i}"]`);
  const edit = i => p.locator(`[data-redit="${i}"]`);
  const modalOK = p.getByRole("button", {name:"知道了", exact:true});

  // 1. 编辑态无改动点击保存不显示「已保存」
  await row(0).click(); await edit(0).click();
  await p.locator("[data-rsave]").click(); await apply(0).waitFor();
  ok("无改动点击保存不误报已保存", !(await p.locator("#save-rules").textContent()).includes("已保存"));

  // 2. 改名保存失败一次后直接应用，原子替换旧名且不留重复预设
  await p.evaluate(() => { __settingsMock.failSaves = true; });
  await p.locator('[data-rname="1"]').click();
  await p.fill(".prename", "学术2");
  await p.locator(".prename").blur();
  await until(() => p.locator("#save-rules").textContent().then(t => t.includes("保存失败")));
  await p.evaluate(() => { __settingsMock.failSaves = false; });
  await row(1).click(); await apply(1).click();
  await p.waitForFunction(() => !ruleWritePending && MOCK_CFG.rules.active === "学术2");
  ok("未落盘改名直接应用不产生重复预设", await p.evaluate(() =>
    MOCK_CFG.rules.presets.length === 9 &&
    MOCK_CFG.rules.presets.slice(0, 2).map(x => x.name).join(",") === "物理,学术2" &&
    !settingsJobs.has("rules") && rulePendingRenames.size === 0));

  // 3. 生效项改名未落盘后执行单条恢复，同样原子替换且保留生效项
  await p.evaluate(() => { __settingsMock.failSaves = true; });
  await p.locator('[data-rname="1"]').click();
  await p.fill(".prename", "学术3");
  await p.locator(".prename").blur();
  await until(() => p.locator("#save-rules").textContent().then(t => t.includes("保存失败")));
  await edit(1).click();
  await p.fill("[data-rtext]", "学术3自定义草稿 ⟦F1⟧");
  await row(1).click(); await row(1).click();
  await p.evaluate(() => { __settingsMock.failSaves = false; });
  await p.locator('[data-rreset="1"]').click();
  await p.getByRole("button", {name:"恢复", exact:true}).click();
  await p.waitForFunction(() => !ruleWritePending && MOCK_CFG.rules.active === "学术3");
  ok("生效项未落盘改名后恢复本条默认不留重复预设", await p.evaluate(() =>
    MOCK_CFG.rules.presets.length === 9 &&
    MOCK_CFG.rules.presets[1].name === "学术3" &&
    MOCK_CFG.rules.active === "学术3" &&
    MOCK_CFG.rules.presets[1].draft_text === undefined &&
    !settingsJobs.has("rules")));

  // 恢复默认预设继续后续场景
  await p.locator("#btn-rule-reset").click();
  await p.getByRole("button", {name:"确认", exact:true}).click();
  await p.waitForFunction(() => !ruleWritePending && MOCK_CFG.rules.presets[1].name === "通用学术");

  // 4. 单条预设进入冲突集合，不阻塞其他无冲突预设保存，且可通过「重新读取」解除冲突
  await p.evaluate(() => { MOCK_CFG.rules.presets[0].draft_text = "窗口B的草稿"; });
  await row(0).click(); await edit(0).click();
  await p.fill("[data-rtext]", "窗口A的冲突草稿 ⟦F1⟧");
  await row(1).click(); await apply(1).click();
  await p.waitForFunction(() => !ruleWritePending && MOCK_CFG.rules.active === "通用学术");
  ok("外部修改物理草稿后本地草稿进入冲突集合", await p.evaluate(() =>
    ruleEditConflicts.has("物理") && CFG.rules.presets[0].draft_text === "窗口A的冲突草稿 ⟦F1⟧"));
  await edit(1).click();
  await p.fill("[data-rtext]", "无冲突的学术草稿 ⟦F1⟧");
  await p.locator("[data-rsave]").click();
  await apply(1).waitFor();
  const conflictBar = await p.locator("#save-rules").textContent();
  ok("单条冲突不阻塞保存其他无冲突预设，且提示不含 Error 前缀并提供重新读取",
    await p.evaluate(() => MOCK_CFG.rules.presets[1].draft_text === "无冲突的学术草稿 ⟦F1⟧") &&
    !conflictBar.includes("Error:") &&
    await p.locator("#save-rules [data-rules-reload]").isVisible());
  await p.locator("#save-rules [data-rules-reload]").click();
  await p.locator("#modal-btns .danger").click();
  await p.waitForFunction(() => !ruleWritePending && ruleEditConflicts.size === 0 && !settingsJobs.has("rules"));
  ok("点击重新读取同步磁盘规则并解除冲突", await p.evaluate(() =>
    CFG.rules.presets[0].draft_text === "窗口B的草稿" &&
    CFG.rules.presets[1].draft_text === "无冲突的学术草稿 ⟦F1⟧") &&
    !(await p.locator("#save-rules").textContent()).includes("保存失败"));

  // 5. 应用目标缺失报错不掐断另一条预设健康的 600ms 防抖草稿
  await p.evaluate(() => { MOCK_CFG.rules.presets.splice(1, 1); });
  await row(0).click(); await edit(0).click();
  await p.fill("[data-rtext]", "防抖应照常落盘 ⟦F1⟧");
  await row(1).click(); await apply(1).click();
  await p.locator("#modal-scrim").waitFor();
  const missingBody = await p.locator("#modal-body").textContent();
  await modalOK.click();
  await p.waitForFunction(() => MOCK_CFG.rules.presets[0].draft_text === "防抖应照常落盘 ⟦F1⟧");
  ok("应用目标冲突不掐断无关防抖草稿，且弹窗无 Error 前缀", !missingBody.includes("Error:") &&
    await p.evaluate(() => !settingsJobs.has("rules")));

  // 6. rebase 重放本地删除时兜底 active，页面不会丢失生效中标记
  await p.locator("#btn-rule-reset").click();
  await p.getByRole("button", {name:"确认", exact:true}).click();
  await p.waitForFunction(() => !ruleWritePending && MOCK_CFG.rules.presets.length === 9);
  await p.locator("#btn-rule-add").click();
  await p.locator("[data-rsave]").click();
  await apply(9).waitFor();
  await p.evaluate(() => { MOCK_CFG.rules.active = MOCK_CFG.rules.presets[9].name; __settingsMock.failSaves = true; });
  await p.locator('[data-rdel="9"]').click();
  await p.locator("#modal-btns .danger").click();
  await until(() => p.locator("#save-rules").textContent().then(t => t.includes("保存失败")));
  await p.evaluate(() => { __settingsMock.failSaves = false; });
  await row(0).click(); await edit(0).click();
  await p.fill("[data-rtext]", "临时草稿");
  await row(0).click(); await row(0).click();
  await p.locator('[data-rreset="0"]').click();
  await p.getByRole("button", {name:"恢复", exact:true}).click();
  await p.waitForFunction(() => !ruleWritePending);
  ok("变基重放本地删除后兜底生效项，界面仍保留生效中标记", await p.evaluate(() =>
    CFG.rules.presets.some(x => x.name === CFG.rules.active)) &&
    await p.locator("#rule-list .rule-card.live").count() === 1);

  // 7. 后台合并外部新增预设时不销毁正在输入的改名框
  await p.evaluate(() => flushSettings(true));
  await p.waitForFunction(() => MOCK_CFG.rules.presets.length === 9 && MOCK_CFG.rules.active === "物理");
  await p.evaluate(() => {
    __settingsMock.delay = 250;
    MOCK_CFG.rules.presets.push({name:"后台新预设", text:"外部新增"});
  });
  await edit(0).click();
  await p.fill("[data-rtext]", "触发后台同步 ⟦F1⟧");
  await p.evaluate(() => saveRulesDraft(0));
  await p.locator('[data-rname="1"]').click();
  await p.fill(".prename", "输入一半的名称");
  await p.waitForFunction(() => CFG.rules.presets.length === 10);
  ok("后台合并外部新增预设时保留正在输入的改名框", await p.locator(".prename").inputValue() === "输入一半的名称" &&
    await p.locator(".prename").evaluate(el => el === document.activeElement));
  await p.evaluate(() => { __settingsMock.delay = 0; });
  await p.keyboard.press("Escape");
  await p.evaluate(() => flushSettings());

  ok("规则扩展回归无前端运行时错误", !errors.length, errors.join("; "));
  await p.close();
}

// ============ [11] 仅实际变更保存与反馈 ============
console.log("\n[11] 保存变更判断与反馈时序");
{
  const p=await browser.newPage({viewport:{width:1040,height:800}});
  const errors=[];p.on("pageerror",e=>errors.push(String(e)));
  await p.goto(PAGE_URL,{waitUntil:"load"});await until(()=>p.evaluate(()=>window.__settingsMock.ready));
  await p.click('.nav-item[data-view="settings"]');
  const writes=()=>p.evaluate(()=>window.__settingsMock.calls.filter(c=>c.method==="save").length);
  const status=()=>p.locator("#save-service").textContent();
  ok("初始设置不显示保存成功",(await p.locator(".autosave-state").allTextContents()).every(t=>!t.trim()));
  await p.evaluate(()=>{
    for(const id of Object.keys(settingsFields)){
      const el=document.getElementById(id);el.focus();el.blur();
      if(el.tagName==="SELECT" || el.type==="checkbox")el.dispatchEvent(new Event("change",{bubbles:true}));
    }
    for(const el of document.querySelectorAll("#glossary-box input")){el.focus();el.blur();}
    document.getElementById("cfg-font").dispatchEvent(new Event("change",{bubbles:true}));
  });
  await p.click('[data-rrow="0"]');await p.click('[data-redit="0"]');
  await p.locator("[data-rtext]").dispatchEvent("input");
  await p.click('.nav-item[data-view="tasks"]');await p.click('.nav-item[data-view="settings"]');
  await p.evaluate(()=>flushSettings());
  ok("无改动的聚焦失焦选择和切页不写盘",await writes()===0);
  ok("无改动操作不产生已保存提示",(await p.locator(".autosave-state").allTextContents()).every(t=>!t.trim()));

  await p.evaluate(()=>window.__settingsMock.delay=120);
  await p.fill("#cfg-llm-model","REAL-CHANGE");await p.locator("#cfg-llm-model").blur();
  ok("实际写入未完成时不显示已保存",!(await status()).includes("已保存"));
  await until(()=>status().then(t=>t.includes("已保存")));
  ok("真实修改成功后才显示已保存",await p.evaluate(()=>MOCK_CFG.llm.model==="REAL-CHANGE") && (await status()).includes("已保存"));
  await p.evaluate(()=>window.__settingsMock.delay=0);
  const afterSave=await writes();
  await p.waitForTimeout(600);await p.locator("#cfg-llm-model").focus();await p.locator("#cfg-llm-model").blur();
  ok("已保存字段再次失焦不重复提交",await writes()===afterSave);
  await p.waitForTimeout(1100);
  ok("成功提示显示一秒后半秒淡出且无改动点击不延长",!(await status()).trim());

  const beforeCancel=await writes();
  await p.fill("#cfg-llm-model","CANCEL-BEFORE-SEND");await p.fill("#cfg-llm-model","REAL-CHANGE");
  await p.waitForTimeout(700);await p.evaluate(()=>flushSettings());
  ok("请求发出前恢复原值不保存",await writes()===beforeCancel);
  ok("撤回未发送修改不显示成功提示",!(await status()).trim());

  await p.evaluate(()=>window.__settingsMock.delay=250);
  const beforeRevert=await writes();
  await p.fill("#cfg-llm-model","IN-FLIGHT");await p.locator("#cfg-llm-model").blur();
  await p.fill("#cfg-llm-model","REAL-CHANGE");
  await until(()=>p.evaluate(()=>MOCK_CFG.llm.model==="IN-FLIGHT"));
  ok("旧响应不把尚未保存的新值标为成功",(await status()).includes("保存中") && !(await status()).includes("已保存"));
  await p.evaluate(()=>flushSettings());
  ok("请求发出后恢复原值仍正确保存",await writes()===beforeRevert+2 && await p.evaluate(()=>MOCK_CFG.llm.model==="REAL-CHANGE"));

  const beforeCoalesce=await writes();
  await p.fill("#cfg-llm-model","TARGET");await p.locator("#cfg-llm-model").blur();
  await p.fill("#cfg-llm-model","TRANSIENT");await p.fill("#cfg-llm-model","TARGET");await p.evaluate(()=>flushSettings());
  ok("改回正在提交的值不重复保存",await writes()===beforeCoalesce+1 && await p.evaluate(()=>MOCK_CFG.llm.model==="TARGET"));
  await p.evaluate(()=>{window.__settingsMock.delay=0;window.__settingsMock.failSaves=true;});
  await p.fill("#cfg-llm-model","SAVE-FAILURE");await p.locator("#cfg-llm-model").blur();
  await until(()=>status().then(t=>t.includes("保存失败")));
  const afterFailure=await writes();
  await p.waitForTimeout(1600);
  ok("失败提示不被旧成功提示的定时器清除",(await status()).includes("保存失败"));
  await p.locator("#cfg-llm-model").focus();await p.locator("#cfg-llm-model").blur();await p.waitForTimeout(150);
  ok("失败后未修改的失焦不自动重试",await writes()===afterFailure && (await status()).includes("保存失败"));
  await p.fill("#cfg-llm-model","TARGET");await p.evaluate(()=>flushSettings());
  ok("恢复已保存内容取消失败修改",await writes()===afterFailure && !(await status()).trim() && await p.evaluate(()=>MOCK_CFG.llm.model==="TARGET"));
  await p.evaluate(()=>window.__settingsMock.delay=200);
  const beforeFailedRevert=await writes();
  await p.fill("#cfg-llm-model","FAIL-IN-FLIGHT");await p.locator("#cfg-llm-model").blur();
  await p.fill("#cfg-llm-model","TARGET");await p.evaluate(()=>flushSettings());
  ok("在途请求失败但已恢复原值不误报成功或失败",await writes()===beforeFailedRevert+1 && !(await status()).trim() && await p.evaluate(()=>MOCK_CFG.llm.model==="TARGET"));
  await p.evaluate(()=>{window.__settingsMock.failSaves=false;window.__settingsMock.delay=0;});

  const beforePartial=await writes();
  await p.evaluate(()=>{
    const set=(id,value)=>{const el=document.getElementById(id);el.value=value;el.dispatchEvent(new Event("input",{bubbles:true}));};
    set("cfg-llm-model","PARTIAL-REVERT");set("cfg-llm-url","https://latest.invalid/v1");set("cfg-llm-model","TARGET");
  });
  await p.evaluate(()=>flushSettings());
  ok("撤回部分字段保留其他实际修改",await writes()===beforePartial+1 && await p.evaluate(()=>MOCK_CFG.llm.model==="TARGET" && MOCK_CFG.llm.base_url==="https://latest.invalid/v1"));

  await p.fill('[data-gi="0"][data-gk="en"]',"changed term");await p.fill('[data-gi="0"][data-gk="zh"]',"已改译名");await p.evaluate(()=>flushSettings());
  const afterTerm=await writes();
  await p.locator('[data-gi="0"][data-gk="en"]').focus();await p.locator('[data-gi="0"][data-gk="en"]').blur();
  await p.evaluate(()=>flushSettings());
  ok("已保存术语再次失焦不重复保存",await writes()===afterTerm && await p.evaluate(()=>MOCK_CFG.glossary[0].en==="changed term"));
  await p.selectOption("#cfg-font","heiti");await p.evaluate(()=>flushSettings());
  const afterFont=await writes();
  await p.locator("#cfg-font").dispatchEvent("change");await p.evaluate(()=>flushSettings());
  ok("已保存字体的相同选择不重复保存",await writes()===afterFont && await p.evaluate(()=>MOCK_CFG.export.font_preset==="heiti"));
  await p.click("#font-import");await p.evaluate(()=>flushSettings());
  const afterImport=await writes();
  await p.locator("#cfg-font").dispatchEvent("change");await p.evaluate(()=>flushSettings());
  ok("导入字体后同一选择不重复保存",await writes()===afterImport && await p.evaluate(()=>MOCK_CFG.export.user_font==="MockFont"));
  const beforeIME=await writes();
  await p.evaluate(()=>{
    const el=document.getElementById("cfg-llm-model");el.focus();
    el.dispatchEvent(new CompositionEvent("compositionstart",{bubbles:true}));
    el.value="IME-PENDING";el.dispatchEvent(new InputEvent("input",{bubbles:true,isComposing:true}));
  });
  await p.waitForTimeout(700);
  ok("组合输入清除旧成功提示且不保存半成品",await writes()===beforeIME && !(await status()).includes("已保存") && await p.evaluate(()=>MOCK_CFG.llm.model==="TARGET"));
  await p.locator("#cfg-llm-model").dispatchEvent("compositionend");await p.evaluate(()=>flushSettings());
  ok("组合输入结束保存后才确认成功",await p.evaluate(()=>MOCK_CFG.llm.model==="IME-PENDING") && (await status()).includes("已保存"));
  await p.evaluate(()=>window.__settingsMock.delay=200);
  await p.fill("#cfg-llm-model","BEFORE-IME");await p.locator("#cfg-llm-model").blur();
  await p.evaluate(()=>{
    const el=document.getElementById("cfg-llm-model");el.focus();
    el.dispatchEvent(new CompositionEvent("compositionstart",{bubbles:true}));
    el.value="IME-LATEST";el.dispatchEvent(new InputEvent("input",{bubbles:true,isComposing:true}));
  });
  await until(()=>p.evaluate(()=>MOCK_CFG.llm.model==="BEFORE-IME"));
  ok("旧写入完成不把当前组合输入标为已保存",!(await status()).includes("已保存"));
  await p.locator("#cfg-llm-model").dispatchEvent("compositionend");await p.evaluate(()=>flushSettings());
  ok("在途保存与组合输入交错后保留最新内容",await p.evaluate(()=>MOCK_CFG.llm.model==="IME-LATEST") && (await status()).includes("已保存"));
  ok("保存状态回归无运行时错误",errors.length===0,errors.join(" | "));
  await p.close();
}

// ============ [12] 输出卡片统一保存提示 ============
console.log("\n[12] 输出卡片右上角保存反馈");
{
  const p=await browser.newPage({viewport:{width:1040,height:800}});
  const errors=[];p.on("pageerror",e=>errors.push(String(e)));
  await p.goto(PAGE_URL,{waitUntil:"load"});await until(()=>p.evaluate(()=>window.__settingsMock.ready));
  await p.click('.nav-item[data-view="settings"]');
  const card=p.locator('.set-card[data-section="output"]');
  const status=()=>p.locator("#save-output").textContent();
  const layout=()=>card.evaluate(el=>{
    const top=el.getBoundingClientRect().top;
    return [el.querySelector("#cfg-font").getBoundingClientRect().top-top,el.querySelector("#cfg-outdir").getBoundingClientRect().top-top];
  });
  const before=await layout();
  await p.selectOption("#cfg-font","songti");await p.evaluate(()=>flushSettings());
  ok("字体保存提示位于输出标题右侧",await p.locator('.set-card[data-section="output"] h3 #save-output.saved').count()===1);
  ok("字体控件下方不再有保存提示",await p.locator("#cfg-font").evaluate(el=>!el.parentElement.querySelector(".autosave-state")) && await card.locator(".autosave-state").count()===1);
  const after=await layout();
  ok("保存提示不改变字体与目录行的位置",before.every((v,i)=>Math.abs(v-after[i])<1));
  await p.evaluate(()=>applyTheme("light"));await p.waitForTimeout(200);
  await card.screenshot({path:"output/playwright/settings-output-status-v4.png"});

  await p.evaluate(()=>window.__settingsMock.delay=600);
  await p.selectOption("#cfg-font","heiti");await p.fill("#cfg-outdir","D:\\Demo\\Library");await p.locator("#cfg-outdir").blur();
  await until(()=>p.evaluate(()=>MOCK_CFG.export.font_preset==="heiti"));
  ok("字体先保存完成时仍提示目录保存中",(await status()).includes("保存中") && !(await status()).includes("已保存"));
  await p.evaluate(()=>flushSettings());
  ok("字体与目录完成后只显示一条成功提示",(await status())==="✓ 已保存" && await card.locator(".autosave-state.saved").count()===1 && await p.evaluate(()=>MOCK_CFG.export.output_dir==="D:\\Demo\\Library"));
  await p.waitForTimeout(1100);
  ok("较早完成的保存定时器不隐藏较晚成功提示",(await status()).includes("已保存"));
  await p.waitForTimeout(650);
  ok("统一成功提示在最后一次保存后一秒加半秒淡出后隐藏",!(await status()).trim());
  await p.evaluate(()=>{window.__settingsMock.delay=0;window.__settingsMock.failSaves=true;});
  await p.fill("#cfg-outdir","D:\\Demo\\Blocked");await p.locator("#cfg-outdir").blur();
  await until(()=>status().then(t=>t.includes("保存失败")));
  await p.evaluate(()=>window.__settingsMock.failSaves=false);await p.selectOption("#cfg-font","songti");
  await until(()=>p.evaluate(()=>MOCK_CFG.export.font_preset==="songti"));
  ok("字体成功不覆盖目录失败",(await status()).includes("保存失败") && (await status()).includes("归档目录："));
  await p.locator("#save-output button").click();await until(()=>status().then(t=>t.includes("已保存")));
  ok("共享位置可重试目录保存",await p.evaluate(()=>MOCK_CFG.export.output_dir==="D:\\Demo\\Blocked"));

  await p.evaluate(()=>window.__settingsMock.failSaves=true);await p.selectOption("#cfg-font","heiti");
  await until(()=>status().then(t=>t.includes("保存失败")));
  await p.evaluate(()=>window.__settingsMock.failSaves=false);
  await p.fill("#cfg-outdir","D:\\Demo\\Other");await p.locator("#cfg-outdir").blur();
  await until(()=>p.evaluate(()=>MOCK_CFG.export.output_dir==="D:\\Demo\\Other"));
  ok("目录成功不覆盖字体失败",(await status()).includes("保存失败") && (await status()).includes("字体："));
  await p.locator("#save-output button").click();await until(()=>status().then(t=>t.includes("已保存")));
  ok("共享位置可重试字体保存",await p.evaluate(()=>MOCK_CFG.export.font_preset==="heiti"));

  await p.evaluate(()=>window.__settingsMock.failSaves=true);await p.selectOption("#cfg-font","songti");
  await p.fill("#cfg-outdir","D:\\Demo\\Both");await p.locator("#cfg-outdir").blur();
  await until(()=>p.locator("#save-output button").count().then(n=>n===2));
  ok("两项失败保留各自的重试入口",(await p.locator("#save-output button").allTextContents()).join("/").includes("重试字体") && (await status()).includes("归档目录："));
  await p.evaluate(()=>window.__settingsMock.failSaves=false);
  await p.getByRole("button",{name:"重试字体",exact:true}).click();
  await until(()=>p.evaluate(()=>MOCK_CFG.export.font_preset==="songti"));
  ok("重试其中一项不清除另一项错误",(await status()).includes("归档目录：") && !(await status()).includes("字体："));
  await p.locator("#save-output button").click();await until(()=>status().then(t=>t.includes("已保存")));
  ok("两项重试后正确保存最终配置",await p.evaluate(()=>MOCK_CFG.export.font_preset==="songti" && MOCK_CFG.export.output_dir==="D:\\Demo\\Both"));
  ok("输出卡片回归无运行时错误",errors.length===0,errors.join(" | "));
  await p.close();
}

// ============ [13] MinerU 探测结果与连通状态 ============
console.log("\n[13] MinerU 检测结果表达");
{
  const p=await browser.newPage({viewport:{width:1040,height:800}});
  const errors=[];p.on("pageerror",e=>errors.push(String(e)));
  await p.goto(PAGE_URL,{waitUntil:"load"});await until(()=>p.evaluate(()=>window.__settingsMock.ready));
  await p.click('.nav-item[data-view="settings"]');
  const dot=p.locator('.conn-dot[data-conn="mineru"]');
  const message=p.locator('.conn-message').first();
  await dot.click();await until(()=>message.textContent().then(t=>t==="Token 有效，服务连通 · 解析功能待验证"));
  ok("MinerU 连通显示绿色对勾",(await dot.getAttribute("class")).includes("ok") && (await dot.textContent())==="✓");
  const green=await until(()=>dot.evaluate(el=>{
    const probe=document.createElement("span");
    probe.style.color="var(--ok)";
    document.body.append(probe);
    const want=getComputedStyle(probe).color;
    probe.remove();
    return getComputedStyle(el).color===want;
  }));
  ok("MinerU 连通图标使用成功绿",green===true);
  ok("探测成功不再使用信息提示图标",!(await dot.getAttribute("class")).includes("info") && (await dot.textContent())!=="ⓘ");
  ok("辅助技术能读取验证范围提示",await dot.getAttribute("aria-label")==="Token 有效，服务连通 · 解析功能待验证" && await message.getAttribute("role")==="status");
  ok("连通结果记录为信息级日志而非警告",await p.evaluate(()=>logLines.some(l=>l.level==="info" && l.msg==="MinerU：Token 有效，服务连通 · 解析功能待验证") && !logLines.some(l=>l.level==="warn" && l.msg==="MinerU：Token 有效，服务连通 · 解析功能待验证")));
  await p.evaluate(()=>applyTheme("light"));await p.waitForTimeout(200);
  await p.locator('.set-card[data-section="service"]').screenshot({path:"output/playwright/settings-mineru-status-v5.png"});
  for(const result of [
    {status:"error",message:"Token 认证失败，请检查凭据或账号权限",icon:"✕",cls:"bad"},
    {status:"error",message:"Token 已过期，请更新",icon:"✕",cls:"bad"},
    {status:"error",message:"暂时无法连接，请检查网络后重试",icon:"✕",cls:"bad"},
    {status:"warning",message:"已收到响应，暂时无法确认服务状态",icon:"!",cls:"warning"},
  ]){
    await p.evaluate(r=>window.__settingsMock.mineruResult={status:r.status,message:r.message},result);
    await dot.click();await until(()=>message.textContent().then(t=>t===result.message));
    ok("分类提示："+result.message,(await dot.getAttribute("class")).includes(result.cls) && (await dot.textContent())===result.icon && await message.textContent()===result.message);
  }
  await p.evaluate(()=>{window.__settingsMock.mineruResult=null;window.__settingsMock.delay=180;});
  await dot.click();await p.fill("#cfg-mineru-token","CHANGED-AFTER-REQUEST");await p.waitForTimeout(300);
  ok("旧信息响应不能覆盖已改变的 Token",(await dot.getAttribute("class")).includes("idle") && !(await message.textContent()).trim());
  ok("MinerU 文案回归无运行时错误",errors.length===0,errors.join(" | "));
  await p.close();
}

// ============ [14] 侧栏服务配置状态实时同步 ============
console.log("\n[14] 侧栏服务配置状态");
{
  const p=await browser.newPage({viewport:{width:1040,height:800}});
  const errors=[];p.on("pageerror",e=>errors.push(String(e)));
  await p.addInitScript(()=>{
    if (!sessionStorage.getItem("literature-settings-mock")) sessionStorage.setItem("literature-settings-mock",JSON.stringify({
      mineru:{token:"",model_version:"vlm"},llm:{base_url:"",api_key:"",model:"",concurrency:3},
    }));
  });
  await p.goto(PAGE_URL,{waitUntil:"load"});
  const sidebar=p.locator("#sidebar-status");
  const status=()=>sidebar.textContent();
  const edit=async values=>p.evaluate(values=>{
    for(const [id,value] of Object.entries(values)){
      const el=document.getElementById(id);el.value=value;el.dispatchEvent(new Event("input",{bubbles:true}));
    }
  },values);
  await until(()=>status().then(t=>t.includes("待配置")));
  ok("启动缺少配置时显示待配置",(await status()).includes("待配置"));
  const missing=await sidebar.getAttribute("title");
  ok("悬停说明缺少的四项必要配置",["MinerU Token","模型 API Key","模型名","模型 API 地址"].every(s=>missing.includes(s)));
  await p.click('.nav-item[data-view="settings"]');
  await p.evaluate(()=>window.__settingsMock.delay=180);
  await edit({"cfg-mineru-token":"fake-sidebar-token","cfg-llm-key":"fake-sidebar-key","cfg-llm-url":"https://sidebar.invalid/v1","cfg-llm-model":"sidebar-demo"});
  ok("填完整但尚未保存时显示保存中",(await status()).includes("保存中") && await p.evaluate(()=>MOCK_CFG.llm.api_key===""));
  await p.evaluate(()=>flushSettings());
  ok("保存成功后无需重启即显示已配置",(await status()).includes("已配置") && !(await status()).includes("就绪"));
  ok("已配置明确说明仍需验证连接与任务",(await sidebar.getAttribute("title")).includes("仍需验证"));
  ok("状态保留版本并支持辅助技术读取",(await status()).includes(APP_VERSION) && await sidebar.getAttribute("role")==="status" && await sidebar.getAttribute("aria-live")==="polite" && (await sidebar.getAttribute("aria-label")).includes("已配置"));
  await p.evaluate(()=>window.__settingsMock.delay=0);

  await edit({"cfg-mineru-token":'""'});await p.evaluate(()=>flushSettings());
  ok("后端规范化为空的凭据不被判为已配置",(await status()).includes("待配置") && (await sidebar.getAttribute("title")).includes("MinerU Token") && await p.evaluate(()=>MOCK_CFG.mineru.token===""));
  ok("规范化响应不覆盖当前表单输入",await p.locator("#cfg-mineru-token").inputValue()==='""');
  await edit({"cfg-mineru-token":"Bearer fake-sidebar-token"});await p.evaluate(()=>flushSettings());
  ok("规范化后有效凭据恢复已配置",(await status()).includes("已配置") && await p.evaluate(()=>MOCK_CFG.mineru.token==="fake-sidebar-token"));
  for(const [id,value,hint] of [
    ["cfg-llm-key","   ","模型 API Key"],
    ["cfg-llm-model","   ","模型名"],
    ["cfg-llm-url","","模型 API 地址"],
    ["cfg-llm-url","ftp://sidebar.invalid/v1","HTTP 或 HTTPS"],
    ["cfg-llm-url","https:sidebar.invalid/v1","HTTP 或 HTTPS"],
  ]){
    await edit({[id]:value});await p.evaluate(()=>flushSettings());
    ok("缺项或格式无效时待配置："+id+" / "+JSON.stringify(value),(await status()).includes("待配置") && (await sidebar.getAttribute("title")).includes(hint));
    await edit({"cfg-llm-key":"fake-sidebar-key","cfg-llm-model":"sidebar-demo","cfg-llm-url":"https://sidebar.invalid/v1"});await p.evaluate(()=>flushSettings());
  }
  await p.evaluate(()=>window.__settingsMock.failSaves=true);
  await edit({"cfg-llm-model":"FAILED-SIDEBAR-EDIT"});await p.evaluate(()=>flushSettings().catch(()=>{}));
  ok("服务保存失败显示配置未保存",(await status()).includes("配置未保存") && (await sidebar.getAttribute("title")).includes("重试"));
  ok("保存失败保留编辑与原有效配置",await p.locator("#cfg-llm-model").inputValue()==="FAILED-SIDEBAR-EDIT" && await p.evaluate(()=>MOCK_CFG.llm.model==="sidebar-demo"));
  await p.evaluate(()=>window.__settingsMock.failSaves=false);
  await p.locator("#cfg-bilingual").check({force:true});await p.evaluate(()=>flushSettings().catch(()=>{}));
  ok("其他卡片保存成功不覆盖服务配置失败",(await status()).includes("配置未保存") && await p.evaluate(()=>MOCK_CFG.export.bilingual));
  await p.waitForTimeout(1650);
  ok("配置未保存不会随成功提示定时消失",(await status()).includes("配置未保存"));
  await p.locator("#save-service button").click();await until(()=>status().then(t=>t.includes("已配置")));
  ok("服务配置重试成功后实时恢复已配置",(await status()).includes("已配置") && await p.evaluate(()=>MOCK_CFG.llm.model==="FAILED-SIDEBAR-EDIT"));

  await p.evaluate(()=>window.__settingsMock.delay=220);
  await edit({"cfg-llm-model":"EARLIER-VALID-MODEL"});await p.locator("#cfg-llm-model").dispatchEvent("blur");
  await edit({"cfg-llm-model":""});
  await until(()=>p.evaluate(()=>MOCK_CFG.llm.model==="EARLIER-VALID-MODEL"));
  ok("旧成功响应不提前确认仍待保存的新输入",(await status()).includes("保存中"));
  await p.evaluate(()=>flushSettings());
  ok("较晚清空字段成功后实时变为待配置",(await status()).includes("待配置") && await p.evaluate(()=>MOCK_CFG.llm.model===""));
  await p.evaluate(()=>window.__settingsMock.delay=0);
  await edit({"cfg-llm-model":"sidebar-demo"});await p.evaluate(()=>flushSettings());
  await p.waitForTimeout(1650);
  ok("卡片成功提示隐藏后侧栏仍显示已配置",!(await p.locator("#save-service").textContent()).trim() && (await status()).includes("已配置"));
  const descriptions=(await sidebar.getAttribute("title"))+(await sidebar.getAttribute("aria-label"));
  ok("状态说明不包含凭据",!descriptions.includes("fake-sidebar-token") && !descriptions.includes("fake-sidebar-key"));
  ok("状态同步不自动调用远程连接检测",await p.evaluate(()=>!window.__settingsMock.calls.some(c=>["mineru","llm","models"].includes(c.method))));
  await p.evaluate(()=>applyTheme("light"));await p.waitForTimeout(200);
  await p.screenshot({path:"output/playwright/settings-sidebar-status-v7.png"});
  await p.reload({waitUntil:"load"});await until(()=>status().then(t=>t.includes("已配置")));
  ok("重载后按持久化配置正确显示状态",(await status()).includes("已配置") && (await status()).includes(APP_VERSION));
  ok("侧栏状态回归无运行时错误",errors.length===0,errors.join(" | "));
  await p.close();
}

// ============ [15] 模型搜索：布局、键盘与独立保存边界 ============
console.log("\n[15] 模型搜索、固定标题与独立滚动");
{
  const p=await browser.newPage({viewport:{width:1040,height:800}});
  const errors=[];p.on("pageerror",e=>errors.push(String(e)));
  await p.goto(PAGE_URL,{waitUntil:"load"});await until(()=>p.evaluate(()=>window.__settingsMock.ready));
  await p.click('.nav-item[data-view="settings"]');
  const pop=p.locator("#model-pop"), head=pop.locator(".mp-head"), list=pop.locator(".mp-list");
  const search=pop.getByRole("combobox",{name:"搜索模型名称"}), count=head.locator(".mp-count");
  const clear=pop.getByRole("button",{name:"清空搜索"}), trigger=p.locator("#btn-fetch-models"), field=p.locator("#cfg-llm-model");
  const selectedName=await field.inputValue();
  ok("模型弹层初始保持隐藏",await pop.isHidden());
  await p.evaluate(model=>window.__settingsMock.models=[model,...Array.from({length:19},(_,i)=>"demo-model-"+String(i+1).padStart(2,"0"))],selectedName);
  await trigger.click();await until(()=>pop.isVisible());
  await until(()=>search.evaluate(el=>document.activeElement===el));await p.waitForTimeout(250);
  ok("拉取成功展示全量，并可直接输入搜索",await pop.locator(".mp-item").count()===20 && await count.textContent()==="共 20 个模型" &&
    await search.evaluate(el=>document.activeElement===el) && await trigger.getAttribute("aria-expanded")==="true");
  ok("当前模型有勾选标记和无障碍选中状态",await list.getByRole("option",{selected:true}).textContent().then(s=>s.includes(selectedName)) &&
    await list.locator(".mp-item.cur .mp-check").isVisible());
  const bounds=await pop.boundingBox(), header=await head.boundingBox(), rows=await list.boundingBox(), fieldBounds=await field.boundingBox();
  ok("弹层与模型输入框对齐且限制长列表高度",Math.abs(bounds.x-fieldBounds.x)<1 && Math.abs(bounds.width-fieldBounds.width)<1 && bounds.height<=265);
  ok("固定区贴齐弹层边缘，列表从分隔线下方开始",Math.abs(header.y-bounds.y-1)<1 && Math.abs(header.x-bounds.x-1)<1 &&
    Math.abs(header.width-bounds.width+2)<1 && Math.abs(rows.y-header.y-header.height)<1);
  ok("搜索在顶部，计数排在下一行，关闭按钮与搜索同行",await head.evaluate(el=>{
    const box=el.querySelector(".mp-search-box").getBoundingClientRect(), close=el.querySelector(".mp-close").getBoundingClientRect();
    const caption=el.querySelector(".mp-count").getBoundingClientRect();
    return caption.top>box.bottom && Math.abs((close.top+close.height/2)-(box.top+box.height/2))<1 && close.left>box.right;
  }));
  await list.hover();await p.mouse.wheel(0,420);
  await until(()=>list.evaluate(el=>el.scrollTop>0));
  ok("鼠标滚轮只滚动模型列表",await list.evaluate(el=>el.scrollTop>0) && await pop.evaluate(el=>el.scrollTop===0));
  const scrolledHeader=await head.boundingBox();
  ok("滚动时搜索和计数位置保持不变",Math.abs(scrolledHeader.y-header.y)<1 && Math.abs(scrolledHeader.height-header.height)<1 &&
    (await list.boundingBox()).y>=scrolledHeader.y+scrolledHeader.height-1);
  ok("滚动条目不会遮住固定区",await head.evaluate(el=>{
    const b=el.getBoundingClientRect();return document.elementFromPoint(b.left+24,b.top+b.height/2)?.closest(".mp-head")===el;
  }));

  await p.mouse.move(0,0);
  await p.evaluate(()=>applyTheme("light"));await p.waitForTimeout(200);
  await search.fill("DEMO-MODEL-0");
  await pop.screenshot({path:"output/playwright/model-search-light.png"});
  await p.evaluate(()=>applyTheme("dark"));await p.waitForTimeout(200);
  await pop.screenshot({path:"output/playwright/model-search-dark.png"});
  ok("大写片段匹配小写模型，命中数正确并回到列表顶部",await list.getByRole("option").count()===9 &&
    await count.textContent()==="找到 9 个 · 共 20 个模型" && await list.evaluate(el=>el.scrollTop===0));
  await search.fill("MODEL-03");
  ok("单个结果按内容收缩且无需滚动",await list.getByRole("option").count()===1 &&
    await list.getByRole("option").getAttribute("data-m")==="demo-model-03" && (await pop.boundingBox()).height<150 &&
    await list.evaluate(el=>el.scrollHeight===el.clientHeight));
  await search.fill("NO-MATCH");
  ok("无匹配时显示提示及清空操作",await pop.getByText("未找到匹配的模型").isVisible() && await clear.isVisible() &&
    await list.getByRole("option").count()===0 && await count.textContent()==="找到 0 个 · 共 20 个模型");
  await pop.screenshot({path:"output/playwright/model-search-empty-dark.png"});
  await clear.click();
  ok("清空搜索恢复全量且焦点回到搜索框",await search.inputValue()==="" && await list.getByRole("option").count()===20 &&
    await search.evaluate(el=>document.activeElement===el));
  await search.fill("model-03");await p.waitForTimeout(650); // 越过设置自动保存的 600ms 防抖。
  ok("搜索与清空不改当前模型、不写配置、不重新拉取",await field.inputValue()===selectedName &&
    await p.evaluate(()=>window.__settingsMock.calls.filter(c=>c.method==="save").length===0 &&
      window.__settingsMock.calls.filter(c=>c.method==="models").length===1));
  await p.keyboard.press("Escape");
  ok("Esc 关闭并还焦模型名，不保存搜索词",await pop.isHidden() && await field.evaluate(el=>document.activeElement===el) &&
    await field.inputValue()===selectedName && await trigger.getAttribute("aria-expanded")==="false");
  await field.press("ArrowDown");
  ok("模型名框方向下键可重新打开搜索，查询不残留",await pop.isVisible() && await search.inputValue()==="" &&
    await search.evaluate(el=>document.activeElement===el));
  await search.press("ArrowUp");
  ok("键盘可高亮末尾模型并滚到可见范围",await list.locator(".mp-item.active").getAttribute("data-m")==="demo-model-19" &&
    await search.getAttribute("aria-activedescendant")===await list.locator(".mp-item.active").getAttribute("id") &&
    await list.evaluate(el=>el.scrollTop>0));
  await search.dispatchEvent("keydown",{key:"Enter",bubbles:true,isComposing:true});
  ok("输入法组合态的 Enter 不意外选择模型",await pop.isVisible() && await field.inputValue()===selectedName);
  await search.press("Enter");await p.evaluate(()=>flushSettings());
  ok("Enter 提交高亮模型并关闭，且只保存选中的模型名",await pop.isHidden() && await field.inputValue()==="demo-model-19" &&
    await p.evaluate(()=>window.__settingsMock.calls.filter(c=>c.method==="save" && c.patch.llm?.model==="demo-model-19").length===1));
  await field.press("ArrowDown");await head.getByRole("button",{name:"关闭模型列表"}).click();
  ok("点击关闭不更改已选模型",await pop.isHidden() && await field.inputValue()==="demo-model-19");
  await field.press("ArrowDown");await p.locator("label[for=cfg-llm-conc]").click({position:{x:5,y:5}});
  ok("点外关闭不更改已选模型",await pop.isHidden() && await field.inputValue()==="demo-model-19");
  await field.press("ArrowDown");await p.locator("#cfg-llm-conc").focus();
  ok("切走焦点时弹层关闭",await pop.isHidden());
  await field.fill("provider/manual-model");await p.evaluate(()=>flushSettings());
  ok("模型名仍可以手填接口列表里没有的值",await field.inputValue()==="provider/manual-model" &&
    await p.evaluate(()=>MOCK_CFG.llm.model==="provider/manual-model"));
  await p.evaluate(()=>{
    window.go.app.App.FetchModelsWithConfig=()=>new Promise(resolve=>{ window.finishModelRefresh=resolve; });
  });
  await trigger.click();
  await field.focus();await field.press("ArrowDown");await search.fill("MODEL-03");
  ok("重新拉取期间不显示旧结果或无匹配提示",await count.textContent()==="正在拉取模型…" &&
    await list.getByRole("option").count()===0 && await pop.getByText("未找到匹配的模型").isHidden());
  await search.press("ArrowDown");await search.press("Enter");
  ok("重新拉取期间不能用键盘提交旧模型",await pop.isVisible() && await field.inputValue()==="provider/manual-model");
  await p.evaluate(()=>window.finishModelRefresh(["fresh-model-03","fresh-model-09"]));
  ok("重新拉取后就地刷新，并保留查询与搜索焦点",await until(()=>list.getByRole("option",{name:"fresh-model-03"}).isVisible()) &&
    await list.getByRole("option").count()===1 && await search.inputValue()==="MODEL-03" && await search.evaluate(el=>document.activeElement===el));
  await search.press("ArrowDown");await search.press("Enter");await p.evaluate(()=>flushSettings());
  ok("重新拉取后可正常保存新模型",await pop.isHidden() && await p.evaluate(()=>MOCK_CFG.llm.model==="fresh-model-03"));
  await field.press("ArrowDown");
  const saveStatus=p.locator("#save-service");
  ok("模型搜索开始输入法组合时不会清除已保存提示",await saveStatus.textContent()==="✓ 已保存" &&
    await search.evaluate(el=>{
      el.dispatchEvent(new CompositionEvent("compositionstart",{bubbles:true}));
      return document.getElementById("save-service").textContent==="✓ 已保存";
    }));
  await p.evaluate(()=>{
    const field=document.getElementById("cfg-llm-conc");
    field.value="5";field.dispatchEvent(new Event("change",{bubbles:true}));
    return flushSettings();
  });
  ok("模型搜索的输入法组合不抑制其他设置的保存提示",await saveStatus.textContent()==="✓ 已保存" &&
    await p.evaluate(()=>MOCK_CFG.llm.concurrency===5));
  await search.dispatchEvent("compositionend");
  ok("模型弹层布局回归无运行时错误",errors.length===0,errors.join(" | "));
  await p.close();
}

// ============ [16] 保存成功提示淡出 ============
console.log("\n[16] 显示一秒再半秒淡出");
{
  const p=await browser.newPage({viewport:{width:1040,height:800}});
  const errors=[];p.on("pageerror",e=>errors.push(String(e)));
  await p.goto(PAGE_URL,{waitUntil:"load"});await until(()=>p.evaluate(()=>window.__settingsMock.ready));
  await p.click('.nav-item[data-view="settings"]');
  const status=p.locator("#save-service");
  const visual=el=>({text:el.textContent,opacity:Number(getComputedStyle(el).opacity),phase:el.className,height:el.getBoundingClientRect().height});
  const duringFade=el=>{
    const opacity=Number(getComputedStyle(el).opacity);
    return el.classList.contains("fading") && opacity>0 && opacity<1 ? {opacity,text:el.textContent,height:el.getBoundingClientRect().height} : null;
  };
  await p.fill("#cfg-llm-model","FADE-DEMO");await p.evaluate(()=>flushSettings());
  const initial=await status.evaluate(visual);
  ok("保存成功立即清晰显示",initial.opacity===1 && initial.text==="✓ 已保存");
  await p.evaluate(()=>{
    window.__fadeTextChanges=0;
    new MutationObserver(()=>window.__fadeTextChanges++).observe(document.getElementById("save-service"),{childList:true,subtree:true,characterData:true});
  });
  await p.waitForTimeout(850);
  ok("前一秒保持完整可见",await status.evaluate(el=>el.classList.contains("saved") && Number(getComputedStyle(el).opacity)===1));
  const faded=await until(()=>status.evaluate(duringFade),1200,20);
  ok("成功提示经过中间透明度逐渐淡出",!!faded && faded.text==="✓ 已保存");
  ok("淡出期间不重复改写提示文字",await p.evaluate(()=>window.__fadeTextChanges===0));
  ok("淡出不改变提示行高度",!!faded && Math.abs(faded.height-initial.height)<1);
  await until(()=>status.textContent().then(t=>!t.trim()));
  ok("半秒淡出结束后移除文字",!(await status.textContent()).trim());

  await p.fill("#cfg-llm-model","INTERRUPT-FADE");await p.evaluate(()=>flushSettings());
  await until(()=>status.evaluate(duringFade),1800,20);
  await p.evaluate(()=>{window.__settingsMock.delay=180;window.__settingsMock.failSaves=true;});
  await p.fill("#cfg-llm-model","FAIL-DURING-FADE");
  ok("新修改立即取消淡出并清晰显示保存中",await status.evaluate(el=>el.classList.contains("saving") && Number(getComputedStyle(el).opacity)===1));
  await p.evaluate(()=>flushSettings().catch(()=>{}));
  ok("淡出中发生保存失败时错误和重试清晰可见",await status.evaluate(el=>el.classList.contains("error") && Number(getComputedStyle(el).opacity)===1 && !!el.querySelector("button")));
  await p.waitForTimeout(1600);
  ok("旧淡出定时器不会清除失败提示",(await status.textContent()).includes("保存失败") && await status.evaluate(el=>Number(getComputedStyle(el).opacity)===1));
  await p.evaluate(()=>{window.__settingsMock.delay=0;window.__settingsMock.failSaves=false;});
  await status.locator("button").click();await p.evaluate(()=>flushSettings());
  ok("重试成功重新完整显示提示",await status.evaluate(el=>el.classList.contains("saved") && Number(getComputedStyle(el).opacity)===1));
  await until(()=>status.evaluate(duringFade),1800,20);
  await p.evaluate(()=>{
    const el=document.getElementById("cfg-llm-model");el.focus();
    el.dispatchEvent(new CompositionEvent("compositionstart",{bubbles:true}));
    el.value="IME-AFTER-FADE";el.dispatchEvent(new InputEvent("input",{bubbles:true,isComposing:true}));
  });
  ok("淡出期间开始组合输入会清除旧成功提示",!(await status.textContent()).trim() && await p.evaluate(()=>MOCK_CFG.llm.model==="FAIL-DURING-FADE"));
  await p.locator("#cfg-llm-model").dispatchEvent("compositionend");await p.evaluate(()=>flushSettings());
  ok("组合输入完成后正常保存并完整显示",await p.evaluate(()=>MOCK_CFG.llm.model==="IME-AFTER-FADE") && await status.evaluate(el=>el.classList.contains("saved") && Number(getComputedStyle(el).opacity)===1));

  await p.evaluate(()=>window.__settingsMock.delay=300);
  await p.selectOption("#cfg-font","songti");await p.fill("#cfg-outdir","D:\\Demo\\Fade");await p.locator("#cfg-outdir").blur();
  await p.evaluate(()=>flushSettings());
  const output=p.locator("#save-output");
  await p.waitForTimeout(700);
  ok("较早的字体淡出不会淡化较晚的目录成功提示",await output.evaluate(el=>el.classList.contains("saved") && Number(getComputedStyle(el).opacity)===1));
  const outputFade=await until(()=>output.evaluate(duringFade),1200,20);
  await p.waitForTimeout(275);
  const later=await output.evaluate(visual);
  ok("较早提示清理时共用位置仍连续淡出",!!outputFade && later.phase.includes("fading") && later.opacity>0 && later.opacity<outputFade.opacity && later.text==="✓ 已保存");
  await until(()=>output.textContent().then(t=>!t.trim()));

  await p.emulateMedia({reducedMotion:"reduce"});
  await p.evaluate(()=>window.__settingsMock.delay=0);
  await p.fill("#cfg-llm-model","REDUCED-MOTION");await p.evaluate(()=>flushSettings());
  await until(()=>status.evaluate(el=>el.classList.contains("fading")),1800,20);
  ok("减少动态效果偏好下保持清晰且不执行淡出动画",await status.evaluate(el=>el.classList.contains("fading") && Number(getComputedStyle(el).opacity)===1 && el.getAnimations().length===0));
  await until(()=>status.textContent().then(t=>!t.trim()));
  ok("减少动态效果时仍按时清理提示",!(await status.textContent()).trim());
  ok("淡出回归无运行时错误",errors.length===0,errors.join(" | "));
  await p.close();
}


console.log("\n[20] 配置恢复、字体真实加载与合法并发回显");
{
 const p=await browser.newPage({viewport:{width:1040,height:900}});
 const errors=[];p.on("pageerror",e=>errors.push(String(e)));
 await p.goto(PAGE_URL,{waitUntil:"load"});await until(()=>p.evaluate(()=>window.__settingsMock.ready));
 await p.click('.nav-item[data-view="settings"]');
 for(let n=1;n<=8;n++) {
  await p.evaluate(async n=>{MOCK_CFG.llm.concurrency=n;await loadSettings();initSettingsBaseline();},n);
  ok(`并发 ${n} 正确回显`,await p.inputValue("#cfg-llm-conc")===String(n));
 }
 const fixturePath = "/assets/lxgw/files/lxgwwenkai-regular-subset-119.woff2";
 const redirect = await p.request.get(new URL("/userfonts/mock.ttf", PAGE_URL).href, {maxRedirects:0});
 ok("模拟字体重定向到仓库字体", redirect.status() === 302 && redirect.headers().location === fixturePath);
 const fixture = await p.request.get(new URL(fixturePath, PAGE_URL).href);
 const fontBytes = await fixture.body();
 ok("仓库测试字体响应有效", fixture.status() === 200 && fixture.headers()["content-type"] === "font/woff2" && fontBytes.subarray(0,4).toString("ascii") === "wOF2");
 await p.click("#font-import");await p.evaluate(()=>flushSettings());
 await until(()=>p.evaluate(()=>document.getElementById("font-preview").style.fontFamily.includes("ImportedPreview")));
 ok("导入字体已真实加载到浏览器",await p.evaluate(()=>[...document.fonts].some(f=>f.family.startsWith("ImportedPreview")&&f.status==="loaded")));
 ok("预览实际选择已加载的字体",await p.locator("#font-preview").evaluate(el=>el.style.fontFamily.includes("ImportedPreview")));
 await p.evaluate(async()=>{
  MOCK_CFG.user_fonts.push({internal_name:"MissingFont",display_name:"missing",file_name:"missing.ttf"});
  CFG.export.user_font="MissingFont";await loadFontSection();
 });
 await until(()=>p.locator("#font-preview-status").textContent().then(s=>s.includes("加载失败")));
 ok("字体加载失败明确提示并回退",(await p.locator("#font-preview-status").textContent()).includes("加载失败") && !(await p.locator("#font-preview").evaluate(el=>el.style.fontFamily.includes("ImportedPreview"))));
 ok("新交互无运行时错误",errors.length===0,errors.join(" | "));
 await p.close();
 const r=await browser.newPage({viewport:{width:1040,height:900}});
 await r.goto(PAGE_URL+"?corrupt",{waitUntil:"load"});await until(()=>r.evaluate(()=>window.__settingsMock.ready));
 await r.click('.nav-item[data-view="settings"]');
 ok("配置损坏时恢复入口可达",await r.locator("#config-recovery").isVisible());
 ok("恢复前禁止编辑与自动保存",await r.locator("#cfg-llm-model").isDisabled() && await r.evaluate(()=>!settingsReady && window.__settingsMock.calls.filter(c=>c.method==="save").length===0));
 ok("恢复前任务入口被阻止",await r.evaluate(async()=>{const promise=requireSettingsSaved();setTimeout(()=>document.querySelector("#modal-btns button")?.click(),30);return !(await promise)}));
 await r.click('[data-recover="reload"]');
 await until(()=>r.locator("#config-recovery-message").textContent().then(s=>s.includes("恢复失败")));
 ok("重新读取失败保留恢复入口",await r.locator("#config-recovery").isVisible() && await r.locator("#cfg-llm-model").isDisabled());
 await r.click('[data-recover="reset"]');
 ok("重建需要明确选择",await r.locator("#modal-scrim").isVisible() && await r.evaluate(()=>!window.__settingsMock.calls.some(c=>c.method==="recover"&&c.action==="reset")));
 await r.locator("#modal-btns button").nth(1).click();
 await r.click('[data-recover="restore_backup"]');
 await until(()=>r.locator("#config-recovery").isHidden());
 ok("恢复有效备份后重新启用编辑",await r.locator("#cfg-llm-model").isEnabled() && await r.evaluate(()=>settingsReady));
 await r.fill("#cfg-llm-model","RECOVERED-MODEL");await r.evaluate(()=>flushSettings());
 ok("恢复后正常持久化",await r.evaluate(()=>MOCK_CFG.llm.model==="RECOVERED-MODEL"));
 await r.close();
}

console.log("\n[21] 损坏恢复保留待保存输入与退出保护");
{
 const p=await browser.newPage({viewport:{width:1040,height:1000}});
 const errors=[];p.on("pageerror",e=>errors.push(String(e)));
 await p.goto(PAGE_URL,{waitUntil:"load"});await until(()=>p.evaluate(()=>window.__settingsMock.ready));
 await p.click('.nav-item[data-view="settings"]');
 await p.evaluate(()=>{
  ruleOpen=0;ruleEditing=true;renderRules();
  window.__settingsMock.recoveryConfig=JSON.parse(JSON.stringify(MOCK_CFG));
  window.__settingsMock.recoveryConfig.llm.model="BACKUP-MODEL";
  window.__settingsMock.recoveryConfig.rules.presets.push({name:"备份中的预设",text:"保留这条预设"});
  document.getElementById("cfg-llm-model").value="PENDING-MODEL";
  document.getElementById("cfg-llm-model").dispatchEvent(new Event("input",{bubbles:true}));
  CFG.rules.presets[0].draft_text="pending draft";saveRulesDraft(600);
  CFG.glossary.push({en:"pending term",zh:""});renderGlossary();saveGlossary(600);
  window.__settingsMock.corrupt=true;
 });
 await p.evaluate(()=>flushSettings().catch(()=>{}));
 ok("损坏后暂停保存但保留三个区域的补丁",await p.evaluate(()=>settingsRecoveryBlocked && settingsJobs.size===3));
 ok("损坏后保留输入并禁用正文编辑",await p.inputValue("#cfg-llm-model")==="PENDING-MODEL" && await p.locator("[data-rtext]").isDisabled());
 await p.evaluate(()=>{window.__evt["settings:before-close"]();});
 await until(()=>p.locator("#modal-scrim").isVisible());
 ok("损坏后仍有退出保护和明确放弃选项",await p.locator("#modal-btns button").count()===3);
 await p.locator("#modal-btns button").nth(1).click();
 await p.evaluate(()=>window.__settingsMock.recoveryFails=true);
 await p.click('[data-recover="restore_backup"]');
 await until(()=>p.locator("#config-recovery-message").textContent().then(s=>s.includes("恢复失败")));
 ok("恢复失败不丢失待保存输入",await p.evaluate(()=>settingsJobs.size===3) && await p.inputValue("#cfg-llm-model")==="PENDING-MODEL");
 await p.evaluate(()=>window.__settingsMock.recoveryFails=false);
 await p.click('[data-recover="restore_backup"]');
 await until(()=>p.locator("#config-recovery").isHidden());
 ok("恢复后编辑区覆盖回待保存字段",await p.inputValue("#cfg-llm-model")==="PENDING-MODEL" && await p.evaluate(()=>CFG.rules.presets[0].draft_text==="pending draft" && CFG.glossary.some(x=>x.en==="pending term" && !x.zh)));
 await p.waitForTimeout(750);
 ok("恢复后未自动覆盖备份，等待用户重试",await p.evaluate(()=>MOCK_CFG.llm.model==="BACKUP-MODEL" && settingsJobs.size===3 && [...settingsJobs.values()].every(j=>!!j.error && !j.ready)));
 await p.evaluate(()=>flushSettings(true));
 ok("显式重试后全部编辑持久化",await p.evaluate(()=>!settingsJobs.size && MOCK_CFG.llm.model==="PENDING-MODEL" && MOCK_CFG.rules.presets[0].draft_text==="pending draft" && MOCK_CFG.glossary_rows.some(x=>x.en==="pending term" && !x.zh)));
 ok("保存恢复前的草稿不会覆盖备份里的其他预设",await p.evaluate(()=>MOCK_CFG.rules.presets.some(p=>p.name==="备份中的预设")));
 await p.fill("#cfg-llm-model","DISCARD-MODEL");
 await p.evaluate(()=>window.__settingsMock.corrupt=true);
 await p.evaluate(()=>flushSettings().catch(()=>{}));
 await p.evaluate(()=>{window.__evt["settings:before-close"]();});
 await until(()=>p.locator("#modal-scrim").isVisible());
 await p.locator("#modal-btns button").nth(2).click();
 await until(() => p.evaluate(() => window.__settingsMock.closed && !closingSettings));
 ok("只有明确放弃且确认退出才清除设置草稿",await p.evaluate(()=>!settingsJobs.size && MOCK_CFG.llm.model==="PENDING-MODEL"));
 ok("损坏恢复无前端运行时错误",errors.length===0,errors.join(" | "));
 await p.close();
}

// ============ [22] UI 布局精修与新增交互回归 ============
console.log("\n[22] UI 布局与新增交互回归");
{
  const p = await browser.newPage({ viewport: { width: 880, height: 600 } });
  const errors = []; p.on("pageerror", e => errors.push(String(e)));
  await p.goto(PAGE_URL, { waitUntil: "load" });
  await until(() => p.evaluate(() => window.__settingsMock.ready));

  await p.evaluate(() => {
    MOCK_TASKS.splice(0, MOCK_TASKS.length,
      {
        id: "T_LONG", code: "Quantum", kind: "pdf",
        source_path: "D:\\Demo\\Library\\Quantum_Information_And_Quantum_Computation_2026.pdf",
        status: "等待", stage: "翻译已暂停（已完成 12/34 段）",
        done: 12, total: 34, failed: 0, pages: 312, parts: 2, refs_kept: 0,
        out_pdf: "", zh_md: "", work_dir: "", err: "",
      },
      {
        id: "T_DONE", code: "L001", kind: "pdf",
        source_path: "D:\\Demo\\Library\\L001_example.pdf",
        status: "完成", stage: "完成",
        done: 37, total: 37, failed: 0, refs_kept: 26,
        out_pdf: "D:\\Demo\\Library\\L001\\out.pdf", zh_md: "", work_dir: "D:\\Demo\\Library\\L001", err: "",
      },
      {
        id: "T_PAUSED_RENDER", code: "REND", kind: "pdf",
        source_path: "D:\\Demo\\Library\\REND_example.pdf",
        status: "等待", stage: "导出已暂停（重开将重新导出）", pause_stage: "排版中",
        done: 37, total: 37, failed: 0, refs_kept: 12,
        out_pdf: "", zh_md: "", work_dir: "", err: "",
      },
      {
        id: "T_PAUSED_ZERO", code: "ZERO", kind: "pdf",
        source_path: "D:\\Demo\\Library\\ZERO_example.pdf",
        status: "等待", stage: "翻译已暂停（已完成 0/34 段）",
        done: 0, total: 34, failed: 0, refs_kept: 0,
        out_pdf: "", zh_md: "", work_dir: "", err: "",
      }
    );
    renderQueue();
  });
  await until(() => p.locator("#task-T_LONG").count().then(n => n === 1));
  const layoutCheck = await p.evaluate(() => {
    const code = document.querySelector("#task-T_LONG .codetile-code");
    const tile = document.querySelector("#task-T_LONG .codetile");
    const steps = [...document.querySelectorAll("#task-T_DONE .stp")].map(s => s.getBoundingClientRect().height);
    const pausedChip = document.querySelector("#task-T_LONG .status-chip")?.textContent;
    const pausedBar = document.querySelectorAll("#task-T_LONG .segbar i.paused").length;
    const warnEta = document.querySelectorAll("#task-T_LONG .seg-cap .eta").length;
    const splitTag = document.querySelector("#task-T_LONG .meta-tag")?.textContent || "";
    const keepExpandedDz = !document.querySelector("#dropzone")?.classList.contains("compact");
    const renderPausedChip = document.querySelector("#task-T_PAUSED_RENDER .status-chip")?.textContent;
    const renderPausedStep = document.querySelector("#task-T_PAUSED_RENDER .stp.paused")?.textContent || "";
    const renderSegBarCount = document.querySelectorAll("#task-T_PAUSED_RENDER .segbar").length;
    const zeroPausedChip = document.querySelector("#task-T_PAUSED_ZERO .status-chip")?.textContent;
    const zeroPausedStep = document.querySelector("#task-T_PAUSED_ZERO .stp.paused")?.textContent || "";
    const zeroSegCount = document.querySelectorAll("#task-T_PAUSED_ZERO .segbar i").length;
    return {
      codeFits: code.scrollWidth <= code.clientWidth + 1 && tile.getBoundingClientRect().width <= 56,
      stepperSingleLine: steps.length === 5 && steps.every(h => h <= 24),
      pausedChip, pausedBar, warnEta, splitTag, keepExpandedDz,
      renderPausedChip, renderPausedStep, renderSegBarCount,
      zeroPausedChip, zeroPausedStep, zeroSegCount,
    };
  });
  ok("长文件名角标不溢出", layoutCheck.codeFits, JSON.stringify(layoutCheck));
  ok("880px 窄窗下步进器单行不折行", layoutCheck.stepperSingleLine, JSON.stringify(layoutCheck));
  ok("暂停态保留状态徽章与分段断点", layoutCheck.pausedChip === "已暂停" && layoutCheck.pausedBar > 0 && layoutCheck.warnEta === 0);
  ok("排版暂停态显示排版断点且不误显翻译进度条", layoutCheck.renderPausedChip === "已暂停" && layoutCheck.renderPausedStep.includes("排版") && layoutCheck.renderSegBarCount === 0, JSON.stringify(layoutCheck));
  ok("零段已译的翻译暂停态保留翻译断点与分段条", layoutCheck.zeroPausedChip === "已暂停" && layoutCheck.zeroPausedStep.includes("翻译") && layoutCheck.zeroSegCount === 34, JSON.stringify(layoutCheck));
  ok("任务卡显示分片预告标签且拖放区保持原尺寸", layoutCheck.splitTag.includes("312 页") && layoutCheck.keepExpandedDz);

  await p.click('.nav-item[data-view="logs"]');
  ok("日志复制按钮保留在 log-wrap 原位", await p.locator(".log-wrap > #btn-copy-log").count() === 1);

  await p.click('.nav-item[data-view="settings"]');
  const languageControls = p.locator("#cfg-mineru-lang, #mineru-lang-override, #btn-mineru-lang-reset");
  ok("解析语言入口已移除，精准和快速解析仍可选择，解析模式无多余说明图标",
    await languageControls.count() === 0 &&
    (await p.locator("#cfg-mineru-mode option").evaluateAll(options => options.map(o => o.value))).join(",") === "vlm,pipeline" &&
    await p.locator('[aria-label="解析模式说明"]').count() === 0);
  // 即便旧桥接数据仍带语言字段，界面也不显示、不主动回写该字段。
  const oldConfigStart = await p.evaluate(() => window.__settingsMock.calls.length);
  await p.evaluate(async () => { MOCK_CFG.mineru.language = "korean"; await loadSettings(); initSettingsBaseline(); });
  ok("打开带旧语言的配置时不显示入口，也不触发保存",
    await languageControls.count() === 0 && await p.evaluate(i => window.__settingsMock.calls.length === i, oldConfigStart));
  await p.selectOption("#cfg-mineru-mode", "pipeline");
  await p.evaluate(() => flushSettings());
  ok("保存解析模式的请求不带旧语言字段", await p.evaluate(i => {
    const saves = window.__settingsMock.calls.slice(i).filter(call => call.method === "save");
    return saves.length === 1 && saves[0].patch.mineru.model_version === "pipeline" && !Object.hasOwn(saves[0].patch.mineru, "language");
  }, oldConfigStart));
  await p.selectOption("#cfg-mineru-mode", "vlm");
  await p.evaluate(() => flushSettings());

  const pwBtn = p.locator('[data-toggle-pw="cfg-llm-key"]');
  ok("API Key 默认掩码", (await p.locator("#cfg-llm-key").getAttribute("type")) === "password");
  await pwBtn.click();
  ok("点击眼睛显示明文", (await p.locator("#cfg-llm-key").getAttribute("type")) === "text" && (await pwBtn.getAttribute("aria-pressed")) === "true");
  await pwBtn.click();
  ok("再次点击恢复掩码", (await p.locator("#cfg-llm-key").getAttribute("type")) === "password");

  await p.click("#btn-outdir-pick");
  await p.evaluate(() => flushSettings());
  ok("选择目录按钮回填并自动保存", (await p.locator("#cfg-outdir").inputValue()) === "D:\\Demo\\CustomLibrary" && await p.evaluate(() => MOCK_CFG.export.output_dir === "D:\\Demo\\CustomLibrary"));

  await p.click("#font-import");
  await p.evaluate(() => flushSettings());
  ok("选中导入字体后显示删除字体按钮", await p.locator("#font-remove").isVisible());
  await p.click("#font-remove");
  await until(() => p.locator("#modal-scrim").isVisible());
  ok("删除字体弹窗具无障碍属性", (await p.locator("#modal-box").getAttribute("aria-labelledby")) === "modal-title");
  await p.locator("#modal-btns .btn.danger").click();
  await p.evaluate(() => flushSettings());
  ok("确认删除后移除字体并回退默认", await p.locator("#font-remove").isHidden() && await p.evaluate(() => MOCK_CFG.user_fonts.length === 0 && MOCK_CFG.export.font_preset === "lxgw"));

  ok("新增 UI 回归无运行时错误", errors.length === 0, errors.join(" | "));
  await p.close();
}

// ============ [23] 任务卡角标/无悬停放大、设置左对齐、(i) 提示与翻译模式二次确认 ============
console.log("\n[23] UI 精修与交互增强回归");
{
  const p = await browser.newPage({ viewport: { width: 1040, height: 800 } });
  const errors = []; p.on("pageerror", e => errors.push(String(e)));
  await p.goto(PAGE_URL, { waitUntil: "load" });
  await until(() => p.evaluate(() => window.__settingsMock.ready));

  // 1) 任务卡悬停无上浮/缩放/光环
  const firstCard = p.locator("#queue-list .task").first();
  await firstCard.hover();
  await p.waitForTimeout(260);
  const hoverStyle = await firstCard.evaluate((el) => {
    const cs = getComputedStyle(el);
    return { transform: cs.transform, boxShadow: cs.boxShadow };
  });
  ok("任务卡悬停无位移/缩放", hoverStyle.transform === "none", hoverStyle.transform);
  ok("任务卡悬停无外光环阴影", hoverStyle.boxShadow === "none", hoverStyle.boxShadow);

  // 2) 左侧语言+类型角标渲染
  await p.evaluate(() => {
    MOCK_TASKS.splice(0, MOCK_TASKS.length,
      { id: "B_EN_PDF", code: "A", kind: "pdf", source_lang: "en", source_path: "D:\\Demo\\en.pdf", status: "等待", stage: "待开始", done: 0, total: 0, failed: 0, refs_kept: 0, out_pdf: "", zh_md: "", work_dir: "", err: "" },
      { id: "B_ZH_PDF", code: "B", kind: "pdf", source_lang: "zh", source_path: "D:\\Demo\\zh.pdf", status: "等待", stage: "待开始", done: 0, total: 0, failed: 0, refs_kept: 0, out_pdf: "", zh_md: "", work_dir: "", err: "" },
      { id: "B_SCAN_PDF", code: "C", kind: "pdf", source_lang: "scan", source_path: "D:\\Demo\\scan.pdf", status: "等待", stage: "待开始", done: 0, total: 0, failed: 0, refs_kept: 0, out_pdf: "", zh_md: "", work_dir: "", err: "" },
      { id: "B_EN_MD", code: "D", kind: "md", source_lang: "en", source_path: "D:\\Demo\\en.md", status: "等待", stage: "待开始", done: 0, total: 0, failed: 0, refs_kept: 0, out_pdf: "", zh_md: "", work_dir: "", err: "" },
      { id: "B_ZH_MD", code: "E", kind: "export", source_lang: "zh", source_path: "D:\\Demo\\zh.md", status: "等待", stage: "待开始", done: 0, total: 0, failed: 0, refs_kept: 0, out_pdf: "", zh_md: "", work_dir: "", err: "" },
    );
    renderQueue();
  });
  await until(() => p.locator("#task-B_ZH_MD").count().then(n => n === 1));
  const badges = await p.evaluate(() => {
    const read = (id) => {
      const tile = document.querySelector(`#task-${id} .codetile`);
      const code = tile.querySelector(".codetile-code");
      const kind = tile.querySelector(".codetile-kind");
      return {
        top: code.textContent,
        bottom: kind.textContent,
        cls: tile.className,
        fits: code.scrollWidth <= code.clientWidth + 1,
        meta: document.querySelector(`#task-${id} .task-meta`).textContent,
      };
    };
    return {
      enPdf: read("B_EN_PDF"),
      zhPdf: read("B_ZH_PDF"),
      scanPdf: read("B_SCAN_PDF"),
      enMd: read("B_EN_MD"),
      zhMd: read("B_ZH_MD"),
    };
  });
  ok("英文 PDF 角标", badges.enPdf.top === "英文" && badges.enPdf.bottom === "PDF" && badges.enPdf.fits);
  ok("中文 PDF 角标与警示样式", badges.zhPdf.top === "中文" && badges.zhPdf.bottom === "PDF" && badges.zhPdf.cls.includes("warn") && badges.zhPdf.meta.includes("疑似中文文献 · 开始后将跳过翻译"));
  ok("扫描 PDF 角标", badges.scanPdf.top === "扫描" && badges.scanPdf.bottom === "PDF" && badges.scanPdf.fits);
  ok("英文 MD 角标", badges.enMd.top === "英文" && badges.enMd.bottom === "MD" && badges.enMd.cls.includes("md"));
  ok("中文 MD 角标与绿色样式", badges.zhMd.top === "中文" && badges.zhMd.bottom === "MD" && badges.zhMd.cls.includes("ok"));

  // 3) 翻译模式下中文/双语 MD 二次确认弹窗
  await p.click('.mode-btn[data-mode="translate"]');
  await p.evaluate(() => {
    MOCK_TASKS.splice(0, MOCK_TASKS.length);
    renderQueue();
    addPaths(["D:\\Demo\\en_batch.md", "D:\\Demo\\paper_zh.md"]);
  });
  await until(() => p.locator("#modal-scrim").isVisible());
  ok("翻译模式中文 MD 弹出确认框", (await p.locator("#modal-title").textContent()) === "检测到中文或双语 MD" && await p.locator("#modal-btns button").count() === 3);
  ok("同批英文 MD 未被阻断且已入队", await p.evaluate(() => MOCK_TASKS.some(t => t.source_path.endsWith("en_batch.md") && t.kind === "md")));
  await p.locator("#modal-btns button").nth(1).click(); // 仍强制翻译
  await until(() => p.evaluate(() => MOCK_TASKS.some(t => t.source_path.endsWith("paper_zh.md"))));
  ok("选择仍强制翻译则以翻译任务入队", await p.evaluate(() => {
    const t = MOCK_TASKS.find(x => x.source_path.endsWith("paper_zh.md"));
    return t && t.kind === "md" && t.mode === "translate" && t.source_lang === "zh";
  }));

  await p.evaluate(() => { addPaths(["D:\\Demo\\paper2_zh.md"]); });
  await until(() => p.locator("#modal-scrim").isVisible());
  await p.locator("#modal-btns button").nth(0).click(); // 改用导出（仅排版）
  await until(() => p.evaluate(() => MOCK_TASKS.some(t => t.source_path.endsWith("paper2_zh.md"))));
  ok("选择改用导出则以导出任务入队", await p.evaluate(() => {
    const t = MOCK_TASKS.find(x => x.source_path.endsWith("paper2_zh.md"));
    return t && t.kind === "export" && t.source_lang === "zh";
  }));

  await p.evaluate(() => { addPaths(["D:\\Demo\\paper3_zh.md"]); });
  await until(() => p.locator("#modal-scrim").isVisible());
  await p.locator("#modal-btns button").nth(2).click(); // 取消
  await until(() => p.locator("#modal-scrim").isHidden());
  ok("选择取消则不入队", await p.evaluate(() => !MOCK_TASKS.some(x => x.source_path.endsWith("paper3_zh.md"))));

  // 连续并发 addPaths 排队：第二个中文 MD 的确认弹窗不会被第一个压掉
  await p.evaluate(() => {
    addPaths(["D:\\Demo\\seq1_zh.md"]);
    addPaths(["D:\\Demo\\seq2_zh.md"]);
  });
  await until(() => p.locator("#modal-scrim").isVisible());
  ok("连续拖入首批中文 MD 弹出确认", (await p.locator("#modal-body").textContent()).includes("seq1_zh.md"));
  await p.locator("#modal-btns button").nth(2).click(); // 取消第一批
  await until(() => p.locator("#modal-scrim").isVisible().then(async (vis) => vis && (await p.locator("#modal-body").textContent()).includes("seq2_zh.md")));
  ok("关闭首批后自动弹出次批中文 MD 确认", (await p.locator("#modal-body").textContent()).includes("seq2_zh.md"));
  await p.locator("#modal-btns button").nth(0).click(); // 次批改用导出
  await until(() => p.locator("#modal-scrim").isHidden() && p.evaluate(() => MOCK_TASKS.some(x => x.source_path.endsWith("seq2_zh.md"))));
  ok("连续拖入次批选择改用导出成功入队", await p.evaluate(() => MOCK_TASKS.some(x => x.source_path.endsWith("seq2_zh.md") && x.kind === "export")));

  // 混合拖入：MD 入队抛错时不跳过同批 PDF
  await p.click('.mode-btn[data-mode="auto"]');
  await p.evaluate(() => {
    const orig = App.QueueAddMD;
    App.QueueAddMD = async () => { throw new Error("模拟 MD 异常"); };
    addPaths(["D:\\Demo\\bad.md", "D:\\Demo\\mixed_good.pdf"]).finally(() => { App.QueueAddMD = orig; });
  });
  await until(() => p.locator("#modal-scrim").isVisible());
  ok("混合拖入 MD 报错时 PDF 仍正常入队", await p.evaluate(() => MOCK_TASKS.some(x => x.source_path.endsWith("mixed_good.pdf"))) && (await p.locator("#modal-body").textContent()).includes("模拟 MD 异常"));
  await p.locator("#modal-btns button").first().click();
  await until(() => p.locator("#modal-scrim").isHidden());

  // 4) 设置页表单左对齐、前往 MinerU API 管理位置与 (i) 图标浮层
  await p.click('.nav-item[data-view="settings"]');
  await until(() => p.locator("#view-settings").evaluate((el) => el.classList.contains("active")));
  const alignCheck = await p.evaluate(() => {
    const labels = [...document.querySelectorAll(".fgrid > label, .fgrid-label > label")];
    const allLeft = labels.length === 9 && labels.every((l) => getComputedStyle(l).textAlign === "left");
    const singleLine = labels.every((l) => l.getBoundingClientRect().height <= 24);
    const serviceCard = document.querySelector('.set-card[data-section="service"]');
    const h3Bottom = serviceCard.querySelector("h3").getBoundingClientRect().bottom;
    const linkEl = document.querySelector("#mineru-link");
    const linkTop = linkEl.getBoundingClientRect().top;
    const linkText = linkEl.textContent.trim();
    const gridTop = serviceCard.querySelector(".fgrid").getBoundingClientRect().top;
    const concOptions = [...document.querySelectorAll("#cfg-llm-conc option")].map((o) => o.textContent.trim());
    const tipButtons = [...document.querySelectorAll(".info-tip")];
    const allHaveSvg = tipButtons.every((b) => b.querySelector("svg"));
    const tips = tipButtons.map((b) => (b.dataset.tip || "").trim());
    const tipsPunctValid = tips.length > 0 && tips.every((t) => !/[;；]/.test(t) && !/[。；;.,!?！？]$/.test(t));
    return {
      labelCount: labels.length, allLeft, singleLine,
      linkBelowTitle: linkTop >= h3Bottom - 2 && linkTop < gridTop,
      linkText,
      concOptions,
      tipCount: tipButtons.length,
      allHaveSvg,
      tipsPunctValid,
    };
  });
  ok("设置页表单标签全部左对齐且单行不折行", alignCheck.allLeft && alignCheck.singleLine, JSON.stringify(alignCheck));
  ok("前往 MinerU API 管理链接文本及位置正确", alignCheck.linkBelowTitle && alignCheck.linkText.includes("前往 MinerU API 管理"), JSON.stringify(alignCheck));
  ok("并发段数选项文案层次完整", JSON.stringify(alignCheck.concOptions) === JSON.stringify(["1（最稳）", "3（推荐）", "5（高速）", "8（极速 · 易限流）"]), JSON.stringify(alignCheck.concOptions));
  ok("16 枚 (i) 说明图标均有图形且提示文案无多余标点", alignCheck.tipCount === 16 && alignCheck.allHaveSvg && alignCheck.tipsPunctValid, JSON.stringify(alignCheck));

  const firstTipBtn = p.locator('.set-card[data-section="service"] h3 .info-tip');
  await firstTipBtn.evaluate((btn) => {
    window.__tipEvents = [];
    const record = (event) => {
      window.__tipEvents.push({ event, at: Math.round(performance.now()) });
      if (window.__tipEvents.length > 40) window.__tipEvents.shift();
    };
    for (const type of ["mouseenter", "mouseleave", "focus", "blur", "click"]) {
      btn.addEventListener(type, () => record(type));
    }
    document.querySelector(".main").addEventListener("scroll", () => record("scroll"));
    new MutationObserver(() => record(document.getElementById("ui-tooltip").hidden ? "hidden" : "shown"))
      .observe(document.getElementById("ui-tooltip"), { attributes: true, attributeFilter: ["hidden"] });
  });
  // 每次同时读取显示、定位和辅助属性，失败时保留鼠标/焦点事件顺序。
  const readTipState = () => p.evaluate(() => {
    const btn = document.querySelector('.set-card[data-section="service"] h3 .info-tip');
    const tip = document.getElementById("ui-tooltip");
    const rect = tip.getBoundingClientRect();
    return {
      visible: !tip.hidden && getComputedStyle(tip).display !== "none",
      text: tip.textContent,
      describedBy: btn.getAttribute("aria-describedby"),
      expanded: btn.getAttribute("aria-expanded"),
      x: rect.x, y: rect.y, width: rect.width, right: rect.right, bottom: rect.bottom,
      viewportWidth: window.innerWidth, viewportHeight: window.innerHeight,
      focused: document.activeElement === btn,
      buttonTop: btn.getBoundingClientRect().top,
      mainTop: document.querySelector(".main").getBoundingClientRect().top,
      scrollTop: document.querySelector(".main").scrollTop,
      events: window.__tipEvents,
    };
  });
  const tipIsOpen = (state) => state.visible && state.describedBy === "ui-tooltip" && state.expanded === "true";
  const tipIsClosed = (state) => !state.visible && state.describedBy === null && state.expanded === "false";
  await firstTipBtn.click();
  let tipState;
  const tipReady = await until(async () => {
    tipState = await readTipState();
    return tipState.visible && tipState.width > 40 && tipState.x >= 0 && tipState.y >= 0 &&
      tipState.right <= tipState.viewportWidth && tipState.bottom <= tipState.viewportHeight &&
      tipState.text.includes("配置解析与翻译接口") && tipState.describedBy === "ui-tooltip" && tipState.expanded === "true";
  });
  ok("点击 (i) 弹出说明浮层且不越界并设置 aria-describedby", !!tipReady, JSON.stringify(tipState));
  await p.mouse.move(0, 0);
  tipState = await readTipState();
  ok("点击钉住的说明浮层在鼠标移出后保持打开", tipIsOpen(tipState), JSON.stringify(tipState));

  // 明确跨过 90ms 悬停延迟，重现旧实现把已固定状态改回普通悬停的缺陷。
  await firstTipBtn.hover();
  await p.evaluate(() => new Promise(resolve => setTimeout(resolve, 150)));
  await p.mouse.move(0, 0);
  tipState = await readTipState();
  ok("已固定的说明浮层重新悬停再移出后仍保持打开", tipIsOpen(tipState), JSON.stringify(tipState));
  await firstTipBtn.click();
  tipState = await readTipState();
  ok("再次点击同一图标关闭固定的说明浮层", tipIsClosed(tipState), JSON.stringify(tipState));

  await firstTipBtn.click();
  await p.keyboard.press("Escape");
  await until(() => p.locator("#ui-tooltip").isHidden());
  tipState = await readTipState();
  ok("Esc 关闭说明浮层并移除 aria-describedby", tipIsClosed(tipState), JSON.stringify(tipState));

  await p.mouse.move(0, 0);
  await firstTipBtn.hover();
  const hoverOpened = await until(() => p.locator("#ui-tooltip").isVisible());
  await p.mouse.move(0, 0);
  tipState = await readTipState();
  ok("普通悬停的说明浮层在鼠标移出后关闭", !!hoverOpened && tipIsClosed(tipState), JSON.stringify(tipState));

  await firstTipBtn.click();
  await p.locator("#cfg-mineru-token").click();
  tipState = await readTipState();
  ok("点击其他位置关闭固定的说明浮层", tipIsClosed(tipState), JSON.stringify(tipState));

  await firstTipBtn.focus();
  tipState = await readTipState();
  ok("键盘聚焦图标显示说明浮层", tipIsOpen(tipState), JSON.stringify(tipState));
  await p.keyboard.press("Enter");
  await firstTipBtn.hover();
  await p.evaluate(() => new Promise(resolve => setTimeout(resolve, 150)));
  await p.mouse.move(0, 0);
  tipState = await readTipState();
  ok("键盘 Enter 固定后重新悬停不会取消固定", tipIsOpen(tipState), JSON.stringify(tipState));
  await p.keyboard.press("Tab");
  tipState = await readTipState();
  ok("键盘 Tab 离开图标关闭说明浮层", tipIsClosed(tipState), JSON.stringify(tipState));

  // 用真实坐标和滚动重现 CI 的半像素边界；不依赖本机字体恰好产生小数坐标。
  const savedTipTransform = await firstTipBtn.evaluate(btn => btn.style.transform);
  for (const clippedPixels of [0.5, 1.5]) {
    await firstTipBtn.focus();
    await p.keyboard.press("Escape");
    const clickPoint = await p.evaluate(async () => {
      const main = document.querySelector(".main");
      const btn = document.querySelector('.set-card[data-section="service"] h3 .info-tip');
      main.scrollTop += Math.round(btn.getBoundingClientRect().top - main.getBoundingClientRect().top);
      const delta = btn.getBoundingClientRect().top - main.getBoundingClientRect().top;
      btn.style.transform = `translateY(${0.5 - delta}px)`;
      await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
      const rect = btn.getBoundingClientRect();
      return { x: rect.x + rect.width / 2, y: rect.y + rect.height / 2 };
    });
    // 直接点击已聚焦图标的坐标，避免 locator 自动滚动改变待测边界。
    await p.mouse.click(clickPoint.x, clickPoint.y);
    const scrolled = await p.evaluate(clipped => new Promise(resolve => {
      const main = document.querySelector(".main");
      const before = main.scrollTop;
      const onScroll = () => resolve(true);
      main.addEventListener("scroll", onScroll, { once: true });
      main.scrollTop += clipped + 0.5;
      if (main.scrollTop === before) {
        main.removeEventListener("scroll", onScroll);
        resolve(false);
      }
    }), clippedPixels);
    await p.mouse.move(0, 0);
    tipState = await readTipState();
    const atBoundary = Math.abs(tipState.buttonTop - tipState.mainTop + clippedPixels) < 0.01;
    ok(clippedPixels === 0.5 ? "图标高出容器 0.5px 时滚动不取消点击固定" : "图标高出容器 1.5px 时滚动仍关闭说明浮层",
      scrolled && atBoundary && (clippedPixels === 0.5 ? tipIsOpen(tipState) : tipIsClosed(tipState)), JSON.stringify(tipState));
    await p.keyboard.press("Escape");
    await firstTipBtn.evaluate((btn, transform) => { btn.style.transform = transform; }, savedTipTransform);
  }
  await p.evaluate(() => { document.querySelector(".main").scrollTop = 0; });

  // 点击钉住后滚动使图标进入顶部标题栏遮挡区（高于 .main 可视顶边），应立即收起浮层
  await firstTipBtn.click();
  await until(() => p.locator("#ui-tooltip").isVisible());
  await p.evaluate(() => {
    const main = document.querySelector(".main");
    const btn = document.querySelector('.set-card[data-section="service"] h3 .info-tip');
    const mainTop = main.getBoundingClientRect().top;
    const rect = btn.getBoundingClientRect();
    main.scrollTop += Math.ceil(rect.top - mainTop + 10);
  });
  await until(() => p.locator("#ui-tooltip").isHidden());
  ok("图标滚入标题栏下方后自动关闭浮层并移除 aria-describedby",
    (await p.locator("#ui-tooltip").isHidden()) && (await firstTipBtn.getAttribute("aria-describedby")) === null);
  await p.evaluate(() => { document.querySelector(".main").scrollTop = 0; });

  // 5) 设置内容框等高等宽，输出单独左移；长内容可滚动，失焦时有渐隐
  const controlIds = [
    "cfg-mineru-token", "cfg-mineru-mode",
    "cfg-llm-url", "cfg-llm-key", "cfg-llm-model", "cfg-llm-conc",
    "cfg-font", "cfg-outdir",
  ];
  const boxCheck = await p.evaluate((ids) => {
    const rects = ids.map((id) => {
      const r = document.getElementById(id).getBoundingClientRect();
      return { id, left: Math.round(r.left * 10) / 10, width: Math.round(r.width * 10) / 10, height: Math.round(r.height * 10) / 10 };
    });
    const serviceLeft = rects[0].left;
    const allAligned = rects.slice(0, -2).every((x) => x.left === serviceLeft) &&
      rects.slice(-2).every((x) => x.left === serviceLeft - 8);
    const all280 = rects.every((x) => x.width === 280);
    const all32 = rects.every((x) => x.height === 32);
    const buttonGap = document.getElementById("btn-outdir-pick").getBoundingClientRect().left - rects.at(-1).left - 280;
    return { allAligned, all280, all32, buttonGap, rects };
  }, controlIds);
  ok("8 个设置内容框统一为 280×32px，输出框和按钮单独左移 8px",
    boxCheck.allAligned && boxCheck.all280 && boxCheck.all32 && boxCheck.buttonGap === 10, JSON.stringify(boxCheck));

  const longUrl = "https://example.invalid/very/long/openai-compatible/proxy/endpoint/v1/chat/completions";
  const longModel = "claude-sonnet-4-5-20260929-thinking-enterprise-preview-extended";
  const longDir = "D:\\Research\\Papers\\Literature-Translation\\Archives\\2026\\Quantum-Optics-Export";
  const longSecret = "DUMMY-NOT-A-REAL-CREDENTIAL-".padEnd(68, "x");
  await p.fill("#cfg-llm-url", longUrl);
  await p.fill("#cfg-llm-model", longModel);
  await p.fill("#cfg-outdir", longDir);
  await p.fill("#cfg-mineru-token", longSecret);
  await p.fill("#cfg-llm-key", longSecret);
  await p.locator("#cfg-llm-key").blur();
  const overflowCheck = await p.evaluate(() => {
    const checkScrollable = (id) => {
      const el = document.getElementById(id);
      const r = el.getBoundingClientRect();
      el.scrollLeft = el.scrollWidth;
      return {
        width: Math.round(r.width * 10) / 10,
        height: Math.round(r.height * 10) / 10,
        overflows: el.scrollWidth > el.clientWidth + 1,
        scrolled: el.scrollLeft > 0,
        title: el.getAttribute("title"),
        value: el.value,
      };
    };
    const fades = [...document.querySelectorAll(".overflow-field > input")].map(el => {
      const pseudo = getComputedStyle(el.parentElement, "::after");
      const end = parseFloat(pseudo.insetInlineEnd);
      const textPadding = parseFloat(getComputedStyle(el).paddingInlineEnd);
      return pseudo.content !== "none" && pseudo.backgroundImage.startsWith("linear-gradient") &&
        pseudo.pointerEvents === "none" && end === textPadding + 1;
    });
    return {
      url: checkScrollable("cfg-llm-url"),
      model: checkScrollable("cfg-llm-model"),
      outdir: checkScrollable("cfg-outdir"),
      tokenTitle: document.getElementById("cfg-mineru-token").getAttribute("title"),
      keyTitle: document.getElementById("cfg-llm-key").getAttribute("title"),
      fades,
    };
  });
  ok("超长内容保持单行 280px 不撑宽且可向右滚动查看",
    ["url", "model", "outdir"].every((k) => overflowCheck[k].width <= 281 && overflowCheck[k].height <= 38 && overflowCheck[k].overflows && overflowCheck[k].scrolled),
    JSON.stringify(overflowCheck));
  ok("非密码溢出框写入悬停 title 预览且密码框绝不暴露 title",
    overflowCheck.url.title === longUrl && overflowCheck.model.title === longModel && overflowCheck.outdir.title === longDir &&
    overflowCheck.tokenTitle === null && overflowCheck.keyTitle === null,
    JSON.stringify(overflowCheck));
  ok("五个输入框的长值失焦时仅在文字末端渐隐，且不拦截指针",
    overflowCheck.fades.length === 5 && overflowCheck.fades.every(Boolean), JSON.stringify(overflowCheck.fades));
  const fadeVisible = id => p.locator(id).evaluate(el => getComputedStyle(el.parentElement, "::after").content !== "none");
  await p.locator("#cfg-outdir").focus();
  await p.keyboard.press("End");
  ok("编辑长路径时不渐隐且能移动光标查看末尾", !(await fadeVisible("#cfg-outdir")) &&
    await p.locator("#cfg-outdir").evaluate(el => el.selectionEnd === el.value.length && el.scrollLeft > 0));
  await p.locator("#cfg-outdir").blur();
  ok("长路径失焦后恢复渐隐", await fadeVisible("#cfg-outdir"));
  for (const id of ["cfg-mineru-token", "cfg-llm-key"]) {
    const eye = p.locator(`[data-toggle-pw="${id}"]`);
    await eye.click();
    ok(`${id} 显示明文后仍不生成悬停预览`, (await p.locator(`#${id}`).getAttribute("type")) === "text" &&
      (await p.locator(`#${id}`).getAttribute("title")) === null && await fadeVisible(`#${id}`));
    await eye.click();
  }
  await p.fill("#cfg-llm-url", "https://api.deepseek.com");
  await p.locator("#cfg-llm-url").blur();
  ok("短内容失焦也不渐隐、不生成悬停提示",
    (await p.locator("#cfg-llm-url").getAttribute("title")) === null && !(await fadeVisible("#cfg-llm-url")));

  await p.click("#font-import");
  await p.evaluate(() => flushSettings());
  await p.setViewportSize({ width: 880, height: 800 });
  const narrowCheck = await p.evaluate((ids) => {
    const fontRect = document.getElementById("cfg-font").getBoundingClientRect();
    const removeRect = document.getElementById("font-remove").getBoundingClientRect();
    const outRect = document.getElementById("cfg-outdir").getBoundingClientRect();
    const openRect = document.getElementById("btn-outdir-open").getBoundingClientRect();
    const widths = ids.map((id) => Math.round(document.getElementById(id).getBoundingClientRect().width * 10) / 10);
    return {
      removeVisible: !document.getElementById("font-remove").hidden,
      fontSameLine: Math.abs(removeRect.top - fontRect.top) <= 6,
      outdirSameLine: Math.abs(openRect.top - outRect.top) <= 6,
      all280: widths.every((w) => Math.abs(w - 280) <= 1),
      widths,
    };
  }, controlIds);
  ok("880px 窄窗显示删除字体与目录双按钮时仍全部单行且维持 280px",
    narrowCheck.removeVisible && narrowCheck.fontSameLine && narrowCheck.outdirSameLine && narrowCheck.all280,
    JSON.stringify(narrowCheck));

  ok("新增精修交互回归无运行时错误", errors.length === 0, errors.join(" | "));
  await p.close();
}

// ============ [24] 拉取中的模型弹层关闭后不重开 ============
console.log("\n[24] 模型拉取期间主动关闭弹层");
{
  const p = await browser.newPage({viewport:{width:1040,height:800}});
  await p.goto(PAGE_URL,{waitUntil:"load"}); await until(()=>p.evaluate(()=>window.__settingsMock.ready));
  await p.click('.nav-item[data-view="settings"]');
  const trigger=p.locator("#btn-fetch-models"), field=p.locator("#cfg-llm-model"), pop=p.locator("#model-pop");
  const search=p.locator("#model-search"), close=pop.getByRole("button",{name:"关闭模型列表"});
  await trigger.click(); await search.waitFor(); await search.press("Escape");
  await p.evaluate(()=>{
    window.go.app.App.FetchModelsWithConfig=()=>new Promise(resolve=>{ window.finishModelDismissal=resolve; });
  });
  for (const [name,dismiss] of [
    ["Esc",()=>search.press("Escape")],
    ["关闭按钮",()=>close.click()],
    ["点击弹层外部",()=>p.locator("#view-settings .view-title").click()],
  ]) {
    await trigger.click(); await field.focus(); await field.press("ArrowDown");
    await search.waitFor(); await dismiss(); await pop.waitFor({state:"hidden"});
    const fresh=`fresh-dismissed-model-${name}`;
    await p.evaluate(model=>window.finishModelDismissal([model]),fresh);
    ok(`${name}关闭后，拉取成功只更新缓存`,await until(()=>trigger.isEnabled()) &&
      await pop.isHidden() && await trigger.getAttribute("aria-expanded")==="false");
    await field.press("ArrowDown");
    ok(`${name}关闭后主动打开可见新结果`,await pop.getByRole("option",{name:fresh,exact:true}).isVisible());
    await search.press("Escape");
  }
  await p.close();
}

// ============ [25] 配置恢复与模型请求隔离 ============
console.log("\n[25] 恢复配置后旧服务的模型列表与响应失效");
for (const keyOnly of [false,true]) {
  const label=keyOnly ? "仅更换 Key" : "更换 API 地址";
  const p=await browser.newPage({viewport:{width:1040,height:850}});
  await p.goto(PAGE_URL,{waitUntil:"load"}); await until(()=>p.evaluate(()=>window.__settingsMock.ready));
  await p.click('.nav-item[data-view="settings"]');
  const trigger=p.locator("#btn-fetch-models"), field=p.locator("#cfg-llm-model"), pop=p.locator("#model-pop");
  const search=p.locator("#model-search"), panel=p.locator("#config-recovery");
  const prior={url:await p.inputValue("#cfg-llm-url"),key:await p.inputValue("#cfg-llm-key")};
  const next={url:keyOnly ? prior.url : "https://backup-models.example.invalid/v1",key:keyOnly ? "backup-demo-key" : prior.key};
  await p.evaluate(()=>{ window.__settingsMock.models=["old-service-model"]; });
  await trigger.click(); await search.waitFor(); await search.press("Escape");
  await p.evaluate(()=>{
    window.modelRequests=[];
    window.go.app.App.FetchModelsWithConfig=(url,key)=>new Promise((resolve,reject)=>window.modelRequests.push({url,key,resolve,reject}));
  });
  await trigger.click();
  await p.evaluate(backup=>{
    Object.assign(window.__settingsMock,{corrupt:true,hasBackup:true,recoveryConfig:{
      llm:{...MOCK_CFG.llm,base_url:backup.url,api_key:backup.key,model:"backup-config-model"},
    }});
  },next);
  await p.selectOption("#cfg-llm-conc","5");
  await panel.waitFor();
  ok(`${label}：配置待恢复时不能拉取模型`,await trigger.isDisabled());
  const saves=()=>p.evaluate(()=>window.__settingsMock.calls.filter(c=>c.method==="save").length);
  const beforeRecovery=await saves();
  await panel.locator('[data-recover="restore_backup"]').click();
  await p.waitForFunction(()=>!settingsRecoveryBlocked && settingsReady);
  await field.focus();
  ok(`${label}：恢复后不重用旧列表、不自动拉取或保存`,await pop.isHidden() &&
    await field.inputValue()==="backup-config-model" && await saves()===beforeRecovery &&
    await p.evaluate(()=>window.modelRequests.length===1 && MOCK_CFG.llm.model==="backup-config-model"));
  if (await pop.isVisible()) await search.press("Escape");
  await trigger.click();
  ok(`${label}：旧请求未完成也能从新配置拉取`,await p.evaluate(expected=>{
    const request=window.modelRequests[1];
    return window.modelRequests.length===2 && request.url===expected.url && request.key===expected.key;
  },next));
  if (keyOnly) {
    await p.evaluate(()=>window.modelRequests[0].reject(new Error("过时的模型拉取失败")));
    ok("过时的失败响应不会结束新请求或覆盖拉取中状态",await trigger.isDisabled() &&
      await trigger.textContent()==="拉取中…" && await pop.isHidden());
  }
  await p.evaluate(()=>window.modelRequests[1].resolve(["new-service-model","new-service-extra"]));
  const fresh=pop.getByRole("option",{name:"new-service-model",exact:true});
  ok(`${label}：只显示新配置的模型`,await until(()=>fresh.isVisible()) &&
    await pop.getByRole("option").count()===2 && await field.inputValue()==="backup-config-model");
  if (!keyOnly) {
    await p.evaluate(()=>window.modelRequests[0].resolve(["old-late-model"]));
    ok("晚到的成功响应不覆盖新列表或按钮提示",await fresh.isVisible() &&
      await pop.getByRole("option").count()===2 && await trigger.textContent()==="✓ 2 个");
  }
  await p.close();
}

// ============ [26] 队列错误与断点提示 ============
console.log("\n[26] 队列错误与断点提示");
{
  const p = await browser.newPage({ viewport: { width: 1040, height: 850 } });
  await p.goto(PAGE_URL, { waitUntil: "load" });
  await until(() => p.evaluate(() => window.__settingsMock.ready));
  await p.evaluate(() => { window.__settingsMock.queueStartError = "模拟配置缺失"; });
  await p.click("#btn-queue-toggle");
  await until(() => p.locator("#modal-title").textContent().then(t => t === "队列操作失败"));
  ok("顶部开始失败弹窗显示原因", (await p.locator("#modal-box").textContent()).includes("模拟配置缺失"));
  await p.locator("#modal-btns button").first().click();

  await p.evaluate(() => {
    const paused = { id: "checkpoint-test", code: "V123", source_path: "paper.md", kind: "md",
      status: "等待", stage: "翻译已暂停（已完成 2/3 段）", done: 2, total: 3, failed: 0, checkpoint_uncertain: true };
    MOCK_TASKS.push(paused, { id: "refs-test", code: "V124", source_path: "paper-with-refs.md", kind: "md",
      status: "完成", stage: "完成", done: 5, total: 5, failed: 0, refs_kept: 2 },
      { id: "partial-test", code: "V125", source_path: "partial.md", kind: "md",
        status: "完成", done: 2, total: 3, failed: 1, checkpoint_uncertain: true },
      { id: "partial-saved-test", code: "V126", source_path: "partial-saved.md", kind: "md",
        status: "完成", done: 2, total: 3, failed: 1 });
    window.__evt["task:update"](paused);
  });
  const cardText = await p.locator("#task-checkpoint-test").textContent();
  ok("断点写入失败时显示需要补翻，不显示已经保存", cardText.includes("可能需要补翻") && !cardText.includes("断点已保存"));
  const doneText = await p.locator("#task-refs-test").textContent();
  ok("保留原文的参考文献不计入已翻译段数", doneText.includes("3 段译文") && doneText.includes("参考文献 2 条保留原文"));

  const partialText = await p.locator("#task-partial-test").textContent();
  ok("部分完成且断点写入失败时不承诺只翻失败段", partialText.includes("部分已翻译段可能需要重新翻译") && !partialText.includes("只重翻失败段"));
  ok("部分完成且断点正常时提示只翻失败段", (await p.locator("#task-partial-saved-test").textContent()).includes("只重翻失败段"));

  await p.evaluate(() => { window.__settingsMock.queueSaveError = "模拟任务列表写入失败"; });
  await p.click("#win-close");
  await until(() => p.locator("#modal-title").textContent().then(t => t === "退出前无法保存任务列表"));
  ok("任务列表没保存时先提示而不是直接关闭", !(await p.evaluate(() => window.__settingsMock.closed)) && await p.locator("#modal-btns button").count() === 3);
  await p.locator("#modal-btns button").nth(1).click();
  ok("留在应用后窗口未关闭", !(await p.evaluate(() => window.__settingsMock.closed)));
  await p.click("#win-close");
  await until(() => p.locator("#modal-scrim").isVisible());
  await p.locator("#modal-btns button").nth(2).click();
  await until(() => p.evaluate(() => window.__settingsMock.closed));
  ok("只有明确放弃才允许带着未保存任务退出", await p.evaluate(() => window.__settingsMock.lastQueueDiscard === true));
  await p.close();
}

{
  const p = await browser.newPage({ viewport: { width: 1040, height: 850 } });
  await p.goto(PAGE_URL, { waitUntil: "load" });
  await until(() => p.evaluate(() => window.__settingsMock.ready));
  await p.click('.nav-item[data-view="settings"]');
  await p.evaluate(() => {
    window.__settingsMock.failSaves = true;
    window.__settingsMock.queueSaveError = "模拟任务列表写入失败";
  });
  await p.fill("#cfg-llm-model", "DRAFT-AFTER-CANCELLED-QUIT");
  await p.click("#win-close");
  await until(() => p.locator("#modal-title").textContent().then(t => t === "退出前保存失败"));
  await p.getByRole("button", { name: "放弃未保存修改并退出", exact: true }).click();
  await until(() => p.locator("#modal-title").textContent().then(t => t === "退出前无法保存任务列表"));
  await p.getByRole("button", { name: "留在应用", exact: true }).click();
  ok("连续保存失败后取消退出，设置输入仍保留", (await p.inputValue("#cfg-llm-model")) === "DRAFT-AFTER-CANCELLED-QUIT" &&
    !(await p.evaluate(() => window.__settingsMock.closed)));
  await p.evaluate(() => { window.__settingsMock.failSaves = false; });
  await p.evaluate(() => flushSettings(true));
  ok("取消退出后可保存原草稿，无需重新输入", await p.evaluate(() => MOCK_CFG.llm.model === "DRAFT-AFTER-CANCELLED-QUIT"));
  await p.close();
}

// ============ [27] 成品定位区分状态、显式文件夹兜底与失败提示 ============
console.log("\n[27] 成品定位与错误兜底交互回归");
{
  const p = await browser.newPage({ viewport: { width: 1040, height: 850 } });
  const errors = []; p.on("pageerror", (e) => errors.push(String(e)));
  await p.goto(PAGE_URL, { waitUntil: "load" });
  await until(() => p.evaluate(() => window.__settingsMock.ready));

  const longOut = `D:\\Demo\\Library\\${"LongBook_".repeat(16)}folder\\04_zh_pdf\\${"Quantum_Mechanics_".repeat(6)}zh.pdf`;
  const longDir = `D:\\Demo\\Library\\${"LongBook_".repeat(16)}folder`;
  const normalOut = "D:\\Demo\\Library\\paper\\04_zh_pdf\\paper, vol1_zh.pdf";
  const normalDir = "D:\\Demo\\Library\\paper";

  await p.evaluate(({ longOut, longDir, normalOut, normalDir }) => {
    window.__settingsMock.calls.length = 0;
    MOCK_TASKS.splice(0, MOCK_TASKS.length,
      {
        id: "OPEN_LONG", code: "Q001", kind: "pdf", source_lang: "en",
        source_path: "D:\\Demo\\Quantum.pdf", status: "完成", stage: "完成",
        done: 10, total: 10, failed: 0, refs_kept: 0,
        out_pdf: longOut, zh_md: "", work_dir: longDir, err: "",
      },
      {
        id: "OPEN_NORMAL", code: "P001", kind: "pdf", source_lang: "en",
        source_path: "D:\\Demo\\paper, vol1.pdf", status: "完成", stage: "完成",
        done: 5, total: 5, failed: 0, refs_kept: 0,
        out_pdf: normalOut, zh_md: "", work_dir: normalDir, err: "",
      },
      {
        id: "OPEN_FAIL_WITH_DIR", code: "F001", kind: "pdf", source_lang: "en",
        source_path: "D:\\Demo\\f1.pdf", status: "失败", stage: "翻译中",
        done: 0, total: 0, failed: 0, refs_kept: 0,
        out_pdf: "", zh_md: "", work_dir: "D:\\Demo\\Library\\f1", err: "模拟失败",
      },
      {
        id: "OPEN_FAIL_NO_DIR", code: "F002", kind: "md", source_lang: "en",
        source_path: "D:\\Demo\\f2.md", status: "失败", stage: "待开始",
        done: 0, total: 0, failed: 0, refs_kept: 0,
        out_pdf: "", zh_md: "", work_dir: "", err: "模拟未建档失败",
      },
    );
    renderQueue();
  }, { longOut, longDir, normalOut, normalDir });
  await until(() => p.locator("#task-OPEN_LONG").count().then((n) => n === 1));

  // 1) 两张成品卡交替点击，以及失败卡按有无归档区分「打开文件夹」与「打开源文件位置」
  await p.locator("#task-OPEN_LONG button", { hasText: "中文 PDF" }).click();
  await p.locator("#task-OPEN_NORMAL button", { hasText: "中文 PDF" }).click();
  await p.locator("#task-OPEN_LONG button", { hasText: "打开文件夹" }).click();
  await p.locator("#task-OPEN_FAIL_WITH_DIR button", { hasText: "打开文件夹" }).click();
  await p.locator("#task-OPEN_FAIL_NO_DIR button", { hasText: "打开源文件位置" }).click();
  await until(() => p.evaluate(() => window.__settingsMock.calls.filter((c) => c.method === "locate-path").length === 5));
  const locateCalls = await p.evaluate(() => window.__settingsMock.calls.filter((c) => c.method === "locate-path"));
  ok("两张完成卡与失败卡各自携带准确路径、类型与按钮文案",
    locateCalls.length === 5 &&
    locateCalls[0].target === longOut && locateCalls[0].kind === "file" && locateCalls[0].fallbackDir === longDir &&
    locateCalls[1].target === normalOut && locateCalls[1].kind === "file" && locateCalls[1].fallbackDir === normalDir &&
    locateCalls[2].target === longDir && locateCalls[2].kind === "dir" &&
    locateCalls[3].kind === "dir" && locateCalls[4].target === "D:\\Demo\\f2.md" && locateCalls[4].kind === "file");

  // 1b) 失败的 Markdown 任务源文件缺失时提示「找不到源文件」，不得误报「找不到成品 PDF」
  await p.evaluate(() => {
    window.__settingsMock.calls.length = 0;
    window.__settingsMock.locateResult = (target) => ({
      status: "missing",
      kind: "file",
      path: target,
      fallback_dir: "D:\\Demo",
      message: "目标文件不存在或已被移动",
    });
  });
  await p.locator("#task-OPEN_FAIL_NO_DIR button", { hasText: "打开源文件位置" }).click();
  await until(() => p.locator("#modal-scrim").isVisible());
  const srcMissingTitle = await p.locator("#modal-title").textContent();
  const srcMissingBody = await p.locator("#modal-box").textContent();
  ok("失败的 Markdown 源文件缺失时不误报「找不到成品 PDF」",
    srcMissingTitle === "找不到源文件" &&
    !srcMissingBody.includes("找不到成品 PDF") &&
    srcMissingBody.includes("f2.md"));
  await p.locator("#modal-btns button", { hasText: "取消" }).click();
  await until(() => p.locator("#modal-scrim").isHidden());

  // 2) 文件缺失/被移动：弹窗展示精确路径并支持取消
  await p.evaluate(() => {
    window.__settingsMock.calls.length = 0;
    window.__settingsMock.locateResult = (target) => ({
      status: "missing",
      kind: "file",
      path: target,
      fallback_dir: "D:\\Demo\\Library\\paper\\04_zh_pdf",
      message: "目标文件不存在或已被移动",
    });
  });
  await p.locator("#task-OPEN_NORMAL button", { hasText: "中文 PDF" }).click();
  await until(() => p.locator("#modal-scrim").isVisible());
  const missingBody = await p.locator("#modal-box").textContent();
  ok("文件缺失时弹出明确提示与目标路径",
    missingBody.includes("找不到成品 PDF") &&
    missingBody.includes("paper, vol1_zh.pdf") &&
    await p.locator("#modal-btns button").count() === 2);
  await p.locator("#modal-btns button", { hasText: "取消" }).click();
  await until(() => p.locator("#modal-scrim").isHidden());
  ok("取消缺失兜底时不调用打开文件夹", await p.evaluate(() => !window.__settingsMock.calls.some((c) => c.method === "open-fallback-dir")));

  // 3) 文件存在但原生选中失败：询问是否打开所在文件夹；确认后记录「已打开所在文件夹，但未能选中 PDF」而非成功
  await p.evaluate(({ longOut }) => {
    window.__settingsMock.calls.length = 0;
    window.__settingsMock.locateResult = (target) => ({
      status: "select_failed",
      kind: "file",
      path: target,
      fallback_dir: `${longOut.replace(/\\[^\\]+$/, "")}`,
      message: "SHOpenFolderAndSelectItems 失败 (HRESULT=0x80070002)",
    });
  }, { longOut });
  await p.locator("#task-OPEN_LONG button", { hasText: "中文 PDF" }).click();
  await until(() => p.locator("#modal-scrim").isVisible());
  const selFailTitle = await p.locator("#modal-title").textContent();
  const selFailBox = await p.locator("#modal-box").evaluate((el) => {
    const r = el.getBoundingClientRect();
    return { text: el.textContent, fitsViewport: r.width <= window.innerWidth && el.scrollWidth <= el.clientWidth + 2 };
  });
  ok("长路径定位失败弹窗询问所在文件夹且不横向撑破弹窗",
    selFailTitle === "无法选中 PDF" &&
    selFailBox.text.includes("是否打开它所在的文件夹") &&
    selFailBox.fitsViewport);
  await p.locator("#modal-btns button", { hasText: "打开所在文件夹" }).click();
  await until(() => p.locator("#modal-scrim").isHidden());
  await until(() => p.locator("#task-OPEN_LONG .warn-note").count().then((n) => n === 1));
  const fallbackNote = await p.locator("#task-OPEN_LONG .warn-note").textContent();
  ok("兜底打开文件夹后显式标记未选中文件，不伪装成定位成功",
    fallbackNote.includes("已打开所在文件夹，但未能选中 PDF") &&
    await p.evaluate(() => window.__settingsMock.calls.some((c) => c.method === "open-fallback-dir")));

  // 4) 点击同一张卡的「打开文件夹」成功，不得错误清除 PDF 未选中警告；仅同一 PDF 定位成功才清除
  await p.evaluate(() => { window.__settingsMock.locateResult = null; });
  await p.locator("#task-OPEN_LONG button", { hasText: "打开文件夹" }).click();
  await until(() => p.evaluate(() => window.__settingsMock.calls.some((c) => c.method === "locate-path" && c.kind === "dir")));
  ok("打开普通文件夹不会错误清除 PDF 定位降级警告",
    await p.locator("#task-OPEN_LONG .warn-note").count() === 1 &&
    (await p.locator("#task-OPEN_LONG .warn-note").textContent()).includes("未能选中 PDF"));

  await p.locator("#task-OPEN_LONG button", { hasText: "中文 PDF" }).click();
  await until(() => p.locator("#task-OPEN_LONG .warn-note").count().then((n) => n === 0));
  ok("同一成品 PDF 再次精准定位成功后才自动清除降级提示", true);

  // 5) 定位在途期间刷新队列重建按钮后再点，不会发出重复请求，且不锁死移除等其他按钮
  await p.evaluate(() => {
    window.__settingsMock.calls.length = 0;
    window.__settingsMock.locateResult = () => new Promise((resolve) => {
      window.__resolveSlowLocate = () => resolve({ status: "ok", kind: "file", path: "slow" });
    });
  });
  await p.locator("#task-OPEN_LONG button", { hasText: "中文 PDF" }).click();
  await until(() => p.evaluate(() => window.__settingsMock.calls.filter((c) => c.method === "locate-path").length === 1));
  await p.evaluate(() => renderQueue());
  await until(() => p.locator("#task-OPEN_LONG button", { hasText: "中文 PDF" }).count().then((n) => n === 1));
  await p.locator("#task-OPEN_LONG button", { hasText: "中文 PDF" }).click();
  const removeBtnDisabled = await p.locator("#task-OPEN_NORMAL button", { hasText: "移除" }).isDisabled();
  ok("队列刷新重建按钮后在途防连点仍生效，且不锁死其他操作按钮",
    await p.evaluate(() => window.__settingsMock.calls.filter((c) => c.method === "locate-path").length === 1) &&
    !removeBtnDisabled);
  await p.evaluate(() => { window.__resolveSlowLocate?.(); window.__settingsMock.locateResult = null; });
  await until(() => p.evaluate(() => !openPathInFlight));

  // 6) 兜底打开在途时任务被重跑，迟到结果不得污染新轮次卡片
  await p.evaluate(({ normalOut }) => {
    window.__settingsMock.calls.length = 0;
    window.__settingsMock.locateResult = (target) => ({
      status: "select_failed",
      kind: "file",
      path: target,
      fallback_dir: `${normalOut.replace(/\\[^\\]+$/, "")}`,
      message: "SHOpenFolderAndSelectItems 失败 (HRESULT=0x80070002)",
    });
    window.__settingsMock.fallbackDirResult = (dirPath, targetFile) => new Promise((resolve) => {
      window.__resolveLateFallback = () => resolve({
        status: "opened_folder_only",
        kind: "dir",
        path: dirPath,
        message: "已打开所在文件夹，但未能选中目标文件",
      });
    });
  }, { normalOut });
  await p.locator("#task-OPEN_NORMAL button", { hasText: "中文 PDF" }).click();
  await until(() => p.locator("#modal-scrim").isVisible());
  await p.locator("#modal-btns button", { hasText: "打开所在文件夹" }).click();
  await until(() => p.evaluate(() => window.__settingsMock.calls.some((c) => c.method === "open-fallback-dir")));
  // 兜底仍在途时用户点击「重跑」，随后旧兜底迟到完成
  await p.locator("#task-OPEN_NORMAL button", { hasText: "重跑" }).click();
  await until(() => p.evaluate(() => MOCK_TASKS.find((t) => t.id === "OPEN_NORMAL")?.status === "等待"));
  await p.evaluate(() => {
    window.__resolveLateFallback?.();
    window.__settingsMock.locateResult = null;
    window.__settingsMock.fallbackDirResult = null;
  });
  await until(() => p.evaluate(() => !openPathInFlight));
  ok("定位兜底未结束时重跑任务，迟到结果不会污染重跑后的卡片",
    await p.locator("#task-OPEN_NORMAL .warn-note").count() === 0);

  // 6b) 兜底打开在途时任务被移除，迟到结果不会残留或重新写入 openNotices
  await p.evaluate(({ longOut }) => {
    window.__settingsMock.calls.length = 0;
    window.__settingsMock.locateResult = (target) => ({
      status: "select_failed",
      kind: "file",
      path: target,
      fallback_dir: `${longOut.replace(/\\[^\\]+$/, "")}`,
      message: "SHOpenFolderAndSelectItems 失败 (HRESULT=0x80070002)",
    });
    window.__settingsMock.fallbackDirResult = (dirPath) => new Promise((resolve) => {
      window.__resolveRemovedFallback = () => resolve({
        status: "opened_folder_only",
        kind: "dir",
        path: dirPath,
        message: "已打开所在文件夹，但未能选中目标文件",
      });
    });
  }, { longOut });
  await p.locator("#task-OPEN_LONG button", { hasText: "中文 PDF" }).click();
  await until(() => p.locator("#modal-scrim").isVisible());
  await p.locator("#modal-btns button", { hasText: "打开所在文件夹" }).click();
  await until(() => p.evaluate(() => window.__settingsMock.calls.some((c) => c.method === "open-fallback-dir")));
  await p.locator("#task-OPEN_LONG button", { hasText: "移除" }).click();
  await until(() => p.locator("#task-OPEN_LONG").count().then((n) => n === 0));
  await p.evaluate(() => {
    window.__resolveRemovedFallback?.();
    window.__settingsMock.locateResult = null;
    window.__settingsMock.fallbackDirResult = null;
  });
  await until(() => p.evaluate(() => !openPathInFlight));
  ok("定位兜底未结束时移除任务，迟到结果不会重新写入 openNotices",
    await p.evaluate(() => !openNotices["OPEN_LONG"]));

  // 6c) 定位在途期间用户移除卡片，随后旧定位返回 select_failed：不得弹旧弹窗，也不得触发兜底
  await p.evaluate(({ longOut, longDir }) => {
    MOCK_TASKS.unshift({
      id: "OPEN_STALE_LOCATE", code: "Q002", kind: "pdf", source_lang: "en",
      source_path: "D:\\Demo\\Quantum2.pdf", status: "完成", stage: "完成",
      done: 10, total: 10, failed: 0, refs_kept: 0,
      out_pdf: longOut, zh_md: "", work_dir: longDir, err: "",
    });
    renderQueue();
    window.__settingsMock.calls.length = 0;
    window.__settingsMock.locateResult = (target) => new Promise((resolve) => {
      window.__resolveStaleLocateFail = () => resolve({
        status: "select_failed",
        kind: "file",
        path: target,
        fallback_dir: `${longOut.replace(/\\[^\\]+$/, "")}`,
        message: "SHOpenFolderAndSelectItems 失败 (HRESULT=0x80070002)",
      });
    });
  }, { longOut, longDir });
  await until(() => p.locator("#task-OPEN_STALE_LOCATE").count().then((n) => n === 1));
  await p.locator("#task-OPEN_STALE_LOCATE button", { hasText: "中文 PDF" }).click();
  await until(() => p.evaluate(() => window.__settingsMock.calls.some((c) => c.method === "locate-path")));
  await p.locator("#task-OPEN_STALE_LOCATE button", { hasText: "移除" }).click();
  await until(() => p.locator("#task-OPEN_STALE_LOCATE").count().then((n) => n === 0));
  await p.evaluate(() => {
    window.__resolveStaleLocateFail?.();
    window.__settingsMock.locateResult = null;
  });
  await until(() => p.evaluate(() => !openPathInFlight));
  ok("定位在途时移除卡片，迟到的失败结果不弹旧弹窗且不发起兜底",
    await p.locator("#modal-scrim").isHidden() &&
    await p.evaluate(() => !window.__settingsMock.calls.some((c) => c.method === "open-fallback-dir")));

  // 6d) 失败弹窗出现后、点击确认前任务被重跑，点击「打开所在文件夹」不得启动旧目录兜底
  await p.evaluate(({ longOut, longDir }) => {
    MOCK_TASKS.unshift({
      id: "OPEN_STALE_MODAL", code: "Q003", kind: "pdf", source_lang: "en",
      source_path: "D:\\Demo\\Quantum3.pdf", status: "完成", stage: "完成",
      done: 10, total: 10, failed: 0, refs_kept: 0,
      out_pdf: longOut, zh_md: "", work_dir: longDir, err: "",
    });
    renderQueue();
    window.__settingsMock.calls.length = 0;
    window.__settingsMock.locateResult = (target) => ({
      status: "select_failed",
      kind: "file",
      path: target,
      fallback_dir: `${longOut.replace(/\\[^\\]+$/, "")}`,
      message: "SHOpenFolderAndSelectItems 失败 (HRESULT=0x80070002)",
    });
  }, { longOut, longDir });
  await until(() => p.locator("#task-OPEN_STALE_MODAL").count().then((n) => n === 1));
  await p.locator("#task-OPEN_STALE_MODAL button", { hasText: "中文 PDF" }).click();
  await until(() => p.locator("#modal-scrim").isVisible());
  // 模拟弹窗展示期间任务状态在后台发生重跑变化
  await p.evaluate(async () => {
    await App.QueueRetry("OPEN_STALE_MODAL");
    renderQueue();
  });
  await until(() => p.evaluate(() => latestTasks.get("OPEN_STALE_MODAL")?.status === "等待"));
  await p.locator("#modal-btns button", { hasText: "打开所在文件夹" }).click();
  await until(() => p.locator("#modal-scrim").isHidden());
  await until(() => p.evaluate(() => !openPathInFlight));
  ok("确认兜底前任务已重跑时，不再启动旧目录打开操作",
    await p.evaluate(() => !window.__settingsMock.calls.some((c) => c.method === "open-fallback-dir")));

  // 6e) 定位在途期间点击「清理已完成」且后端尚未回复：迟到失败不弹旧窗，等待清理期间也不允许受影响卡片发起新定位，等待中任务不受影响
  await p.evaluate(({ longOut, longDir }) => {
    MOCK_TASKS.splice(0, MOCK_TASKS.length,
      {
        id: "OPEN_CLEAR_RACE", code: "Q004", kind: "pdf", source_lang: "en",
        source_path: "D:\\Demo\\Quantum4.pdf", status: "完成", stage: "完成",
        done: 10, total: 10, failed: 0, refs_kept: 0,
        out_pdf: longOut, zh_md: "", work_dir: longDir, err: "",
      },
      {
        id: "OPEN_KEEP_PENDING", code: "Q005", kind: "md", source_lang: "en",
        source_path: "D:\\Demo\\KeepPending.md", status: "等待", stage: "待开始",
        done: 0, total: 0, failed: 0, refs_kept: 0,
        out_pdf: "", zh_md: "", work_dir: "", err: "",
      },
    );
    renderQueue();
    window.__settingsMock.calls.length = 0;
    window.__settingsMock.locateResult = (target) => new Promise((resolve) => {
      window.__resolveClearRaceLocate = () => resolve({
        status: "select_failed",
        kind: "file",
        path: target,
        fallback_dir: `${longOut.replace(/\\[^\\]+$/, "")}`,
        message: "SHOpenFolderAndSelectItems 失败 (HRESULT=0x80070002)",
      });
    });
    window.__settingsMock.clearFinished = () => new Promise((resolve) => {
      window.__resolveClearFinished = () => {
        const kept = MOCK_TASKS.filter((t) => t.status !== "完成" && t.status !== "失败");
        MOCK_TASKS.splice(0, MOCK_TASKS.length, ...kept);
        resolve(kept);
      };
    });
  }, { longOut, longDir });
  await until(() => p.locator("#task-OPEN_CLEAR_RACE").count().then((n) => n === 1));
  await p.locator("#task-OPEN_CLEAR_RACE button", { hasText: "中文 PDF" }).click();
  await until(() => p.evaluate(() => window.__settingsMock.calls.filter((c) => c.method === "locate-path").length === 1));
  await p.locator("#btn-clear-finished").click();
  await until(() => p.evaluate(() => window.__settingsMock.calls.some((c) => c.method === "clear-finished")));
  // 清理 RPC 尚未回复时，旧定位返回 select_failed：不得弹旧弹窗
  await p.evaluate(() => {
    window.__resolveClearRaceLocate?.();
    window.__settingsMock.locateResult = null;
  });
  await until(() => p.evaluate(() => !openPathInFlight || !document.getElementById("modal-scrim").hidden));
  const modalStillHiddenDuringClear = await p.locator("#modal-scrim").isHidden();
  // 清理 RPC 仍未回复时，再次点击受影响卡片的「中文 PDF」：不得发起新的定位请求
  let noNewLocateWhileClearing = false;
  if (modalStillHiddenDuringClear) {
    await p.locator("#task-OPEN_CLEAR_RACE button", { hasText: "中文 PDF" }).click();
    noNewLocateWhileClearing = await p.evaluate(() => window.__settingsMock.calls.filter((c) => c.method === "locate-path").length === 1);
  }
  // 放行清理完成后，已完成卡片消失、等待中任务完好保留
  await p.evaluate(() => {
    window.__resolveClearFinished?.();
    window.__settingsMock.clearFinished = null;
  });
  await until(() => p.locator("#task-OPEN_CLEAR_RACE").count().then((n) => n === 0));
  ok("清理已完成在途时拦截迟到失败弹窗、阻止重复发起定位，且不影响等待中任务",
    modalStillHiddenDuringClear &&
    noNewLocateWhileClearing &&
    await p.locator("#task-OPEN_KEEP_PENDING").count() === 1 &&
    await p.evaluate(() => !window.__settingsMock.calls.some((c) => c.method === "open-fallback-dir")));

  // 6f) 连续点击两次「清理已完成」：只发一次在途清理请求，保护不会因重入提前解除
  await p.evaluate(({ longOut, longDir }) => {
    MOCK_TASKS.splice(0, MOCK_TASKS.length,
      {
        id: "OPEN_CLEAR_DOUBLE", code: "Q006", kind: "pdf", source_lang: "en",
        source_path: "D:\\Demo\\Quantum6.pdf", status: "完成", stage: "完成",
        done: 10, total: 10, failed: 0, refs_kept: 0,
        out_pdf: longOut, zh_md: "", work_dir: longDir, err: "",
      },
      {
        id: "OPEN_KEEP_PENDING", code: "Q005", kind: "md", source_lang: "en",
        source_path: "D:\\Demo\\KeepPending.md", status: "等待", stage: "待开始",
        done: 0, total: 0, failed: 0, refs_kept: 0,
        out_pdf: "", zh_md: "", work_dir: "", err: "",
      },
    );
    renderQueue();
    window.__settingsMock.calls.length = 0;
    window.__clearDoubleResolvers = [];
    window.__settingsMock.clearFinished = () => new Promise((resolve, reject) => {
      window.__clearDoubleResolvers.push({
        resolve: () => {
          const kept = MOCK_TASKS.filter((t) => t.status !== "完成" && t.status !== "失败");
          MOCK_TASKS.splice(0, MOCK_TASKS.length, ...kept);
          resolve(kept);
        },
        reject: () => reject(new Error("simulated first clear error")),
      });
    });
  }, { longOut, longDir });
  await until(() => p.locator("#task-OPEN_CLEAR_DOUBLE").count().then((n) => n === 1));
  await p.locator("#btn-clear-finished").click();
  await until(() => p.evaluate(() => window.__settingsMock.calls.filter((c) => c.method === "clear-finished").length === 1));
  await p.locator("#btn-clear-finished").click();
  const clearDoubleCallCount = await p.evaluate(() => window.__settingsMock.calls.filter((c) => c.method === "clear-finished").length);
  // 若存在第二次重入请求，模拟第一次先结束而第二次仍在途，验证保护是否提前解除
  if (clearDoubleCallCount > 1) {
    await p.evaluate(() => { window.__clearDoubleResolvers.shift()?.reject(); });
    await p.waitForTimeout(30);
  }
  const stillProtectedDuringClear = await p.evaluate(() => clearingTaskIds.has("OPEN_CLEAR_DOUBLE"));
  await p.locator("#task-OPEN_CLEAR_DOUBLE button", { hasText: "中文 PDF" }).click();
  const noLocateDuringDoubleClear = await p.evaluate(() => window.__settingsMock.calls.filter((c) => c.method === "locate-path").length === 0);
  await p.evaluate(() => {
    while (window.__clearDoubleResolvers.length) window.__clearDoubleResolvers.shift()?.resolve();
    window.__settingsMock.clearFinished = null;
  });
  await until(() => p.locator("#task-OPEN_CLEAR_DOUBLE").count().then((n) => n === 0));
  ok("连续点击两次清理已完成只发一次请求且保护不提前解除",
    clearDoubleCallCount === 1 &&
    stillProtectedDuringClear &&
    noLocateDuringDoubleClear &&
    await p.locator("#task-OPEN_KEEP_PENDING").count() === 1);

  // 6g) 清理已完成已回复、但异步队列刷新延迟落地：旧 DOM 卡片点击不得发起定位，且早先滞后的列表快照不得回写覆盖
  await p.evaluate(({ longOut, longDir }) => {
    MOCK_TASKS.splice(0, MOCK_TASKS.length,
      {
        id: "OPEN_CLEAR_DELAYED", code: "Q007", kind: "pdf", source_lang: "en",
        source_path: "D:\\Demo\\Quantum7.pdf", status: "完成", stage: "完成",
        done: 10, total: 10, failed: 0, refs_kept: 0,
        out_pdf: longOut, zh_md: "", work_dir: longDir, err: "",
      },
      {
        id: "OPEN_KEEP_PENDING", code: "Q005", kind: "md", source_lang: "en",
        source_path: "D:\\Demo\\KeepPending.md", status: "等待", stage: "待开始",
        done: 0, total: 0, failed: 0, refs_kept: 0,
        out_pdf: "", zh_md: "", work_dir: "", err: "",
      },
    );
    renderQueue();
  }, { longOut, longDir });
  await until(() => p.locator("#task-OPEN_CLEAR_DELAYED").count().then((n) => n === 1));
  await p.evaluate(() => {
    window.__settingsMock.calls.length = 0;
    const staleSnapshot = JSON.parse(JSON.stringify(MOCK_TASKS));
    window.__queueListCalls = [];
    window.__settingsMock.queueList = () => new Promise((resolve) => {
      window.__queueListCalls.push({
        resolveStale: () => resolve(staleSnapshot),
        resolveCurrent: () => resolve(MOCK_TASKS),
      });
    });
    // 先发起一次将在清理之后才返回的旧刷新，验证 queueReqSeq 顺序保护不被破坏
    renderQueue();
  });
  await until(() => p.evaluate(() => window.__queueListCalls.length === 1));
  await p.locator("#btn-clear-finished").click();
  // 等待清理 RPC 已返回且触发了清理后的新一次 renderQueue()，但 QueueList 尚未落地（旧卡片仍在 DOM）
  await until(() => p.evaluate(() => window.__queueListCalls.length === 2));
  await p.waitForTimeout(30);
  // 此时点击仍在 DOM 中的已删除卡片「中文 PDF」：不得发起新的定位请求
  await p.locator("#task-OPEN_CLEAR_DELAYED button", { hasText: "中文 PDF" }).click();
  const noLocateBeforeDelayedRefresh = await p.evaluate(() => window.__settingsMock.calls.filter((c) => c.method === "locate-path").length === 0);
  // 先放行清理后的最新列表，再放行早先的旧快照：已删除卡片不得被旧快照回写回来
  await p.evaluate(() => {
    window.__settingsMock.queueList = null;
    window.__queueListCalls[1].resolveCurrent();
  });
  await until(() => p.locator("#task-OPEN_CLEAR_DELAYED").count().then((n) => n === 0));
  await p.evaluate(() => {
    window.__queueListCalls[0].resolveStale();
  });
  await p.waitForTimeout(30);
  ok("清理回复后异步刷新延迟落地时拦截旧卡片定位，且旧队列快照不回写",
    noLocateBeforeDelayedRefresh &&
    await p.locator("#task-OPEN_CLEAR_DELAYED").count() === 0 &&
    await p.locator("#task-OPEN_KEEP_PENDING").count() === 1);

  // 7) Shell 超时与后端在途 busy 均返回独立提示，不诱导立即二次打开文件夹
  await p.evaluate(({ longOut, longDir }) => {
    MOCK_TASKS.unshift({
      id: "OPEN_LONG", code: "Q001", kind: "pdf", source_lang: "en",
      source_path: "D:\\Demo\\Quantum.pdf", status: "完成", stage: "完成",
      done: 10, total: 10, failed: 0, refs_kept: 0,
      out_pdf: longOut, zh_md: "", work_dir: longDir, err: "",
    });
    renderQueue();
    window.__settingsMock.calls.length = 0;
    window.__settingsMock.locateResult = (target) => ({
      status: "timeout",
      kind: "file",
      path: target,
      message: "系统资源管理器响应较慢（超过 10s），操作仍在后台进行中且结果暂未确认",
    });
  }, { longOut, longDir });
  await until(() => p.locator("#task-OPEN_LONG").count().then((n) => n === 1));
  await p.locator("#task-OPEN_LONG button", { hasText: "中文 PDF" }).click();
  await until(() => p.locator("#modal-scrim").isVisible());
  ok("Shell 超时返回「仍在处理中」提示且不诱导重复打开文件夹",
    (await p.locator("#modal-title").textContent()) === "资源管理器仍在处理中" &&
    await p.locator("#modal-btns button").count() === 1);
  await p.locator("#modal-btns button").first().click();
  await until(() => p.locator("#modal-scrim").isHidden());

  await p.evaluate(() => {
    window.__settingsMock.locateResult = (target) => ({
      status: "busy",
      kind: "file",
      path: target,
      message: "上一次资源管理器定位仍在进行中，请稍候后再试",
    });
  });
  await p.locator("#task-OPEN_LONG button", { hasText: "中文 PDF" }).click();
  await until(() => p.locator("#modal-scrim").isVisible());
  ok("后端在途门禁返回 busy 时提示上一次定位仍在进行中",
    (await p.locator("#modal-title").textContent()) === "上一次定位仍在进行中" &&
    await p.locator("#modal-btns button").count() === 1);
  await p.locator("#modal-btns button").first().click();
  await until(() => p.locator("#modal-scrim").isHidden());

  // 8) 设置页区分「非法相对路径」与「目录尚未创建」
  await p.click('.nav-item[data-view="settings"]');
  await until(() => p.locator("#view-settings").evaluate((el) => el.classList.contains("active")));
  await p.fill("#cfg-outdir", "D:folder");
  await p.evaluate(() => {
    window.__settingsMock.locateResult = (target) => ({
      status: "invalid_path",
      kind: "dir",
      path: target,
      message: "路径格式不正确，请填写完整的绝对路径（例如 D:\\目录）",
    });
  });
  await p.click("#btn-outdir-open");
  await until(() => p.locator("#modal-scrim").isVisible());
  const invalidTitle = await p.locator("#modal-title").textContent();
  const invalidBody = await p.locator("#modal-box").textContent();
  ok("设置页相对路径明确提示格式不正确，不混成目录尚未创建",
    invalidTitle === "归档路径格式不正确" && !invalidBody.includes("首次处理文献时自动建立"));
  await p.locator("#modal-btns button").first().click();
  await until(() => p.locator("#modal-scrim").isHidden());

  await p.fill("#cfg-outdir", "D:\\Demo\\MissingOutDir");
  await p.evaluate(() => {
    window.__settingsMock.locateResult = (target) => ({
      status: "missing",
      kind: "dir",
      path: target,
      message: "目标文件夹不存在或已被移动",
    });
  });
  await p.click("#btn-outdir-open");
  await until(() => p.locator("#modal-scrim").isVisible());
  ok("设置页打开不存在绝对目录时明确提示目录尚未创建", (await p.locator("#modal-title").textContent()) === "目录尚未创建");
  await p.locator("#modal-btns button").first().click();
  await until(() => p.locator("#modal-scrim").isHidden());

  ok("成品定位交互回归无运行时错误", errors.length === 0, errors.join(" | "));
  await p.close();
}

// ============ [Typst] 自研（Typst）引擎、双字体槽、双栏置灰与 WebView2 手动重导 ============
console.log("\n[Typst] 自研（Typst）设置与手动重导交互");
{
  const p = await browser.newPage({ viewport: { width: 1280, height: 800 } });
  const errors = [];
  p.on("pageerror", (e) => errors.push(String(e)));
  await p.goto(PAGE_URL, { waitUntil: "load" });
  await until(() => p.evaluate(() => window.__settingsMock.ready));
  await p.click('.nav-item[data-view="settings"]');
  await until(() => p.locator("#view-settings").evaluate((el) => el.classList.contains("active")));

  // 1) 导出引擎 3 选项（webview2 / typst / legacy）
  const engineVals = await p.locator("#cfg-export-engine option").evaluateAll((opts) => opts.map((o) => o.value));
  ok("导出引擎包含 webview2/typst/legacy 三项",
    engineVals.join(",") === "webview2,typst,legacy", engineVals.join(","));

  // 2) 开启双栏 + 浏览器槽切 heiti，再切 typst：双栏强制显示关且置灰，但不改写已保存 two_column
  await p.check("#cfg-twocolumn");
  await p.selectOption("#cfg-font", "heiti");
  await p.evaluate(() => flushSettings());
  ok("切 typst 前 two_column=true 且 font_preset=heiti",
    await p.evaluate(() => MOCK_CFG.export.two_column === true && MOCK_CFG.export.font_preset === "heiti"));

  await p.evaluate(() => {
    window.__settingsMock.typstStatus = { ok: false, category: "engine_unavailable", message: "未找到 typst.exe" };
  });
  await p.selectOption("#cfg-export-engine", "typst");
  await p.evaluate(() => flushSettings());
  await until(() => p.locator("#typst-engine-hint").isVisible());
  const fallback = p.locator("#cfg-typst-formula-fallback");
  ok("Typst 公式默认严格", await fallback.isVisible() && !(await fallback.isChecked()));
  await fallback.check();
  await until(() => p.evaluate(() => MOCK_CFG.export.typst_formula_fallback === true));
  await fallback.uncheck();
  await until(() => p.evaluate(() => MOCK_CFG.export.typst_formula_fallback === false));
  const typstOpts = await p.locator("#cfg-font option").evaluateAll((opts) => opts.map((o) => o.value));
  const twoColTip = (await p.locator('[aria-label="双栏排版说明"]').getAttribute("data-tip")) || "";
  ok("typst 下双栏强制关且置灰、说明已并入信息图标、不改写配置与基线",
    !(await p.locator("#cfg-twocolumn").isChecked()) &&
    await p.locator("#cfg-twocolumn").isDisabled() &&
    await p.locator("#twocolumn-typst-note").count() === 0 &&
    twoColTip.includes("Typst") && twoColTip.includes("恢复") &&
    await p.locator("#font-preview-note").isVisible() &&
    await p.evaluate(() => MOCK_CFG.export.two_column === true && settingsConfirmed.export.two_column === true));
  ok("typst 状态异常时显示 #typst-engine-hint",
    (await p.locator("#typst-engine-hint").textContent()).includes("未找到 typst.exe"));
  ok("typst 字体下拉隐藏 lxgw 并独立显示默认 songti",
    !typstOpts.includes("lxgw") && typstOpts.includes("songti") && typstOpts.includes("heiti") &&
    (await p.locator("#cfg-font").inputValue()) === "songti");

  // 3) typst 下点击「导入字体」，在文件框未返回前切回 webview2：导入仍写入锁定好的 typst 槽位
  await p.evaluate(() => {
    window.__resolvePick = null;
    window.__settingsMock.pickFontFile = () => new Promise((r) => { window.__resolvePick = r; });
  });
  await p.click("#font-import");
  await until(() => p.evaluate(() => typeof window.__resolvePick === "function"));
  await p.selectOption("#cfg-export-engine", "webview2");
  await p.evaluate(() => flushSettings());
  ok("浏览器模式隐藏 Typst 专属公式设置", await fallback.isHidden());
  ok("切回 webview2 后恢复双栏勾选与独立 heiti 槽位，隐藏 typst 提示",
    await p.locator("#cfg-twocolumn").isChecked() &&
    !(await p.locator("#cfg-twocolumn").isDisabled()) &&
    (await p.locator("#cfg-font").inputValue()) === "heiti" &&
    await p.locator("#typst-engine-hint").isHidden());

  await p.evaluate(() => window.__resolvePick("C:\\Demo\\SharedFont.ttf"));
  await until(() => p.evaluate(() => MOCK_CFG.export.user_font_typst === "MockFont"));
  await p.evaluate(() => flushSettings());
  ok("选框期间切换引擎仍写入打开选框前锁定的 typst 槽位",
    await p.evaluate(() => MOCK_CFG.export.user_font_typst === "MockFont" && MOCK_CFG.export.font_preset_typst === "custom" &&
      MOCK_CFG.export.user_font === "" && MOCK_CFG.export.font_preset === "heiti"));

  // 4) 同编号字体文件身份冲突时，选择和删除均携带 expectedFile 并被拒绝
  await p.evaluate(() => {
    MOCK_CFG.user_fonts[0].file_name = "replaced.ttf"; // 模拟外部窗口同编号替换物理文件
  });
  await p.selectOption("#cfg-font", "MockFont");
  await until(() => p.locator("#save-output").textContent().then((t) => t.includes("文件身份已变化")));
  ok("切换导入字体时文件身份冲突报错且不静默覆盖",
    (await p.locator("#save-output").textContent()).includes("文件身份已变化"));

  // 恢复一致的 file_name，让两槽同时引用 MockFont，再验证删除时双槽原子复位
  await p.evaluate(() => {
    MOCK_CFG.user_fonts[0].file_name = "mock.ttf";
  });
  await p.locator("#save-output button").click();
  await until(() => p.evaluate(() => MOCK_CFG.export.user_font === "MockFont"));
  await p.evaluate(() => flushSettings());
  await p.click("#font-remove");
  await until(() => p.locator("#modal-scrim").isVisible());
  await p.locator("#modal-btns button", { hasText: "删除" }).click();
  await until(() => p.evaluate(() => MOCK_CFG.user_fonts.length === 0));
  await p.evaluate(() => flushSettings());
  ok("删除共用导入字体后 webview2 复位 lxgw 且 typst 复位 songti",
    await p.evaluate(() =>
      MOCK_CFG.export.user_font === "" && MOCK_CFG.export.font_preset === "lxgw" &&
      MOCK_CFG.export.user_font_typst === "" && MOCK_CFG.export.font_preset_typst === "songti"));

  // 5) 失败任务卡片「用 WebView2 重新导出」：可用派生新任务+保留原卡+防重复点击；不可用置灰并带原因
  await p.click('.nav-item[data-view="tasks"]');
  await until(() => p.locator("#view-tasks").evaluate((el) => el.classList.contains("active")));
  await p.evaluate(() => {
    window.__settingsMock.delay = 120;
    MOCK_TASKS.unshift(
      {
        id: "TYPST_FAIL_OK", code: "S001", kind: "export", mode: "export", source_lang: "zh",
        source_path: "D:\\Demo\\Library\\S001_zh.md", work_dir: "D:\\Demo\\Library\\S001",
        status: "失败", stage: "排版中", done: 0, total: 0, failed: 0, refs_kept: 0,
        out_pdf: "", zh_md: "", err: "公式超出单栏宽度",
        export_engine: "typst",
        export_report: { engine: "typst", typst: { allow_manual_retry: true, error_category: "formula_unsupported" } },
        export_options: { engine: "typst", font_preset: "songti", two_column: false, toc: true, enbg: "paper", zhbg: "paper" },
        can_retry_webview2: true,
        retry_webview2_why: "",
      },
      {
        id: "TYPST_FAIL_DIS", code: "S002", kind: "export", mode: "export", source_lang: "zh",
        source_path: "D:\\Demo\\Library\\S002_zh.md", work_dir: "D:\\Demo\\Library\\S002",
        status: "失败", stage: "排版中", done: 0, total: 0, failed: 0, refs_kept: 0,
        out_pdf: "", zh_md: "", err: "公式不支持",
        export_engine: "typst",
        export_report: { engine: "typst", typst: { allow_manual_retry: true, error_category: "formula_unsupported" } },
        export_options: { engine: "typst", font_preset: "songti", two_column: false },
        can_retry_webview2: false,
        retry_webview2_why: "当前系统缺少可用的 WebView2 Runtime",
      },
    );
    MOCK_TASKS.push({ ...MOCK_TASKS[0], id: "TYPST_DONE_SRC", code: "S003", status: "完成", err: "", can_retry_webview2: false,
      export_report: { engine: "typst", typst: { formula_fallbacks: 3 } } });
    window.__cfgBeforeRetry = JSON.stringify(MOCK_CFG);
    renderQueue();
  });
  await until(() => p.locator("#task-TYPST_FAIL_OK").count().then((n) => n === 1));
  ok("完成卡片标明保留源码的公式数", (await p.locator("#task-TYPST_DONE_SRC").innerText()).includes("3 条公式未排版，已用红色保留源码"));
  await p.evaluate(() => { MOCK_TASKS.pop(); renderQueue(); });
  const disBtn = p.locator("#task-TYPST_FAIL_DIS button", { hasText: "用 WebView2 重新导出" });
  ok("不可重导卡片显示置灰按钮并携带原因 title",
    await disBtn.count() === 1 && await disBtn.isDisabled() &&
    (await disBtn.getAttribute("title")).includes("WebView2 Runtime"));

  const okBtn = p.locator("#task-TYPST_FAIL_OK button[data-retry-webview2]");
  const countBefore = await p.locator("#queue-list .task").count();
  // 快速连续点击两次，验证防重复派生
  await okBtn.evaluate((el) => { el.click(); el.click(); });
  await until(() => p.locator("#queue-list .task").count().then((n) => n === countBefore + 1));
  await p.waitForTimeout(200);
  const derivedCheck = await p.evaluate(() => {
    const derived = MOCK_TASKS.filter((t) => t.retry_from_task_id === "TYPST_FAIL_OK");
    const orig = MOCK_TASKS.find((t) => t.id === "TYPST_FAIL_OK");
    return {
      derivedLen: derived.length,
      origStatus: orig?.status,
      origLink: orig?.retried_to_task_id,
      derivedId: derived[0]?.id,
      derivedEngine: derived[0]?.retry_override?.engine,
      derivedTwoCol: derived[0]?.retry_override?.two_column,
      cfgUnchanged: JSON.stringify(MOCK_CFG) === window.__cfgBeforeRetry,
    };
  });
  ok("点击重导派生 1 条新任务、保留原失败卡、防双击、且不改动全局配置",
    derivedCheck.derivedLen === 1 &&
    derivedCheck.origStatus === "失败" &&
    derivedCheck.origLink === derivedCheck.derivedId &&
    derivedCheck.derivedEngine === "webview2" &&
    derivedCheck.derivedTwoCol === false &&
    derivedCheck.cfgUnchanged,
    JSON.stringify(derivedCheck));
  ok("派生任务进行中/排队中原卡重导按钮保持禁用",
    await p.locator("#task-TYPST_FAIL_OK button[data-retry-webview2]").isDisabled());

  // 6) 派生 WebView2 重导任务失败后点击普通「重试」仍保留仅导出与 webview2 覆盖约束
  const retryPreserved = await p.evaluate(async () => {
    const derived = MOCK_TASKS.find((t) => t.retry_from_task_id === "TYPST_FAIL_OK");
    if (!derived) return null;
    derived.status = "失败";
    derived.err = "模拟 WebView2 瞬时失败";
    const after = await window.go.app.App.QueueRetry(derived.id);
    return {
      status: after?.status,
      engine: after?.export_engine,
      onlyExport: after?.retry_only_export,
      ovEngine: after?.retry_override?.engine,
      ovTwoCol: after?.retry_override?.two_column,
      fromId: after?.retry_from_task_id,
    };
  });
  ok("派生重导任务普通重试保留 webview2 与仅导出约束",
    Boolean(retryPreserved && retryPreserved.status === "等待" && retryPreserved.engine === "webview2" &&
      retryPreserved.onlyExport === true && retryPreserved.ovEngine === "webview2" &&
      retryPreserved.ovTwoCol === false && retryPreserved.fromId === "TYPST_FAIL_OK"),
    JSON.stringify(retryPreserved));

  // 7) 派生 WebView2 重导任务完成后，「重跑」按钮置灰并提示快照已清理
  const doneId = await p.evaluate(() => {
    const derived = MOCK_TASKS.find((t) => t.retry_from_task_id === "TYPST_FAIL_OK");
    derived.status = "完成";
    derived.stage = "完成";
    derived.out_pdf = "D:\\Demo\\Library\\S001\\S001_zh.pdf";
    derived.work_dir = "D:\\Demo\\Library\\S001";
    renderQueue();
    return derived.id;
  });
  const doneRerun = p.locator(`#task-${doneId} button`, { hasText: "重跑" });
  ok("已完成的一次性重导任务禁用重跑按钮并提示原因",
    await doneRerun.count() === 1 && await doneRerun.isDisabled() &&
    (await doneRerun.getAttribute("title")).includes("快照已清理"));

  // 8) 删除字体时清理指向该字体的过期失败槽位任务，不阻断 flushSettings，且保留另一槽位草稿
  await p.click('.nav-item[data-view="settings"]');
  await until(() => p.locator("#view-settings").evaluate((el) => el.classList.contains("active")));
  await p.evaluate(async () => {
    window.__settingsMock.delay = 0;
    MOCK_CFG.user_fonts = [
      { internal_name: "UserFont-A", display_name: "Font A", file_name: "font-a.ttf" },
      { internal_name: "UserFont-B", display_name: "Font B", file_name: "font-b.ttf" },
    ];
    MOCK_CFG.export.engine = "typst";
    MOCK_CFG.export.font_preset = "lxgw";
    MOCK_CFG.export.user_font = "";
    MOCK_CFG.export.font_preset_typst = "songti";
    MOCK_CFG.export.user_font_typst = "";
    window.__settingsMock.failSaves = false;
    await loadSettings();
    initSettingsBaseline();
    settingsReady = true;
    // 1) 在 WebView2 槽位制造指向 UserFont-B 的失败保存任务（应保留）
    window.__settingsMock.failSaves = true;
    $("cfg-export-engine").value = "webview2";
    onExportEngineChanged();
    $("cfg-font").value = "UserFont-B";
    $("cfg-font").dispatchEvent(new Event("change"));
  });
  await until(() => p.evaluate(() => Boolean(settingsJobs.get("output-font-webview2")?.error)));
  await p.evaluate(() => {
    // 2) 在 Typst 槽位制造指向 UserFont-A 的失败保存任务（删掉 UserFont-A 后应自动清除）
    $("cfg-export-engine").value = "typst";
    onExportEngineChanged();
    $("cfg-font").value = "UserFont-A";
    $("cfg-font").dispatchEvent(new Event("change"));
  });
  await until(() => p.evaluate(() => Boolean(settingsJobs.get("output-font-typst")?.error)));
  await p.evaluate(() => { window.__settingsMock.failSaves = false; });
  await p.locator("#font-remove").click();
  await until(() => p.locator("#modal-scrim").isVisible());
  await p.locator("#modal-btns button", { hasText: "删除" }).click();
  await until(() => p.evaluate(() => !settingsRunning && !settingsJobs.has("output-font-typst")));
  const fontDelCheck = await p.evaluate(async () => {
    const typstCleared = !settingsJobs.has("output-font-typst") && outputSaveStates.get("output-font-typst")?.state === "idle";
    const draftKeptBeforeFlush = CFG.export.user_font === "UserFont-B" &&
      CFG.export.user_font_typst === "" &&
      settingsConfirmed.export?.user_font === "";
    $("cfg-export-engine").value = "webview2";
    onExportEngineChanged();
    const uiDropdownKept = $("cfg-font").value === "UserFont-B";
    const webKept = Boolean(settingsJobs.get("output-font-webview2")?.error &&
      settingsJobs.get("output-font-webview2")?.patch?.export?.user_font === "UserFont-B");
    let flushOk = false;
    await flushSettings(true);
    flushOk = settingsJobs.size === 0 && MOCK_CFG.export.user_font === "UserFont-B";
    return { typstCleared, draftKeptBeforeFlush, uiDropdownKept, webKept, flushOk };
  });
  ok("删除字体后清除指向该字体的失败槽位任务，保留另一槽位内存草稿/下拉框/后端基线并可正常冲刷保存",
    fontDelCheck.typstCleared && fontDelCheck.draftKeptBeforeFlush && fontDelCheck.uiDropdownKept &&
      fontDelCheck.webKept && fontDelCheck.flushOk,
    JSON.stringify(fontDelCheck));

  // 8) 导出状态展示一致性：三引擎普通红字、源码保留、混合子集不重复加总、统计未知、旧任务、0 错误与失败态
  await p.click('.nav-item[data-view="tasks"]');
  await until(() => p.locator("#view-tasks").evaluate((el) => el.classList.contains("active")));
  await p.evaluate(() => {
    const base = {
      kind: "export", mode: "export", source_lang: "zh",
      source_path: "D:\\Demo\\Library\\P22_zh.md", work_dir: "D:\\Demo\\Library\\P22",
      out_pdf: "D:\\Demo\\Library\\P22\\P22_zh.pdf", zh_md: "D:\\Demo\\Library\\P22\\P22_zh.md",
      done: 1, total: 1, failed: 0, refs_kept: 0, err: "",
    };
    const p22Tasks = [
      { ...base, id: "P22_TYPST_OK", code: "P01", status: "完成", stage: "完成", export_engine: "typst",
        export_report: { engine: "typst", formula_errors: 0, formula_errors_known: true, typst: { formula_fallbacks: 0 } } },
      { ...base, id: "P22_WV2_OK", code: "P02", status: "完成", stage: "完成", export_engine: "webview2",
        export_report: { engine: "webview2", formula_errors: 0, formula_errors_known: true } },
      { ...base, id: "P22_LEG_OK", code: "P03", status: "完成", stage: "完成", export_engine: "legacy",
        export_report: { engine: "legacy", formula_errors: 0, formula_errors_known: true } },
      { ...base, id: "P22_TYPST_RED", code: "P04", status: "完成", stage: "完成", export_engine: "typst",
        export_report: { engine: "typst", formula_errors: 2, formula_errors_known: true, typst: { formula_fallbacks: 0 } } },
      { ...base, id: "P22_WV2_RED", code: "P05", status: "完成", stage: "完成", export_engine: "webview2",
        export_report: { engine: "webview2", formula_errors: 2, formula_errors_known: true } },
      { ...base, id: "P22_LEG_RED", code: "P06", status: "完成", stage: "完成", export_engine: "legacy",
        export_report: { engine: "legacy", formula_errors: 1, formula_errors_known: true } },
      { ...base, id: "P22_TYPST_MIX", code: "P07", status: "完成", stage: "完成", export_engine: "typst",
        export_report: { engine: "typst", formula_errors: 5, formula_errors_known: true, typst: { formula_fallbacks: 3 } } },
      { ...base, id: "P22_TYPST_FBONLY", code: "P08", status: "完成", stage: "完成", export_engine: "typst",
        export_report: { engine: "typst", formula_errors: 3, formula_errors_known: true, typst: { formula_fallbacks: 3 } } },
      { ...base, id: "P22_WV2_UNK", code: "P09", status: "完成", stage: "完成", export_engine: "webview2",
        export_report: { engine: "webview2", formula_errors: 0, formula_errors_known: false } },
      { ...base, id: "P22_LEG_UNK", code: "P10", status: "完成", stage: "完成", export_engine: "legacy",
        export_report: { engine: "legacy", formula_errors: 0, formula_errors_known: false } },
      { ...base, id: "P22_TYPST_UNK", code: "P11", status: "完成", stage: "完成", export_engine: "typst",
        export_report: { engine: "typst", formula_errors: 0, formula_errors_known: false } },
      { ...base, id: "P22_OLD_NOREPORT", code: "P12", status: "完成", stage: "完成" },
      { ...base, id: "P22_FAIL", code: "P13", status: "失败", stage: "排版中", out_pdf: "", err: "排版失败测试",
        export_engine: "typst", export_report: { engine: "typst", formula_errors: 2, formula_errors_known: false } },
      { ...base, id: "P22_REFONLY", code: "P14", status: "完成", stage: "完成", export_engine: "typst",
        export_report: { engine: "typst", formula_errors: 0, formula_errors_known: true,
          scientific: { unresolved_references: 1 },
          diagnostics: [{ code: "unresolved_reference", severity: "warning", count: 1, summary: "1 处引用、0 处标签无法唯一匹配显式编号，未猜测编号" }] } },
      { ...base, id: "P22_SPARSE", code: "P15", status: "完成", stage: "完成", export_engine: "webview2",
        export_report: { engine: "webview2", formula_errors: 0, formula_errors_known: true,
          diagnostics: [{ code: "table_degraded", severity: "warning", count: 1, summary: "表格超预算已降级为稀疏行保留" }] } },
      { ...base, id: "P22_LAND_INFO", code: "P16", status: "完成", stage: "完成", export_engine: "typst",
        export_report: { engine: "typst", formula_errors: 0, formula_errors_known: true,
          diagnostics: [{ code: "table_landscape", severity: "info", count: 1, summary: "1 张宽表已局部切换为横向宽页" }] } },
      ...["typst", "webview2", "legacy"].map((engine, i) => ({ ...base, id: "R4_" + engine, code: "R4" + i, status: "完成", stage: "完成", export_engine: engine,
        export_report: { engine, formula_errors: 0, formula_errors_known: true, diagnostics: [
          { code: "table_math_small", severity: "warning", count: 3, summary: "表内公式字号偏小，请复核可读性" },
          { code: "table_math_size_unknown", severity: "warning", count: 1, summary: "未能确认表内公式字号，请复核可读性" }] } })),
      { ...base, id: "P22_RAWHTML", code: "P17", status: "完成", stage: "完成", export_engine: "typst",
        export_report: { engine: "typst", formula_errors: 0, formula_errors_known: true,
          diagnostics: [{ code: "raw_html_omitted", severity: "warning", count: 1, summary: "原始 HTML 安全过滤 1 处，请核对正文完整性" }] } },
    ];
    MOCK_TASKS.splice(0, MOCK_TASKS.length, ...p22Tasks);
    renderQueue();
  });
  await until(() => p.locator("#task-P22_RAWHTML").count().then((n) => n === 1));
  const p22State = await p.evaluate(() => {
    const inspect = (id) => {
      const card = document.querySelector(`#task-${id}`);
      const chip = card?.querySelector(".status-chip");
      const warn = Array.from(card?.querySelectorAll(".warn-note") || []).map((el) => el.textContent || "").join(" | ");
      const fail = card?.querySelector(".fail-note")?.textContent || "";
      return {
        chipText: chip?.textContent || "",
        isOk: Boolean(chip?.classList.contains("ok")),
        isWarn: Boolean(chip?.classList.contains("warn")),
        isBad: Boolean(chip?.classList.contains("bad")),
        warn,
        fail,
      };
    };
    return {
      typstOk: inspect("P22_TYPST_OK"),
      wv2Ok: inspect("P22_WV2_OK"),
      legOk: inspect("P22_LEG_OK"),
      typstRed: inspect("P22_TYPST_RED"),
      wv2Red: inspect("P22_WV2_RED"),
      legRed: inspect("P22_LEG_RED"),
      typstMix: inspect("P22_TYPST_MIX"),
      typstFbOnly: inspect("P22_TYPST_FBONLY"),
      wv2Unk: inspect("P22_WV2_UNK"),
      legUnk: inspect("P22_LEG_UNK"),
      typstUnk: inspect("P22_TYPST_UNK"),
      oldNoRep: inspect("P22_OLD_NOREPORT"),
      failCard: inspect("P22_FAIL"),
      refOnly: inspect("P22_REFONLY"),
      sparse: inspect("P22_SPARSE"),
      landInfo: inspect("P22_LAND_INFO"),
      rawHtml: inspect("P22_RAWHTML"),
      sizes: ["typst", "webview2", "legacy"].map(engine => inspect("R4_" + engine)),
    };
  });
  ok("三引擎表内小字与测量未知叠加只标记内容风险", p22State.sizes.every(s =>
    s.isWarn && !s.isOk && s.chipText === "完成（含内容风险）" && s.warn.includes("3 处表内公式字号偏小") && s.warn.includes("1 处未能确认表内公式字号")), JSON.stringify(p22State.sizes));
  ok("三引擎 0 错误且统计已知均显示正常绿色完成且无告警",
    [p22State.typstOk, p22State.wv2Ok, p22State.legOk].every((s) => s.chipText === "完成" && s.isOk && s.warn === ""),
    JSON.stringify([p22State.typstOk, p22State.wv2Ok, p22State.legOk]));
  ok("三引擎普通红字公式错误不得显示绿色成功，须给橙色警示与数量",
    [p22State.typstRed, p22State.wv2Red, p22State.legRed].every((s) => !s.isOk && s.isWarn && s.chipText === "完成（有公式错误）" && s.warn.includes("公式显示错误提示")),
    JSON.stringify([p22State.typstRed, p22State.wv2Red, p22State.legRed]));
  ok("混合红字+保留源码把回退数按子集展示，不重复加总（5含3而非8）",
    !p22State.typstMix.isOk && p22State.typstMix.isWarn &&
    p22State.typstMix.warn.includes("5 条公式存在错误（其中 3 条未排版，已用红色保留源码）") &&
    !p22State.typstMix.warn.includes("8 条"),
    JSON.stringify(p22State.typstMix));
  ok("纯源码回退（3含3）非绿色并明确标注保留源码数",
    !p22State.typstFbOnly.isOk && p22State.typstFbOnly.isWarn &&
    p22State.typstFbOnly.warn.includes("3 条公式未排版，已用红色保留源码"),
    JSON.stringify(p22State.typstFbOnly));
  ok("三引擎统计未知不得显示绿色成功，须标明统计未知",
    [p22State.wv2Unk, p22State.legUnk, p22State.typstUnk].every((s) => !s.isOk && s.isWarn && s.chipText === "完成（统计未知）" && s.warn.includes("未能获取完整公式错误统计")),
    JSON.stringify([p22State.wv2Unk, p22State.legUnk, p22State.typstUnk]));
  ok("历史旧任务无 export_report 保持兼容不报错，失败任务显式红色失败且不混入完成告警",
    p22State.oldNoRep.chipText === "完成" && p22State.oldNoRep.warn === "" &&
    p22State.failCard.isBad && p22State.failCard.chipText === "失败" && p22State.failCard.warn === "" && p22State.failCard.fail.includes("排版失败测试"),
    JSON.stringify({ oldNoRep: p22State.oldNoRep, failCard: p22State.failCard }));
  ok("未解析引用/表格降级/原始HTML过滤须呈橙色含内容风险，正常局部横页(info)保持绿色完成",
    [p22State.refOnly, p22State.sparse, p22State.rawHtml].every((s) => !s.isOk && s.isWarn && s.chipText === "完成（含内容风险）" && s.warn !== "") &&
    p22State.landInfo.isOk && !p22State.landInfo.isWarn && p22State.landInfo.chipText === "完成" && p22State.landInfo.warn === "",
    JSON.stringify({ refOnly: p22State.refOnly, sparse: p22State.sparse, rawHtml: p22State.rawHtml, landInfo: p22State.landInfo }));

  ok("Typst 设置与手动重导交互回归无运行时错误", errors.length === 0, errors.join(" | "));
  await p.close();
}

// Real KaTeX + print styles: a tag is out of flow but must reserve a lane.
{
  const p = await browser.newPage({ viewport: { width: 850, height: 850 } });
  const renderRoot = new URL("../internal/render/", import.meta.url);
  const css = fs.readFileSync(new URL("render.go", renderRoot), "utf8").split("const css = \x60")[1].split("\x60")[0];
  const html = String.raw`<!doctype html><meta charset=utf-8>
    <link rel=stylesheet href="/assets/katex/katex.min.css"><style>${css}</style>
    <article class="content"><h2 id="wide-section">Results Section</h2><p id="wide-caption" class="lit-keep-next">Table 4. Dense formula comparison</p>
    <table><thead><tr><th>ID</th><th>Value</th><th>Marker</th></tr></thead>
    <tbody><tr><td>EE</td><td><span class="ktx-disp" data-tex="\begin{align}x&amp;=12\tag{12}\\y&amp;=34\tag{34}\end{align}"></span></td><td>RIGHT123</td></tr>
    <tr><td>FF</td><td colspan="2"><span class="ktx-disp" data-tex="x=2\tag{21}"></span></td></tr></tbody></table></article>
    <script src="/assets/katex/katex.min.js"></script><script src="/assets/katex/render.js"></script>`;
  await p.route("**/*", route => {
    const name = new URL(route.request().url()).pathname;
    if (name === "/") return route.fulfill({ contentType: "text/html; charset=utf-8", body: html });
    if (!/^\/assets\/katex\/(fonts\/)?[\w.-]+$/.test(name)) return route.abort();
    return route.fulfill({ body: fs.readFileSync(new URL(name.slice(1), renderRoot)),
      contentType: name.endsWith(".js") ? "application/javascript" : name.endsWith(".css") ? "text/css" : "font/woff2" });
  });
  await p.emulateMedia({ media: "print" });
  await p.goto("http://localhost/");
  await p.waitForFunction(() => window.__ktxDone && document.fonts.status === "loaded");
  const result = await p.evaluate(() => {
    const list = Array.from(document.querySelectorAll(".ktx-disp"));
    const measure = () => {
      prepareForPrint();
      return list.map(el => {
        const g = measureDisplayGeometry(el);
        return { ratio: parseFloat(getComputedStyle(el).fontSize) / parseFloat(getComputedStyle(el.closest("td")).fontSize),
          gap: g.tagLeft - g.bodyRight, over: formulaOverflowPx(el) };
      });
    };
    const first = measure(), second = measure(), report = collectRenderReport();
    list[0].style.fontSize = "6px";
    delete list[1].dataset.naturalFs;
    return { first, second, errors: report.errors, normal: report.tableMath, simulated: collectRenderReport().tableMath };
  });
  ok("多行编号和跨列短式保持自然字号、重复准备不累缩", result.errors.length === 0 &&
    result.first.length === 2 && result.first.every(x => x.ratio >= 0.95 && x.gap >= 7.9 && x.over <= 2) &&
    JSON.stringify(result.first) === JSON.stringify(result.second), JSON.stringify(result));
  ok("多行小字只计一次，丢失自然尺寸不当成零风险", result.normal.small === 0 && result.normal.unknown === 0 &&
    result.simulated.small === 1 && result.simulated.unknown === 1, JSON.stringify(result));
  const crowded = await p.evaluate(async () => {
    const table = document.querySelector("table");
    table.tBodies[0].deleteRow(1);
    const eq = document.createElement("span");
    eq.className = "ktx-disp";
    const line = Array(34).fill("x").join("+");
    eq.dataset.tex = "\\begin{align}z&=" + line + "\\tag{71}\\\\u&=" + line + "\\tag{72}\\end{align}";
    table.tBodies[0].rows[0].cells[1].replaceChildren(eq);
    prepareForPrint();
    await document.fonts.ready;
    const read = () => {
      prepareForPrint();
      const g = measureDisplayGeometry(eq);
      const marker = table.tBodies[0].rows[0].cells[2];
      const range = document.createRange();
      range.selectNodeContents(marker);
      return { lines: range.getClientRects().length, over: formulaOverflowPx(eq), gap: g.tagLeft - g.bodyRight,
        marker: range.getBoundingClientRect().left, edge: eq.getBoundingClientRect().right,
        tracks: table.querySelectorAll("colgroup[data-lit-fit]").length, report: collectRenderReport().tableMath,
        tableLandscape: collectRenderReport().tableLandscape, tableWidth: table.getBoundingClientRect().width,
        contentWidth: document.querySelector(".content").getBoundingClientRect().width,
        formulaSize: parseFloat(getComputedStyle(eq).fontSize),
        intro: Array.from(document.querySelectorAll(".lit-table-wide-intro"), el => [el.id, getComputedStyle(el).page]) };
    };
    const first = read(), second = read();
    const h2 = document.createElement("h2"); h2.id = "wide-uncaptioned-section"; h2.textContent = "Uncaptioned section";
    const h3 = document.createElement("h3"); h3.id = "wide-uncaptioned-subsection"; h3.textContent = "Uncaptioned subsection";
    const nextTable = table.cloneNode(true);
    nextTable.removeAttribute("id"); nextTable.removeAttribute("style"); nextTable.className = "";
    nextTable.querySelectorAll("colgroup").forEach(col => col.remove());
    nextTable.querySelectorAll(".ktx-disp").forEach(el => el.removeAttribute("style"));
    table.after(h2, h3, nextTable);
    prepareForPrint();
    const uncaptioned = { page: getComputedStyle(h2).page, intro: [h2, h3].map(el => el.classList.contains("lit-table-wide-intro") && getComputedStyle(el).page),
      tableLandscape: collectRenderReport().tableLandscape };
    const quote = document.createElement("blockquote"); quote.id = "wide-quote";
    const quoteHeading = document.createElement("h2"); quoteHeading.textContent = "Quoted table";
    const quoteCaption = document.createElement("p"); quoteCaption.className = "lit-keep-next"; quoteCaption.textContent = "Table 8. Quoted formula";
    const quoteTable = nextTable.cloneNode(true); quoteTable.removeAttribute("id"); quoteTable.removeAttribute("style"); quoteTable.className = "";
    quoteTable.querySelectorAll("colgroup").forEach(col => col.remove());
    quoteTable.querySelectorAll(".ktx-disp").forEach(el => el.removeAttribute("style"));
    quote.append(quoteHeading, quoteCaption, quoteTable); document.querySelector(".content").appendChild(quote);
    prepareForPrint();
    const quoted = { page: getComputedStyle(quoteHeading).page, background: getComputedStyle(quote).backgroundColor,
      landscape: collectRenderReport().tableLandscape };
    return { first, second, uncaptioned, quoted };
  });
  ok("超宽带编号公式保留相邻短标识，重复准备后仍为单行", crowded.first.lines === 1 &&
    crowded.first.marker > crowded.first.edge && crowded.first.gap >= 6 && crowded.first.over <= 2 && crowded.first.tracks === 1 &&
    crowded.first.report.small === 0 && crowded.first.tableLandscape === 1 &&
    crowded.first.tableWidth >= crowded.first.contentWidth + 200 && crowded.first.formulaSize >= 10 &&
    JSON.stringify(crowded.first.intro) === JSON.stringify([["wide-section", "lit-table-wide"], ["wide-caption", "lit-table-wide"]]) &&
    JSON.stringify(crowded.first) === JSON.stringify(crowded.second) && crowded.uncaptioned.page === "lit-table-wide" &&
    JSON.stringify(crowded.uncaptioned.intro) === JSON.stringify(["lit-table-wide", "lit-table-wide"]) && crowded.uncaptioned.tableLandscape === 2 &&
    crowded.quoted.page === "lit-table-wide" && crowded.quoted.background === "rgba(0, 0, 0, 0)" && crowded.quoted.landscape === 3, JSON.stringify(crowded));
  // 横页表格要相对正文栏左右对称地越出。用表格自身 em 推算负边距会随容器字号变化，
  // 引用块、列表里的表格因此偏出页边距，成品里边框或首列被裁。
  const alignment = await p.evaluate(() => {
    const clone = (src) => {
      const t = src.cloneNode(true);
      t.removeAttribute("id"); t.removeAttribute("style"); t.className = "";
      t.querySelectorAll("colgroup").forEach(col => col.remove());
      t.querySelectorAll(".ktx-disp").forEach(el => el.removeAttribute("style"));
      return t;
    };
    const item = document.createElement("li");
    item.append(clone(document.querySelector("#wide-quote table")));
    const list = document.createElement("ol"); list.append(item);
    document.querySelector(".content").appendChild(list);
    const clip = document.querySelector(".content").getBoundingClientRect();
    const read = () => Array.from(document.querySelectorAll("table.lit-table-wide-page"), t => {
      const r = t.getBoundingClientRect();
      return [Math.round(r.left - clip.left), Math.round(clip.right - r.right)];
    });
    prepareForPrint();
    const first = read();
    prepareForPrint();
    return { first, second: read(), landscape: collectRenderReport().tableLandscape };
  });
  ok("横页表格在顶层、引用块、列表内都相对正文栏对称越出，重复准备结果不变",
    alignment.landscape === 4 && alignment.first.length === 4 &&
    alignment.first.every(([left, right]) => left < 0 && right < 0 && Math.abs(left - right) <= 1) &&
    JSON.stringify(alignment.first) === JSON.stringify(alignment.second), JSON.stringify(alignment));
  await p.close();
}

// ============ [32] 术语表空表示例行恢复保护与折叠规则重命名保活 ============
console.log("\n[32] 术语表空表示例行恢复保护与折叠规则重命名保活");
{
  const p = await browser.newPage({ viewport: { width: 1040, height: 900 } });
  const errors = []; p.on("pageerror", e => errors.push(String(e)));
  await p.goto(PAGE_URL, { waitUntil: "load" });
  await until(() => p.evaluate(() => window.__settingsMock.ready));
  await p.click('.nav-item[data-view="settings"]');

  // 1) 空术语表在配置损坏并恢复后，示例行删除按钮与 #g-reset 仍保持 disabled
  await p.evaluate(async () => {
    MOCK_CFG.glossary = [];
    MOCK_CFG.glossary_rows = [];
    await loadSettings(); initSettingsBaseline();
    window.__settingsMock.corrupt = true;
    await checkConfigRecovery();
    window.__settingsMock.corrupt = false;
    await checkConfigRecovery();
  });
  const glossaryCheck = await p.evaluate(() => ({
    exampleDelDisabled: !!document.querySelector('[data-gexample="1"] .g-del')?.disabled,
    resetDisabled: !!document.getElementById("g-reset")?.disabled,
  }));
  ok("空术语表恢复后示例行删除按钮与重置按钮均保持禁用",
    glossaryCheck.exampleDelDisabled && glossaryCheck.resetDisabled, JSON.stringify(glossaryCheck));

  // 2) 折叠态下即使未展开正文（ruleOpen=-1），对隐藏预设重命名时收到 updateRuleView 仍自动展开并保留输入框
  await p.evaluate(async () => {
    settingsRecoveryBlocked = false;
    settingsReady = true;
    await loadSettings(); initSettingsBaseline();
    rulesExpanded = true;
    ruleOpen = -1;
    ruleEditing = false;
    renderRules();
    const targetIdx = CFG.rules.presets.length - 1;
    startRuleRename(targetIdx);
    rulesExpanded = false;
    const next = JSON.parse(JSON.stringify(CFG.rules));
    next.presets[0] = { ...next.presets[0], text: next.presets[0].text + " " };
    updateRuleView(next);
  });
  const renameCheck = await p.evaluate(() => ({
    expanded: rulesExpanded,
    hasInput: !!document.querySelector(".rule-card .prename"),
  }));
  ok("折叠态重命名隐藏预设收到外部更新时自动展开并保活重命名输入框",
    renameCheck.expanded && renameCheck.hasInput, JSON.stringify(renameCheck));
  ok("第 32 组前端回归无运行时错误", errors.length === 0, errors.join(" | "));
  await p.close();
}

// ============ [33] 双栏引文块拆分横页表格时仅中段横页引用块保留 lit-table-wide-quote ============
console.log("\n[33] 双栏引文块拆分后竖页前后引用块不带 lit-table-wide-quote");
{
  const p = await browser.newPage({ viewport: { width: 850, height: 850 } });
  const errors = []; p.on("pageerror", e => errors.push(String(e)));
  const renderRoot = new URL("../internal/render/", import.meta.url);
  const css = fs.readFileSync(new URL("render.go", renderRoot), "utf8").split("const css = \x60")[1].split("\x60")[0];
  const line = Array(30).fill("x").join("+");
  const html = String.raw`<!doctype html><meta charset=utf-8>
    <link rel=stylesheet href="/assets/katex/katex.min.css"><style>${css}
    .content{columns:2;column-gap:2.2em}</style>
    <article class="content">
      <blockquote id="split-quote">
        <p id="q-before">Leading quote context before wide table.</p>
        <p id="q-cap" class="lit-keep-next">Table 9. Narrow formula promoted inside blockquote</p>
        <table class="tbl-math"><thead><tr><th>ID</th><th>Formula</th><th>Note</th></tr></thead>
        <tbody><tr><td>R1</td><td><span class="ktx-disp" data-tex="\begin{align}z&amp;=${line}\tag{91}\end{align}"></span></td><td>OK</td></tr></tbody></table>
        <p id="q-after">Trailing quote context after wide table.</p>
      </blockquote>
    </article>
    <script src="/assets/katex/katex.min.js"></script><script src="/assets/katex/render.js"></script>`;
  await p.route("**/*", route => {
    const name = new URL(route.request().url()).pathname;
    if (name === "/") return route.fulfill({ contentType: "text/html; charset=utf-8", body: html });
    if (!/^\/assets\/katex\/(fonts\/)?[\w.-]+$/.test(name)) return route.abort();
    return route.fulfill({ body: fs.readFileSync(new URL(name.slice(1), renderRoot)),
      contentType: name.endsWith(".js") ? "application/javascript" : name.endsWith(".css") ? "text/css" : "font/woff2" });
  });
  await p.emulateMedia({ media: "print" });
  await p.goto("http://localhost/");
  await p.waitForFunction(() => window.__ktxDone && document.fonts.status === "loaded");
  const split = await p.evaluate(() => {
    prepareForPrint();
    prepareForPrint();
    const wideHost = document.querySelector(".lit-wide-host");
    const wideQuote = wideHost ? wideHost.querySelector("blockquote") : null;
    const beforeEl = document.getElementById("q-before");
    const afterEl = document.getElementById("q-after");
    const beforeQuote = beforeEl ? beforeEl.closest("blockquote") : null;
    const afterQuote = afterEl ? afterEl.closest("blockquote") : null;
    return {
      wideCount: document.querySelectorAll("blockquote.lit-table-wide-quote").length,
      wideInsideHost: !!(wideQuote && wideQuote.classList.contains("lit-table-wide-quote")),
      beforeHasWide: !!(beforeQuote && beforeQuote.classList.contains("lit-table-wide-quote")),
      afterHasWide: !!(afterQuote && afterQuote.classList.contains("lit-table-wide-quote")),
      beforeSameAsAfter: beforeQuote === afterQuote,
      tableLandscape: collectRenderReport().tableLandscape,
    };
  });
  ok("双栏 blockquote 拆分后仅横页中段带 lit-table-wide-quote，竖页前后块均洁净",
    split.wideCount === 1 && split.wideInsideHost && !split.beforeHasWide && !split.afterHasWide &&
    !split.beforeSameAsAfter && split.tableLandscape === 1, JSON.stringify(split));
  ok("第 33 组前端回归无运行时错误", errors.length === 0, errors.join(" | "));
  await p.close();
}

// ------------------------------------------------ 收尾
await browser.close();
server.close();
console.log(`\n════════ 通过 ${passed} · 失败 ${failed} ════════`);
process.exit(failed ? 1 : 0);
