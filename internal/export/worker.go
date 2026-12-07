package export

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"literature-translation/internal/render"
	"literature-translation/internal/repair"
)

const (
	EngineWebView2 = "webview2"
	EngineLegacy   = "legacy"
	workerFlag     = "--lit-export-worker"
	workerGate     = "LIT-EXPORT-GO-1"
)

// 未指定时默认使用 WebView2；其他路线必须明确选择，不静默回退。
func ResolveEngine(engine string) (string, error) {
	switch engine {
	case EngineTypst:
		return EngineTypst, nil
	case EngineLegacy:
		return EngineLegacy, nil
	case "", EngineWebView2:
		return EngineWebView2, nil
	default:
		return "", fmt.Errorf("未知PDF导出器 %q（支持 webview2、typst、legacy）", engine)
	}
}

type MarkdownOptions struct {
	Engine       string         `json:"engine"`
	Render       render.Options `json:"render"`
	UserFontsDir string         `json:"user_fonts_dir"`
	Typst        *TypstOptions  `json:"typst,omitempty"`
	// OnLog 仅在当前进程使用；级别通过工人事件传递，不序列化函数。
	OnLog func(level, message string) `json:"-"`
}

type ChunkReport struct {
	Index     int   `json:"index"`
	HTMLBytes int   `json:"html_bytes"`
	Formulas  int   `json:"formulas"`
	Images    int   `json:"images"`
	Oversize  bool  `json:"oversize"`
	ElapsedMS int64 `json:"elapsed_ms"`
	Pages     int   `json:"pages"`
	FirstPage int   `json:"first_page"`
	LastPage  int   `json:"last_page"`
}

type ExportReport struct {
	Engine             string        `json:"engine"`
	Chunks             []ChunkReport `json:"chunks,omitempty"`
	FormulaErrors      int           `json:"formula_errors"`
	FormulaErrorsKnown bool          `json:"formula_errors_known"`
	HTMLEqnCount       int           `json:"html_eqn_count,omitempty"`
	MMLEqnCount        int           `json:"mml_eqn_count,omitempty"`
	CleanupIncomplete  bool          `json:"cleanup_incomplete,omitempty"`
	Warnings           []string      `json:"warnings,omitempty"`
	ElapsedMS          int64         `json:"elapsed_ms"`
	Typst              *TypstReport  `json:"typst,omitempty"`
}

type htmlPrintStats struct {
	FormulaErrors int
	HTMLEqnCount  int
	MMLEqnCount   int
}

type workerRequest struct {
	Kind    string          `json:"kind"`
	Input   string          `json:"input"`
	WorkDir string          `json:"work_dir"`
	OutPDF  string          `json:"out_pdf"`
	Root    string          `json:"root"`
	Footer  bool            `json:"footer"`
	Options MarkdownOptions `json:"options"`
}

type workerEvent struct {
	Type      string        `json:"type"`
	PID       uint32        `json:"pid,omitempty"`
	Message   string        `json:"message,omitempty"`
	Level     string        `json:"level,omitempty"`
	Error     string        `json:"error,omitempty"`
	ErrorKind string        `json:"error_kind,omitempty"`
	Report    *ExportReport `json:"report,omitempty"`
}

var eventMu sync.Mutex

func emitWorkerEvent(event workerEvent) {
	eventMu.Lock()
	defer eventMu.Unlock()
	_ = json.NewEncoder(os.Stdout).Encode(event)
}

// HandleWorker must be called before GUI/queue/config startup in every executable
// and test host. No browser or expensive work is allowed before the parent's gate.
func HandleWorker(args []string) (bool, int) {
	if len(args) == 0 || args[0] != workerFlag {
		return false, 0
	}
	if len(args) != 2 {
		return true, 2
	}
	reader := bufio.NewReader(io.LimitReader(os.Stdin, 4096))
	gate, err := reader.ReadString('\n')
	if err != nil || strings.TrimSpace(gate) != workerGate {
		return true, 2
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// EOF also cancels if the parent dies before the Job handle has been closed.
	go func() { _, _ = reader.ReadString('\n'); cancel() }()
	var req workerRequest
	f, err := os.Open(args[1])
	if err == nil {
		dec := json.NewDecoder(io.LimitReader(f, 1<<20))
		dec.DisallowUnknownFields()
		err = dec.Decode(&req)
		_ = f.Close()
	}
	if err != nil {
		emitWorkerEvent(workerEvent{Type: "result", Error: err.Error()})
		return true, 1
	}
	req.Options.OnLog = func(level, message string) {
		emitWorkerEvent(workerEvent{Type: "log", Level: level, Message: message})
	}
	logf := func(s string) {
		level := "info"
		if strings.HasPrefix(s, "警告：") {
			level = "warn"
		}
		req.Options.OnLog(level, s)
	}
	report, err := executeWorker(ctx, req, logf)
	event := workerEvent{Type: "result", Report: &report}
	if err != nil {
		event.Error = err.Error()
		var startup *browserStartupError
		switch {
		case errors.Is(err, ErrCleanup):
			event.ErrorKind = "cleanup"
		case errors.As(err, &startup):
			event.ErrorKind = "startup"
		}
	}
	emitWorkerEvent(event)
	if err != nil {
		return true, 1
	}
	return true, 0
}

// PrintMarkdown keeps parsing, browser rendering, merging and numbering outside
// the GUI process. Only a fully finished staging PDF is returned to its publisher.
func PrintMarkdown(ctx context.Context, mdPath, workDir, outPDF string, opts MarkdownOptions, logf func(string)) (ExportReport, error) {
	engine, err := ResolveEngine(opts.Engine)
	if err != nil {
		return ExportReport{}, err
	}
	opts.Engine = engine
	if engine == EngineTypst && opts.Render.TwoColumn {
		return ExportReport{
				Engine: engine,
				Typst:  &TypstReport{ErrorCategory: "entry_rejected", AllowManualRetry: false},
			}, &TypstError{
				Category:         "entry_rejected",
				Message:          "自研排版引擎暂不支持双栏排版（已拒绝 two_column=true）",
				AllowManualRetry: false,
			}
	}
	return runOwnedWorker(ctx, workerRequest{Kind: "markdown", Input: mdPath, WorkDir: workDir, OutPDF: outPDF, Options: opts}, logf)
}

func PrintHTML(ctx context.Context, workDir, html, outPDF, fontsDir, engine string, footer bool, logf func(string)) (ExportReport, error) {
	engine, err := ResolveEngine(engine)
	if err != nil {
		return ExportReport{}, err
	}
	if engine == EngineTypst {
		return ExportReport{
				Engine: engine,
				Typst:  &TypstReport{ErrorCategory: "entry_rejected", AllowManualRetry: false},
			}, &TypstError{
				Category:         "entry_rejected",
				Message:          "自研导出器仅支持 Markdown 导出，已拒绝 HTML 入口",
				AllowManualRetry: false,
			}
	}
	return runHTMLWorker(ctx, html, workerRequest{Kind: "html", WorkDir: workDir, OutPDF: outPDF, Footer: footer, Options: MarkdownOptions{Engine: engine, UserFontsDir: fontsDir}}, logf)
}

func executeWorker(ctx context.Context, req workerRequest, logf func(string)) (ExportReport, error) {
	start := time.Now()
	report := ExportReport{Engine: req.Options.Engine}
	if logf == nil {
		logf = func(string) {}
	}
	warn := func(s string) {
		report.Warnings = appendUnique(report.Warnings, s)
		if req.Options.OnLog != nil {
			req.Options.OnLog("warn", s)
		} else {
			logf(s)
		}
	}
	if _, err := ResolveEngine(req.Options.Engine); err != nil {
		return report, err
	}
	rejectInput := func(category string, err error) (ExportReport, error) {
		if req.Options.Engine == EngineTypst {
			report.Typst = &TypstReport{ErrorCategory: category, AllowManualRetry: false}
			return report, &TypstError{Category: category, Message: err.Error(), AllowManualRetry: false, Cause: err}
		}
		return report, err
	}
	if req.Kind == "html" && req.Options.Engine == EngineTypst {
		report.Typst = &TypstReport{ErrorCategory: "entry_rejected", AllowManualRetry: false}
		return report, &TypstError{
			Category:         "entry_rejected",
			Message:          "自研导出器仅支持 Markdown 导出，已拒绝 HTML 入口",
			AllowManualRetry: false,
		}
	}
	if !filepath.IsAbs(req.Root) || !filepath.IsAbs(req.Input) || !filepath.IsAbs(req.OutPDF) || !filepath.IsAbs(req.WorkDir) {
		return rejectInput("entry_rejected", errors.New("导出工人只接受绝对路径"))
	}
	st, err := os.Stat(req.Input)
	if err != nil {
		return rejectInput("missing_input", err)
	}
	if !st.Mode().IsRegular() {
		return rejectInput("missing_input", errors.New("导出输入不是普通文件或超过32 MiB安全上限"))
	}
	if st.Size() > 32<<20 {
		return rejectInput("entry_rejected", errors.New("导出输入不是普通文件或超过32 MiB安全上限"))
	}
	if req.Kind == "html" {
		data, err := os.ReadFile(req.Input)
		if err != nil {
			return report, err
		}
		var ps htmlPrintStats
		if req.Options.Engine == EngineWebView2 {
			ps, err = printWebView2(ctx, req, string(data), warn)
		} else {
			ps, err = printPDFLegacy(ctx, req.WorkDir, string(data), req.OutPDF, req.Options.UserFontsDir, req.Footer, req.Root, warn)
		}
		report.FormulaErrors = ps.FormulaErrors
		report.HTMLEqnCount = ps.HTMLEqnCount
		report.MMLEqnCount = ps.MMLEqnCount
		report.FormulaErrorsKnown = err == nil
		report.ElapsedMS = time.Since(start).Milliseconds()
		return report, err
	}
	if req.Kind != "markdown" {
		return rejectInput("entry_rejected", fmt.Errorf("无效导出工人类型 %q", req.Kind))
	}
	if req.Options.Engine == EngineTypst {
		return runTypstMarkdownWorker(ctx, req, &report, warn, logf)
	}
	data, err := os.ReadFile(req.Input)
	if err != nil {
		return report, err
	}
	if err := ctx.Err(); err != nil {
		return report, err
	}
	prepStart := time.Now()
	md, repairs := repair.NormalizeStructure(string(data))
	normMS := time.Since(prepStart).Milliseconds()
	if repairs.Tables+repairs.Syms+repairs.SupSub > 0 {
		logf(fmt.Sprintf("排版前结构还原：表格 %d，公式 %d，上下标 %d", repairs.Tables, repairs.Syms, repairs.SupSub))
	}
	planStart := time.Now()
	plan, err := render.BuildPrintPlan(ctx, md, req.Options.Render, render.DefaultPrintLimits())
	planMS := time.Since(planStart).Milliseconds()
	if err != nil {
		logf(fmt.Sprintf("排版预处理%s：结构还原 %d ms，分段规划 %d ms（%v）", phaseStatusLabel(err), normMS, planMS, err))
		return report, err
	}
	logf(fmt.Sprintf("排版预处理完成：结构还原 %d ms，分段规划 %d ms（共 %d 段）", normMS, planMS, len(plan.Parts)))
	if plan.Stats.RawHTMLOmitted > 0 {
		warn(fmt.Sprintf("原始HTML安全过滤 %d 处", plan.Stats.RawHTMLOmitted))
	}
	if plan.Stats.Affected > 0 {
		warn(fmt.Sprintf("公式窄清洗：受影响公式 %d 处", plan.Stats.Affected))
	}
	for _, s := range plan.Warnings {
		warn(s)
	}
	logf(fmt.Sprintf("%s 导出：%d 段，完整内容块安全分段（目标128 KiB正文HTML）", req.Options.Engine, len(plan.Parts)))
	if req.Options.Render.TOC && len(plan.Parts) > 1 {
		warn("分段目录保留条目；本版不保证跨段点击跳转")
	}
	report.FormulaErrorsKnown = true
	parts := make([]string, 0, len(plan.Parts))
	totalPages := 0
	htmlEqnOffset, mmlEqnOffset := 0, 0
	for i, part := range plan.Parts {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		logf(fmt.Sprintf("打印第 %d/%d 段：%d B，公式 %d，图片 %d", i+1, len(plan.Parts), part.BodyBytes, part.Formulas, part.Images))
		partPDF := filepath.Join(req.Root, fmt.Sprintf("part-%03d.pdf", i+1))
		partHTML := part.HTML
		if i > 0 && (htmlEqnOffset > 0 || mmlEqnOffset > 0) {
			partHTML = render.InjectEqnCounterReset(partHTML, htmlEqnOffset, mmlEqnOffset)
		}
		t0 := time.Now()
		// 整本链上限为 1800 秒，但单段打印仍受 180 秒（htmlWorkerBudget）与内部 90 秒就绪等待约束，取较早到期者。
		partCtx, cancel := context.WithTimeout(ctx, htmlWorkerBudget)
		child, err := runHTMLWorker(partCtx, partHTML, workerRequest{
			Kind: "html", WorkDir: req.WorkDir, OutPDF: partPDF, Footer: len(plan.Parts) == 1,
			Options: MarkdownOptions{Engine: req.Options.Engine, UserFontsDir: req.Options.UserFontsDir, OnLog: req.Options.OnLog},
		}, logf)
		cancel()
		if err != nil {
			return report, fmt.Errorf("第 %d/%d 段失败: %w", i+1, len(plan.Parts), err)
		}
		htmlEqnOffset += child.HTMLEqnCount
		mmlEqnOffset += child.MMLEqnCount
		pages, err := api.PageCountFile(ctx, partPDF)
		if err != nil || pages < 1 {
			return report, fmt.Errorf("第%d段页数核验失败：%v", i+1, err)
		}
		mergeFormulaStats(&report, child)
		for _, s := range child.Warnings {
			report.Warnings = appendUnique(report.Warnings, s)
		}
		report.CleanupIncomplete = report.CleanupIncomplete || child.CleanupIncomplete
		report.Chunks = append(report.Chunks, ChunkReport{Index: i + 1, HTMLBytes: part.BodyBytes, Formulas: part.Formulas, Images: part.Images, Oversize: part.Oversize, ElapsedMS: time.Since(t0).Milliseconds(), Pages: pages, FirstPage: totalPages + 1, LastPage: totalPages + pages})
		logf(fmt.Sprintf("分段页码映射：第%d段 -> %d-%d页（%d页）", i+1, totalPages+1, totalPages+pages, pages))
		totalPages += pages
		parts = append(parts, partPDF)
	}
	if err := ctx.Err(); err != nil {
		return report, err
	}
	if len(parts) == 1 {
		copyStart := time.Now()
		err = copyNewPDF(parts[0], req.OutPDF)
		logPhaseOutcome(logf, "单段成品写入", err, time.Since(copyStart))
	} else {
		logf("各段打印工人已退出，开始合并并补连续总页码…")
		conf := model.NewStatelessConfiguration()
		merged := filepath.Join(req.Root, "merged-no-footer.pdf")
		mergeStart := time.Now()
		err = api.MergeCreateFile(ctx, parts, merged, false, conf)
		logPhaseOutcome(logf, "合并PDF", err, time.Since(mergeStart))
		if err == nil {
			watermarkStart := time.Now()
			err = api.AddTextWatermarksFile(ctx, merged, req.OutPDF, nil, true, "%p / %P", "font:Helvetica,points:8,position:bc,offset:0 16,scale:1 abs,rotation:0,opacity:1", conf)
			logPhaseOutcome(logf, "补连续总页码", err, time.Since(watermarkStart))
		}
	}
	if err != nil {
		return report, fmt.Errorf("合并／补页码失败: %w", err)
	}
	if pages, err := api.PageCountFile(ctx, req.OutPDF); err != nil || pages != totalPages {
		return report, fmt.Errorf("成品页数与分段总数不符：%d / %d（%v）", pages, totalPages, err)
	}
	report.ElapsedMS = time.Since(start).Milliseconds()
	return report, ctx.Err()
}

func phaseStatusLabel(err error) string {
	switch {
	case err == nil:
		return "完成"
	case errors.Is(err, context.Canceled):
		return "已取消"
	case errors.Is(err, context.DeadlineExceeded):
		return "已超时"
	default:
		return "失败"
	}
}

func logPhaseOutcome(logf func(string), stage string, err error, elapsed time.Duration) {
	if logf == nil {
		return
	}
	ms := elapsed.Milliseconds()
	if err == nil {
		logf(fmt.Sprintf("%s完成：%d ms", stage, ms))
		return
	}
	logf(fmt.Sprintf("%s%s：耗时 %d ms（%v）", stage, phaseStatusLabel(err), ms, err))
}

func appendUnique(values []string, s string) []string {
	for _, value := range values {
		if value == s {
			return values
		}
	}
	return append(values, s)
}

func mergeFormulaStats(dst *ExportReport, child ExportReport) {
	if child.FormulaErrorsKnown && child.FormulaErrors >= 0 {
		dst.FormulaErrors += child.FormulaErrors
	} else {
		dst.FormulaErrorsKnown = false
	}
	dst.HTMLEqnCount += child.HTMLEqnCount
	dst.MMLEqnCount += child.MMLEqnCount
}

// 只有已明确分类的浏览器启动故障可重试；清理、内容和取消错误不重试。
type browserStartupError struct{ error }

func (e *browserStartupError) Unwrap() error { return e.error }

func retryBrowserStartup(ctx context.Context, delay time.Duration, attempt func(context.Context) (ExportReport, error), logf func(string)) (ExportReport, error) {
	for n := 1; ; n++ {
		if err := ctx.Err(); err != nil {
			return ExportReport{}, err
		}
		report, err := attempt(ctx) // 返回前必须已 Wait 且所属 Job 为空。
		var startup *browserStartupError
		if ctx.Err() != nil {
			return report, ctx.Err()
		}
		if err == nil || n >= 3 || report.CleanupIncomplete || errors.Is(err, ErrCleanup) || !errors.As(err, &startup) {
			return report, err
		}
		if logf != nil {
			logf(fmt.Sprintf("浏览器启动失败（第%d/3次）：%v；所属进程已退出，等待后重试", n, err))
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return report, ctx.Err()
		case <-timer.C:
		}
	}
}

func copyNewPDF(src, dst string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	return writeStagedPDF(dst, f)
}

var ErrCleanup = errors.New("导出进程回收异常，已阻止新的导出任务；请保存工作并重启软件")
