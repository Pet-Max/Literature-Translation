package export

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"golang.org/x/image/webp"

	"literature-translation/internal/pdftext"
	"literature-translation/internal/render"
	"literature-translation/internal/repair"
	"literature-translation/internal/typstconv"
)

const (
	// EngineTypst 表示内置自研排版路线（Go AST → Typst → PDF）。
	EngineTypst = "typst"

	typstExpectedVersion  = "typst 0.15.1 (9dfd3a08)"
	typstExpectedSHA256   = "081217a463adb006f8894b44227fe4b9c9e91fc85f5463d5948e8370db9bb31e"
	typstCompileTimeout   = 180 * time.Second
	typstFontTimeout      = 30 * time.Second
	typstMaxStdioBytes    = 64 * 1024
	typstMaxFontListBytes = 2 * 1024 * 1024
	typstMaxDataImgBytes  = 32 * 1024 * 1024
)

// allowedControlledCodes 为受控溢出诊断码集合。typstconv 中按 96 DPI 换算，
// 4.5pt 字号下限对应此处的 6 px 最小缩放可读字号。
var allowedControlledCodes = map[string]string{
	"LIT-DISP-OVERFLOW":     "行间公式过宽，缩至 6 px 下限仍无法容纳",
	"LIT-CODE-OVERFLOW":     "代码块单行过长，缩至 6 px 下限仍无法容纳",
	"LIT-IMG-OVERFLOW":      "图片超出页面可用高度上限",
	"LIT-TBL-OVERFLOW":      "长表超出本版自适应能力",
	"LIT-TBL-MATH-OVERFLOW": "表内长公式过宽，重分列宽、缩至 6 px 下限及横向宽页后仍无法容纳",
}

var (
	typstShortDiagRe = regexp.MustCompile(`^(.+?):(\d+):(\d+):\s*(error|warning):\s*(.+)$`)
	safeImageExtRe   = regexp.MustCompile(`^\.[a-z0-9]{1,10}$`)
	svgProtoRelCSSRe = regexp.MustCompile(`(?:url\s*\(|@import\b)\s*['"]?\s*//`)
)

// TypstOptions 描述一次自研导出请求的引擎专属选项（脱离 CSS 字体栈解析）。
type TypstOptions struct {
	FormulaFallback   bool   `json:"formula_fallback,omitempty"`
	FontPreset        string `json:"font_preset,omitempty"`        // "songti" | "heiti" | "custom"
	CustomFontName    string `json:"custom_font_name,omitempty"`   // 导入字体内部名或期望族名提示
	CustomFontFile    string `json:"custom_font_file,omitempty"`   // 位于 UserFontsDir 中的物理文件名
	CreationTimestamp *int64 `json:"creation_timestamp,omitempty"` // 固定时间戳（秒），nil 时取当前时间
}

// TypstReport 记录自研导出产物与诊断摘要。
type TypstReport struct {
	FormulaFallbacks     int                      `json:"formula_fallbacks,omitempty"`
	SmallFormulas        int                      `json:"small_formulas,omitempty"`
	SmallFormulasKnown   bool                     `json:"small_formulas_known"`
	MissingGlyphCount    int                      `json:"missing_glyph_count,omitempty"`
	MissingGlyphSamples  []string                 `json:"missing_glyph_samples,omitempty"`
	NetworkImagesSkipped int                      `json:"network_images_skipped,omitempty"`
	DataImages           int                      `json:"data_images,omitempty"`
	BoldStrokedRuns      int                      `json:"bold_stroked_runs,omitempty"`
	BoldUncoveredChars   int                      `json:"bold_uncovered_chars,omitempty"`
	FontDecisions        []typstconv.FontDecision `json:"font_decisions,omitempty"`
	StdioTruncated       bool                     `json:"stdio_truncated,omitempty"`
	ErrorCategory        string                   `json:"error_category,omitempty"`
	AllowManualRetry     bool                     `json:"allow_manual_retry,omitempty"`
}

// TypstError 描述带明确分类与「是否允许人工用 WebView2 重导」标志的自研失败原因。
type TypstError struct {
	Category         string
	Message          string
	AllowManualRetry bool
	Cause            error
}

func (e *TypstError) Error() string { return e.Message }
func (e *TypstError) Unwrap() error { return e.Cause }

// CanRetryTypstWithWebView2 按三项前置条件判定是否允许启动「用 WebView2 重新导出」：
// 1) 不存在取消、资源保护或清理异常，且错误分类允许人工重导；
// 2) 提供了输入校验回调且重新校验通过（缺少校验回调默认拒绝）；
// 3) 当前环境 WebView2 可用。
func CanRetryTypstWithWebView2(ctx context.Context, cleanupIncomplete bool, err error, validateInput func() error, webview2OK bool) (bool, string) {
	if (ctx != nil && errors.Is(ctx.Err(), context.Canceled)) || errors.Is(err, context.Canceled) {
		return false, "任务已取消，不能改用 WebView2 重导"
	}
	if ctx != nil && ctx.Err() != nil {
		return false, "任务上下文已结束，不能改用 WebView2 重导"
	}
	if cleanupIncomplete || errors.Is(err, ErrCleanup) {
		return false, "任务临时资源清理异常，优先阻断后续导出"
	}
	if errors.Is(err, ErrMemoryGuard) {
		return false, "触发系统内存资源保护，不能启动浏览器重导"
	}
	if errors.Is(err, ErrMemoryProbe) {
		return false, "无法读取系统内存状态，不能启动浏览器重导"
	}
	if err == nil {
		return false, "任务未失败"
	}
	var te *TypstError
	if !errors.As(err, &te) {
		return false, "未能确认错误分类，不允许发起 WebView2 重导"
	}
	if !te.AllowManualRetry {
		return false, fmt.Sprintf("当前失败类型（%s）不支持改用 WebView2 重导", te.Category)
	}
	if validateInput == nil {
		return false, "缺少输入重新校验步骤，不允许发起 WebView2 重导"
	}
	if verr := validateInput(); verr != nil {
		return false, fmt.Sprintf("输入校验未通过：%v", verr)
	}
	if !webview2OK {
		return false, "当前系统缺少可用的 WebView2 Runtime"
	}
	return true, ""
}

type typstCmdResult struct {
	stdout         string
	stderr         string
	stdioTruncated bool
	err            error
}

var (
	typstExecPathFn      = os.Executable
	typstLookPathFn      = exec.LookPath
	typstVerifyFn        = verifyTypstBinary
	typstCompileTo       = typstCompileTimeout
	typstRunCmdFn        = runTypstSubprocess
	typstPageCount       = api.PageCountFile
	typstCheckTextBounds = pdftext.CheckTextBounds
	typstOverflowRuns    = pdftext.OverflowRuns
)

// FindTypstBin 查找并校验随包或测试环境指定的 Typst 可执行文件（版本与 SHA-256 双锁定）。
func FindTypstBin(ctx context.Context) (string, error) {
	candidates := make([]string, 0, 3)
	explicitEnv := false
	for _, key := range []string{"LIT_TYPST_BIN", "TYPST_BIN"} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			candidates = append(candidates, v)
			explicitEnv = true
			break
		}
	}
	if !explicitEnv {
		if exe, err := typstExecPathFn(); err == nil && exe != "" {
			binName := "typst.exe"
			if runtime.GOOS != "windows" {
				binName = "typst"
			}
			exeDir := filepath.Dir(exe)
			for _, bundled := range []string{
				filepath.Join(exeDir, "typst", binName),
				filepath.Join(exeDir, binName),
			} {
				_, statErr := os.Stat(bundled)
				if statErr == nil {
					if err := typstVerifyFn(ctx, bundled); err != nil {
						return "", &TypstError{
							Category:         "engine_unavailable",
							Message:          fmt.Sprintf("随包自研引擎校验未通过：%v", err),
							AllowManualRetry: true,
							Cause:            err,
						}
					}
					return bundled, nil
				}
				if !errors.Is(statErr, os.ErrNotExist) {
					return "", &TypstError{
						Category:         "engine_unavailable",
						Message:          fmt.Sprintf("访问随包自研引擎失败：%v", statErr),
						AllowManualRetry: true,
						Cause:            statErr,
					}
				}
			}
		}
		if lp, err := typstLookPathFn("typst"); err == nil && lp != "" {
			candidates = append(candidates, lp)
		}
	}
	if len(candidates) == 0 {
		return "", &TypstError{
			Category:         "engine_unavailable",
			Message:          "未找到自研排版引擎（typst.exe）",
			AllowManualRetry: true,
		}
	}
	if err := typstVerifyFn(ctx, candidates[0]); err != nil {
		return "", &TypstError{
			Category:         "engine_unavailable",
			Message:          fmt.Sprintf("自研排版引擎版本或哈希不符：%v", err),
			AllowManualRetry: true,
			Cause:            err,
		}
	}
	return candidates[0], nil
}

// CheckTypstAvailable 检查自研引擎与当前所选主字体族是否就绪（供预检调用）。
func CheckTypstAvailable(ctx context.Context, preset, customFontFile, userFontsDir string) error {
	bin, err := FindTypstBin(ctx)
	if err != nil {
		return err
	}
	tmpDir, err := os.MkdirTemp("", "lit-typst-check-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)
	_, _, _, err = prepareTypstFontBridge(ctx, bin, tmpDir, TypstOptions{
		FontPreset:     preset,
		CustomFontFile: customFontFile,
	}, userFontsDir)
	return err
}

func verifyTypstBinary(ctx context.Context, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("无法打开 %s: %w", path, err)
	}
	h := sha256.New()
	_, copyErr := io.Copy(h, f)
	closeErr := f.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if sum != typstExpectedSHA256 {
		return fmt.Errorf("SHA-256=%s，期望 %s", sum, typstExpectedSHA256)
	}
	vCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	tmp := os.TempDir()
	res := typstRunCmdFn(vCtx, path, []string{"--version"}, typstCommandEnv(tmp, tmp, tmp, os.Environ()), "")
	if res.err != nil {
		return fmt.Errorf("执行 --version 失败: %w（%s）", res.err, strings.TrimSpace(res.stderr))
	}
	got := strings.TrimSpace(res.stdout)
	if got != typstExpectedVersion {
		return fmt.Errorf("版本输出=%q，期望 %q", got, typstExpectedVersion)
	}
	return nil
}

type cappedOutput struct {
	mu        sync.Mutex
	buf       []byte
	limit     int
	truncated bool
}

func newCappedOutput(limit int) *cappedOutput {
	if limit <= 0 {
		limit = typstMaxStdioBytes
	}
	return &cappedOutput{limit: limit}
}

func (c *cappedOutput) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := len(p)
	if len(c.buf) < c.limit {
		avail := c.limit - len(c.buf)
		if n <= avail {
			c.buf = append(c.buf, p...)
		} else {
			c.buf = append(c.buf, p[:avail]...)
			c.truncated = true
		}
	} else if n > 0 {
		c.truncated = true
	}
	return n, nil
}

func (c *cappedOutput) result() (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return string(c.buf), c.truncated
}

// typstCommandEnv 构造白名单环境：仅保留 SystemRoot / WINDIR，隔离 TEMP/TMP 与包目录，
// 并显式排除 TYPST_FONT_PATHS。
func typstCommandEnv(tempDir, pkgDir, cacheDir string, baseEnv []string) []string {
	env := make([]string, 0, 8)
	for _, entry := range baseEnv {
		eq := strings.IndexByte(entry, '=')
		if eq <= 0 {
			continue
		}
		key := entry[:eq]
		if strings.EqualFold(key, "SystemRoot") || strings.EqualFold(key, "WINDIR") {
			env = append(env, entry)
		}
	}
	if tempDir != "" {
		env = append(env, "TEMP="+tempDir, "TMP="+tempDir)
	}
	if pkgDir != "" {
		env = append(env, "TYPST_PACKAGE_PATH="+pkgDir)
	}
	if cacheDir != "" {
		env = append(env, "TYPST_PACKAGE_CACHE_PATH="+cacheDir)
	}
	return env
}

func runTypstSubprocess(ctx context.Context, bin string, args []string, env []string, stdinText string) typstCmdResult {
	outLimit := typstMaxStdioBytes
	if len(args) > 0 && args[0] == "fonts" {
		outLimit = typstMaxFontListBytes
	}
	return runTypstSubprocessWithLimit(ctx, bin, args, env, stdinText, outLimit, typstMaxStdioBytes)
}

func runTypstSubprocessWithLimit(ctx context.Context, bin string, args []string, env []string, stdinText string, outLimit, errLimit int) typstCmdResult {
	cmd := exec.CommandContext(ctx, bin, args...)
	configureHiddenCmd(cmd)
	cmd.WaitDelay = 2 * time.Second
	cmd.Env = env
	if stdinText != "" {
		cmd.Stdin = strings.NewReader(stdinText)
	}
	outCap := newCappedOutput(outLimit)
	errCap := newCappedOutput(errLimit)
	cmd.Stdout = outCap
	cmd.Stderr = errCap
	err := cmd.Run()
	outStr, outTrunc := outCap.result()
	errStr, errTrunc := errCap.result()
	return typstCmdResult{
		stdout:         outStr,
		stderr:         errStr,
		stdioTruncated: outTrunc || errTrunc,
		err:            err,
	}
}

type typstFontVariantInfo struct {
	displayName      string
	hasVariantInfo   bool
	hasNormalBold700 bool
	evidence         string
}

var (
	typstWeightSingleRe = regexp.MustCompile(`Weight:\s*(\d+)`)
	typstWeightRangeRe  = regexp.MustCompile(`Weight:\s*(\d+)\s*-\s*(\d+)`)
)

// parseTypstFontsVariants 解析 `typst fonts --variants` 输出，按小写族名汇总常规体粗体（Weight >= 700 或覆盖 700 的可变轴）证据。
func parseTypstFontsVariants(out string) map[string]*typstFontVariantInfo {
	installed := make(map[string]*typstFontVariantInfo)
	var cur *typstFontVariantInfo
	curNormal := false
	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimSuffix(raw, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		if line[0] != ' ' && line[0] != '\t' {
			name := strings.TrimSpace(line)
			key := strings.ToLower(name)
			info, ok := installed[key]
			if !ok {
				info = &typstFontVariantInfo{displayName: name}
				installed[key] = info
			}
			cur = info
			curNormal = false
			continue
		}
		if cur == nil {
			continue
		}
		cur.hasVariantInfo = true
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "├") || strings.HasPrefix(trimmed, "└") {
			curNormal = false
			continue
		}
		if strings.Contains(trimmed, "Style: Normal") {
			curNormal = true
		} else if strings.Contains(trimmed, "Style:") {
			curNormal = false
		}
		if curNormal && strings.Contains(trimmed, "Weight:") {
			if m := typstWeightRangeRe.FindStringSubmatch(trimmed); m != nil {
				lo, _ := strconv.Atoi(m[1])
				hi, _ := strconv.Atoi(m[2])
				if lo <= 700 && hi >= 700 {
					cur.hasNormalBold700 = true
					cur.evidence = fmt.Sprintf("typst fonts --variants: Normal Variable Weight %d-%d", lo, hi)
				} else if cur.evidence == "" {
					cur.evidence = fmt.Sprintf("typst fonts --variants: Normal Variable Weight %d-%d", lo, hi)
				}
			} else if m := typstWeightSingleRe.FindStringSubmatch(trimmed); m != nil {
				w, _ := strconv.Atoi(m[1])
				if w >= 700 {
					cur.hasNormalBold700 = true
					cur.evidence = fmt.Sprintf("typst fonts --variants: Normal Weight %d", w)
				} else if cur.evidence == "" {
					cur.evidence = fmt.Sprintf("typst fonts --variants: 仅 Normal Weight %d", w)
				}
			}
		}
	}
	return installed
}

func applyEngineVariantsToStack(stack *typstconv.FontStack, variants map[string]*typstFontVariantInfo) {
	if stack == nil || len(variants) == 0 {
		return
	}
	for i := range stack.Faces {
		info, ok := variants[strings.ToLower(stack.Faces[i].Family)]
		if !ok || !info.hasVariantInfo {
			continue
		}
		ev := info.evidence
		if ev == "" {
			if info.hasNormalBold700 {
				ev = "typst fonts --variants: Normal Weight >= 700"
			} else {
				ev = "typst fonts --variants: 无 Normal Weight >= 700 变体"
			}
		}
		stack.Faces[i].ApplyEngineEvidence(info.hasNormalBold700, ev)
	}
}

// prepareTypstFontBridge 执行两阶段字体枚举与校验：custom 预设先在隔离目录下复核导入字体自身族名与字重，
// 再结合系统字体列表校验主字体族并构造 FontStack；任意阶段若字体列表输出超限截断则返回 engine_unavailable。
func prepareTypstFontBridge(ctx context.Context, typstBin, rootDir string, opts TypstOptions, userFontsDir string) (preset string, customFamily string, stack *typstconv.FontStack, err error) {
	ctx, cancel := context.WithTimeout(ctx, typstFontTimeout)
	defer cancel()
	preset = opts.FontPreset
	switch preset {
	case "heiti", "custom":
	default:
		preset = "songti"
	}

	jobFonts := filepath.Join(rootDir, "typst-fonts")
	if mkErr := os.MkdirAll(jobFonts, 0o700); mkErr != nil {
		return "", "", nil, &TypstError{
			Category:         "write_output",
			Message:          fmt.Sprintf("创建字体暂存目录失败：%v", mkErr),
			AllowManualRetry: true,
			Cause:            mkErr,
		}
	}
	jobTmp := filepath.Join(rootDir, "typst-tmp")
	_ = os.MkdirAll(jobTmp, 0o700)
	env := typstCommandEnv(jobTmp, jobTmp, jobTmp, os.Environ())

	var copiedCustom string
	var customFace typstconv.FontFace
	if preset == "custom" {
		if opts.CustomFontFile == "" || filepath.Base(opts.CustomFontFile) != opts.CustomFontFile || userFontsDir == "" {
			return "", "", nil, &TypstError{
				Category:         "missing_input",
				Message:          fmt.Sprintf("已选择的导入字体文件缺失或路径无效（%q）", opts.CustomFontFile),
				AllowManualRetry: false,
			}
		}
		srcFont := filepath.Join(userFontsDir, opts.CustomFontFile)
		st, statErr := os.Stat(srcFont)
		if statErr != nil || !st.Mode().IsRegular() {
			return "", "", nil, &TypstError{
				Category:         "missing_input",
				Message:          fmt.Sprintf("导入字体文件真实丢失或不可读：%s", opts.CustomFontFile),
				AllowManualRetry: false,
				Cause:            statErr,
			}
		}
		dstFont := filepath.Join(jobFonts, opts.CustomFontFile)
		if isWrite, cpErr := copyRegularFile(srcFont, dstFont); cpErr != nil {
			if isWrite {
				return "", "", nil, &TypstError{
					Category:         "write_output",
					Message:          fmt.Sprintf("写入导入字体暂存文件失败：%v", cpErr),
					AllowManualRetry: true,
					Cause:            cpErr,
				}
			}
			return "", "", nil, &TypstError{
				Category:         "missing_input",
				Message:          fmt.Sprintf("读取导入字体文件失败：%v", cpErr),
				AllowManualRetry: false,
				Cause:            cpErr,
			}
		}
		copiedCustom = dstFont

		inspected, inspErr := typstconv.InspectFontFiles("", dstFont)
		if inspErr != nil || inspected.Family == "" {
			return "", "", nil, &TypstError{
				Category:         "missing_input",
				Message:          fmt.Sprintf("导入字体文件格式无效，无法读取字体族信息：%v", inspErr),
				AllowManualRetry: false,
				Cause:            inspErr,
			}
		}
		customFace = inspected
		customFamily = inspected.Family

		// 用 typst fonts --variants --ignore-system-fonts 严格核验导入文件自身被引擎识别的族名与字重。
		fRes := typstRunCmdFn(ctx, typstBin, []string{"fonts", "--variants", "--ignore-system-fonts", "--ignore-embedded-fonts", "--font-path", jobFonts}, env, "")
		if fRes.err != nil {
			return "", "", nil, &TypstError{
				Category:         "engine_unavailable",
				Message:          fmt.Sprintf("查询导入字体失败：%v", fRes.err),
				AllowManualRetry: true,
				Cause:            fRes.err,
			}
		}
		if fRes.stdioTruncated {
			return "", "", nil, &TypstError{
				Category:         "engine_unavailable",
				Message:          "导入字体列表输出超出上限被截断，无法可靠核查可用字体",
				AllowManualRetry: true,
			}
		}
		customFound := parseTypstFontsVariants(fRes.stdout)
		if len(customFound) == 0 {
			return "", "", nil, &TypstError{
				Category:         "missing_primary_font",
				Message:          fmt.Sprintf("自研引擎未从导入文件识别到可用字体族（期望 %s）", customFamily),
				AllowManualRetry: true,
			}
		}
		var matchedCustom *typstFontVariantInfo
		for _, cand := range customFace.CandidateFamilies {
			if info, ok := customFound[strings.ToLower(cand)]; ok {
				matchedCustom = info
				break
			}
		}
		if matchedCustom == nil {
			// 禁止取 typst fonts 第一行替代；SFNT 族名与引擎识别族名不匹配时明确失败。
			return "", "", nil, &TypstError{
				Category:         "missing_primary_font",
				Message:          fmt.Sprintf("导入字体的 SFNT 族名（%s）与自研引擎识别到的字体族不匹配", strings.Join(customFace.CandidateFamilies, " / ")),
				AllowManualRetry: true,
			}
		}
		customFamily = matchedCustom.displayName
		customFace.Family = matchedCustom.displayName
		if matchedCustom.hasVariantInfo {
			ev := matchedCustom.evidence
			if ev == "" {
				if matchedCustom.hasNormalBold700 {
					ev = "typst fonts --variants (isolated): Normal Weight >= 700"
				} else {
					ev = "typst fonts --variants (isolated): 无 Normal Weight >= 700 变体"
				}
			}
			customFace.ApplyEngineEvidence(matchedCustom.hasNormalBold700, ev)
		}
	}

	args := []string{"fonts", "--variants"}
	if copiedCustom != "" {
		args = append(args, "--font-path", jobFonts)
	}
	sysRes := typstRunCmdFn(ctx, typstBin, args, env, "")
	if sysRes.err != nil {
		return "", "", nil, &TypstError{
			Category:         "engine_unavailable",
			Message:          fmt.Sprintf("列举可用字体失败：%v", sysRes.err),
			AllowManualRetry: true,
			Cause:            sysRes.err,
		}
	}
	if sysRes.stdioTruncated {
		return "", "", nil, &TypstError{
			Category:         "engine_unavailable",
			Message:          "字体列表输出超出上限被截断，无法可靠核查可用字体",
			AllowManualRetry: true,
		}
	}
	installed := parseTypstFontsVariants(sysRes.stdout)

	switch preset {
	case "songti":
		for _, reqFam := range []string{"Times New Roman", "SimSun"} {
			if installed[strings.ToLower(reqFam)] == nil {
				return "", "", nil, &TypstError{
					Category:         "missing_primary_font",
					Message:          fmt.Sprintf("系统缺少自研宋体预设所需的主字体族「%s」", reqFam),
					AllowManualRetry: true,
				}
			}
		}
		baseStack := typstconv.DefaultFontStack("songti", "", "")
		applyEngineVariantsToStack(baseStack, installed)
		stack = filterInstalledFontStack(baseStack, installed)
	case "heiti":
		for _, reqFam := range []string{"Arial", "SimHei"} {
			if installed[strings.ToLower(reqFam)] == nil {
				return "", "", nil, &TypstError{
					Category:         "missing_primary_font",
					Message:          fmt.Sprintf("系统缺少自研黑体预设所需的主字体族「%s」", reqFam),
					AllowManualRetry: true,
				}
			}
		}
		baseStack := typstconv.DefaultFontStack("heiti", "", "")
		applyEngineVariantsToStack(baseStack, installed)
		stack = filterInstalledFontStack(baseStack, installed)
	case "custom":
		baseStack := typstconv.DefaultFontStack("songti", "", "")
		applyEngineVariantsToStack(baseStack, installed)
		faces := []typstconv.FontFace{customFace}
		faces = append(faces, filterInstalledFontStack(baseStack, installed).Faces...)
		stack = &typstconv.FontStack{Faces: faces}
	}
	return preset, customFamily, stack, nil
}

func filterInstalledFontStack(stack *typstconv.FontStack, installed map[string]*typstFontVariantInfo) *typstconv.FontStack {
	if stack == nil {
		return nil
	}
	faces := make([]typstconv.FontFace, 0, len(stack.Faces))
	for _, fb := range stack.Faces {
		if installed[strings.ToLower(fb.Family)] != nil {
			faces = append(faces, fb)
		}
	}
	return &typstconv.FontStack{Faces: faces}
}

func decodeDataImage(src string) (string, []byte, *TypstError) {
	src = strings.TrimSpace(src)
	comma := strings.IndexByte(src, ',')
	if comma < 5 || !strings.EqualFold(src[:5], "data:") {
		return "", nil, &TypstError{
			Category:         "data_image_corrupt",
			Message:          "内嵌 data: 图片格式损坏（缺少数据分隔符）",
			AllowManualRetry: false,
		}
	}
	meta := src[5:comma]
	payload := src[comma+1:]
	parts := strings.Split(meta, ";")
	mimeType := strings.ToLower(strings.TrimSpace(parts[0]))
	isBase64 := false
	for _, p := range parts[1:] {
		if strings.EqualFold(strings.TrimSpace(p), "base64") {
			isBase64 = true
		}
	}
	var raw []byte
	var decErr error
	if isBase64 {
		cleaned := strings.NewReplacer("\r", "", "\n", "", " ", "", "\t", "").Replace(payload)
		if cleaned == "" {
			return "", nil, &TypstError{
				Category:         "data_image_corrupt",
				Message:          "内嵌 data: 图片内容为空",
				AllowManualRetry: false,
			}
		}
		raw, decErr = base64.StdEncoding.DecodeString(cleaned)
		if decErr != nil {
			raw, decErr = base64.RawStdEncoding.DecodeString(cleaned)
		}
	} else {
		var unesc string
		unesc, decErr = url.PathUnescape(payload)
		raw = []byte(unesc)
	}
	if decErr != nil || len(raw) == 0 {
		return "", nil, &TypstError{
			Category:         "data_image_corrupt",
			Message:          "内嵌 data: 图片编码数据损坏，无法解析",
			AllowManualRetry: false,
			Cause:            decErr,
		}
	}
	if len(raw) > typstMaxDataImgBytes {
		return "", nil, &TypstError{
			Category:         "data_image_unsupported",
			Message:          fmt.Sprintf("内嵌 data: 图片超出大小上限（%d 字节 > %d 字节）", len(raw), typstMaxDataImgBytes),
			AllowManualRetry: true,
		}
	}

	switch mimeType {
	case "image/png", "image/jpeg", "image/jpg", "image/gif", "image/webp":
		ext, ok := verifyRasterImage(mimeType, raw)
		if !ok {
			return "", nil, &TypstError{
				Category:         "data_image_corrupt",
				Message:          fmt.Sprintf("内嵌 %s 图片数据损坏，解码失败", mimeType),
				AllowManualRetry: false,
			}
		}
		return ext, raw, nil
	case "image/svg+xml":
		return verifySVGImage(raw)
	case "":
		_, format, err := image.DecodeConfig(bytes.NewReader(raw))
		if err == nil && (format == "png" || format == "jpeg" || format == "gif" || format == "webp") {
			ext, ok := verifyRasterImage("image/"+format, raw)
			if !ok {
				return "", nil, &TypstError{
					Category:         "data_image_corrupt",
					Message:          fmt.Sprintf("内嵌 %s 图片数据损坏，解码失败", format),
					AllowManualRetry: false,
				}
			}
			return ext, raw, nil
		}
		return "", nil, &TypstError{
			Category:         "data_image_unsupported",
			Message:          "内嵌 data: 图片未声明受支持的图像格式",
			AllowManualRetry: true,
		}
	default:
		return "", nil, &TypstError{
			Category:         "data_image_unsupported",
			Message:          fmt.Sprintf("自研导出暂不支持 %s 格式的 data: 图片", mimeType),
			AllowManualRetry: true,
		}
	}
}

func verifyRasterImage(mimeType string, raw []byte) (string, bool) {
	var err error
	var ext string
	switch mimeType {
	case "image/png":
		ext = "png"
		_, err = png.Decode(bytes.NewReader(raw))
	case "image/jpeg", "image/jpg":
		ext = "jpg"
		_, err = jpeg.Decode(bytes.NewReader(raw))
	case "image/gif":
		ext = "gif"
		_, err = gif.DecodeAll(bytes.NewReader(raw))
	case "image/webp":
		ext = "webp"
		_, err = webp.Decode(bytes.NewReader(raw))
	default:
		return "", false
	}
	return ext, err == nil
}

func verifySVGImage(raw []byte) (string, []byte, *TypstError) {
	if !utf8.Valid(raw) {
		return "", nil, &TypstError{
			Category:         "data_image_corrupt",
			Message:          "内嵌 SVG 图片包含无效 UTF-8 字节",
			AllowManualRetry: false,
		}
	}
	dec := xml.NewDecoder(bytes.NewReader(raw))
	sawRoot := false
	styleDepth := 0
	var styleBuf strings.Builder
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", nil, &TypstError{
				Category:         "data_image_corrupt",
				Message:          "内嵌 SVG XML 结构损坏，无法解析",
				AllowManualRetry: false,
				Cause:            err,
			}
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if !sawRoot {
				if !strings.EqualFold(t.Name.Local, "svg") {
					return "", nil, &TypstError{
						Category:         "data_image_corrupt",
						Message:          "内嵌 SVG 缺少 <svg> 根节点",
						AllowManualRetry: false,
					}
				}
				sawRoot = true
			}
			elemName := strings.ToLower(t.Name.Local)
			if elemName == "script" || elemName == "foreignobject" {
				return "", nil, &TypstError{
					Category:         "data_image_unsupported",
					Message:          fmt.Sprintf("内嵌 SVG 包含自研规则拒绝的元素 <%s>", elemName),
					AllowManualRetry: true,
				}
			}
			if elemName == "style" {
				styleDepth++
			}
			for _, attr := range t.Attr {
				attrName := strings.ToLower(attr.Name.Local)
				attrSpace := strings.ToLower(attr.Name.Space)
				if attrName == "xmlns" || attrSpace == "xmlns" || strings.HasPrefix(attrName, "xmlns:") {
					continue
				}
				if strings.HasPrefix(attrName, "on") {
					return "", nil, &TypstError{
						Category:         "data_image_unsupported",
						Message:          fmt.Sprintf("内嵌 SVG 包含脚本事件属性 %s", attrName),
						AllowManualRetry: true,
					}
				}
				if te := checkSVGExternalRef(attr.Value, attrName == "style"); te != nil {
					return "", nil, te
				}
			}
		case xml.CharData:
			if styleDepth > 0 {
				styleBuf.Write(t)
			}
		case xml.EndElement:
			if strings.EqualFold(t.Name.Local, "style") && styleDepth > 0 {
				styleDepth--
				if styleDepth == 0 {
					if te := checkSVGExternalRef(styleBuf.String(), true); te != nil {
						return "", nil, te
					}
					styleBuf.Reset()
				}
			}
		}
	}
	if !sawRoot {
		return "", nil, &TypstError{
			Category:         "data_image_corrupt",
			Message:          "内嵌 SVG 缺少有效图形内容",
			AllowManualRetry: false,
		}
	}
	return "svg", raw, nil
}

// stripCSSComments 只剥离字符串之外的块注释；不完整的字符串或注释保留原文供保守校验。
func stripCSSComments(css string) string {
	var out strings.Builder
	var quote byte
	for i := 0; i < len(css); i++ {
		c := css[i]
		if quote != 0 {
			out.WriteByte(c)
			if c == '\\' && i+1 < len(css) {
				i++
				out.WriteByte(css[i])
			} else if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
		} else if c == '/' && i+1 < len(css) && css[i+1] == '*' {
			end := strings.Index(css[i+2:], "*/")
			if end < 0 {
				return css
			}
			i += end + 3
			continue
		}
		out.WriteByte(c)
	}
	if quote != 0 {
		return css
	}
	return out.String()
}

// checkSVGExternalRef 校验 SVG 外部引用；CSS 中的无害注释不参与协议检查，普通属性仍校验原文。
func checkSVGExternalRef(val string, isCSS bool) *TypstError {
	lower := strings.ToLower(val)
	cssNoComments := stripCSSComments(lower)
	if isCSS {
		lower = cssNoComments
	}
	if (!isCSS && strings.HasPrefix(strings.TrimSpace(lower), "//")) ||
		svgProtoRelCSSRe.MatchString(lower) || svgProtoRelCSSRe.MatchString(cssNoComments) {
		return &TypstError{
			Category:         "data_image_unsupported",
			Message:          "内嵌 SVG 包含自研规则拒绝的协议相对外部引用（//）",
			AllowManualRetry: true,
		}
	}
	for _, bad := range []string{"javascript:", "file:", "http://", "https://"} {
		if strings.Contains(lower, bad) || strings.Contains(cssNoComments, bad) {
			return &TypstError{
				Category:         "data_image_unsupported",
				Message:          fmt.Sprintf("内嵌 SVG 包含自研规则拒绝的属性或外部引用（%s）", bad),
				AllowManualRetry: true,
			}
		}
	}
	return nil
}

// classifyTypstFailure 按固定优先级归类编译结果：取消 → 编译/总预算超时 → 字体告警 →
// 退出码 0 时的非空/截断诊断 → 受控溢出断言 → 一般编译错误 → 无诊断崩溃。
func classifyTypstFailure(
	parentCtx, compileCtx context.Context,
	mainTypPath, stdoutStr, stderrStr string,
	stdioTruncated bool,
	runErr error,
	helperLines map[string][2]int,
) *TypstError {
	if parentCtx != nil && errors.Is(parentCtx.Err(), context.Canceled) {
		return &TypstError{
			Category:         "canceled_or_guard",
			Message:          "导出已取消",
			AllowManualRetry: false,
			Cause:            parentCtx.Err(),
		}
	}
	if parentCtx != nil && errors.Is(parentCtx.Err(), context.DeadlineExceeded) {
		return &TypstError{
			Category:         "compile_timeout",
			Message:          "导出总预算超时",
			AllowManualRetry: true,
			Cause:            parentCtx.Err(),
		}
	}
	if compileCtx != nil && errors.Is(compileCtx.Err(), context.DeadlineExceeded) {
		return &TypstError{
			Category:         "compile_timeout",
			Message:          fmt.Sprintf("自研排版编译超时（%d s）", int(typstCompileTo.Round(time.Second).Seconds())),
			AllowManualRetry: true,
			Cause:            compileCtx.Err(),
		}
	}

	combined := strings.TrimSpace(stderrStr)
	if combined == "" {
		combined = strings.TrimSpace(stdoutStr)
	}
	lowerAll := strings.ToLower(stderrStr + "\n" + stdoutStr)
	hasFontWarning := strings.Contains(lowerAll, "unknown font family")

	// 字体告警优先阻断，即使退出码为 0 也不放行成品。
	if hasFontWarning {
		return &TypstError{
			Category:         "font_warning",
			Message:          fmt.Sprintf("自研引擎报告字体告警，已拦截成品：%s", tailText(combined, 400)),
			AllowManualRetry: true,
			Cause:            runErr,
		}
	}

	if runErr == nil {
		// 只要 stderr 非空或输出发生截断，即使退出码为 0 也必须拦截成品。
		if strings.TrimSpace(stderrStr) != "" || stdioTruncated {
			msg := tailText(combined, 600)
			if msg == "" {
				msg = "诊断输出超出 64 KiB 上限被截断"
			}
			return &TypstError{
				Category:         "compile_error",
				Message:          fmt.Sprintf("自研引擎退出码为 0 但存在非空/截断诊断，按严格策略拦截成品：%s", msg),
				AllowManualRetry: true,
			}
		}
		return nil
	}

	// 受控断言的封闭清单识别（以下条件须全部满足）。
	if !stdioTruncated && strings.TrimSpace(stderrStr) != "" {
		if code, ok := matchControlledAssertion(mainTypPath, stderrStr, helperLines); ok {
			return &TypstError{
				Category:         "controlled_overflow",
				Message:          allowedControlledCodes[code],
				AllowManualRetry: true,
				Cause:            runErr,
			}
		}
	}

	if combined != "" {
		return &TypstError{
			Category:         "compile_error",
			Message:          fmt.Sprintf("自研排版编译未通过（非原稿误写判断）：%s", tailText(combined, 600)),
			AllowManualRetry: true,
			Cause:            runErr,
		}
	}

	return &TypstError{
		Category:         "compile_crash_or_bad_pdf",
		Message:          fmt.Sprintf("自研排版进程异常退出且无诊断输出：%v", runErr),
		AllowManualRetry: true,
		Cause:            runErr,
	}
}

func sameTypstFilePath(diagFile, mainTypPath string) bool {
	if mainTypPath == "" {
		return diagFile != ""
	}
	if diagFile == "" || diagFile == "-" {
		return false
	}
	norm := func(p string) string {
		p = strings.TrimPrefix(strings.TrimSpace(p), `\\?\`)
		return filepath.Clean(p)
	}
	d := norm(diagFile)
	m := norm(mainTypPath)
	if strings.EqualFold(d, m) {
		return true
	}
	// Windows 8.3 短路径或符号链接别名场景下，仅在两端均为绝对路径且解析到同一真实文件时匹配；禁止仅按文件名匹配。
	if filepath.IsAbs(d) && filepath.IsAbs(m) {
		if dAbs, err1 := resolveRealPath(d); err1 == nil {
			if mAbs, err2 := resolveRealPath(m); err2 == nil {
				return strings.EqualFold(norm(dAbs), norm(mAbs))
			}
		}
	}
	return false
}

type controlledAssertion struct {
	rawCode  string
	baseCode string
}

// parseControlledAssertions 严格校验 stderr 中每一条非空行均为可解析的 short 级 error 诊断、
// 指向 mainTypPath、带有受控 panic 错误码（允许同批出现多条受控断言，如多张宽表同时触发横向切页），
// 且每条行号均精确落入 helperLines 对应区间；混入任何非受控错误、告警或未解析杂行时整批拒认。
func parseControlledAssertions(mainTypPath, stderrStr string, helperLines map[string][2]int) ([]controlledAssertion, bool) {
	lines := strings.Split(strings.ReplaceAll(stderrStr, "\r\n", "\n"), "\n")
	const prefix = "panicked with: "
	var out []controlledAssertion
	for _, raw := range lines {
		ln := strings.TrimSpace(raw)
		if ln == "" {
			continue
		}
		m := typstShortDiagRe.FindStringSubmatch(ln)
		if m == nil {
			return nil, false
		}
		diagFile, lineNumStr, sev, msg := m[1], m[2], strings.ToLower(m[4]), strings.TrimSpace(m[5])
		if sev != "error" || !sameTypstFilePath(diagFile, mainTypPath) {
			return nil, false
		}
		lineNo, err := strconv.Atoi(lineNumStr)
		if err != nil || lineNo <= 0 {
			return nil, false
		}
		if !strings.HasPrefix(msg, prefix) {
			return nil, false
		}
		rawCode := strings.TrimSpace(strings.TrimPrefix(msg, prefix))
		baseCode := rawCode
		if idx := strings.IndexByte(rawCode, ':'); idx > 0 {
			baseCode = rawCode[:idx]
		}
		if _, allowed := allowedControlledCodes[baseCode]; !allowed && baseCode != "LIT-TBL-NEED-LANDSCAPE" {
			return nil, false
		}
		span, exists := helperLines[baseCode]
		if !exists || lineNo < span[0] || lineNo > span[1] {
			return nil, false
		}
		out = append(out, controlledAssertion{rawCode: rawCode, baseCode: baseCode})
	}
	if len(out) == 0 {
		return nil, false
	}
	return out, true
}

func matchControlledAssertion(mainTypPath, stderrStr string, helperLines map[string][2]int) (string, bool) {
	items, ok := parseControlledAssertions(mainTypPath, stderrStr, helperLines)
	if !ok || len(items) == 0 {
		return "", false
	}
	for _, item := range items {
		if _, allowed := allowedControlledCodes[item.baseCode]; !allowed {
			return "", false
		}
	}
	return items[0].baseCode, true
}

// resolveTypstLocalImage 校验本地相对图片位于 workDir 沙箱内并复制到 stagingDir/_local_images/ 下，
// 按真实路径去重，并区分源读取错误（missing_input）与目标写出错误（write_output）。
func resolveTypstLocalImage(workDir, stagingDir, raw string, copied map[string]string) (typstconv.ImageResolved, error) {
	u, err := url.Parse(render.RelativeImageURL(raw))
	if err != nil || u.Scheme != "" || u.Host != "" {
		return typstconv.ImageResolved{}, &TypstError{
			Category:         "missing_input",
			Message:          "本地图片地址无效或超出本地沙箱",
			AllowManualRetry: false,
			Cause:            err,
		}
	}
	local := filepath.FromSlash(u.Path)
	if local == "" || strings.HasPrefix(local, string(filepath.Separator)) || filepath.IsAbs(local) || strings.Contains(local, ":") {
		return typstconv.ImageResolved{}, &TypstError{
			Category:         "missing_input",
			Message:          "本地图片须指向文档工作目录内的相对路径",
			AllowManualRetry: false,
		}
	}
	rootReal, err := resolveRealPath(workDir)
	if err != nil {
		return typstconv.ImageResolved{}, &TypstError{
			Category:         "missing_input",
			Message:          fmt.Sprintf("无法解析文档工作目录：%v", err),
			AllowManualRetry: false,
			Cause:            err,
		}
	}
	resolved, err := resolveRealPath(filepath.Join(rootReal, local))
	if err != nil {
		return typstconv.ImageResolved{}, &TypstError{
			Category:         "missing_input",
			Message:          "本地图片缺失或无法访问",
			AllowManualRetry: false,
			Cause:            err,
		}
	}
	if !withinSandbox(rootReal, resolved) {
		return typstconv.ImageResolved{}, &TypstError{
			Category:         "missing_input",
			Message:          "图片路径越出工作目录边界",
			AllowManualRetry: false,
		}
	}
	st, err := os.Stat(resolved)
	if err != nil || !st.Mode().IsRegular() {
		return typstconv.ImageResolved{}, &TypstError{
			Category:         "missing_input",
			Message:          "本地图片缺失或不是普通文件",
			AllowManualRetry: false,
			Cause:            err,
		}
	}

	relClean := filepath.Clean(local)
	if !withinSandbox(stagingDir, filepath.Join(stagingDir, relClean)) {
		return typstconv.ImageResolved{}, &TypstError{
			Category:         "missing_input",
			Message:          "图片暂存路径越界",
			AllowManualRetry: false,
		}
	}
	if relOut, ok := copied[resolved]; ok {
		return typstconv.ImageResolved{TypstPath: relOut}, nil
	}
	// 统一暂存到 _local_images/img-NNN.<ext>，与 _data_images/ 及 main.typ 隔离，避免重名覆盖。
	ext := strings.ToLower(filepath.Ext(relClean))
	if ext == "" {
		ext = strings.ToLower(filepath.Ext(resolved))
	}
	if !safeImageExtRe.MatchString(ext) {
		ext = ""
	}
	slashRel := fmt.Sprintf("_local_images/img-%03d%s", len(copied)+1, ext)
	dst := filepath.Join(stagingDir, filepath.FromSlash(slashRel))
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return typstconv.ImageResolved{}, &TypstError{
			Category:         "write_output",
			Message:          fmt.Sprintf("创建本地图片暂存目录失败：%v", err),
			AllowManualRetry: true,
			Cause:            err,
		}
	}
	if isWrite, err := copyRegularFile(resolved, dst); err != nil {
		if isWrite {
			return typstconv.ImageResolved{}, &TypstError{
				Category:         "write_output",
				Message:          fmt.Sprintf("写入本地图片暂存文件失败：%v", err),
				AllowManualRetry: true,
				Cause:            err,
			}
		}
		return typstconv.ImageResolved{}, &TypstError{
			Category:         "missing_input",
			Message:          fmt.Sprintf("读取本地图片失败：%v", err),
			AllowManualRetry: false,
			Cause:            err,
		}
	}
	copied[resolved] = slashRel
	return typstconv.ImageResolved{TypstPath: slashRel}, nil
}

func resolveRealPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	var tail []string
	for {
		r, e := filepath.EvalSymlinks(abs)
		if e == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				r = filepath.Join(r, tail[i])
			}
			return filepath.Clean(r), nil
		}
		if !os.IsNotExist(e) {
			return "", e
		}
		parent := filepath.Dir(abs)
		if parent == abs {
			return "", e
		}
		tail = append(tail, filepath.Base(abs))
		abs = parent
	}
}

func withinSandbox(root, target string) bool {
	rel, err := filepath.Rel(strings.ToLower(root), strings.ToLower(target))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func copyRegularFile(src, dst string) (isWrite bool, err error) {
	in, err := os.Open(src)
	if err != nil {
		return false, err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return true, err
	}
	buf := make([]byte, 32*1024)
	for {
		nr, rErr := in.Read(buf)
		if nr > 0 {
			nw, wErr := out.Write(buf[:nr])
			if wErr != nil {
				_ = out.Close()
				return true, wErr
			}
			if nw != nr {
				_ = out.Close()
				return true, io.ErrShortWrite
			}
		}
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			_ = out.Close()
			return false, rErr
		}
	}
	if clErr := out.Close(); clErr != nil {
		return true, clErr
	}
	return false, nil
}

// runTypstMarkdownWorker 执行单次自研 Markdown → Typst → PDF 导出：校验引擎与字体、暂存隔离图片、
// 编译并校验成品 PDF，再以可选 eval 查询过小公式数（仅父 ctx 结束时中止并删除 PDF）。
func runTypstMarkdownWorker(ctx context.Context, req workerRequest, report *ExportReport, warn func(string), logf func(string)) (ExportReport, error) {
	start := time.Now()
	if report == nil {
		report = &ExportReport{Engine: EngineTypst}
	}
	report.Engine = EngineTypst
	typRep := &TypstReport{}
	report.Typst = typRep
	failWith := func(te *TypstError) (ExportReport, error) {
		report.FormulaErrorsKnown = false
		if te != nil {
			typRep.ErrorCategory = te.Category
			typRep.AllowManualRetry = te.AllowManualRetry
			switch te.Category {
			case "controlled_overflow":
				report.AddDiagnostic(ContentDiagnostic{
					Code:     "layout_overflow",
					Severity: "blocking",
					Count:    1,
					Summary:  "排版越界，拒绝交付裁剪成品",
				})
			case "missing_input":
				report.AddDiagnostic(ContentDiagnostic{
					Code:     "missing_asset",
					Severity: "blocking",
					Count:    1,
					Summary:  "导出所需的输入或资源缺失",
				})
			}
			// 工人进程不自行推断用户取消原因；若为外层监督器取消，由监督器写入权威 CancelReason。
			report.Failure = BuildFailureRecordWithCancel(EngineTypst, req.Options.TaskID, te, *report, CancelReasonNone, te.Category == "compile_timeout", 1, 0, false, false)
		}
		report.ElapsedMS = time.Since(start).Milliseconds()
		return *report, te
	}

	if req.Options.Render.TwoColumn {
		return failWith(&TypstError{
			Category:         "entry_rejected",
			Message:          "自研排版引擎暂不支持双栏排版（已拒绝 two_column=true）",
			AllowManualRetry: false,
		})
	}

	typstBin, err := FindTypstBin(ctx)
	if err != nil {
		var te *TypstError
		if errors.As(err, &te) {
			return failWith(te)
		}
		return failWith(&TypstError{Category: "engine_unavailable", Message: err.Error(), AllowManualRetry: true, Cause: err})
	}

	rawBytes, err := os.ReadFile(req.Input)
	if err != nil {
		return failWith(&TypstError{
			Category:         "missing_input",
			Message:          fmt.Sprintf("读取待排版 Markdown 失败：%v", err),
			AllowManualRetry: false,
			Cause:            err,
		})
	}
	normalizedMD, repairs := repair.NormalizeStructure(string(rawBytes))
	if repairs.Tables+repairs.AlgoBlocks+repairs.Syms+repairs.SupSub > 0 {
		logf(fmt.Sprintf("排版前结构还原：表格 %d，算法块 %d，公式 %d，上下标 %d", repairs.Tables, repairs.AlgoBlocks, repairs.Syms, repairs.SupSub))
	}
	if rejErr := report.CheckTableInput(repairs); rejErr != nil {
		return failWith(&TypstError{
			Category:         "entry_rejected",
			Message:          rejErr.Error(),
			AllowManualRetry: false,
			Cause:            rejErr,
		})
	}
	srcDmg := applySourceDamageDiagnostics(normalizedMD, report, warn)

	tOpts := TypstOptions{}
	if req.Options.Typst != nil {
		tOpts = *req.Options.Typst
	}
	preset, customFamily, fontStack, err := prepareTypstFontBridge(ctx, typstBin, req.Root, tOpts, req.Options.UserFontsDir)
	if err != nil {
		var te *TypstError
		if errors.As(err, &te) {
			return failWith(te)
		}
		return failWith(&TypstError{Category: "missing_primary_font", Message: err.Error(), AllowManualRetry: true, Cause: err})
	}

	workStaging := filepath.Join(req.Root, "typst-work")
	pkgDir := filepath.Join(req.Root, "typst-pkg")
	cacheDir := filepath.Join(req.Root, "typst-cache")
	tmpDir := filepath.Join(req.Root, "typst-tmp")
	for _, d := range []string{workStaging, pkgDir, cacheDir, tmpDir} {
		if mkErr := os.MkdirAll(d, 0o700); mkErr != nil {
			return failWith(&TypstError{Category: "write_output", Message: mkErr.Error(), AllowManualRetry: true, Cause: mkErr})
		}
	}

	ts := time.Now().Unix()
	if tOpts.CreationTimestamp != nil {
		ts = *tOpts.CreationTimestamp
	}
	env := typstCommandEnv(tmpDir, pkgDir, cacheDir, os.Environ())
	mainTyp := filepath.Join(workStaging, "main.typ")

	landscapeTables := map[int]bool{}
	cellMathRawFallback := map[int]bool{}
	var convRes typstconv.DocResult
	var cmdRes typstCmdResult
	var pendingWarns []string
	var landscapeWarns []string

	const maxAdaptivePasses = 16
	// compileArgs 保留最后一次编译的完整命令：文字边界门禁拒绝后的两遍法重排须用同一命令重编译。
	var compileArgs []string
	convertMD := func(breakTokens map[string]bool) (typstconv.DocResult, error) {
		copied := make(map[string]string)
		dataSeq := 0
		var imageErr error
		res, convErr := typstconv.Convert(normalizedMD, typstconv.DocOptions{
			FormulaFallback:      tOpts.FormulaFallback,
			Render:               req.Options.Render,
			FontPreset:           preset,
			CustomFontFamily:     customFamily,
			FontStack:            fontStack,
			LandscapeTables:      landscapeTables,
			PreferReadableTables: true,
			CellMathRawFallback:  cellMathRawFallback,
			BreakTokens:          breakTokens,
			ResolveImage: func(src string) (typstconv.ImageResolved, error) {
				lower := strings.ToLower(strings.TrimSpace(src))
				if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "//") {
					return typstconv.ImageResolved{SkipNetwork: true}, nil
				}
				if strings.HasPrefix(lower, "data:") {
					ext, imgBytes, te := decodeDataImage(src)
					if te != nil {
						imageErr = te
						return typstconv.ImageResolved{}, te
					}
					dataSeq++
					relName := fmt.Sprintf("_data_images/img-%03d.%s", dataSeq, ext)
					dst := filepath.Join(workStaging, filepath.FromSlash(relName))
					if mkErr := os.MkdirAll(filepath.Dir(dst), 0o700); mkErr != nil {
						te := &TypstError{
							Category:         "write_output",
							Message:          fmt.Sprintf("创建内嵌图片暂存目录失败：%v", mkErr),
							AllowManualRetry: true,
							Cause:            mkErr,
						}
						imageErr = te
						return typstconv.ImageResolved{}, te
					}
					if wErr := os.WriteFile(dst, imgBytes, 0o600); wErr != nil {
						te := &TypstError{
							Category:         "write_output",
							Message:          fmt.Sprintf("写入内嵌图片暂存文件失败：%v", wErr),
							AllowManualRetry: true,
							Cause:            wErr,
						}
						imageErr = te
						return typstconv.ImageResolved{}, te
					}
					return typstconv.ImageResolved{TypstPath: relName, DataImage: true}, nil
				}
				resolved, rErr := resolveTypstLocalImage(req.WorkDir, workStaging, src, copied)
				if rErr != nil {
					imageErr = rErr
					return typstconv.ImageResolved{}, rErr
				}
				return resolved, nil
			},
		})
		if imageErr != nil && convErr == nil {
			convErr = imageErr
		}
		return res, convErr
	}
	for attempt := 0; attempt < maxAdaptivePasses; attempt++ {
		pendingWarns = pendingWarns[:0]
		var convErr error
		convRes, convErr = convertMD(nil)
		// 无论转换成功与否，先回填已采集的统计与字体核查结论，不因提前失败而丢失报告上下文。
		report.Scientific = &convRes.Stats.Scientific
		report.FormulaErrors = convRes.Stats.FormulaErrors
		report.FormulaErrorsKnown = convRes.Stats.FormulaErrorsKnown && convErr == nil
		typRep.FormulaFallbacks = convRes.Stats.FormulaFallbacks
		typRep.FontDecisions = convRes.Stats.FontDecisions
		typRep.MissingGlyphCount = convRes.Stats.MissingGlyphCount
		typRep.MissingGlyphSamples = convRes.Stats.MissingGlyphSamples
		typRep.NetworkImagesSkipped = convRes.Stats.NetworkImagesSkipped
		typRep.DataImages = convRes.Stats.DataImages
		typRep.BoldStrokedRuns = convRes.Stats.BoldStrokedRuns
		typRep.BoldUncoveredChars = convRes.Stats.BoldUncoveredChars

		if typRep.FormulaFallbacks > 0 {
			pendingWarns = append(pendingWarns, fmt.Sprintf("Typst 异常公式标红继续导出：%d 条不支持或过宽的公式已用红色标记并保留源码，请核对原文", typRep.FormulaFallbacks))
		}
		landIDs := make([]int, 0, len(landscapeTables))
		for tidx, flipped := range landscapeTables {
			if flipped {
				landIDs = append(landIDs, tidx)
			}
		}
		sort.Ints(landIDs)
		// 容器内的表切不了横页（#page 不能嵌在引用块、列表里），不能报成“已局部切换为横向宽页”；
		// 它们由循环结束后的 typst_landscape_container_unsupported 告警统一说明。
		unsupportedNow := make(map[int]bool, len(convRes.LandscapeUnsupported))
		for _, tidx := range convRes.LandscapeUnsupported {
			unsupportedNow[tidx] = true
		}
		landscapeWarns = nil
		for _, tidx := range landIDs {
			if unsupportedNow[tidx] {
				continue
			}
			landscapeWarns = append(landscapeWarns, fmt.Sprintf("第 %d 张表格超出竖页可用宽度，已局部切换为横向宽页保留完整性", tidx+1))
		}
		pendingWarns = append(pendingWarns, convRes.Stats.Warnings...)

		if convErr != nil {
			if convRes.Stats.TableIncomplete {
				report.AddDiagnostic(ContentDiagnostic{
					Code:     "table_truncated",
					Severity: "blocking",
					Count:    1,
					Summary:  "表格结构不完整，已拒绝导出",
				})
				for _, pw := range pendingWarns {
					warn(pw)
				}
				return failWith(&TypstError{
					Category:         "entry_rejected",
					Message:          "表格结构不完整，已拒绝导出",
					AllowManualRetry: false,
					Cause:            convErr,
				})
			}
			for _, pw := range pendingWarns {
				warn(pw)
			}
			var te *TypstError
			if errors.As(convErr, &te) {
				return failWith(te)
			}
			return failWith(&TypstError{
				Category:         "formula_unsupported",
				Message:          conversionFailureMessage(convErr),
				AllowManualRetry: true,
				Cause:            convErr,
			})
		}

		if err := os.WriteFile(mainTyp, []byte(convRes.Typst), 0o600); err != nil {
			for _, pw := range pendingWarns {
				warn(pw)
			}
			return failWith(&TypstError{
				Category:         "write_output",
				Message:          fmt.Sprintf("写入 Typst 暂存源文件失败：%v", err),
				AllowManualRetry: true,
				Cause:            err,
			})
		}

		compileArgs = []string{"compile", "--root", workStaging}
		if preset == "custom" {
			compileArgs = append(compileArgs, "--font-path", filepath.Join(req.Root, "typst-fonts"))
		}
		compileArgs = append(compileArgs,
			"--package-path", pkgDir,
			"--package-cache-path", cacheDir,
			"--creation-timestamp", strconv.FormatInt(ts, 10),
			"--diagnostic-format", "short",
			mainTyp,
			req.OutPDF,
		)

		attemptCtx, cancelAttempt := context.WithTimeout(ctx, typstCompileTo)
		cmdRes = typstRunCmdFn(attemptCtx, typstBin, compileArgs, env, "")
		attemptTimedOut := errors.Is(attemptCtx.Err(), context.DeadlineExceeded)
		cancelAttempt()
		typRep.StdioTruncated = cmdRes.stdioTruncated
		if attemptTimedOut {
			evalTimedOutCtx, cancelTimedOut := context.WithDeadline(ctx, time.Now().Add(-time.Second))
			te := classifyTypstFailure(ctx, evalTimedOutCtx, mainTyp, cmdRes.stdout, cmdRes.stderr, cmdRes.stdioTruncated, cmdRes.err, convRes.HelperLines)
			cancelTimedOut()
			if te != nil {
				recordTypstPreCompileDiagnostics(report, convRes, cmdRes.stdioTruncated, srcDmg, pendingWarns, warn)
				reportTypstLandscapeContainer(report, convRes, nil, warn)
				_ = os.Remove(req.OutPDF)
				return failWith(te)
			}
		}

		if !cmdRes.stdioTruncated && cmdRes.err != nil && attempt+1 < maxAdaptivePasses {
			if items, matched := parseControlledAssertions(mainTyp, cmdRes.stderr, convRes.HelperLines); matched {
				allActionable := true
				var addLandscape []int
				var addRawFallback []int
				for _, item := range items {
					switch item.baseCode {
					case "LIT-TBL-NEED-LANDSCAPE":
						tidx, pErr := strconv.Atoi(strings.TrimPrefix(item.rawCode, "LIT-TBL-NEED-LANDSCAPE:"))
						if pErr != nil || tidx < 0 {
							allActionable = false
						} else if !landscapeTables[tidx] {
							addLandscape = append(addLandscape, tidx)
						}
					case "LIT-TBL-MATH-OVERFLOW":
						if !tOpts.FormulaFallback {
							allActionable = false
							break
						}
						rest := strings.TrimPrefix(item.rawCode, "LIT-TBL-MATH-OVERFLOW:")
						if _, midStr, okCut := strings.Cut(rest, ":"); !okCut {
							allActionable = false
						} else if mid, pErr := strconv.Atoi(midStr); pErr != nil || mid < 0 {
							allActionable = false
						} else if !cellMathRawFallback[mid] {
							addRawFallback = append(addRawFallback, mid)
						}
					default:
						allActionable = false
					}
					if !allActionable {
						break
					}
				}
				if allActionable && (len(addLandscape) > 0 || len(addRawFallback) > 0) {
					for _, tidx := range addLandscape {
						landscapeTables[tidx] = true
					}
					for _, mid := range addRawFallback {
						cellMathRawFallback[mid] = true
					}
					continue
				}
			}
		}
		break
	}

	recordTypstPreCompileDiagnostics(report, convRes, cmdRes.stdioTruncated, srcDmg, pendingWarns, warn)
	// 容器内切不了横页的宽表：明示限制。公式编号的统计要等下面的 eval 查询，
	// 编译或成品校验失败时只认“实际请求过横页”的那一类，不让已知的限制随失败一起丢失。
	reportLandscapeContainer := func(smallCells []int) {
		reportTypstLandscapeContainer(report, convRes, smallCells, warn)
	}

	if te := classifyTypstFailure(ctx, ctx, mainTyp, cmdRes.stdout, cmdRes.stderr, cmdRes.stdioTruncated, cmdRes.err, convRes.HelperLines); te != nil {
		reportLandscapeContainer(nil)
		_ = os.Remove(req.OutPDF)
		return failWith(te)
	}

	if err := validateFinishedPDF(req.OutPDF); err != nil {
		reportLandscapeContainer(nil)
		_ = os.Remove(req.OutPDF)
		return failWith(&TypstError{
			Category:         "compile_crash_or_bad_pdf",
			Message:          fmt.Sprintf("自研成品 PDF 校验未通过：%v", err),
			AllowManualRetry: true,
			Cause:            err,
		})
	}
	pages, pageErr := typstPageCount(ctx, req.OutPDF)
	if pageErr != nil || pages < 1 {
		reportLandscapeContainer(nil)
		_ = os.Remove(req.OutPDF)
		return failWith(&TypstError{
			Category:         "compile_crash_or_bad_pdf",
			Message:          fmt.Sprintf("自研成品页数异常（pages=%d, err=%v）", pages, pageErr),
			AllowManualRetry: true,
			Cause:            pageErr,
		})
	}
	if err := typstCheckTextBounds(ctx, req.OutPDF); err != nil {
		// 两遍法：文字越界被拒绝后，仅对越界的纯文本长串补换行机会并用同一命令重编译一次，
		// 第二次仍由同一门禁判定；其余拒绝原因（超时、取消）不重试。
		var overflow *pdftext.TextBoundsError
		if errors.As(err, &overflow) && ctx.Err() == nil {
			if retried, secondErr := typstSecondPassWithBreaks(ctx, req, typstBin, mainTyp, compileArgs, env, convertMD, report, warn, err); retried {
				err = secondErr
			}
		}
		if err != nil {
			reportLandscapeContainer(nil)
			_ = os.Remove(req.OutPDF)
			te := &TypstError{
				Category:         "compile_crash_or_bad_pdf",
				Message:          fmt.Sprintf("自研成品文字边界校验未通过：%v", err),
				AllowManualRetry: true,
				Cause:            err,
			}
			if ctx.Err() != nil {
				te.Cause = ctx.Err()
			}
			switch {
			case errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded):
				te.Category, te.Message = "compile_timeout", "导出总预算超时"
			case errors.Is(ctx.Err(), context.Canceled) || errors.Is(err, context.Canceled):
				te.Category, te.Message, te.AllowManualRetry = "canceled_or_guard", "导出已取消", false
			case errors.As(err, &overflow):
				te.Category, te.Message = "controlled_overflow", fmt.Sprintf("自研成品存在文字裁切，已拒绝交付：%v", err)
			}
			return failWith(te)
		}
	}
	// 仅在 PDF 编译与完印校验通过后才记录“已局部切换为横向宽页”，避免失败或超时路径误报。
	for _, lw := range landscapeWarns {
		warn(lw)
	}
	if switched := len(landscapeTables) - len(convRes.LandscapeUnsupported); switched > 0 {
		report.AddDiagnostic(ContentDiagnostic{
			Code:     "table_landscape",
			Severity: "info",
			Count:    switched,
			Summary:  fmt.Sprintf("%d 张宽表已局部切换为横向宽页", switched),
		})
	}

	if convRes.Stats.DisplayFormulas == 0 && convRes.Stats.Tables == 0 {
		typRep.SmallFormulasKnown = true
	} else {
		// 单次有界查询；共享同一编号的多页重复表头或跨行单元格按源码 ID 去重。
		// 第三项带回字号偏小的表内公式编号，第四项带回过宽降级为红色源码的行间公式条数。
		evalArgs := []string{"eval", "--format", "json", "(query(<lit-small-formula>).len(), query(<lit-small-cell>).map(it => it.value).dedup().len(), query(<lit-small-cell>).map(it => it.value).dedup(), query(<lit-disp-fallback>).len())", "--in", mainTyp, "--root", workStaging}
		if preset == "custom" {
			evalArgs = append(evalArgs, "--font-path", filepath.Join(req.Root, "typst-fonts"))
		}
		evalArgs = append(evalArgs,
			"--package-path", pkgDir,
			"--package-cache-path", cacheDir,
			"--diagnostic-format", "short",
		)
		evalCtx, cancelEval := context.WithTimeout(ctx, typstCompileTo)
		defer cancelEval()
		evalRes := typstRunCmdFn(evalCtx, typstBin, evalArgs, env, "")
		if ctx.Err() != nil {
			reportLandscapeContainer(nil)
			_ = os.Remove(req.OutPDF)
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return failWith(&TypstError{
					Category:         "compile_timeout",
					Message:          "导出总预算超时",
					AllowManualRetry: true,
					Cause:            ctx.Err(),
				})
			}
			return failWith(&TypstError{
				Category:         "canceled_or_guard",
				Message:          "导出已取消",
				AllowManualRetry: false,
				Cause:            ctx.Err(),
			})
		}
		var quality tableMathQuality
		sizes, ok := parseFormulaSizeReport(evalRes, convRes.Stats.TableMath)
		if ok {
			typRep.SmallFormulasKnown = true
			typRep.SmallFormulas = sizes.Display + sizes.Small
			quality.Small = sizes.Small
			if sizes.DispFallbacks > 0 {
				report.FormulaErrors += sizes.DispFallbacks
				typRep.FormulaFallbacks += sizes.DispFallbacks
				warn(fmt.Sprintf("Typst 过宽公式降级导出：%d 条过宽行间公式已用红色标记并保留源码，请核对原文", sizes.DispFallbacks))
			}
			if sizes.Display > 0 {
				warn(fmt.Sprintf("有 %d 条过宽行间公式已缩放到 55%% 以下（建议复核可读性）", sizes.Display))
			}
		} else {
			quality.Unknown = convRes.Stats.TableMath
			if tOpts.FormulaFallback && convRes.Stats.DisplayFormulas > 0 {
				report.FormulaErrorsKnown = false
			}
			warn("公式缩放比例统计未完成，未能确认是否存在小字号公式")
		}
		quality.report(report, warn)
		reportLandscapeContainer(sizes.SmallCells)
	}
	if convRes.Stats.MissingGlyphCount > 0 {
		var remainSamples []string
		for _, s := range convRes.Stats.MissingGlyphSamples {
			r, sz := utf8.DecodeRuneInString(s)
			if !(r == utf8.RuneError && sz <= 1) && srcDmg.CoordRunes[r] {
				continue
			}
			remainSamples = append(remainSamples, s)
		}
		if coords := findGlyphSampleCoords(normalizedMD, remainSamples); len(coords) > 0 {
			warn(fmt.Sprintf("缺字位置线索：%s（请对照原 PDF）", strings.Join(coords, "；")))
		}
	}
	if report.FormulaErrors > 0 {
		warnFormulaDamageCoords(normalizedMD, warn)
	}

	report.ElapsedMS = time.Since(start).Milliseconds()
	return *report, nil
}

// typstLandscapeContainerSummary 是容器内宽表切不了横页时给用户的固定说明。
const typstLandscapeContainerSummary = "Typst 暂不支持引用块或列表内宽表的局部横页；可将表格移到容器外，或手动选择其他引擎。"

// recordTypstPreCompileDiagnostics 汇总不依赖成品 eval 的排版警告与诊断，供正常收尾与编译超时路径共用。
func recordTypstPreCompileDiagnostics(report *ExportReport, convRes typstconv.DocResult, stdioTruncated bool, srcDmg sourceDamageSummary, pendingWarns []string, warn func(string)) {
	for _, pw := range pendingWarns {
		warn(pw)
	}
	if stdioTruncated {
		warn("自研引擎输出超过 64 KiB 上限，已截断保留前半部诊断")
	}
	if convRes.Stats.MissingGlyphCount > 0 {
		warn(fmt.Sprintf("字形覆盖检查发现 %d 处字符未被已配置字体族覆盖（样例：%s），成品中将使用系统回退或可能缺字",
			convRes.Stats.MissingGlyphCount, strings.Join(convRes.Stats.MissingGlyphSamples, " ")))
	}
	if convRes.Stats.BoldUncoveredChars > 0 {
		warn(fmt.Sprintf("有 %d 个加粗字符不由已配置字体提供，未能描边模拟（保持常规显示）", convRes.Stats.BoldUncoveredChars))
	}
	if convRes.Stats.NetworkImagesSkipped > 0 {
		warn(fmt.Sprintf("已按安全策略跳过 %d 处网络图片", convRes.Stats.NetworkImagesSkipped))
	}
	if convRes.Stats.TexAffected > 0 {
		warn(fmt.Sprintf("公式窄清洗：受影响公式 %d 处", convRes.Stats.TexAffected))
	}
	if convRes.Stats.RawHTMLOmitted > 0 {
		warn(fmt.Sprintf("原始HTML安全过滤 %d 处", convRes.Stats.RawHTMLOmitted))
		report.AddDiagnostic(ContentDiagnostic{
			Code:     "raw_html_omitted",
			Severity: "warning",
			Count:    convRes.Stats.RawHTMLOmitted,
			Summary:  fmt.Sprintf("原始 HTML 安全过滤 %d 处，请核对正文完整性", convRes.Stats.RawHTMLOmitted),
		})
	}
	if convRes.Stats.Scientific.Unresolved+convRes.Stats.Scientific.UnboundLabels > 0 {
		report.AddDiagnostic(ContentDiagnostic{
			Code:     "unresolved_reference",
			Severity: "warning",
			Count:    convRes.Stats.Scientific.Unresolved + convRes.Stats.Scientific.UnboundLabels,
			Summary:  fmt.Sprintf("%d 处引用、%d 处标签无法唯一匹配显式编号，未猜测编号", convRes.Stats.Scientific.Unresolved, convRes.Stats.Scientific.UnboundLabels),
		})
	}
	if convRes.Stats.Scientific.DuplicateNumbers > 0 {
		report.AddDiagnostic(ContentDiagnostic{
			Code:     "duplicate_equation_number",
			Severity: "warning",
			Count:    convRes.Stats.Scientific.DuplicateNumbers,
			Summary:  fmt.Sprintf("检测到 %d 处显式公式编号重复，请核对原文 \\tag 编号唯一性", convRes.Stats.Scientific.DuplicateNumbers),
		})
	}
	if convRes.Stats.Scientific.Unhandled > 0 {
		report.AddDiagnostic(ContentDiagnostic{
			Code:     "unhandled_scientific",
			Severity: "warning",
			Count:    convRes.Stats.Scientific.Unhandled,
			Summary:  fmt.Sprintf("%d 条公式含未覆盖专业命令，未强行改写", convRes.Stats.Scientific.Unhandled),
		})
	}
	report.addFigureWarnings(convRes.Stats.FigureWarnings)
	if len(convRes.Stats.TableDegradedWarnings) > 0 {
		report.AddDiagnostic(ContentDiagnostic{
			Code:     "table_degraded",
			Severity: "warning",
			Count:    len(convRes.Stats.TableDegradedWarnings),
			Summary:  convRes.Stats.TableDegradedWarnings[0],
		})
	}
	// Typst 的 MissingGlyphCount 仅覆盖已校验字体栈的正文区；互补合并未校验正文的来源损伤与数学区损伤。
	proseMissing := convRes.Stats.MissingGlyphCount
	if srcDmg.ProseGlyphCount > proseMissing {
		proseMissing = srcDmg.ProseGlyphCount
	}
	totalGlyphs := proseMissing + srcDmg.MathGlyphCount
	if totalGlyphs > 0 {
		report.AddDiagnostic(ContentDiagnostic{
			Code:     "missing_glyphs",
			Severity: "warning",
			Count:    totalGlyphs,
			Summary:  fmt.Sprintf("发现 %d 处字形缺失", totalGlyphs),
		})
	}
}

func reportTypstLandscapeContainer(report *ExportReport, convRes typstconv.DocResult, smallCells []int, warn func(string)) {
	ids := landscapeContainerUnsupported(convRes, smallCells)
	if len(ids) == 0 {
		return
	}
	report.AddDiagnostic(ContentDiagnostic{
		Code:     "typst_landscape_container_unsupported",
		Severity: "warning",
		Count:    len(ids),
		Summary:  typstLandscapeContainerSummary,
	})
	warn(fmt.Sprintf("%s（共 %d 张表）", typstLandscapeContainerSummary, len(ids)))
}

// formulaSizeReport 是一次 eval 查询的完整读数：过宽行间公式数、字号偏小的表内公式数、
// 这些偏小公式的编号（Typst 源码里 fitcellmath 的 mid，已去重），以及过宽降级为源码的行间公式数。
type formulaSizeReport struct {
	Display       int
	Small         int
	SmallCells    []int
	DispFallbacks int
}

// parseFormulaSizeReport 解析 eval 的四元组输出。前两项沿用 parseFormulaSizes 的全部校验；
// 第三项必须与第二项自洽（个数相同、编号在范围内、不重复）；第四项为非负整数。
// 任何一处不规范都整体不采信，按“未能确认表内公式字号”处理。
func parseFormulaSizeReport(res typstCmdResult, cellCount int) (formulaSizeReport, bool) {
	var tuple []json.RawMessage
	if json.Unmarshal([]byte(res.stdout), &tuple) != nil || len(tuple) != 4 {
		return formulaSizeReport{}, false
	}
	pair := res
	pair.stdout = "[" + string(tuple[0]) + "," + string(tuple[1]) + "]"
	display, small, ok := parseFormulaSizes(pair, cellCount)
	if !ok {
		return formulaSizeReport{}, false
	}
	var cells []*int
	if json.Unmarshal(tuple[2], &cells) != nil || len(cells) != small {
		return formulaSizeReport{}, false
	}
	var dispFallbacks *int
	if json.Unmarshal(tuple[3], &dispFallbacks) != nil || dispFallbacks == nil || *dispFallbacks < 0 {
		return formulaSizeReport{}, false
	}
	seen := make(map[int]bool, len(cells))
	out := formulaSizeReport{
		Display:       display,
		Small:         small,
		SmallCells:    make([]int, 0, len(cells)),
		DispFallbacks: *dispFallbacks,
	}
	for _, cell := range cells {
		if cell == nil || *cell < 0 || *cell >= cellCount || seen[*cell] {
			return formulaSizeReport{}, false
		}
		seen[*cell] = true
		out.SmallCells = append(out.SmallCells, *cell)
	}
	return out, true
}

// landscapeContainerUnsupported 汇总“位于容器内、无法局部切换横页”的表编号（升序、去重）：
// 实际请求过横页的表，加上含字号偏小公式的容器内表。偏小的口径沿用 table_math_small，
// 不另立阈值。smallCells 是 eval 查到的偏小公式编号；查询没完成时传 nil，此时只认前一类。
// 顶层表即使公式偏小也不计入——它们能切横页，偏小是切换后仍偏小，由 table_math_small 说明。
func landscapeContainerUnsupported(res typstconv.DocResult, smallCells []int) []int {
	seen := make(map[int]bool, len(res.LandscapeUnsupported)+len(smallCells))
	var ids []int
	for _, tbl := range res.LandscapeUnsupported {
		if !seen[tbl] {
			seen[tbl] = true
			ids = append(ids, tbl)
		}
	}
	inContainer := make(map[int]bool, len(res.ContainerTables))
	for _, tbl := range res.ContainerTables {
		inContainer[tbl] = true
	}
	for _, mid := range smallCells {
		if mid < 0 || mid >= len(res.CellMathTable) {
			continue
		}
		tbl := res.CellMathTable[mid]
		if inContainer[tbl] && !seen[tbl] {
			seen[tbl] = true
			ids = append(ids, tbl)
		}
	}
	sort.Ints(ids)
	return ids
}

func parseFormulaSizes(res typstCmdResult, cellCount int) (int, int, bool) {
	var counts []*int
	if res.err != nil || res.stdioTruncated || strings.TrimSpace(res.stderr) != "" ||
		json.Unmarshal([]byte(res.stdout), &counts) != nil || len(counts) != 2 || counts[0] == nil || counts[1] == nil ||
		*counts[0] < 0 || *counts[1] < 0 || *counts[1] > cellCount {
		return 0, 0, false
	}
	return *counts[0], *counts[1], true
}

// The conversion error may contain a TeX snippet, a path, or an inline
// image. Keep that only in the in-process cause, not the worker event.
func conversionFailureMessage(err error) string {
	var ce *typstconv.ConvertError
	if errors.As(err, &ce) && (ce.HasPos || ce.Pos > 0) {
		return fmt.Sprintf("自研转换未能完成：此公式暂不支持（公式内位置偏移 %d），未生成 PDF", ce.Pos)
	}
	return "自研转换未能完成：存在不支持的内容或无法确认内容完整性，未生成 PDF"
}
