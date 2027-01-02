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

// MarkdownOptions 指定 Markdown/HTML 导出工人的引擎、渲染选项与日志回调配置。
type MarkdownOptions struct {
	Engine       string         `json:"engine"`
	TaskID       string         `json:"task_id,omitempty"`
	Render       render.Options `json:"render"`
	UserFontsDir string         `json:"user_fonts_dir"`
	Typst        *TypstOptions  `json:"typst,omitempty"`
	// OnLog 仅在当前进程使用；级别通过工人事件传递，不序列化函数。
	OnLog func(level, message string) `json:"-"`
	// SuppressFailureSummaryLog 由外层编排器（如 pipeline）或工人进程入口显式接管摘要输出时置 true；
	// 不序列化进 request.json，与旧版工人请求 DisallowUnknownFields() 保持 100% 兼容。
	SuppressFailureSummaryLog bool `json:"-"`
}

// ChunkReport 记录分段导出时单个 HTML 打印分片的字节规模、公式与页码区间统计。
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

// ContentDiagnostic 是跨引擎、跨分段及前后端一致的结构化内容完整性诊断。
// Severity 仅取 "blocking"（阻断交付）、"warning"（内容存在风险，不得显示无条件绿色完成）、"info"（信息性调整）。
type ContentDiagnostic struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	Count    int    `json:"count,omitempty"`
	Summary  string `json:"summary"`
}

// ExportReport 汇总一次 PDF 导出尝试的引擎信息、公式错误统计、内容诊断及结构化失败详情。
type ExportReport struct {
	Scientific         *render.ScientificAudit `json:"scientific,omitempty"`
	Engine             string                  `json:"engine"`
	Chunks             []ChunkReport           `json:"chunks,omitempty"`
	FormulaErrors      int                     `json:"formula_errors"`
	FormulaErrorsKnown bool                    `json:"formula_errors_known"`
	HTMLEqnCount       int                     `json:"html_eqn_count,omitempty"`
	MMLEqnCount        int                     `json:"mml_eqn_count,omitempty"`
	CleanupIncomplete  bool                    `json:"cleanup_incomplete,omitempty"`
	Diagnostics        []ContentDiagnostic     `json:"diagnostics,omitempty"`
	Warnings           []string                `json:"warnings,omitempty"`
	ElapsedMS          int64                   `json:"elapsed_ms"`
	Typst              *TypstReport            `json:"typst,omitempty"`
	Failure            *ExportFailureRecord    `json:"failure,omitempty"`
}

func diagnosticSeverityRank(sev string) int {
	switch strings.ToLower(strings.TrimSpace(sev)) {
	case "blocking":
		return 3
	case "warning":
		return 2
	case "info":
		return 1
	default:
		return 0
	}
}

func isKnownDiagnosticCode(code string) bool {
	switch code {
	case "webview2_gpu_exit_recovered",
		"table_landscape",
		"table_math_small",
		"table_math_size_unknown",
		"raw_html_omitted",
		"unresolved_reference",
		"duplicate_equation_number",
		"unhandled_scientific",
		"missing_glyphs",
		"typst_landscape_container_unsupported",
		"table_truncated",
		"figure_group_split",
		"table_degraded",
		"missing_asset",
		"layout_overflow",
		"layout_break_opportunities",
		"engine_failed":
		return true
	default:
		return false
	}
}

func rebuildKnownDiagnosticSummary(d *ContentDiagnostic) {
	switch d.Code {
	case "webview2_gpu_exit_recovered":
		if d.Count >= gpuExitWarnThreshold || diagnosticSeverityRank(d.Severity) >= 2 {
			d.Severity = "warning"
			d.Summary = fmt.Sprintf("WebView2 GPU 进程重复退出 %d 次，本次已恢复并完成打印，请复核成品", d.Count)
		} else {
			d.Severity = "info"
			d.Summary = fmt.Sprintf("WebView2 GPU 进程退出 %d 次，运行时已自动恢复，成品已通过完印校验", d.Count)
		}
	case "table_landscape":
		if strings.Contains(d.Summary, "宽表") {
			d.Summary = fmt.Sprintf("%d 张宽表已局部切换为横向宽页", d.Count)
		} else {
			d.Summary = fmt.Sprintf("%d 张表内公式过窄，已局部切换为横向宽页", d.Count)
		}
	case "table_math_small":
		if d.Summary == "" {
			d.Summary = "表内公式字号偏小，请复核可读性"
		}
	case "table_math_size_unknown":
		if d.Summary == "" {
			d.Summary = "未能确认表内公式字号，请复核可读性"
		}
	case "raw_html_omitted":
		d.Summary = fmt.Sprintf("原始 HTML 安全过滤 %d 处，请核对正文完整性", d.Count)
	case "duplicate_equation_number":
		d.Summary = fmt.Sprintf("检测到 %d 处显式公式编号重复，请核对原文 \\tag 编号唯一性", d.Count)
	case "unhandled_scientific":
		d.Summary = fmt.Sprintf("%d 条公式含未覆盖专业命令，未强行改写", d.Count)
	case "missing_glyphs":
		d.Summary = fmt.Sprintf("发现 %d 处字形缺失", d.Count)
	case "typst_landscape_container_unsupported":
		d.Summary = typstLandscapeContainerSummary
	case "layout_break_opportunities":
		d.Summary = fmt.Sprintf("%d 处无空白长串已补换行机会后重排导出", d.Count)
	}
}

// AddDiagnostic 向报告写入一条结构化诊断：已知诊断码按 Code 归并并提升至最高严重级别
// （blocking > warning > info）、累加计数，其中跨段计数型诊断按规则重建摘要，其余已知诊断保留主摘要；
// 未知诊断码仅在级别与摘要完全一致时合并，避免覆盖未知上下文。
func (r *ExportReport) AddDiagnostic(d ContentDiagnostic) {
	if r == nil || d.Code == "" {
		return
	}
	if d.Count <= 0 {
		d.Count = 1
	}
	known := isKnownDiagnosticCode(d.Code)
	for i := range r.Diagnostics {
		cur := &r.Diagnostics[i]
		if cur.Code != d.Code {
			continue
		}
		if !known && (cur.Severity != d.Severity || cur.Summary != d.Summary) {
			continue
		}
		cur.Count += d.Count
		if diagnosticSeverityRank(d.Severity) > diagnosticSeverityRank(cur.Severity) {
			cur.Severity = d.Severity
			if d.Summary != "" {
				cur.Summary = d.Summary
			}
		} else if cur.Summary == "" && d.Summary != "" {
			cur.Summary = d.Summary
		}
		if known {
			rebuildKnownDiagnosticSummary(cur)
		}
		return
	}
	if known {
		rebuildKnownDiagnosticSummary(&d)
	}
	r.Diagnostics = append(r.Diagnostics, d)
}

func mergeDiagnostics(dst *ExportReport, child ExportReport) {
	for _, d := range child.Diagnostics {
		dst.AddDiagnostic(d)
	}
}

// A quality warning is not a parser error or a fallback. Counts are per source
// formula (including multi-row environments), independent of rendered glyphs.
type tableMathQuality struct {
	Small   int `json:"small"`
	Unknown int `json:"unknown"`
}

func (q tableMathQuality) report(r *ExportReport, warn func(string)) {
	for _, d := range []ContentDiagnostic{
		{Code: "table_math_small", Severity: "warning", Count: q.Small, Summary: "表内公式字号偏小，请复核可读性"},
		{Code: "table_math_size_unknown", Severity: "warning", Count: q.Unknown, Summary: "未能确认表内公式字号，请复核可读性"},
	} {
		if d.Count > 0 {
			r.AddDiagnostic(d)
			if warn != nil {
				warn(fmt.Sprintf("%d 处%s", d.Count, d.Summary))
			}
		}
	}
}

type htmlPrintStats struct {
	TableMath            tableMathQuality
	TableLandscape       int
	FormulaErrors        int
	FormulaErrorsUnknown bool
	HTMLEqnCount         int
	MMLEqnCount          int
	// GPUExits 是打印期间 WebView2 GPU 进程退出的次数（WebView2 路线专用，其余引擎恒为 0）。
	// 能返回统计说明打印回调已完成；是否告警由 reportGPUExits 按次数决定。
	GPUExits int
	// DiagLines 是引擎诊断的结构化日志行（进程退出、导航失败），是 info 级的事实记录：
	// 不进警告列表，由 executeWorker 用自己的日志函数写出。打印函数拿到的日志函数是“警告”闭包，
	// 从那里写会把这些行升成警告。
	DiagLines []string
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
	// 工人进程内部绝不主动发 export_failure_summary，统一交由外层监督器或管道按权威原因只发一次。
	req.Options.SuppressFailureSummaryLog = true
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
		te := &TypstError{
			Category:         "entry_rejected",
			Message:          "自研排版引擎暂不支持双栏排版（已拒绝 two_column=true）",
			AllowManualRetry: false,
		}
		rep := ExportReport{
			Engine: engine,
			Typst:  &TypstReport{ErrorCategory: "entry_rejected", AllowManualRetry: false},
		}
		rep.Failure = BuildFailureRecordWithCancel(engine, opts.TaskID, te, rep, CancelReasonNone, false, 1, 0, false, false)
		if !opts.SuppressFailureSummaryLog {
			line := rep.Failure.LogLine()
			if opts.OnLog != nil {
				opts.OnLog("error", line)
			} else if logf != nil {
				logf(line)
			}
		}
		return rep, te
	}
	return runOwnedWorker(ctx, workerRequest{Kind: "markdown", Input: mdPath, WorkDir: workDir, OutPDF: outPDF, Options: opts}, logf)
}

// PrintHTML 使用指定浏览器引擎（WebView2 或兼容路线）在隔离工人进程内将 HTML 打印到新 PDF 文件。
func PrintHTML(ctx context.Context, workDir, html, outPDF, fontsDir, engine string, footer bool, logf func(string)) (ExportReport, error) {
	engine, err := ResolveEngine(engine)
	if err != nil {
		return ExportReport{}, err
	}
	if engine == EngineTypst {
		te := &TypstError{
			Category:         "entry_rejected",
			Message:          "自研导出器仅支持 Markdown 导出，已拒绝 HTML 入口",
			AllowManualRetry: false,
		}
		rep := ExportReport{
			Engine: engine,
			Typst:  &TypstReport{ErrorCategory: "entry_rejected", AllowManualRetry: false},
		}
		rep.Failure = BuildFailureRecordWithCancel(engine, "", te, rep, CancelReasonNone, false, 1, 0, false, false)
		if logf != nil {
			logf(rep.Failure.LogLine())
		}
		return rep, te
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
		// 引擎诊断的结构化行按 info 写出：GPU 进程退出后恢复是信息，不是警告；导出失败的那一次本身已按错误报告。
		for _, line := range ps.DiagLines {
			logf(line)
		}
		if err == nil {
			ps.TableMath.report(&report, warn)
			if ps.TableLandscape > 0 {
				report.AddDiagnostic(ContentDiagnostic{
					Code:     "table_landscape",
					Severity: "info",
					Count:    ps.TableLandscape,
					Summary:  fmt.Sprintf("%d 张表内公式过窄，已局部切换为横向宽页", ps.TableLandscape),
				})
			}
			// 界面卡片不列 info，这条也要进日志，命令行输出和界面日志里才看得到。
			if severity, line := reportGPUExits(&report, ps.GPUExits); line != "" {
				if severity == "warning" {
					warn(line)
				} else {
					logf(line)
				}
			}
		}
		report.FormulaErrors = ps.FormulaErrors
		report.HTMLEqnCount = ps.HTMLEqnCount
		report.MMLEqnCount = ps.MMLEqnCount
		report.FormulaErrorsKnown = err == nil && !ps.FormulaErrorsUnknown
		var blocked *printContentError
		if errors.As(err, &blocked) {
			report.AddDiagnostic(blocked.diagnostic)
		}
		// 引擎自身异常退出：没有成品，按阻断记进报告，界面不显示为成功。
		if diag, ok := engineFailureDiagnostic(err); ok {
			report.AddDiagnostic(diag)
		}
		if err != nil {
			// 工人进程不自行推断外层取消原因（stdin CANCEL 无法区分用户取消、超时或内存保护），
			// 由外层监督器按停机分支写入权威 CancelReason。
			report.Failure = BuildFailureRecordWithCancel(req.Options.Engine, req.Options.TaskID, err, report, CancelReasonNone, errors.Is(err, context.DeadlineExceeded), 1, ps.GPUExits, false, false)
		}
		report.ElapsedMS = time.Since(start).Milliseconds()
		return report, err
	}
	if req.Kind != "markdown" {
		return rejectInput("entry_rejected", fmt.Errorf("无效导出工人类型 %q", req.Kind))
	}
	if req.Options.Engine == EngineTypst {
		return runTypstMarkdownWorker(ctx, req, &report, warn, logf)
	}
	failMarkdown := func(err error) (ExportReport, error) {
		report.ElapsedMS = time.Since(start).Milliseconds()
		if err != nil && report.Failure == nil {
			report.Failure = BuildFailureRecordWithCancel(req.Options.Engine, req.Options.TaskID, err, report, CancelReasonNone, errors.Is(err, context.DeadlineExceeded), 1, 0, false, false)
		}
		return report, err
	}
	data, err := os.ReadFile(req.Input)
	if err != nil {
		return failMarkdown(err)
	}
	if err := ctx.Err(); err != nil {
		return failMarkdown(err)
	}
	prepStart := time.Now()
	md, repairs := repair.NormalizeStructure(string(data))
	normMS := time.Since(prepStart).Milliseconds()
	if repairs.Tables+repairs.AlgoBlocks+repairs.Syms+repairs.SupSub > 0 {
		logf(fmt.Sprintf("排版前结构还原：表格 %d，算法块 %d，公式 %d，上下标 %d", repairs.Tables, repairs.AlgoBlocks, repairs.Syms, repairs.SupSub))
	}
	if rejErr := report.CheckTableInput(repairs); rejErr != nil {
		return failMarkdown(rejErr)
	}
	applySourceDamageDiagnostics(md, &report, warn)
	planStart := time.Now()
	plan, err := render.BuildPrintPlan(ctx, md, req.Options.Render, render.DefaultPrintLimits())
	report.Scientific = &plan.Stats.Scientific
	planMS := time.Since(planStart).Milliseconds()
	if err != nil {
		if plan.Stats.TableAudit.Incomplete {
			diag := ContentDiagnostic{
				Code:     "table_truncated",
				Severity: "blocking",
				Count:    1,
				Summary:  "表格结构不完整，已拒绝导出",
			}
			report.AddDiagnostic(diag)
			err = &printContentError{diagnostic: diag, cause: err}
		}
		logf(fmt.Sprintf("排版预处理%s：结构还原 %d ms，分段规划 %d ms（%v）", phaseStatusLabel(err), normMS, planMS, err))
		return failMarkdown(err)
	}
	logf(fmt.Sprintf("排版预处理完成：结构还原 %d ms，分段规划 %d ms（共 %d 段）", normMS, planMS, len(plan.Parts)))
	if plan.Stats.RawHTMLOmitted > 0 {
		warn(fmt.Sprintf("原始HTML安全过滤 %d 处", plan.Stats.RawHTMLOmitted))
		report.AddDiagnostic(ContentDiagnostic{
			Code:     "raw_html_omitted",
			Severity: "warning",
			Count:    plan.Stats.RawHTMLOmitted,
			Summary:  fmt.Sprintf("原始 HTML 安全过滤 %d 处，请核对正文完整性", plan.Stats.RawHTMLOmitted),
		})
	}
	if plan.Stats.Scientific.Unresolved+plan.Stats.Scientific.UnboundLabels > 0 {
		report.AddDiagnostic(ContentDiagnostic{
			Code:     "unresolved_reference",
			Severity: "warning",
			Count:    plan.Stats.Scientific.Unresolved + plan.Stats.Scientific.UnboundLabels,
			Summary:  fmt.Sprintf("%d 处引用、%d 处标签无法唯一匹配显式编号，未猜测编号", plan.Stats.Scientific.Unresolved, plan.Stats.Scientific.UnboundLabels),
		})
	}
	if plan.Stats.Scientific.DuplicateNumbers > 0 {
		report.AddDiagnostic(ContentDiagnostic{
			Code:     "duplicate_equation_number",
			Severity: "warning",
			Count:    plan.Stats.Scientific.DuplicateNumbers,
			Summary:  fmt.Sprintf("检测到 %d 处显式公式编号重复，请核对原文 \\tag 编号唯一性", plan.Stats.Scientific.DuplicateNumbers),
		})
	}
	if plan.Stats.Scientific.Unhandled > 0 {
		report.AddDiagnostic(ContentDiagnostic{
			Code:     "unhandled_scientific",
			Severity: "warning",
			Count:    plan.Stats.Scientific.Unhandled,
			Summary:  fmt.Sprintf("%d 条公式含未覆盖专业命令，未强行改写", plan.Stats.Scientific.Unhandled),
		})
	}
	if tblWarns := plan.Stats.TableAudit.AllWarnings(); len(tblWarns) > 0 {
		report.AddDiagnostic(ContentDiagnostic{
			Code:     "table_degraded",
			Severity: "warning",
			Count:    len(tblWarns),
			Summary:  tblWarns[0],
		})
	}
	if plan.Stats.Affected > 0 {
		warn(fmt.Sprintf("公式窄清洗：受影响公式 %d 处", plan.Stats.Affected))
	}
	for _, s := range plan.Warnings {
		warn(s)
	}
	report.addFigureWarnings(plan.Stats.FigureWarnings)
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
			Options: MarkdownOptions{
				Engine:                    req.Options.Engine,
				TaskID:                    req.Options.TaskID,
				UserFontsDir:              req.Options.UserFontsDir,
				OnLog:                     req.Options.OnLog,
				SuppressFailureSummaryLog: true,
			},
		}, logf)
		cancel()
		report.CleanupIncomplete = report.CleanupIncomplete || child.CleanupIncomplete
		if err != nil {
			report.FormulaErrorsKnown = false
			mergeDiagnostics(&report, child)
			if child.Failure != nil {
				cp := *child.Failure
				cp.Cleanup = cleanupStatus(err, report.CleanupIncomplete)
				report.Failure = &cp
			} else {
				report.Failure = BuildFailureRecordWithCancel(req.Options.Engine, req.Options.TaskID, err, report, CancelReasonNone, errors.Is(err, context.DeadlineExceeded), 1, 0, false, false)
			}
			return report, fmt.Errorf("第 %d/%d 段失败: %w", i+1, len(plan.Parts), err)
		}
		htmlEqnOffset += child.HTMLEqnCount
		mmlEqnOffset += child.MMLEqnCount
		pages, err := api.PageCountFile(ctx, partPDF)
		if err != nil || pages < 1 {
			report.FormulaErrorsKnown = false
			mergeDiagnostics(&report, child)
			for _, s := range child.Warnings {
				report.Warnings = appendUnique(report.Warnings, s)
			}
			return failMarkdown(fmt.Errorf("第%d段页数核验失败：%v", i+1, err))
		}
		mergeFormulaStats(&report, child)
		mergeDiagnostics(&report, child)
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
		return failMarkdown(err)
	}
	if report.FormulaErrors > 0 {
		warnFormulaDamageCoords(md, warn)
	}
	// 跨分段累加若导致 GPU 退出次数越过告警阈值，向导出警告补充一条摘要（避免日志停留在纯 info）。
	for _, d := range report.Diagnostics {
		if d.Code == "webview2_gpu_exit_recovered" && d.Severity == "warning" && d.Summary != "" {
			seenGPUWarn := false
			for _, w := range report.Warnings {
				if strings.Contains(w, "WebView2 GPU 进程重复退出") {
					seenGPUWarn = true
					break
				}
			}
			if !seenGPUWarn {
				warn(d.Summary)
			}
		}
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
		return failMarkdown(fmt.Errorf("合并／补页码失败: %w", err))
	}
	if pages, err := api.PageCountFile(ctx, req.OutPDF); err != nil || pages != totalPages {
		return failMarkdown(fmt.Errorf("成品页数与分段总数不符：%d / %d（%v）", pages, totalPages, err))
	}
	if err := ctx.Err(); err != nil {
		return failMarkdown(err)
	}
	report.ElapsedMS = time.Since(start).Milliseconds()
	return report, nil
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
		// 仅对可重试的启动故障重试；清理残留、内存保护/探针、非启动引擎故障与正常产出不得被迟到 ctx.Err() 覆盖。
		if err == nil || n >= 3 || report.CleanupIncomplete || errors.Is(err, ErrCleanup) || !errors.As(err, &startup) {
			return report, err
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			report.Failure = nil
			return report, ctxErr
		}
		if logf != nil {
			logf(fmt.Sprintf("浏览器启动失败（第%d/3次）：%v；所属进程已退出，等待后重试", n, err))
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			report.Failure = nil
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

// ErrCleanup 表示导出关联进程未能完整回收，为保护环境已阻断后续新导出任务。
var ErrCleanup = errors.New("导出进程回收异常，已阻止新的导出任务；请保存工作并重启软件")

// CheckTableInput attaches the same blocking diagnostic even when the pipeline
// rejects an input before launching a PDF worker.
func (r *ExportReport) CheckTableInput(st repair.Stats) error {
	err := st.BlockingError()
	if err != nil {
		diag := ContentDiagnostic{Code: "table_truncated", Severity: "blocking", Count: len(st.RejectedTables), Summary: "表格超出安全上限或无法确认列坐标，已拒绝导出"}
		r.AddDiagnostic(diag)
		return &printContentError{diagnostic: diag, cause: err}
	}
	return nil
}

func (r *ExportReport) addFigureWarnings(ws []string) {
	if len(ws) > 0 {
		r.AddDiagnostic(ContentDiagnostic{Code: "figure_group_split", Severity: "warning", Count: len(ws), Summary: ws[0]})
	}
}

// Do not pass renderer samples, source snippets or asset paths through the
// worker boundary. Classification must not depend on translated error text.
type printContentError struct {
	diagnostic ContentDiagnostic
	cause      error
}

func (e *printContentError) Error() string {
	if e.cause != nil {
		return e.cause.Error()
	}
	return e.diagnostic.Summary
}

func (e *printContentError) Unwrap() error { return e.cause }

func printBlocked(code, reason string, n int) error {
	return &printContentError{diagnostic: ContentDiagnostic{Code: code, Severity: "blocking", Count: n, Summary: fmt.Sprintf("%s（共%d处）", reason, n)}}
}
