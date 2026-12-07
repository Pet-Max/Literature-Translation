package export

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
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
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"golang.org/x/image/webp"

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

var allowedControlledCodes = map[string]string{
	"LIT-DISP-OVERFLOW": "行间公式过宽，缩至 6 px 下限仍无法容纳",
	"LIT-CODE-OVERFLOW": "代码块单行过长，缩至 6 px 下限仍无法容纳",
	"LIT-IMG-OVERFLOW":  "图片超出页面可用高度上限",
	"LIT-TBL-OVERFLOW":  "长表超出本版自适应能力",
}

var (
	typstShortDiagRe = regexp.MustCompile(`^(.+?):(\d+):(\d+):\s*(error|warning):\s*(.+)$`)
	safeImageExtRe   = regexp.MustCompile(`^\.[a-z0-9]{1,10}$`)
	svgProtoRelCSSRe = regexp.MustCompile(`(?:url\s*\(|@import\b)\s*['"]?\s*//`)
)

// TypstOptions 描述一次自研导出请求的引擎专属选项（脱离 CSS 字体栈解析）。
type TypstOptions struct {
	FontPreset        string `json:"font_preset,omitempty"`        // "songti" | "heiti" | "custom"
	CustomFontName    string `json:"custom_font_name,omitempty"`   // 导入字体内部名或期望族名提示
	CustomFontFile    string `json:"custom_font_file,omitempty"`   // 位于 UserFontsDir 中的物理文件名
	CreationTimestamp *int64 `json:"creation_timestamp,omitempty"` // 固定时间戳（秒），nil 时取当前时间
}

// TypstReport 记录自研导出产物与诊断摘要。
type TypstReport struct {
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
	if err != nil && strings.Contains(err.Error(), "资源保护") {
		return false, "触发系统内存资源保护，不能启动浏览器重导"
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
	typstExecPathFn = os.Executable
	typstLookPathFn = exec.LookPath
	typstVerifyFn   = verifyTypstBinary
	typstCompileTo  = typstCompileTimeout
	typstRunCmdFn   = runTypstSubprocess
	typstPageCount  = api.PageCountFile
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
		stack = typstconv.DefaultFontStack("songti", "", "")
		applyEngineVariantsToStack(stack, installed)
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
		stack = typstconv.DefaultFontStack("heiti", "", "")
		applyEngineVariantsToStack(stack, installed)
	case "custom":
		baseStack := typstconv.DefaultFontStack("songti", "", "")
		applyEngineVariantsToStack(baseStack, installed)
		faces := []typstconv.FontFace{customFace}
		for _, fb := range baseStack.Faces {
			if installed[strings.ToLower(fb.Family)] != nil {
				faces = append(faces, fb)
			}
		}
		stack = &typstconv.FontStack{Faces: faces}
	}
	return preset, customFamily, stack, nil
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
		cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
		_ = cfg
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

// matchControlledAssertion 仅当 stderr 为单条可解析的 short 级 error 诊断、指向 mainTypPath、
// 错误码位于 allowedControlledCodes 且行号落入 helperLines 对应区间时返回受控断言码。
func matchControlledAssertion(mainTypPath, stderrStr string, helperLines map[string][2]int) (string, bool) {
	lines := strings.Split(strings.ReplaceAll(stderrStr, "\r\n", "\n"), "\n")
	var errorDiags [][2]string // {lineStr, message}
	for _, raw := range lines {
		ln := strings.TrimSpace(raw)
		if ln == "" {
			continue
		}
		m := typstShortDiagRe.FindStringSubmatch(ln)
		if m == nil {
			// 任何无法按 short 诊断格式解析的非空行都退出受控断言识别，避免混杂异常被误归类。
			return "", false
		}
		diagFile, lineNumStr, sev, msg := m[1], m[2], strings.ToLower(m[4]), strings.TrimSpace(m[5])
		if sev != "error" {
			return "", false
		}
		if !sameTypstFilePath(diagFile, mainTypPath) {
			return "", false
		}
		errorDiags = append(errorDiags, [2]string{lineNumStr, msg})
	}
	if len(errorDiags) != 1 {
		return "", false
	}
	lineNo, err := strconv.Atoi(errorDiags[0][0])
	if err != nil || lineNo <= 0 {
		return "", false
	}
	const prefix = "panicked with: "
	if !strings.HasPrefix(errorDiags[0][1], prefix) {
		return "", false
	}
	code := strings.TrimSpace(strings.TrimPrefix(errorDiags[0][1], prefix))
	if _, ok := allowedControlledCodes[code]; !ok {
		return "", false
	}
	span, ok := helperLines[code]
	if !ok || lineNo < span[0] || lineNo > span[1] {
		return "", false
	}
	return code, true
}

// resolveTypstLocalImage 校验本地相对图片位于 workDir 沙箱内并复制到 stagingDir/_local_images/ 下，
// 按真实路径去重，并区分源读取错误（missing_input）与目标写出错误（write_output）。
func resolveTypstLocalImage(workDir, stagingDir, raw string, copied map[string]string) (typstconv.ImageResolved, error) {
	u, err := url.Parse(render.RelativeImageURL(raw))
	if err != nil || u.Scheme != "" || u.Host != "" {
		return typstconv.ImageResolved{}, &TypstError{
			Category:         "missing_input",
			Message:          fmt.Sprintf("本地图片地址无效或超出本地沙箱：%q", raw),
			AllowManualRetry: false,
			Cause:            err,
		}
	}
	local := filepath.FromSlash(u.Path)
	if local == "" || strings.HasPrefix(local, string(filepath.Separator)) || filepath.IsAbs(local) || strings.Contains(local, ":") {
		return typstconv.ImageResolved{}, &TypstError{
			Category:         "missing_input",
			Message:          fmt.Sprintf("本地图片须指向文档工作目录内的相对路径：%q", raw),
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
			Message:          fmt.Sprintf("本地图片缺失或无法访问：%q", raw),
			AllowManualRetry: false,
			Cause:            err,
		}
	}
	if !withinSandbox(rootReal, resolved) {
		return typstconv.ImageResolved{}, &TypstError{
			Category:         "missing_input",
			Message:          fmt.Sprintf("图片路径越出工作目录边界：%q", raw),
			AllowManualRetry: false,
		}
	}
	st, err := os.Stat(resolved)
	if err != nil || !st.Mode().IsRegular() {
		return typstconv.ImageResolved{}, &TypstError{
			Category:         "missing_input",
			Message:          fmt.Sprintf("本地图片缺失或不是普通文件：%q", raw),
			AllowManualRetry: false,
			Cause:            err,
		}
	}

	relClean := filepath.Clean(local)
	if !withinSandbox(stagingDir, filepath.Join(stagingDir, relClean)) {
		return typstconv.ImageResolved{}, &TypstError{
			Category:         "missing_input",
			Message:          fmt.Sprintf("图片暂存路径越界：%q", raw),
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
		if te != nil {
			typRep.ErrorCategory = te.Category
			typRep.AllowManualRetry = te.AllowManualRetry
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
	if repairs.Tables+repairs.Syms+repairs.SupSub > 0 {
		logf(fmt.Sprintf("排版前结构还原：表格 %d，公式 %d，上下标 %d", repairs.Tables, repairs.Syms, repairs.SupSub))
	}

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

	copied := make(map[string]string)
	dataSeq := 0
	var imageErr error
	convRes, convErr := typstconv.Convert(normalizedMD, typstconv.DocOptions{
		Render:           req.Options.Render,
		FontPreset:       preset,
		CustomFontFamily: customFamily,
		FontStack:        fontStack,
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
	// 无论转换成功与否，先回填已采集的统计与字体核查结论，不因提前失败而丢失报告上下文。
	report.FormulaErrors = convRes.Stats.FormulaErrors
	report.FormulaErrorsKnown = convRes.Stats.FormulaErrorsKnown && convErr == nil
	typRep.FontDecisions = convRes.Stats.FontDecisions
	typRep.MissingGlyphCount = convRes.Stats.MissingGlyphCount
	typRep.MissingGlyphSamples = convRes.Stats.MissingGlyphSamples
	typRep.NetworkImagesSkipped = convRes.Stats.NetworkImagesSkipped
	typRep.DataImages = convRes.Stats.DataImages
	typRep.BoldStrokedRuns = convRes.Stats.BoldStrokedRuns
	typRep.BoldUncoveredChars = convRes.Stats.BoldUncoveredChars
	for _, w := range convRes.Stats.Warnings {
		warn(w)
	}
	if convErr != nil {
		var te *TypstError
		if errors.As(convErr, &te) {
			return failWith(te)
		}
		return failWith(&TypstError{
			Category:         "formula_unsupported",
			Message:          fmt.Sprintf("自研转换未能完成：%v", convErr),
			AllowManualRetry: true,
			Cause:            convErr,
		})
	}

	if convRes.Stats.MissingGlyphCount > 0 {
		warn(fmt.Sprintf("字形覆盖检查发现 %d 处字符未被已配置字体族覆盖（样例：%s），成品中将使用系统回退或可能缺字",
			convRes.Stats.MissingGlyphCount, strings.Join(convRes.Stats.MissingGlyphSamples, " ")))
	}
	if convRes.Stats.BoldUncoveredChars > 0 {
		warn(fmt.Sprintf("有 %d 个加粗字符不由已配置字体提供，未能描边模拟（保持常规显示）", convRes.Stats.BoldUncoveredChars))
	}
	if convRes.Stats.NetworkImagesSkipped > 0 {
		logf(fmt.Sprintf("已按安全策略跳过 %d 处网络图片", convRes.Stats.NetworkImagesSkipped))
	}

	mainTyp := filepath.Join(workStaging, "main.typ")
	if err := os.WriteFile(mainTyp, []byte(convRes.Typst), 0o600); err != nil {
		return failWith(&TypstError{
			Category:         "write_output",
			Message:          fmt.Sprintf("写入 Typst 暂存源文件失败：%v", err),
			AllowManualRetry: true,
			Cause:            err,
		})
	}

	ts := time.Now().Unix()
	if tOpts.CreationTimestamp != nil {
		ts = *tOpts.CreationTimestamp
	}
	env := typstCommandEnv(tmpDir, pkgDir, cacheDir, os.Environ())
	compileArgs := []string{"compile", "--root", workStaging}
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

	compileCtx, cancelCompile := context.WithTimeout(ctx, typstCompileTo)
	defer cancelCompile()
	cmdRes := typstRunCmdFn(compileCtx, typstBin, compileArgs, env, "")
	typRep.StdioTruncated = cmdRes.stdioTruncated
	if cmdRes.stdioTruncated {
		warn("自研引擎输出超过 64 KiB 上限，已截断保留前半部诊断")
	}

	if te := classifyTypstFailure(ctx, compileCtx, mainTyp, cmdRes.stdout, cmdRes.stderr, cmdRes.stdioTruncated, cmdRes.err, convRes.HelperLines); te != nil {
		_ = os.Remove(req.OutPDF)
		return failWith(te)
	}

	if err := validateFinishedPDF(req.OutPDF); err != nil {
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
		_ = os.Remove(req.OutPDF)
		return failWith(&TypstError{
			Category:         "compile_crash_or_bad_pdf",
			Message:          fmt.Sprintf("自研成品页数异常（pages=%d, err=%v）", pages, pageErr),
			AllowManualRetry: true,
			Cause:            pageErr,
		})
	}

	if convRes.Stats.DisplayFormulas == 0 {
		typRep.SmallFormulasKnown = true
	} else {
		evalArgs := []string{"eval", "query(<lit-small-formula>).len()", "--in", mainTyp, "--root", workStaging}
		if preset == "custom" {
			evalArgs = append(evalArgs, "--font-path", filepath.Join(req.Root, "typst-fonts"))
		}
		evalArgs = append(evalArgs,
			"--package-path", pkgDir,
			"--package-cache-path", cacheDir,
			"--diagnostic-format", "short",
		)
		evalRes := typstRunCmdFn(compileCtx, typstBin, evalArgs, env, "")
		if ctx.Err() != nil {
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
		// 不把 eval 失败、非空 stderr 或解析失败当作 0 条小公式；仅无错、stderr 为空且成功解析整数时标记 SmallFormulasKnown=true。
		if evalRes.err == nil && !evalRes.stdioTruncated && strings.TrimSpace(evalRes.stderr) == "" {
			if n, pErr := strconv.Atoi(strings.TrimSpace(evalRes.stdout)); pErr == nil && n >= 0 {
				typRep.SmallFormulasKnown = true
				typRep.SmallFormulas = n
				if n > 0 {
					warn(fmt.Sprintf("有 %d 条过宽行间公式已缩放到 55%% 以下（建议复核可读性）", n))
				}
			} else {
				warn("行间公式缩放比例统计解析失败，未能确认是否存在缩至 55% 以下的公式")
			}
		} else {
			warn("行间公式缩放比例统计未完成（eval 返回错误或非空诊断），未能确认是否存在缩至 55% 以下的公式")
		}
	}

	report.ElapsedMS = time.Since(start).Milliseconds()
	return *report, nil
}
