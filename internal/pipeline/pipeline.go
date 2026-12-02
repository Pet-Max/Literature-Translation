// Package pipeline 是Literature Translation 的核心编排层：
// 解析 → 拼写校准 → 翻译 → 排版导出的完整流程，供 CLI 与 GUI 共用。
// 调用方通过 Callbacks 注入日志与进度输出（CLI 打印到终端，GUI 推送事件）。
package pipeline

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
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

// Pipeline 核心编排器。Cfg 为当前任务的独立快照，执行期间保持不变。
type Pipeline struct {
	Cfg       *config.Config
	CB        Callbacks
	fontsDir  string
	ownsFonts bool
	// 单文件解析与批量解析（探针窗口/片）的测试注入钩子：nil 走真实
	// MinerU 客户端；测试注入假实现（直接产出结果目录，不打网络）。
	// parseBatch 为宽容模式（条目级失败不中止批次，逐条目回报），探针
	// 与片解析各自处理。真实实现必须是方法（调用时读**当前** p.Cfg）：
	// GUI 任务流的 taskPipeline() 会复制基础管线并替换 Cfg（基础管线
	// 创建时 Cfg 为 nil、由 PrepareTask 填充）——若用捕获 cfg 的闭包，
	// 任务里拿到的就是 nil，实机曾触发（invalid memory address）。
	// 测试注入打印器以模拟打印过程中输入变化或写盘失败。
	printPDFFn   func(context.Context, string, string, string, string, func(string)) (string, error)
	parseOneFn   func(ctx context.Context, pdfPath, workDir string, onState func(string)) (*mineru.Result, error)
	parseBatchFn func(ctx context.Context, pdfPaths []string, workDir string, onState func(idx int, state string)) ([]*mineru.Result, []error, error)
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
	OutPDF         string           `json:"out_pdf"`
	ZHMD           string           `json:"zh_md"`
	WorkDir        string           `json:"work_dir"`
	Total          int              `json:"total"`
	Done           int              `json:"done"`
	KeptReferences int              `json:"kept_references"`
	Failed         []SegmentFailure `json:"failed"`
	Warnings       []string         `json:"warnings"`
}

// Check 预检：配置完整性 + 内置 Go 引擎自检 + Edge。
func (p *Pipeline) Check() error {
	for _, m := range p.Cfg.ValidateAndReport() {
		p.warnf("%s", m)
	}
	if err := engine.SelfCheck(); err != nil {
		return fmt.Errorf("引擎自检失败: %v", err)
	}
	p.logf("引擎: OK（内置 Go 引擎）")
	browser, err := export.FindBrowser()
	if err != nil {
		return err
	}
	p.logf("Edge/Chrome: %s", browser)
	p.logf("✓ 预检完成")
	return nil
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

	// [0/4] 先检查本地文字层；正文信息不足时，改用解析后的 Markdown 判断。
	// 后续步骤复用已提取的文字，避免同一个 PDF 读取两遍。
	var srcText string
	var languageKnown bool
	if text, err := pdftext.ExtractText(input.Path); err == nil {
		srcText = text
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
				if text, err := pdftext.ExtractText(input.Path); err == nil {
					srcText = text
				}
			}
			if strings.TrimSpace(srcText) == "" {
				p.warnf("文本抽取失败，跳过词级/符号校准，仅执行无损结构还原")
			} else {
				repairedFull = true
				st, err := repair.Apply(res.MDPath, srcText, repair.Options{
					Spelling: cfg.Repair.Spelling,
					Symbols:  cfg.Repair.Symbols,
				})
				if err != nil {
					p.warnf("拼写校准失败（继续用未校准文本）：%v", err)
				} else {
					p.logf("拼写校准：修正 %d，合并 %d，拆分 %d，符号 %d，上下文 %d，表格 %d，重音符 %d，控制码 %d，行间公式 %d，上下标 %d，数学区 %d",
						st.Fixed, st.Merged, st.Split, st.Syms, st.Ctx, st.Tables, st.Accents, st.Ctrl, st.Display, st.SupSub, st.MathFix)
				}
			}
		} else {
			p.logf("拼写校准与符号修复均已关闭，仅执行无损结构还原")
		}
		if !repairedFull {
			if rawMD, rerr := os.ReadFile(res.MDPath); rerr == nil {
				norm, nst := repair.NormalizeStructure(string(rawMD))
				if norm != string(rawMD) {
					backupRaw()
					if werr := os.WriteFile(res.MDPath, []byte(norm), 0o644); werr != nil {
						p.warnf("结构还原写回失败：%v", werr)
					} else {
						p.logf("无损结构还原：表格 %d，公式 %d，上下标 %d", nst.Tables, nst.Syms, nst.SupSub)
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
	finalPath, err := p.export(ctx, zhTarget{MDPath: zhMD, Dir: renderDir, Title: stem}, outPDF, cfg.Export.TOC, cfg.Export.TwoColumn, input.check)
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
// 显式的修复命令，始终跑全量（符号 + 词级），不受 repair 配置开关限制。
func (p *Pipeline) Recalibrate(ctx context.Context, mdPath, pdfPath string) (*repair.Stats, error) {
	srcText, err := pdftext.ExtractText(pdfPath)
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
	st, err := repair.Apply(mdPath, srcText, repair.Options{Spelling: true, Symbols: true})
	if err != nil {
		return nil, err
	}
	return &st, nil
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
		if norm, _ := repair.NormalizeStructure(string(rawMD)); norm != string(rawMD) {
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
	finalPath, err := p.export(ctx, zhTarget{MDPath: renderMD, Dir: renderRoot, Title: stem}, outPDF,
		cfg.Export.TOC, cfg.Export.TwoColumn, input.check)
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
	}, nil
}

// ExportMD 纯排版导出（不翻译）。toc/twoCol 传 nil 表示跟随配置。
func (p *Pipeline) ExportMD(ctx context.Context, mdPath, outPDF string, toc, twoCol *bool) (string, error) {
	input, err := snapshotInput(ctx, mdPath, true)
	if err != nil {
		return "", err
	}
	defer input.Close()
	useTOC, useTwo := p.Cfg.Export.TOC, p.Cfg.Export.TwoColumn
	if toc != nil {
		useTOC = *toc
	}
	if twoCol != nil {
		useTwo = *twoCol
	}
	result, err := p.export(ctx, zhTarget{MDPath: input.Path, Dir: input.dir,
		Title: strings.TrimSuffix(filepath.Base(mdPath), filepath.Ext(mdPath))}, outPDF, useTOC, useTwo, input.check)
	if err != nil {
		return "", err
	}
	return result, nil
}

// ExportMDPlan 归档体系的仅排版导出（中文 MD → 04_zh_pdf/<原名>.pdf）。
// 将源 Markdown 和引用的图片复制到 03_zh_md，从归档目录读取资源。
// 不启动翻译引擎，使用 Edge 或 Chrome 打印 PDF。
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
		if norm, _ := repair.NormalizeStructure(string(rawMD)); norm != string(rawMD) {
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
	finalPath, err := p.export(ctx, zhTarget{MDPath: archivedMD, Dir: plan.ZhMDDir, Title: stem},
		outPDF, p.Cfg.Export.TOC, p.Cfg.Export.TwoColumn, input.check)
	if err != nil {
		return nil, err
	}
	return &Result{OutPDF: finalPath, ZHMD: archivedMD, WorkDir: plan.Dir}, nil
}

// ResumeExport 「翻译已完成、仅重试导出」的短路路径：上次失败于排版阶段
// 的任务重试时，若译文已归档、断点指纹与当前配置一致且无失败段，直接
// 排版导出归档译文，不再重烧 MinerU / LLM 配额。图片相对链接用归档目录
// 解析（03_zh_md/images 在翻译完成后即已同步）。
// 返回值三态：
//   - attempted=false：守卫未过（原因经 reason 返回并写日志），调用方回退全流程；
//   - (res, true, "", nil)：已短路导出成功；
//   - (nil, true, "", err)：短路导出本身失败——多为确定性错误（KaTeX/Edge），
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
	finalPath, err := p.export(ctx, zhTarget{MDPath: plan.ZhMDPath, Dir: plan.ZhMDDir, Title: title},
		plan.ZhPDFPath, p.Cfg.Export.TOC, p.Cfg.Export.TwoColumn, func(ctx context.Context) error {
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
	}, true, "", nil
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

// export 排版渲染 + Edge 打印。渲染结果经 /__final 内存路由提供给无头
// 浏览器，不落盘、不污染用户的文档文件夹。预算 15 分钟 = 整本直出 6 分钟
// + 分段打印回退余量；超时派生自任务 ctx（此前用 Background，任务取消
// 拦不住导出）。
func (p *Pipeline) export(ctx context.Context, t zhTarget, outPDF string, useTOC, useTwo bool, validate func(context.Context) error) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if _, err := resourceFiles(t.MDPath); err != nil {
		return "", err
	}
	p.stage("排版中")
	cfg := p.Cfg
	mdBytes, err := os.ReadFile(t.MDPath)
	if err != nil {
		return "", fmt.Errorf("读取译文 Markdown 失败: %w", err)
	}
	if norm, nst := repair.NormalizeStructure(string(mdBytes)); norm != string(mdBytes) {
		mdBytes = []byte(norm)
		if nst.Tables+nst.Syms+nst.SupSub > 0 {
			p.logf("排版前结构还原：表格 %d，公式 %d，上下标 %d", nst.Tables, nst.Syms, nst.SupSub)
		}
	}
	htmlDoc, buildStats := render.BuildWithStats(string(mdBytes), render.Options{
		Title:       t.Title,
		FontCSS:     fontStack(cfg),
		UserFontCSS: userFontCSS(cfg),
		EnBg:        cfg.Export.EnBg,
		ZhBg:        cfg.Export.ZhBg,
		TOC:         useTOC,
		TwoColumn:   useTwo,
	})
	if buildStats.RawHTMLOmitted > 0 {
		p.warnf("排版检测到 %d 处原始 HTML 标签未能直接渲染（已安全过滤）", buildStats.RawHTMLOmitted)
	}
	// 透明性：清洗命中必须可观察。干净文档零命中不产生任何日志；
	// 干净书大量命中即说明管线自身（如合并缝合）出了损伤。
	// 两个口径：Affected=受影响公式数；命中次数=规则触发次数，一条
	// 公式可同时命中多条规则，故命中次数可能大于公式数。
	if buildStats.Affected > 0 {
		total := 0
		parts := make([]string, 0, len(buildStats.Fixes))
		for k, v := range buildStats.Fixes {
			total += v
			parts = append(parts, fmt.Sprintf("%s×%d", k, v))
		}
		sort.Strings(parts)
		p.warnf("公式修复 %d 处（规则命中 %d 次：%s）",
			buildStats.Affected, total, strings.Join(parts, "、"))
	}
	p.logf("排版渲染完成，Edge 打印 PDF …")
	// 导出总预算（整本直出 + 分段打印回退）；超时派生自任务 ctx，保证任务取消能及时中止导出。
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	fontsDir := p.fontsDir
	if fontsDir == "" {
		fontsDir, _ = fonts.Dir()
	}
	// 浏览器启动类故障在 printWithRetry 里自动重试；整本直出的打印规模
	// 类失败（生成崩溃/超时）转分段打印回退——超大文档分段渲染打印更稳定
	if err := os.MkdirAll(filepath.Dir(outPDF), 0o755); err != nil {
		return "", err
	}
	stagingDir, err := os.MkdirTemp(filepath.Dir(outPDF), ".lit-print-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stagingDir)
	stagedPDF := filepath.Join(stagingDir, "result.pdf")
	_, err = p.printWithRetry(ctx, t.Dir, htmlDoc, stagedPDF, fontsDir)
	if err != nil && export.IsPrintScaleErr(err) && ctx.Err() == nil && len(mdBytes) > chunkTargetBytes {
		chunks := splitMarkdownChunks(string(mdBytes), chunkTargetBytes, chunkMaxCount)
		if len(chunks) > 1 {
			p.warnf("整本打印未成功（%v）——改用分段打印合并", err)
			err = p.chunkedExport(ctx, chunks, t, stagedPDF, cfg, useTOC, useTwo, fontsDir, htmlDoc)
		}
	}
	if err != nil {
		return "", err
	}
	finalPath, err := publishPDF(ctx, stagedPDF, outPDF, validate)
	if err != nil {
		return "", err
	}
	p.logf("✓ 成品：%s", finalPath)
	if finalPath != outPDF {
		p.warnf("原目标文件被占用（可能正被阅读器打开），已另存为新文件")
	}
	return finalPath, nil
}

// isBrowserLaunchErr 识别无头浏览器启动阶段的瞬时故障：进程未及打印
// DevTools 端点就退出（chrome failed to start），或 20 秒内没等到端点
// （websocket url timeout reached）。错误文案与 chromedp 版本耦合，
// 升级其版本时需核对。
func isBrowserLaunchErr(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "chrome failed to start") ||
		strings.Contains(msg, "websocket url timeout reached")
}

func glossaryPairs(cfg *config.Config) [][]string {
	pairs := make([][]string, 0, len(cfg.Glossary))
	for _, t := range cfg.Glossary {
		pairs = append(pairs, []string{t.En, t.Zh})
	}
	return pairs
}

func fontStack(cfg *config.Config) string {
	base := cfg.Export.Font
	if strings.TrimSpace(base) == "" {
		base = config.Default().Export.Font
	}
	if cfg.Export.UserFont == "" {
		return base
	}
	if uf := cfg.FindUserFont(cfg.Export.UserFont); uf != nil {
		return fmt.Sprintf(`"%s", %s`, uf.InternalName, base)
	}
	return base
}

func userFontCSS(cfg *config.Config) string {
	if cfg.Export.UserFont == "" {
		return ""
	}
	uf := cfg.FindUserFont(cfg.Export.UserFont)
	if uf == nil || uf.FileName == "" {
		return ""
	}
	safe := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9',
			r == '.', r == '-', r == '_':
			return r
		}
		return -1
	}, uf.FileName)
	if safe == "" || (!strings.HasSuffix(strings.ToLower(safe), ".ttf") &&
		!strings.HasSuffix(strings.ToLower(safe), ".otf")) {
		return ""
	}
	return fmt.Sprintf(`@font-face{font-family:"%s";src:url("/userfonts/%s");}`,
		uf.InternalName, safe)
}

func sanitize(name string) string {
	r := strings.NewReplacer(`\`, "_", "/", "_", ":", "_", "*", "_", "?", "_",
		`"`, "_", "<", "_", ">", "_", "|", "_", " ", "_")
	return r.Replace(name)
}
