// Package pipeline 是Literature Translation 的核心编排层：
// 解析 → 拼写校准 → 翻译 → 排版导出的完整流程，供 CLI 与 GUI 共用。
// 调用方通过 Callbacks 注入日志与进度输出（CLI 打印到终端，GUI 推送事件）。
package pipeline

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"time"

	"literature-translation/internal/config"
	"literature-translation/internal/engine"
	"literature-translation/internal/export"
	"literature-translation/internal/fonts"
	"literature-translation/internal/mineru"
	"literature-translation/internal/pdftext"
	"literature-translation/internal/render"
	"literature-translation/internal/repair"
)

// LogFunc level: "info" | "warn" | "error" | "step"（step 表示阶段头）
type LogFunc func(level, msg string)

// ProgressFunc 翻译段进度。doneIdx/failedIdx 为已完成/失败段的 0 基编号
// （供前端逐段着色）；sweep 表示正处收尾补翻阶段；旧引擎事件不含时为零值。
type ProgressFunc func(done, total, failed int, doneIdx, failedIdx []int, sweep bool)

// ParseStateFunc MinerU 解析状态回调（pending/running/done…）。
type ParseStateFunc func(state string)

// StageFunc 阶段切换回调（解析中/校准/翻译中/排版中）。
type StageFunc func(stage string)

// Callbacks 调用方注入的输出通道。
type Callbacks struct {
	Log             LogFunc
	Progress        ProgressFunc
	ParseState      ParseStateFunc
	Stage           StageFunc
	CheckpointError func(error)
}

// stage 内部辅助：切阶段。
func (p *Pipeline) stage(name string) {
	if p.CB.Stage != nil {
		p.CB.Stage(name)
	}
}

// EffectiveExportOptions 记录某次导出实际生效的引擎、完整字体选择、目录、配色、单双栏与输入输出路径。
// 不包含任何 API Key 或 Token，可安全持久化在队列任务记录中供失败后「用 WebView2 重新导出」复用。
type EffectiveExportOptions struct {
	Engine               string `json:"engine"`
	FontPreset           string `json:"font_preset"`
	FontCSS              string `json:"font_css"`                 // WebView2 基础字体栈（Typst custom 时为 Times New Roman, SimSun, serif）
	UserFont             string `json:"user_font,omitempty"`      // 导入字体内部名
	UserFontFile         string `json:"user_font_file,omitempty"` // 导入字体物理文件名（身份核对依据）
	UserFontDisplay      string `json:"user_font_display,omitempty"`
	TOC                  bool   `json:"toc"`
	TypstFormulaFallback bool   `json:"typst_formula_fallback,omitempty"`
	TwoColumn            bool   `json:"two_column"` // 实际生效的单双栏状态（Typst 恒为 false）
	EnBg                 string `json:"enbg"`
	ZhBg                 string `json:"zhbg"`
	SourceMD             string `json:"source_md,omitempty"`
	SourceMDHash         string `json:"source_md_hash,omitempty"`
	RenderDir            string `json:"render_dir,omitempty"`
	OutPDF               string `json:"out_pdf,omitempty"`
	OutputDir            string `json:"output_dir,omitempty"`
	Title                string `json:"title,omitempty"`
}

// Pipeline 核心编排器。Cfg 为当前任务的独立快照，执行期间保持不变。
type Pipeline struct {
	Cfg       *config.Config
	CB        Callbacks
	fontsDir  string
	ownsFonts bool
	// OverrideExport 非空时强制沿用其记录的实际导出选项（仅用于「用 WebView2 重新导出」新任务），
	// 不再读取当前配置字体槽位或双栏设置。
	OverrideExport *EffectiveExportOptions
	// LastExportReport 与 LastExportOptions 在每次 export 尝试后回填（无论成功或失败），
	// 供上层任务卡片展示报告摘要及判定人工重导资格。
	LastExportReport  *export.ExportReport
	LastExportOptions *EffectiveExportOptions
	// CleanupIncomplete 标记本次导出的暂存目录清理是否出现异常（清理异常优先阻断重导）。
	CleanupIncomplete bool
	// TaskID 由 GUI 传入任务 ID；CLI 或无外部任务 ID 时由导出阶段自动生成不含路径信息的随机 ID。
	TaskID string

	// 单文件解析与批量解析（探针窗口/片）的测试注入钩子：nil 走真实
	// MinerU 客户端；测试注入假实现（直接产出结果目录，不打网络）。
	// parseBatch 为宽容模式（条目级失败不中止批次，逐条目回报），探针
	// 与片解析各自处理。真实实现必须是方法（调用时读**当前** p.Cfg）：
	// GUI 任务流的 taskPipeline() 会复制基础管线并替换 Cfg（基础管线
	// 创建时 Cfg 为 nil、由 PrepareTask 填充）——若用捕获 cfg 的闭包，
	// 任务里拿到的就是 nil，实机曾触发（invalid memory address）。
	// printMarkdownFn 为测试注入打印器以模拟打印过程中输入变化或写盘失败。
	printMarkdownFn func(context.Context, string, string, string, export.MarkdownOptions, func(string)) (export.ExportReport, error)
	parseOneFn      func(ctx context.Context, pdfPath, workDir string, onState func(string)) (*mineru.Result, error)
	parseBatchFn    func(ctx context.Context, pdfPaths []string, workDir string, onState func(idx int, state string)) ([]*mineru.Result, []error, error)
}

// New 创建进程内编排器；
// 保留 error 签名以兼容既有调用方。解析实现留空走 parseOne/parseBatch
// 默认方法（调用时读取 p.Cfg，兼容 taskPipeline 的配置替换模式）。
func New(cfg *config.Config, cb Callbacks) (*Pipeline, error) {
	return &Pipeline{Cfg: cfg, CB: cb}, nil
}

func (p *Pipeline) logf(format string, a ...any) {
	if p.CB.Log != nil {
		p.CB.Log("info", fmt.Sprintf(format, a...))
	}
}

func (p *Pipeline) warnf(format string, a ...any) {
	if p.CB.Log != nil {
		p.CB.Log("warn", fmt.Sprintf(format, a...))
	}
}

// parseOne 单文件解析默认实现（调用时读取当前 p.Cfg——任务流的管线
// 是 taskPipeline 复制并替换过 Cfg 的副本，方法接收者保证拿到正确快照）。
func (p *Pipeline) parseOne(ctx context.Context, pdfPath, workDir string, onState func(string)) (*mineru.Result, error) {
	if p.parseOneFn != nil { // 测试注入钩子
		return p.parseOneFn(ctx, pdfPath, workDir, onState)
	}
	return mineru.ParsePDF(ctx, p.Cfg.MinerU.Token, pdfPath, p.Cfg.MinerU.ModelVersion, workDir, onState)
}

// parseBatch 批量解析默认实现（宽容模式：条目级失败不中止批次）。
func (p *Pipeline) parseBatch(ctx context.Context, pdfPaths []string, workDir string, onState func(idx int, state string)) ([]*mineru.Result, []error, error) {
	if p.parseBatchFn != nil { // 测试注入钩子
		return p.parseBatchFn(ctx, pdfPaths, workDir, onState)
	}
	return mineru.ParseFilesBatch(ctx, p.Cfg.MinerU.Token, pdfPaths, p.Cfg.MinerU.ModelVersion, workDir, onState)
}

// SegmentFailure 最终翻译失败的段落（engine.SegmentFailure 的别名：
// 两域共用一份定义，省去逐字段转换）。
type SegmentFailure = engine.SegmentFailure

// Result 一次翻译/导出的产物信息。
type Result struct {
	OutPDF         string                  `json:"out_pdf"`
	ZHMD           string                  `json:"zh_md"`
	WorkDir        string                  `json:"work_dir"`
	Total          int                     `json:"total"`
	Done           int                     `json:"done"`
	KeptReferences int                     `json:"kept_references"`
	Failed         []SegmentFailure        `json:"failed"`
	Warnings       []string                `json:"warnings"`
	ExportReport   *export.ExportReport    `json:"export_report,omitempty"`
	ExportOptions  *EffectiveExportOptions `json:"export_options,omitempty"`
}

// Check 预检：配置完整性、内置 Go 引擎及所选导出方式的运行依赖。
func (p *Pipeline) Check() error {
	for _, m := range p.Cfg.ValidateAndReport() {
		p.warnf("%s", m)
	}
	if err := engine.SelfCheck(); err != nil {
		return fmt.Errorf("引擎自检失败: %v", err)
	}
	p.logf("引擎: OK（内置 Go 引擎）")
	engineName, err := export.ResolveEngine(p.Cfg.Export.Engine)
	if err != nil {
		return err
	}
	switch engineName {
	case export.EngineTypst:
		topts := typstOptionsFromSelection(p.Cfg.FontFor(export.EngineTypst))
		uDir := p.fontsDir
		if uDir == "" {
			uDir, _ = fonts.Dir()
		}
		if err := export.CheckTypstAvailable(context.Background(), topts.FontPreset, topts.CustomFontFile, uDir); err != nil {
			return fmt.Errorf("自研引擎预检失败: %w", err)
		}
		p.logf("Typst 引擎: OK（预设 %s）", topts.FontPreset)
		p.logf("✓ 预检完成")
		return nil
	case export.EngineWebView2:
		v, err := export.WebView2Version()
		if err != nil {
			return fmt.Errorf("WebView2 Runtime不可用（不会自动下载）: %w", err)
		}
		p.logf("WebView2 Runtime: %s（打印接口将在导出工人中实测）", v)
		p.logf("✓ 预检完成")
		return nil
	default:
		browser, err := export.FindBrowser()
		if err != nil {
			return err
		}
		p.logf("Edge/Chrome: %s", browser)
		p.logf("✓ 预检完成")
		return nil
	}
}

// RunPDF 全流程：MinerU 解析 → 拼写校准 → 翻译 → 导出。
// plan 非 nil 时启用归档体系：过程文件留在 _process/mineru，四类产物分目录归档；
// plan 为 nil 时沿用旧平铺行为（工作目录在源文件旁，CLI 兼容）。
// 文字层足以判定为中文时，在发起解析请求前结束；文字不足时使用解析结果复检。
// （文本层为空的扫描件放行，由解析后流程自然处理）。
func (p *Pipeline) RunPDF(ctx context.Context, pdfPath, outDirOverride string, plan *ArchivePlan) (*Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("翻译已取消: %w", err)
	}
	cfg := p.Cfg
	pdfPath, _ = filepath.Abs(pdfPath)
	stem := strings.TrimSuffix(filepath.Base(pdfPath), filepath.Ext(pdfPath))
	input, err := snapshotInput(ctx, pdfPath, false)
	if err != nil {
		return nil, err
	}
	defer input.Close()

	var workDir, parseDir, outPDF, zhMD string
	if plan != nil {
		if plan.EnPDFPath != "" {
			if err := copyFileContext(ctx, input.Path, plan.EnPDFPath); err != nil {
				return nil, fmt.Errorf("归档原始 PDF 失败: %w", err)
			}
		}
		workDir = plan.MineruDir
		parseDir = plan.MineruDir
		outPDF = plan.ZhPDFPath
		zhMD = plan.ZhMDPath
	} else {
		workDir = filepath.Join(filepath.Dir(pdfPath), "literature_"+sanitize(stem))
		if outDirOverride != "" {
			workDir = outDirOverride
		}
		parseDir = filepath.Join(workDir, "parse")
		outPDF = filepath.Join(workDir, stem+"_zh.pdf")
		if outDirOverride == "" && cfg.Export.OutputDir != "" {
			outPDF = filepath.Join(cfg.Export.OutputDir, stem+"_zh.pdf")
		}
		zhMD = filepath.Join(parseDir, stem+"_zh.md")
	}

	// [0/4] 先检查本地文字层并抽样判定扫描件特征；正文信息不足时，改用解析后的 Markdown 判断。
	// 后续步骤复用已提取的文字与扫描判定结果，避免同一个 PDF 读取两遍。
	var srcText string
	var languageKnown bool
	var scannedPDF bool
	var scannedKnown bool
	if text, scanned, err := pdftext.ExtractTextForRepair(input.Path); err == nil {
		srcText = text
		scannedPDF = scanned
		scannedKnown = true
		var chinese bool
		chinese, languageKnown = PDFTextLanguage(text)
		if chinese {
			p.warnf("语言预检：中文 PDF，无需翻译流程")
			return nil, fmt.Errorf("检测到中文 PDF，无需翻译。")
		}
	}

	// [1/4] MinerU 解析（内部判定页数/体积：未超限单文件；超限分片接续）。
	// 解析复用守卫：归档英文 MD 与源文件、配置指纹、校准后内容哈希一致时
	// 直接续用——立即暂停接续、重试降级等场景不再重烧 MinerU 配额；与
	// resumableRun 的差异：不要求翻译已完成（暂停接续正是未完成场景）。
	p.stage("解析中")
	start := time.Now()
	var res *mineru.Result
	parseReused := false
	if p.reusableArchiveParse(plan) {
		parseReused = true
		p.logf("归档英文 MD 与源文件/配置一致，跳过 MinerU 解析直接续用")
		res = &mineru.Result{MDPath: plan.EnMDPath}
	} else {
		p.logf("MinerU 精准解析（%s 模式）…", cfg.MinerU.ModelVersion)
		if err := input.check(ctx); err != nil {
			return nil, err
		}
		res, err = p.parseForTask(ctx, input.Path, parseDir)
		if err != nil {
			return nil, err
		}
	}
	if err := input.check(ctx); err != nil {
		return nil, err
	}
	p.logf("解析完成，用时 %s：%s", time.Since(start).Round(time.Second), res.MDPath)
	if !languageKnown && FileIsChinese(res.MDPath) {
		return nil, fmt.Errorf("检测到中文扫描 PDF（解析后判定），无需翻译。")
	}

	// 校准会原地改写解析产物；先在结果目录留一份未校准底稿（full.raw.md），
	// 供重试排查与人工审计，避免原地校准覆盖原始解析产物。备份失败不拦路。
	// 解析复用时归档件已是校准后产物（哈希守卫保证），无需再备份/校准
	rawBackedUp := false
	backupRaw := func() {
		if rawBackedUp {
			return
		}
		if err := copyFileContext(ctx, res.MDPath, filepath.Join(filepath.Dir(res.MDPath), "full.raw.md")); err != nil {
			p.warnf("解析底稿备份失败（继续校准）：%v", err)
		}
		rawBackedUp = true
	}

	// [1.5/4] 校准（复用预检抽取的文本层；预检未取到时再抽一次）。
	// 符号修复与词级拼写校准是两个独立开关；无文本层（扫描件）或全关时
	// 仍执行无损结构还原（HTML 表格→管道表、<eq>→$…$），避免整表静默丢失；
	// 解析复用时归档件已是校准后产物，一并跳过（避免二次校准）
	if !parseReused {
		repairedFull := false
		if cfg.Repair.Spelling || cfg.Repair.Symbols {
			backupRaw()
			p.stage("拼写校准")
			if strings.TrimSpace(srcText) == "" {
				if text, scanned, err := pdftext.ExtractTextForRepair(input.Path); err == nil {
					srcText = text
					scannedPDF = scanned
					scannedKnown = true
				}
			}
			if strings.TrimSpace(srcText) == "" {
				p.warnf("文本抽取失败，跳过词级/符号校准，仅执行无损结构还原")
			} else {
				repairedFull = true
				spellingEnabled := cfg.Repair.Spelling
				if spellingEnabled {
					scanned := scannedPDF
					if !scannedKnown {
						var serr error
						scanned, serr = pdftext.IsScannedPDF(input.Path)
						scannedKnown = serr == nil
					}
					if scannedKnown && scanned {
						spellingEnabled = false
						p.warnf("检测到扫描件 PDF（内嵌 OCR 文本层噪声高），自动关闭词级拼写校准，仅保留结构还原与符号修复")
					}
				}
				st, err := repair.Apply(res.MDPath, srcText, repair.Options{
					Spelling: spellingEnabled,
					Symbols:  cfg.Repair.Symbols,
				})
				if reject := p.checkTableInput(st); reject != nil {
					return nil, reject
				}
				if err != nil {
					p.warnf("拼写校准失败（继续用未校准文本）：%v", err)
				} else {
					p.logf("拼写校准：修正 %d，合并 %d，拆分 %d，符号 %d，上下文 %d，表格 %d，算法块 %d，重音符 %d，控制码 %d，行间公式 %d，上下标 %d，数学区 %d",
						st.Fixed, st.Merged, st.Split, st.Syms, st.Ctx, st.Tables, st.AlgoBlocks, st.Accents, st.Ctrl, st.Display, st.SupSub, st.MathFix)
					p.warnUnanchoredControlChars(st.Details)
					p.warnReplacementChars(st.ReplacementChars)
					p.warnPUAChars(st.PUAChars)
				}
			}
		} else {
			p.logf("拼写校准与符号修复均已关闭，仅执行无损结构还原")
		}
		if !repairedFull {
			if rawMD, rerr := os.ReadFile(res.MDPath); rerr == nil {
				norm, nst := repair.NormalizeStructure(string(rawMD))
				if rejErr := p.checkTableInput(nst); rejErr != nil {
					return nil, rejErr
				}
				if norm != string(rawMD) {
					backupRaw()
					if werr := os.WriteFile(res.MDPath, []byte(norm), 0o644); werr != nil {
						p.warnf("结构还原写回失败：%v", werr)
					} else {
						p.logf("无损结构还原：表格 %d，算法块 %d，公式 %d，上下标 %d", nst.Tables, nst.AlgoBlocks, nst.Syms, nst.SupSub)
					}
				}
			}
		}
	}

	if err := input.check(ctx); err != nil {
		return nil, err
	}
	renderDir := filepath.Dir(zhMD)
	// 不变量：归档 02_en_md 与关联资源必须在调用翻译引擎前落盘。
	// 原因：reusableArchiveParse 通过比对 run.json 与 02_en_md 判断解析是否可复用，
	// 滞后归档会导致翻译中途暂停或失败后重开重新触发解析。
	translateSrc := res.MDPath
	if plan != nil {
		translateSrc = plan.EnMDPath
		if !parseReused {
			if err := copyFileContext(ctx, res.MDPath, plan.EnMDPath); err != nil {
				return nil, fmt.Errorf("归档英文 MD: %w", err)
			}
			if err := archiveResources(ctx, res.MDPath, plan.EnMDDir, plan.ZhMDDir); err != nil {
				return nil, err
			}
		} else if err := archiveResources(ctx, plan.EnMDPath, plan.ZhMDDir); err != nil {
			// 解析复用（如删掉 03_zh_md 强制重译）时须补齐 03_zh_md 下关联图片，防 finishRun 缺图报错
			return nil, err
		}
	}

	// [2/4] 翻译
	p.stage("翻译中")
	p.logf("翻译（%d 路并发）…", cfg.LLM.Concurrency)
	start = time.Now()
	tr, err := p.translate(ctx, input.Path, translateSrc, zhMD, plan)
	if err != nil {
		return nil, err
	}
	p.logf("翻译完成，用时 %s：%d/%d 段成功", time.Since(start).Round(time.Second), tr.Done, tr.Total)
	for _, f := range tr.Failed {
		p.warnf("第 %d 段需人工处理：%s", f.I+1, f.Reasons)
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := input.check(ctx); err != nil {
		return nil, err
	}
	if plan == nil {
		if err := archiveResources(ctx, res.MDPath, renderDir); err != nil {
			return nil, err
		}
	}
	if err := p.finishRun(ctx, pdfPath, translateSrc, zhMD, plan, tr); err != nil {
		return nil, err
	}
	useTwo, _ := p.resolveEffectiveTwoColumn(cfg, nil)
	finalPath, err := p.export(ctx, zhTarget{MDPath: zhMD, Dir: renderDir, Title: stem}, outPDF, cfg.Export.TOC, useTwo, input.check)
	if err != nil {
		return nil, err
	}
	// 任务成功：分片接续的中间产物（片 PDF/片结果/探针窗口）不再需要，
	// 清理以减半归档占用（保留合并结果目录）。失败路径不清理——重试的
	// 增量恢复依赖它们。
	cleanupSplitArtifacts(parseDir)
	archiveDir := workDir
	if plan != nil {
		archiveDir = plan.Dir
	}
	return &Result{
		OutPDF: finalPath, ZHMD: zhMD, WorkDir: archiveDir,
		Total: tr.Total, Done: tr.Done, KeptReferences: tr.KeptReferences,
		Failed: tr.Failed, Warnings: tr.Warnings,
		ExportReport: p.LastExportReport, ExportOptions: p.LastExportOptions,
	}, nil
}

// oversizeIssue 描述超出 MinerU 单文件限制的具体问题；空串表示未超限。
// 页数与体积都超时合并为一条消息，用户一次看到全部原因。
func oversizeIssue(pages int, size int64) string {
	var issues []string
	if pages > mineru.MaxPages {
		issues = append(issues, fmt.Sprintf("页数 %d 页超过单次 %d 页上限", pages, mineru.MaxPages))
	}
	if size > mineru.MaxBytes {
		issues = append(issues, fmt.Sprintf("体积 %d MB 超过单次 %d MB 上限", size>>20, mineru.MaxBytes>>20))
	}
	if len(issues) == 0 {
		return ""
	}
	return "PDF " + strings.Join(issues, "，") + "，请拆分后分批处理"
}

// fileSize 取文件字节数；读取失败返回 0（视为不超体积，不拦路）。
func fileSize(path string) int64 {
	st, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return st.Size()
}

// Recalibrate 对已解析的英文 MD 离线重跑校准（不烧 MinerU 配额）：
// 取原 PDF 文本层 → repair.Apply 原地改写（改写前备份 <名>.md.bak）。
// 供存量文档在新版校准规则下重新加工，也用于人工抽查修复明细。
// 显式的修复命令，默认跑全量（符号 + 词级），不受 repair 配置开关限制；PDF 判定为扫描件时关闭词级拼写校准。
func (p *Pipeline) Recalibrate(ctx context.Context, mdPath, pdfPath string) (*repair.Stats, error) {
	srcText, scanned, err := pdftext.ExtractTextForRepair(pdfPath)
	if err != nil {
		return nil, fmt.Errorf("文本抽取失败: %w", err)
	}
	if strings.TrimSpace(srcText) == "" {
		return nil, fmt.Errorf("PDF 文本层为空（扫描件无法校准）")
	}
	// 备份只保留首次：二次运行若覆盖 .bak，第一次的原件就丢了
	bakPath := mdPath + ".bak"
	if _, err := os.Stat(bakPath); os.IsNotExist(err) {
		if bak, err := os.ReadFile(mdPath); err == nil {
			if err := os.WriteFile(bakPath, bak, 0o644); err != nil {
				p.warnf("备份失败（继续校准，无备份）：%v", err)
			}
		}
	}
	spellingEnabled := true
	if scanned {
		spellingEnabled = false
		p.warnf("检测到扫描件 PDF（内嵌 OCR 文本层噪声高），自动关闭词级拼写校准，仅保留结构还原与符号修复")
	}
	st, err := repair.Apply(mdPath, srcText, repair.Options{Spelling: spellingEnabled, Symbols: true})
	if reject := p.checkTableInput(st); reject != nil {
		return nil, reject
	}
	if err != nil {
		return nil, err
	}
	p.warnUnanchoredControlChars(st.Details)
	p.warnReplacementChars(st.ReplacementChars)
	p.warnPUAChars(st.PUAChars)
	return &st, nil
}

// warnReplacementChars 在解析文本残留 U+FFFD 替换符时输出非阻断来源校准提示。
func (p *Pipeline) warnReplacementChars(n int) {
	if p == nil || n <= 0 {
		return
	}
	p.warnf("来源校准提示：解析文本包含 %d 处 U+FFFD 替换符（源 PDF 字体编码或上游 OCR 字符缺失），无法自动还原，请对照原 PDF 核对对应上下文", n)
}

// warnPUAChars 在解析文本残留 Unicode 私用区字符时输出非阻断来源校准提示。
func (p *Pipeline) warnPUAChars(n int) {
	if p == nil || n <= 0 {
		return
	}
	p.warnf("来源校准提示：解析文本包含 %d 处 Unicode 私用区（PUA）字符（源 PDF 字体私有编码映射缺失），无法安全猜测原字符，请对照原 PDF 核对对应上下文", n)
}

var ctrlDetailCodeRe = regexp.MustCompile(`U\+[0-9A-F]{4}`)

func (p *Pipeline) warnUnanchoredControlChars(details []string) {
	if p == nil || len(details) == 0 {
		return
	}
	count := 0
	seen := map[string]bool{}
	var codes []string
	for _, d := range details {
		if !strings.Contains(d, "PDF 字符映射缺失") {
			continue
		}
		count++
		if m := ctrlDetailCodeRe.FindString(d); m != "" && !seen[m] {
			seen[m] = true
			if len(codes) < 5 {
				codes = append(codes, m)
			}
		}
	}
	if count > 0 {
		p.warnf("来源校准提示：已清除 %d 处无法唯一锚定的 PDF 控制符（%s），原位疑缺符号，请对照原 PDF 核对对应上下文",
			count, strings.Join(codes, "、"))
	}
}

// TranslateMD 翻译已有 MD（跳过解析；无原 PDF 时拼写校准自动跳过）。
// plan 非 nil 时启用归档体系（英文 md/图片拷入 02，zh md → 03，pdf → 04）。
func (p *Pipeline) TranslateMD(ctx context.Context, mdPath, outPDFOverride string, plan *ArchivePlan) (*Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("翻译已取消: %w", err)
	}
	cfg := p.Cfg
	mdPath, _ = filepath.Abs(mdPath)
	stem := strings.TrimSuffix(filepath.Base(mdPath), filepath.Ext(mdPath))
	input, err := snapshotInput(ctx, mdPath, true)
	if err != nil {
		return nil, err
	}
	defer input.Close()
	// 规整结果写入另一个文件：SourceHash 核对原始快照，InputHash 核对实际待译输入。
	translateInput := input.Path
	if rawMD, rerr := os.ReadFile(input.Path); rerr == nil {
		norm, nst := repair.NormalizeStructure(string(rawMD))
		if rejErr := p.checkTableInput(nst); rejErr != nil {
			return nil, rejErr
		}
		if norm != string(rawMD) {
			normPath := filepath.Join(input.dir, ".normalized-"+filepath.Base(input.Path))
			if werr := os.WriteFile(normPath, []byte(norm), 0o644); werr == nil {
				translateInput = normPath
			}
		}
	}

	var zhMD, outPDF, renderDir string
	if plan != nil {
		zhMD = plan.ZhMDPath
		outPDF = plan.ZhPDFPath
		renderDir = plan.ZhMDDir
		// 归档：英文原件拷入 02（连同其旁 images/），图片同时拷给 03 供相对链接
		if err := copyFileContext(ctx, translateInput, plan.EnMDPath); err != nil {
			return nil, fmt.Errorf("归档英文 MD 失败: %w", err)
		}
		if err := archiveResources(ctx, translateInput, plan.EnMDDir, plan.ZhMDDir); err != nil {
			return nil, err
		}
	} else {
		zhMD = strings.TrimSuffix(mdPath, filepath.Ext(mdPath)) + "_zh.md"
		outPDF = strings.TrimSuffix(mdPath, filepath.Ext(mdPath)) + "_zh.pdf"
		if outPDFOverride != "" {
			outPDF = outPDFOverride
		} else if cfg.Export.OutputDir != "" {
			outPDF = filepath.Join(cfg.Export.OutputDir, stem+"_zh.pdf")
		}
		renderDir = filepath.Dir(zhMD)
	}

	if err := input.check(ctx); err != nil {
		return nil, err
	}
	p.stage("翻译中")
	p.logf("翻译（%d 路并发，参考文献保留原文）…", cfg.LLM.Concurrency)
	start := time.Now()
	tr, err := p.translate(ctx, input.Path, translateInput, zhMD, plan)
	if err != nil {
		return nil, err
	}
	p.logf("翻译完成，用时 %s：%d/%d 段成功", time.Since(start).Round(time.Second), tr.Done, tr.Total)
	for _, f := range tr.Failed {
		p.warnf("第 %d 段需人工处理：%s", f.I+1, f.Reasons)
	}

	if err := input.check(ctx); err != nil {
		return nil, err
	}
	if err := p.finishRun(ctx, mdPath, translateInput, zhMD, plan, tr); err != nil {
		return nil, err
	}
	renderMD := zhMD
	renderRoot := renderDir
	if plan == nil {
		renderMD = filepath.Join(input.dir, filepath.Base(zhMD))
		renderRoot = input.dir
		if err := copyFileContext(ctx, zhMD, renderMD); err != nil {
			return nil, err
		}
	}
	useTwo, _ := p.resolveEffectiveTwoColumn(cfg, nil)
	finalPath, err := p.export(ctx, zhTarget{MDPath: renderMD, Dir: renderRoot, Title: stem}, outPDF,
		cfg.Export.TOC, useTwo, input.check)
	if err != nil {
		return nil, err
	}
	archiveDir := renderDir
	if plan != nil {
		archiveDir = plan.Dir
	}
	return &Result{
		OutPDF: finalPath, ZHMD: zhMD, WorkDir: archiveDir,
		Total: tr.Total, Done: tr.Done, KeptReferences: tr.KeptReferences,
		Failed: tr.Failed, Warnings: tr.Warnings,
		ExportReport: p.LastExportReport, ExportOptions: p.LastExportOptions,
	}, nil
}

// ExportMD 纯排版导出（不翻译）。toc/twoCol 传 nil 表示跟随配置；
// twoCol 非 nil 表示显式命令行覆盖（自研下显式 true 拒绝、显式 false 不报错）。
func (p *Pipeline) ExportMD(ctx context.Context, mdPath, outPDF string, toc, twoCol *bool) (string, error) {
	input, err := snapshotInput(ctx, mdPath, true)
	if err != nil {
		return "", err
	}
	defer input.Close()
	useTOC := p.Cfg.Export.TOC
	if toc != nil {
		useTOC = *toc
	}
	useTwo, err := p.resolveEffectiveTwoColumn(p.Cfg, twoCol)
	if err != nil {
		return "", err
	}
	exportInput := input.Path
	if rawMD, rerr := os.ReadFile(input.Path); rerr == nil {
		norm, nst := repair.NormalizeStructure(string(rawMD))
		if rejErr := p.checkTableInput(nst); rejErr != nil {
			return "", rejErr
		}
		if norm != string(rawMD) {
			normPath := filepath.Join(input.dir, ".normalized-"+filepath.Base(mdPath))
			if werr := os.WriteFile(normPath, []byte(norm), 0o644); werr == nil {
				exportInput = normPath
			}
		}
	}
	result, err := p.export(ctx, zhTarget{MDPath: exportInput, Dir: input.dir,
		Title: strings.TrimSuffix(filepath.Base(mdPath), filepath.Ext(mdPath))}, outPDF, useTOC, useTwo, input.check)
	if err != nil {
		return "", err
	}
	return result, nil
}

// ExportMDPlan 归档体系的仅排版导出（中文 MD → 04_zh_pdf/<原名>.pdf）。
// 将源 Markdown 和引用的图片复制到 03_zh_md，从归档目录读取资源。
// 不启动翻译引擎，按当前配置的导出方式打印 PDF。
func (p *Pipeline) ExportMDPlan(ctx context.Context, mdPath string, plan *ArchivePlan) (*Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	mdPath, _ = filepath.Abs(mdPath)
	base := filepath.Base(mdPath)
	stem := strings.TrimSuffix(base, filepath.Ext(mdPath))
	input, err := snapshotInput(ctx, mdPath, true)
	if err != nil {
		return nil, err
	}
	defer input.Close()
	exportInput := input.Path
	if rawMD, rerr := os.ReadFile(input.Path); rerr == nil {
		norm, nst := repair.NormalizeStructure(string(rawMD))
		if rejErr := p.checkTableInput(nst); rejErr != nil {
			return nil, rejErr
		}
		if norm != string(rawMD) {
			normPath := filepath.Join(input.dir, ".normalized-"+base)
			if werr := os.WriteFile(normPath, []byte(norm), 0o644); werr == nil {
				exportInput = normPath
			}
		}
	}

	archivedMD := filepath.Join(plan.ZhMDDir, base)
	if err := copyFileContext(ctx, exportInput, archivedMD); err != nil {
		return nil, fmt.Errorf("归档中文 MD 失败: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := archiveResources(ctx, exportInput, plan.ZhMDDir); err != nil {
		return nil, err
	}

	if err := input.check(ctx); err != nil {
		return nil, err
	}
	outPDF := filepath.Join(plan.ZhPDFDir, stem+".pdf")
	useTOC := p.Cfg.Export.TOC
	if p.OverrideExport != nil {
		useTOC = p.OverrideExport.TOC
	}
	useTwo, _ := p.resolveEffectiveTwoColumn(p.Cfg, nil)
	finalPath, err := p.export(ctx, zhTarget{MDPath: archivedMD, Dir: plan.ZhMDDir, Title: stem},
		outPDF, useTOC, useTwo, input.check)
	if err != nil {
		return nil, err
	}
	return &Result{
		OutPDF: finalPath, ZHMD: archivedMD, WorkDir: plan.Dir,
		ExportReport: p.LastExportReport, ExportOptions: p.LastExportOptions,
	}, nil
}

// ResumeExport 「翻译已完成、仅重试导出」的短路路径：上次失败于排版阶段
// 的任务重试时，若译文已归档、断点指纹与当前配置一致且无失败段，直接
// 排版导出归档译文，不再重烧 MinerU / LLM 配额。图片相对链接用归档目录
// 解析（03_zh_md/images 在翻译完成后即已同步）。
// 返回值三态：
//   - attempted=false：守卫未过（原因经 reason 返回并写日志），调用方回退全流程；
//   - (res, true, "", nil)：已短路导出成功；
//   - (nil, true, "", err)：短路导出本身失败（如公式排版或 PDF 打印导出异常），
//     自动回退全流程只会白烧配额，调用方应按任务失败处理；
//     用户可删除归档 03_zh_md 译文后重试来强制全流程。
//
// reason 仅供 attempted=false 时透出到任务卡片（用户可读的守卫未过原因）。
func (p *Pipeline) ResumeExport(ctx context.Context, plan *ArchivePlan) (*Result, bool, string, error) {
	m, checkErr := p.resumableRun(plan)
	if checkErr != nil {
		p.logf("不能复用已归档的译文：%v", checkErr)
		return nil, false, checkErr.Error(), nil
	}
	doneCount := m.Done
	p.logf("检测到上次翻译已完成（%d 段），跳过解析与翻译，直接排版导出", doneCount)
	title := strings.TrimSuffix(filepath.Base(plan.SourcePath), filepath.Ext(plan.SourcePath))
	useTOC := p.Cfg.Export.TOC
	if p.OverrideExport != nil {
		useTOC = p.OverrideExport.TOC
	}
	useTwo, _ := p.resolveEffectiveTwoColumn(p.Cfg, nil)
	finalPath, err := p.export(ctx, zhTarget{MDPath: plan.ZhMDPath, Dir: plan.ZhMDDir, Title: title},
		plan.ZhPDFPath, useTOC, useTwo, func(ctx context.Context) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			current, err := p.resumableRun(plan)
			if err != nil || !reflect.DeepEqual(current, m) {
				return fmt.Errorf("打印期间源文件、译文或归档记录发生变化，请重新运行")
			}
			return nil
		})
	if err != nil {
		return nil, true, "", fmt.Errorf("仅重试导出失败: %w（如需全流程重译，删除归档 03_zh_md 中的译文后重试）", err)
	}
	return &Result{
		OutPDF: finalPath, ZHMD: plan.ZhMDPath, WorkDir: plan.Dir,
		Total: m.Total, Done: doneCount, KeptReferences: m.References,
		ExportReport: p.LastExportReport, ExportOptions: p.LastExportOptions,
	}, true, "", nil
}

// resolveEffectiveTwoColumn 统一按实际导出引擎计算双栏开关：
//   - 若设置 OverrideExport，直接沿用原失败任务实际生效的单双栏状态（Typst 恒 false）；
//   - 若传入显式覆盖（CLI 旗标），在 Typst 下显式 true 拒绝、显式 false 允许且不告警；
//   - 否则统一调用 cfg.TwoColumnFor(engine)，Typst 下按单栏导出并在原配置为 true 时记提示日志。
func (p *Pipeline) resolveEffectiveTwoColumn(cfg *config.Config, explicit *bool) (bool, error) {
	if p.OverrideExport != nil {
		if p.OverrideExport.Engine == export.EngineTypst {
			return false, nil
		}
		return p.OverrideExport.TwoColumn, nil
	}
	eng := ""
	if cfg != nil {
		eng = cfg.Export.Engine
	}
	resolved, err := export.ResolveEngine(eng)
	if err != nil {
		return false, err
	}
	if explicit != nil {
		if resolved == export.EngineTypst && *explicit {
			return false, fmt.Errorf("自研（Typst）暂不支持双栏排版，请关闭 -twocolumn 或改用 webview2 引擎")
		}
		return *explicit, nil
	}
	useTwo, warnMsg := cfg.TwoColumnFor(resolved)
	if warnMsg != "" {
		p.warnf("%s", warnMsg)
	}
	return useTwo, nil
}

type translateOutcome struct {
	Total          int              `json:"total"`
	Done           int              `json:"done"`
	KeptReferences int              `json:"kept_references"`
	Failed         []SegmentFailure `json:"failed"`
	Warnings       []string         `json:"warnings"`
}

// translate 共用的翻译环节（RunPDF 与 TranslateMD 唯一的差异在输入输出路径）。
// 直接调用可取消的翻译引擎；进度事件经 OnEvent 转给回调。
// 引擎诊断日志（切段数、断点复用、校验未过原因、收尾补翻过程等）
// 沿用 warn 级诊断日志。
func (p *Pipeline) translate(ctx context.Context, sourcePath, mdPath, outPath string, plan *ArchivePlan) (*translateOutcome, error) {
	cfg := p.Cfg
	progressPath, err := p.beginRun(ctx, sourcePath, mdPath, outPath, plan)
	if err != nil {
		return nil, err
	}
	tr, err := engine.TranslateContext(ctx, engine.TranslateOptions{
		MDPath: mdPath, OutPath: outPath, ProgressPath: progressPath,
		Glossary: glossaryPairs(cfg), SystemRules: cfg.Rules.ActiveText(),
		Bilingual: cfg.Export.Bilingual, SkipReferences: cfg.Translate.SkipReferences,
		LLM: engine.LLMOptions{BaseURL: cfg.LLM.BaseURL, APIKey: cfg.LLM.APIKey, Model: cfg.LLM.Model, Concurrency: cfg.LLM.Concurrency},
		OnEvent: func(ev engine.Event) {
			if p.CB.Progress != nil {
				p.CB.Progress(ev.Done, ev.Total, ev.Failed, ev.DoneIdx, ev.FailedIdx, ev.Sweep)
			}
		},
		Logf:            func(format string, a ...any) { p.warnf(format, a...) },
		CheckpointError: p.CB.CheckpointError,
	})
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("翻译已取消: %w", ctx.Err())
		}
		return nil, err
	}
	for _, w := range tr.Warnings {
		p.warnf("成品校验警告：%s", w)
	}
	return &translateOutcome{
		Total: tr.Total, Done: tr.Done, KeptReferences: tr.KeptReferences,
		Failed: tr.Failed, Warnings: tr.Warnings,
	}, nil
}

// zhTarget 排版导出的输入。
type zhTarget struct {
	MDPath string // 译文 Markdown 路径
	Dir    string // 工作目录（图片相对路径的根）
	Title  string // 文档标题（无一级标题时的回退）
}

// export 在独立导出工人进程中完成排版导出（WebView2/兼容路线走 HTML 分段打印与合并，
// 自研路线走 Go AST → Typst 编译）；工人链受统一预算（HTML 180 秒、Markdown 1800 秒）
// 及任务取消约束，发布前复检输入。
func (p *Pipeline) export(ctx context.Context, t zhTarget, outPDF string, useTOC, useTwo bool, validate func(context.Context) error) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if _, err := resourceFiles(t.MDPath); err != nil {
		return "", err
	}
	p.stage("排版中")
	cfg := p.Cfg
	engineName, err := p.requestedEngine()
	if err != nil {
		return "", err
	}
	fontsDir := p.fontsDir
	if fontsDir == "" {
		fontsDir, _ = fonts.Dir()
	}
	if err := os.MkdirAll(filepath.Dir(outPDF), 0755); err != nil {
		return "", err
	}
	stagingDir, err := os.MkdirTemp(filepath.Dir(outPDF), ".lit-print-*")
	if err != nil {
		return "", err
	}
	stagingCleaned := false
	cleanupStaging := func() {
		if stagingCleaned {
			return
		}
		stagingCleaned = true
		if rmErr := os.RemoveAll(stagingDir); rmErr != nil {
			p.CleanupIncomplete = true
			p.warnf("本次PDF暂存目录未清理：%s（%v）", stagingDir, rmErr)
		}
	}
	defer cleanupStaging()
	staged := filepath.Join(stagingDir, "result.pdf")
	taskID := strings.TrimSpace(p.TaskID)
	if taskID == "" {
		taskID = export.NewTaskID()
	}
	var warnMu sync.Mutex
	seenWarnings := map[string]bool{}
	forward := func(level, message string) {
		if level == "warn" {
			warnMu.Lock()
			if seenWarnings[message] {
				warnMu.Unlock()
				return
			}
			seenWarnings[message] = true
			warnMu.Unlock()
			p.warnf("%s", message)
		} else if level == "error" {
			if p.CB.Log != nil {
				p.CB.Log("error", message)
			}
		} else {
			p.logf("%s", message)
		}
	}
	printer := p.printMarkdownFn
	if printer == nil {
		printer = export.PrintMarkdown
	}

	var (
		fullCSS string
		ufCSS   string
		enBg    string
		zhBg    string
		typOpts *export.TypstOptions
		effOpts EffectiveExportOptions
	)
	if p.OverrideExport != nil {
		ov := *p.OverrideExport
		enBg, zhBg = ov.EnBg, ov.ZhBg
		useTOC = ov.TOC
		useTwo = ov.TwoColumn
		if engineName == export.EngineTypst {
			useTwo = false
			topts := export.TypstOptions{
				FontPreset:     ov.FontPreset,
				CustomFontName: ov.UserFont,
				CustomFontFile: ov.UserFontFile,
			}
			typOpts = &topts
		}
		baseCSS := strings.TrimSpace(ov.FontCSS)
		if ov.UserFont != "" {
			if baseCSS != "" {
				fullCSS = fmt.Sprintf(`"%s", %s`, ov.UserFont, baseCSS)
			} else {
				fullCSS = fmt.Sprintf(`"%s", %s`, ov.UserFont, `"Times New Roman", "SimSun", serif`)
			}
			ufCSS = buildUserFontCSS(ov.UserFont, ov.UserFontFile)
		} else {
			fullCSS = baseCSS
		}
		effOpts = ov
		effOpts.Engine = engineName
		effOpts.TwoColumn = useTwo
		effOpts.SourceMD = t.MDPath
		effOpts.RenderDir = t.Dir
		effOpts.OutPDF = outPDF
		effOpts.Title = t.Title
	} else {
		// 统一从同一次 FontFor(engineName) 生成 WebView2 样式、@font-face 与 TypstOptions。
		sel := cfg.FontFor(engineName)
		enBg, zhBg = cfg.Export.EnBg, cfg.Export.ZhBg
		fullCSS = sel.FullCSSStack
		ufCSS = userFontCSSFor(sel)
		if engineName == export.EngineTypst {
			useTwo = false
			topts := typstOptionsFromSelection(sel)
			typOpts = &topts
		}
		effOpts = EffectiveExportOptions{
			Engine:     engineName,
			FontPreset: sel.Preset,
			FontCSS:    sel.CSSStack,
			UserFont:   sel.UserFont,
			TOC:        useTOC,
			TwoColumn:  useTwo,
			EnBg:       enBg,
			ZhBg:       zhBg,
			SourceMD:   t.MDPath,
			RenderDir:  t.Dir,
			OutPDF:     outPDF,
			OutputDir:  cfg.Export.OutputDir,
			Title:      t.Title,
		}
		if sel.UserFontInfo != nil {
			effOpts.UserFontFile = sel.UserFontInfo.FileName
			effOpts.UserFontDisplay = sel.UserFontInfo.DisplayName
		}
	}
	if typOpts != nil {
		typOpts.FormulaFallback = cfg.Export.TypstFormulaFallback
		if p.OverrideExport != nil {
			typOpts.FormulaFallback = p.OverrideExport.TypstFormulaFallback
		}
		effOpts.TypstFormulaFallback = typOpts.FormulaFallback
	} else {
		effOpts.TypstFormulaFallback = false
	}
	if h, herr := fileHash(t.MDPath); herr == nil {
		effOpts.SourceMDHash = h
	}
	effCopy := effOpts
	p.LastExportOptions = &effCopy

	report, err := printer(ctx, t.MDPath, t.Dir, staged, export.MarkdownOptions{
		Engine: engineName, TaskID: taskID, UserFontsDir: fontsDir, Typst: typOpts, OnLog: forward,
		SuppressFailureSummaryLog: true,
		Render:                    render.Options{Title: t.Title, FontCSS: fullCSS, UserFontCSS: ufCSS, EnBg: enBg, ZhBg: zhBg, TOC: useTOC, TwoColumn: useTwo},
	}, func(s string) { p.logf("%s", s) })
	// 暂存 PDF 状态严格以实际发布流程为准：仅当导出工人正常完成并交付暂存成品后才视为已产生，
	// 失败路径中未通过完印校验或已回收的半成品不记为 staged_pdf=true。
	stagedCreated := err == nil
	repCopy := report
	p.LastExportReport = &repCopy
	p.CleanupIncomplete = p.CleanupIncomplete || report.CleanupIncomplete
	for _, message := range report.Warnings {
		forward("warn", message)
	}
	recordFailure := func(failErr error, stageOverride, sourceOverride string, published bool) {
		cleanupStaging()
		if repCopy.Failure == nil {
			// 仅当本次失败错误自身为取消或超时时，才采集当前 ctx 的显式取消原因；
			// 非取消/非超时错误（如资源变更、磁盘失败、引擎失败）绝不被事后取消倒灌为 user_cancelled。
			reason, timedOut := export.CancelReasonNone, errors.Is(failErr, context.DeadlineExceeded)
			if errors.Is(failErr, context.Canceled) {
				reason, _, timedOut = export.CancelReasonFromContext(ctx)
				if reason == export.CancelReasonNone {
					reason = export.CancelReasonUnknown
				}
			} else if timedOut {
				reason = export.CancelReasonTimeout
			}
			repCopy.Failure = export.BuildFailureRecordWithCancel(engineName, taskID, failErr, repCopy, reason, timedOut, 1, 0, stagedCreated, published)
		} else {
			// 保留监督器在停机瞬间已锁定的权威 CancelReason / UserCancelled / TimedOut，绝不事后反推覆写。
			if strings.TrimSpace(repCopy.Failure.CancelReason) == "" {
				repCopy.Failure.CancelReason = export.CancelReasonNone
			}
			repCopy.Failure.UserCancelled = repCopy.Failure.CancelReason == export.CancelReasonUser
		}
		repCopy.Failure.TaskID = taskID
		if repCopy.Failure.Engine == "" || repCopy.Failure.Engine == "unknown" {
			repCopy.Failure.Engine = engineName
		}
		if stageOverride != "" {
			repCopy.Failure.Stage = stageOverride
		}
		if sourceOverride != "" {
			repCopy.Failure.ErrorSource = sourceOverride
		}
		repCopy.Failure.StagedPDF = stagedCreated
		repCopy.Failure.Published = published
		switch {
		case errors.Is(failErr, export.ErrCleanup):
			repCopy.Failure.Cleanup = "process_residual"
		case p.CleanupIncomplete:
			repCopy.Failure.Cleanup = "dir_warning"
		default:
			repCopy.Failure.Cleanup = "ok"
		}
		repCopy.CleanupIncomplete = p.CleanupIncomplete
		p.LastExportReport = &repCopy
		forward("error", repCopy.Failure.LogLine())
	}
	if err != nil {
		recordFailure(err, "", "", false)
		return "", err
	}
	if !report.FormulaErrorsKnown {
		if report.FormulaErrors > 0 {
			forward("warn", fmt.Sprintf("已检测到 %d 条公式显示错误提示，且导出器未返回完整公式错误统计，请检查原稿和成品", report.FormulaErrors))
		} else {
			forward("warn", "导出器未返回完整公式错误统计，请检查成品")
		}
	} else if report.FormulaErrors > 0 {
		if report.Typst != nil && report.Typst.FormulaFallbacks > 0 {
			fb := report.Typst.FormulaFallbacks
			if fb > report.FormulaErrors {
				fb = report.FormulaErrors
			}
			p.warnf("导出完成，但有%d条公式显示错误提示（其中%d条保留源码），请检查原稿和成品", report.FormulaErrors, fb)
		} else {
			p.warnf("导出完成，但有%d条公式显示错误提示，请检查原稿和成品", report.FormulaErrors)
		}
	}
	finalPath, err := publishPDF(ctx, staged, outPDF, validate)
	if err != nil {
		recordFailure(err, "publish", "Pipeline.Publish", false)
		return "", err
	}
	cleanupStaging()
	if p.CleanupIncomplete && p.LastExportReport != nil {
		cp := *p.LastExportReport
		cp.CleanupIncomplete = true
		p.LastExportReport = &cp
	}
	p.logf("✓ 成品：%s", finalPath)
	if finalPath != outPDF {
		p.warnf("原目标文件被占用，已另存为新文件")
	}
	return finalPath, nil
}

func glossaryPairs(cfg *config.Config) [][]string {
	pairs := make([][]string, 0, len(cfg.Glossary))
	for _, t := range cfg.Glossary {
		pairs = append(pairs, []string{t.En, t.Zh})
	}
	return pairs
}

func userFontCSSFor(sel config.FontSelection) string {
	if sel.UserFont == "" || sel.UserFontInfo == nil || sel.UserFontInfo.FileName == "" {
		return ""
	}
	return buildUserFontCSS(sel.UserFont, sel.UserFontInfo.FileName)
}

func buildUserFontCSS(internalName, fileName string) string {
	if internalName == "" || fileName == "" {
		return ""
	}
	safe := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9',
			r == '.', r == '-', r == '_':
			return r
		}
		return -1
	}, fileName)
	if safe == "" || (!strings.HasSuffix(strings.ToLower(safe), ".ttf") &&
		!strings.HasSuffix(strings.ToLower(safe), ".otf")) {
		return ""
	}
	return fmt.Sprintf(`@font-face{font-family:"%s";src:url("/userfonts/%s");}`,
		internalName, safe)
}

func typstOptionsFromSelection(sel config.FontSelection) export.TypstOptions {
	if sel.Preset == "heiti" {
		return export.TypstOptions{FontPreset: "heiti"}
	}
	if sel.Preset == "custom" && sel.UserFontInfo != nil {
		return export.TypstOptions{
			FontPreset:     "custom",
			CustomFontName: sel.UserFont,
			CustomFontFile: sel.UserFontInfo.FileName,
		}
	}
	return export.TypstOptions{FontPreset: "songti"}
}

func sanitize(name string) string {
	r := strings.NewReplacer(`\`, "_", "/", "_", ":", "_", "*", "_", "?", "_",
		`"`, "_", "<", "_", ">", "_", "|", "_", " ", "_")
	return r.Replace(name)
}

func (p *Pipeline) requestedEngine() (string, error) {
	var name string
	if p.Cfg != nil {
		name = p.Cfg.Export.Engine
	}
	if p.OverrideExport != nil && p.OverrideExport.Engine != "" {
		name = p.OverrideExport.Engine
	}
	return export.ResolveEngine(name)
}

func (p *Pipeline) checkTableInput(st repair.Stats) error {
	if len(st.RejectedTables) == 0 {
		return nil
	}
	// No worker ran. Do not inherit retry settings from a prior export, and
	// never let an invalid engine override mask the original content failure.
	engine, _ := p.requestedEngine()
	p.LastExportOptions = nil
	p.LastExportReport = &export.ExportReport{Engine: engine}
	if engine == export.EngineTypst {
		p.LastExportReport.Typst = &export.TypstReport{ErrorCategory: "entry_rejected"}
	}
	err := p.LastExportReport.CheckTableInput(st)
	taskID := strings.TrimSpace(p.TaskID)
	if taskID == "" {
		taskID = export.NewTaskID()
	}
	p.LastExportReport.Failure = export.BuildFailureRecordWithCancel(engine, taskID, err, *p.LastExportReport, export.CancelReasonNone, false, 1, 0, false, false)
	if p.CB.Log != nil {
		p.CB.Log("error", p.LastExportReport.Failure.LogLine())
	}
	return err
}
