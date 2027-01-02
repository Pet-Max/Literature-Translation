package export

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"literature-translation/internal/render"
)

func pngDataURI(t *testing.T) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(1, 1, color.RGBA{R: 30, G: 90, B: 87, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

func writeValidPNGFile(t *testing.T, path string) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	img.Set(2, 2, color.RGBA{R: 20, G: 40, B: 120, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

func requireTypstTestBin(t *testing.T) string {
	t.Helper()
	bin := os.Getenv("TYPST_BIN")
	if bin == "" {
		bin = os.Getenv("LIT_TYPST_BIN")
	}
	if bin == "" {
		t.Skip("TYPST_BIN not set")
	}
	return bin
}

func TestTypstResolveEngineAndEntryGuards(t *testing.T) {
	got, err := ResolveEngine(EngineTypst)
	if err != nil || got != EngineTypst {
		t.Fatalf("ResolveEngine(typst) = %q, %v", got, err)
	}
	if _, err := PrintHTML(context.Background(), t.TempDir(), "<html></html>", filepath.Join(t.TempDir(), "out.pdf"), "", EngineTypst, true, nil); err == nil {
		t.Fatal("PrintHTML must reject typst engine")
	} else {
		var te *TypstError
		if !errors.As(err, &te) || te.AllowManualRetry || te.Category != "entry_rejected" {
			t.Fatalf("unexpected PrintHTML typst error: %#v", err)
		}
	}
	rep, err := executeWorker(context.Background(), workerRequest{
		Kind:    "html",
		Input:   filepath.Join(t.TempDir(), "in.html"),
		WorkDir: t.TempDir(),
		OutPDF:  filepath.Join(t.TempDir(), "out.pdf"),
		Root:    t.TempDir(),
		Options: MarkdownOptions{Engine: EngineTypst},
	}, nil)
	if err == nil || rep.Typst == nil || rep.Typst.AllowManualRetry {
		t.Fatalf("executeWorker(html, typst) should fail without manual retry: rep=%+v err=%v", rep, err)
	}
	rep2, err2 := PrintMarkdown(context.Background(), filepath.Join(t.TempDir(), "in.md"), t.TempDir(), filepath.Join(t.TempDir(), "out.pdf"), MarkdownOptions{
		Engine: EngineTypst,
		Render: render.Options{TwoColumn: true},
	}, nil)
	if err2 == nil || rep2.Typst == nil || rep2.Typst.AllowManualRetry || rep2.Typst.ErrorCategory != "entry_rejected" {
		t.Fatalf("PrintMarkdown(two_column=true, typst) should be rejected: rep=%+v err=%v", rep2, err2)
	}
}

func TestTypstBinaryVersionAndHashLock(t *testing.T) {
	t.Run("missing-binary", func(t *testing.T) {
		t.Setenv("LIT_TYPST_BIN", "")
		t.Setenv("TYPST_BIN", "")
		origExec, origLook := typstExecPathFn, typstLookPathFn
		defer func() { typstExecPathFn, typstLookPathFn = origExec, origLook }()
		emptyDir := t.TempDir()
		typstExecPathFn = func() (string, error) { return filepath.Join(emptyDir, "app.exe"), nil }
		typstLookPathFn = func(string) (string, error) { return "", errors.New("not found") }

		_, err := FindTypstBin(context.Background())
		var te *TypstError
		if !errors.As(err, &te) || !te.AllowManualRetry || te.Category != "engine_unavailable" {
			t.Fatalf("expected retryable engine_unavailable, got %#v", err)
		}
	})

	t.Run("wrong-sha256", func(t *testing.T) {
		badBin := filepath.Join(t.TempDir(), "typst.exe")
		if err := os.WriteFile(badBin, []byte("not real typst"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("LIT_TYPST_BIN", badBin)
		_, err := FindTypstBin(context.Background())
		var te *TypstError
		if !errors.As(err, &te) || !te.AllowManualRetry || !strings.Contains(te.Error(), "SHA-256") {
			t.Fatalf("expected SHA-256 mismatch error, got %#v", err)
		}
	})

	t.Run("wrong-version", func(t *testing.T) {
		realBin := requireTypstTestBin(t)
		origRun := typstRunCmdFn
		defer func() { typstRunCmdFn = origRun }()
		typstRunCmdFn = func(context.Context, string, []string, []string, string) typstCmdResult {
			return typstCmdResult{stdout: "typst 0.14.0 (00000000)\n"}
		}
		err := verifyTypstBinary(context.Background(), realBin)
		if err == nil || !strings.Contains(err.Error(), "版本输出") {
			t.Fatalf("expected version lock failure, got %v", err)
		}
	})

	t.Run("valid-real-bin", func(t *testing.T) {
		realBin := requireTypstTestBin(t)
		t.Setenv("LIT_TYPST_BIN", realBin)
		got, err := FindTypstBin(context.Background())
		if err != nil || got != realBin {
			t.Fatalf("FindTypstBin valid real bin failed: got=%q err=%v", got, err)
		}
	})

	t.Run("bundled-subdir-preferred-over-sibling", func(t *testing.T) {
		realBin := requireTypstTestBin(t)
		realBytes, err := os.ReadFile(realBin)
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("LIT_TYPST_BIN", "")
		t.Setenv("TYPST_BIN", "")
		origExec, origLook := typstExecPathFn, typstLookPathFn
		defer func() { typstExecPathFn, typstLookPathFn = origExec, origLook }()

		appDir := t.TempDir()
		subDir := filepath.Join(appDir, "typst")
		if err := os.MkdirAll(subDir, 0o755); err != nil {
			t.Fatal(err)
		}
		subBin := filepath.Join(subDir, "typst.exe")
		sibBin := filepath.Join(appDir, "typst.exe")
		if err := os.WriteFile(subBin, realBytes, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(sibBin, []byte("corrupt sibling"), 0o755); err != nil {
			t.Fatal(err)
		}
		typstExecPathFn = func() (string, error) { return filepath.Join(appDir, "Literature-Translation.exe"), nil }
		typstLookPathFn = func(string) (string, error) { return "", errors.New("not found") }

		got, err := FindTypstBin(context.Background())
		if err != nil || got != subBin {
			t.Fatalf("expected subdir typst.exe %q, got=%q err=%v", subBin, got, err)
		}
	})

	t.Run("bundled-subdir-corrupt-does-not-fallback", func(t *testing.T) {
		realBin := requireTypstTestBin(t)
		realBytes, err := os.ReadFile(realBin)
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("LIT_TYPST_BIN", "")
		t.Setenv("TYPST_BIN", "")
		origExec, origLook := typstExecPathFn, typstLookPathFn
		defer func() { typstExecPathFn, typstLookPathFn = origExec, origLook }()

		appDir := t.TempDir()
		subDir := filepath.Join(appDir, "typst")
		if err := os.MkdirAll(subDir, 0o755); err != nil {
			t.Fatal(err)
		}
		subBin := filepath.Join(subDir, "typst.exe")
		sibBin := filepath.Join(appDir, "typst.exe")
		if err := os.WriteFile(subBin, []byte("corrupt subdir"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(sibBin, realBytes, 0o755); err != nil {
			t.Fatal(err)
		}
		typstExecPathFn = func() (string, error) { return filepath.Join(appDir, "Literature-Translation.exe"), nil }
		typstLookPathFn = func(string) (string, error) { return realBin, nil }

		_, err = FindTypstBin(context.Background())
		var te *TypstError
		if !errors.As(err, &te) || !te.AllowManualRetry || !strings.Contains(te.Error(), "SHA-256") {
			t.Fatalf("expected corrupt subdir typst.exe to fail closed with SHA-256 mismatch, got %#v", err)
		}
	})

	t.Run("bundled-sibling-fallback", func(t *testing.T) {
		realBin := requireTypstTestBin(t)
		realBytes, err := os.ReadFile(realBin)
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("LIT_TYPST_BIN", "")
		t.Setenv("TYPST_BIN", "")
		origExec, origLook := typstExecPathFn, typstLookPathFn
		defer func() { typstExecPathFn, typstLookPathFn = origExec, origLook }()

		appDir := t.TempDir()
		sibBin := filepath.Join(appDir, "typst.exe")
		if err := os.WriteFile(sibBin, realBytes, 0o755); err != nil {
			t.Fatal(err)
		}
		typstExecPathFn = func() (string, error) { return filepath.Join(appDir, "Literature-Translation.exe"), nil }
		typstLookPathFn = func(string) (string, error) { return "", errors.New("not found") }

		got, err := FindTypstBin(context.Background())
		if err != nil || got != sibBin {
			t.Fatalf("expected sibling fallback %q, got=%q err=%v", sibBin, got, err)
		}
	})
}

func TestTypstEnvWhitelistAndStdioCap(t *testing.T) {
	base := []string{
		"SystemRoot=C:\\Windows",
		"WINDIR=C:\\Windows",
		"TYPST_FONT_PATHS=C:\\ShouldBeDeleted",
		"PATH=C:\\ShouldNotLeak",
		"OTHER_VAR=secret",
	}
	env := typstCommandEnv("J:\\tmp", "J:\\pkg", "J:\\cache", base)
	keys := make(map[string]string, len(env))
	for _, kv := range env {
		if eq := strings.IndexByte(kv, '='); eq > 0 {
			keys[kv[:eq]] = kv[eq+1:]
		}
	}
	for _, forbidden := range []string{"TYPST_FONT_PATHS", "OTHER_VAR", "PATH"} {
		if _, exists := keys[forbidden]; exists {
			t.Fatalf("env leaked forbidden key %s:\n%v", forbidden, env)
		}
	}
	joined := strings.Join(env, "\n")
	for _, want := range []string{"SystemRoot=C:\\Windows", "WINDIR=C:\\Windows", "TEMP=J:\\tmp", "TMP=J:\\tmp", "TYPST_PACKAGE_PATH=J:\\pkg", "TYPST_PACKAGE_CACHE_PATH=J:\\cache"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing whitelist entry %q in:\n%s", want, joined)
		}
	}

	capOut := newCappedOutput(typstMaxStdioBytes)
	big := bytes.Repeat([]byte("A"), typstMaxStdioBytes+512)
	_, _ = capOut.Write(big)
	s, trunc := capOut.result()
	if !trunc || len(s) != typstMaxStdioBytes {
		t.Fatalf("cappedOutput trunc=%v len=%d", trunc, len(s))
	}
}

func TestTypstPrimaryFontMissingAndCustomFontFileMissing(t *testing.T) {
	origRun := typstRunCmdFn
	defer func() { typstRunCmdFn = origRun }()

	typstRunCmdFn = func(context.Context, string, []string, []string, string) typstCmdResult {
		return typstCmdResult{stdout: "Arial\nCalibri\n"}
	}
	_, _, _, err := prepareTypstFontBridge(context.Background(), "typst.exe", t.TempDir(), TypstOptions{FontPreset: "songti"}, "")
	var te *TypstError
	if !errors.As(err, &te) || te.Category != "missing_primary_font" || !te.AllowManualRetry || !strings.Contains(te.Message, "Times New Roman") {
		t.Fatalf("songti missing font unexpected err: %#v", err)
	}

	_, _, _, err = prepareTypstFontBridge(context.Background(), "typst.exe", t.TempDir(), TypstOptions{FontPreset: "heiti"}, "")
	if !errors.As(err, &te) || te.Category != "missing_primary_font" || !te.AllowManualRetry || !strings.Contains(te.Message, "SimHei") {
		t.Fatalf("heiti missing font unexpected err: %#v", err)
	}

	_, _, _, err = prepareTypstFontBridge(context.Background(), "typst.exe", t.TempDir(), TypstOptions{
		FontPreset:     "custom",
		CustomFontName: "UserFont-1",
		CustomFontFile: "deleted_font.ttf",
	}, t.TempDir())
	if !errors.As(err, &te) || te.Category != "missing_input" || te.AllowManualRetry {
		t.Fatalf("missing custom font file must forbid manual retry: %#v", err)
	}
}

func TestTypstDataImageClassification(t *testing.T) {
	if ext, raw, te := decodeDataImage(pngDataURI(t)); te != nil || ext != "png" || len(raw) == 0 {
		t.Fatalf("valid PNG failed: ext=%q len=%d te=%#v", ext, len(raw), te)
	}
	if ext, raw, te := decodeDataImage("  " + pngDataURI(t) + "\n"); te != nil || ext != "png" || len(raw) == 0 {
		t.Fatalf("trimmed PNG data URI failed: ext=%q len=%d te=%#v", ext, len(raw), te)
	}
	if ext, _, te := decodeDataImage("data:image/svg+xml," + "<svg xmlns=\"http://www.w3.org/2000/svg\" viewBox=\"0 0 10 10\"></svg>"); te != nil || ext != "svg" {
		t.Fatalf("valid static SVG failed: ext=%q te=%#v", ext, te)
	}
	// 不支持格式或按规则拒绝 -> 允许人工重导
	for _, uri := range []string{
		"data:image/bmp;base64," + base64.StdEncoding.EncodeToString([]byte("BMfake")),
		"data:text/plain;base64," + base64.StdEncoding.EncodeToString([]byte("hello")),
		"data:image/svg+xml,<svg><script>alert(1)</script></svg>",
		"data:image/svg+xml,<svg><foreignObject/></svg>",
	} {
		if _, _, te := decodeDataImage(uri); te == nil || !te.AllowManualRetry || te.Category != "data_image_unsupported" {
			t.Fatalf("expected retryable unsupported for %q, got %#v", uri, te)
		}
	}
	// 已确认输入损坏 -> 禁止人工重导
	for _, uri := range []string{
		"data:image/png;base64",
		"data:image/png;base64,!!!not-base64!!!",
		"data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte("corrupt-png-bytes")),
		"data:image/svg+xml,<svg><broken",
	} {
		if _, _, te := decodeDataImage(uri); te == nil || te.AllowManualRetry || te.Category != "data_image_corrupt" {
			t.Fatalf("expected non-retryable corrupt for %q, got %#v", uri, te)
		}
	}
}

func TestTypstLocalImageMissingAndPathTraversal(t *testing.T) {
	workDir := t.TempDir()
	staging := t.TempDir()
	copied := make(map[string]string)
	for _, bad := range []string{"missing.png", "../outside.png", "C:/abs/outside.png", "file:///etc/passwd"} {
		_, err := resolveTypstLocalImage(workDir, staging, bad, copied)
		var te *TypstError
		if !errors.As(err, &te) || te.AllowManualRetry || te.Category != "missing_input" {
			t.Fatalf("bad path %q should be non-retryable missing_input, got %#v", bad, err)
		}
	}
}

func TestTypstDiagnosticClassificationAndControlledConditions(t *testing.T) {
	mainPath := filepath.Join("J:\\work", "main.typ")
	helpers := map[string][2]int{
		"LIT-DISP-OVERFLOW": {40, 40},
		"LIT-CODE-OVERFLOW": {55, 55},
	}

	// 受控断言识别（支持常规路径与 Windows \\?\ 规范路径）
	te := classifyTypstFailure(context.Background(), context.Background(), mainPath, "", mainPath+":40:7: error: panicked with: LIT-DISP-OVERFLOW\n", false, errors.New("exit 1"), helpers)
	if te == nil || te.Category != "controlled_overflow" || !te.AllowManualRetry {
		t.Fatalf("expected controlled_overflow, got %#v", te)
	}
	teWinPrefix := classifyTypstFailure(context.Background(), context.Background(), mainPath, "", `\\?\`+mainPath+":40:7: error: panicked with: LIT-DISP-OVERFLOW\n", false, errors.New("exit 1"), helpers)
	if teWinPrefix == nil || teWinPrefix.Category != "controlled_overflow" || !teWinPrefix.AllowManualRetry {
		t.Fatalf("expected Windows \\\\?\\ prefix controlled_overflow, got %#v", teWinPrefix)
	}

	// 非封闭清单 / 行号不匹配 / 输出截断 / 混入其他错误、告警、乱码、不同目录同名文件 -> 均不得识别为受控断言
	for _, tc := range []struct {
		name    string
		stderr  string
		trunc   bool
		wantCat string
	}{
		{"unknown-code", mainPath + ":40:7: error: panicked with: LIT-OTHER\n", false, "compile_error"},
		{"line-mismatch", mainPath + ":12:7: error: panicked with: LIT-DISP-OVERFLOW\n", false, "compile_error"},
		{"truncated", mainPath + ":40:7: error: panicked with: LIT-DISP-OVERFLOW\n", true, "compile_error"},
		{"mixed-errors", mainPath + ":40:7: error: panicked with: LIT-DISP-OVERFLOW\n" + mainPath + ":88:1: error: unknown variable\n", false, "compile_error"},
		{"mixed-warning", mainPath + ":40:7: error: panicked with: LIT-DISP-OVERFLOW\n" + mainPath + ":10:1: warning: layout did not converge\n", false, "compile_error"},
		{"mixed-garbage-line", mainPath + ":40:7: error: panicked with: LIT-DISP-OVERFLOW\nunparsed extra diagnostic line\n", false, "compile_error"},
		{"other-dir-same-basename", `C:\other\main.typ:40:7: error: panicked with: LIT-DISP-OVERFLOW` + "\n", false, "compile_error"},
		{"bare-filename-vs-abs", "main.typ:40:7: error: panicked with: LIT-DISP-OVERFLOW\n", false, "compile_error"},
		{"font-warning-with-panic", "warning: unknown font family: GhostFont\n" + mainPath + ":40:7: error: panicked with: LIT-DISP-OVERFLOW\n", false, "font_warning"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyTypstFailure(context.Background(), context.Background(), mainPath, "", tc.stderr, tc.trunc, errors.New("exit 1"), helpers)
			if got == nil || got.Category != tc.wantCat || !got.AllowManualRetry {
				t.Fatalf("got %#v, want category=%s retry=true", got, tc.wantCat)
			}
		})
	}

	// 退出码 0 时，仅当 stderr 为空/纯空白且未截断才放行；任何普通告警、未知诊断、截断均拦截。
	if got := classifyTypstFailure(context.Background(), context.Background(), mainPath, "", "  \r\n\t ", false, nil, helpers); got != nil {
		t.Fatalf("whitespace-only stderr on exit 0 should succeed, got %#v", got)
	}
	for _, tc := range []struct {
		name    string
		stderr  string
		trunc   bool
		wantCat string
	}{
		{"exit0-font-warning", "warning: unknown font family: FooBar\n", false, "font_warning"},
		{"exit0-normal-warning", mainPath + ":12:1: warning: layout did not converge within 5 attempts\n", false, "compile_error"},
		{"exit0-unknown-stderr", "unexpected stderr notice\n", false, "compile_error"},
		{"exit0-truncated-stdio", "", true, "compile_error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyTypstFailure(context.Background(), context.Background(), mainPath, "", tc.stderr, tc.trunc, nil, helpers)
			if got == nil || got.Category != tc.wantCat || !got.AllowManualRetry {
				t.Fatalf("exit-0 non-clean stderr must fail: got %#v, want cat=%s", got, tc.wantCat)
			}
		})
	}

	// 未识别诊断保留且不归咎于原稿
	if got := classifyTypstFailure(context.Background(), context.Background(), mainPath, "", "main.typ:99:1: error: unclosed delimiter", false, errors.New("exit 1"), helpers); got == nil || got.Category != "compile_error" || strings.Contains(got.Message, "原稿有误") {
		t.Fatalf("unexpected compile_error message: %#v", got)
	}

	// 无诊断崩溃 -> 允许重导
	if got := classifyTypstFailure(context.Background(), context.Background(), mainPath, "", "", false, errors.New("exit status 3221225477"), helpers); got == nil || got.Category != "compile_crash_or_bad_pdf" || !got.AllowManualRetry {
		t.Fatalf("crash without diag: %#v", got)
	}

	// 编译超时 -> 允许重导；父取消 -> 禁止重导
	toCtx, cancelTo := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelTo()
	if got := classifyTypstFailure(context.Background(), toCtx, mainPath, "", "", false, context.DeadlineExceeded, helpers); got == nil || got.Category != "compile_timeout" || !got.AllowManualRetry {
		t.Fatalf("timeout: %#v", got)
	}

	canCtx, cancelParent := context.WithCancel(context.Background())
	cancelParent()
	if got := classifyTypstFailure(canCtx, canCtx, mainPath, "", "error: ...", false, context.Canceled, helpers); got == nil || got.Category != "canceled_or_guard" || got.AllowManualRetry {
		t.Fatalf("cancel: %#v", got)
	}

	parentToCtx, cancelParentTo := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelParentTo()
	if got := classifyTypstFailure(parentToCtx, toCtx, mainPath, "", "", false, context.DeadlineExceeded, helpers); got == nil || got.Category != "compile_timeout" || !got.AllowManualRetry || got.Message != "导出总预算超时" {
		t.Fatalf("parent deadline should win over compile deadline: %#v", got)
	}
}

func TestTypstManualRetryPreconditions(t *testing.T) {
	retryable := &TypstError{Category: "compile_error", Message: "err", AllowManualRetry: true}
	nonRetryable := &TypstError{Category: "missing_input", Message: "missing", AllowManualRetry: false}

	if ok, reason := CanRetryTypstWithWebView2(context.Background(), false, retryable, func() error { return nil }, true); !ok || reason != "" {
		t.Fatalf("all 3 preconditions met should pass: ok=%v reason=%q", ok, reason)
	}
	if ok, _ := CanRetryTypstWithWebView2(context.Background(), true, retryable, func() error { return nil }, true); ok {
		t.Fatal("cleanupIncomplete must block retry")
	}
	if ok, _ := CanRetryTypstWithWebView2(context.Background(), false, errors.Join(retryable, ErrCleanup), func() error { return nil }, true); ok {
		t.Fatal("ErrCleanup must block retry")
	}
	if ok, _ := CanRetryTypstWithWebView2(context.Background(), false, ErrMemoryGuard, func() error { return nil }, true); ok {
		t.Fatal("memory guard must block retry")
	}
	if ok, why := CanRetryTypstWithWebView2(context.Background(), false, ErrMemoryProbe, func() error { return nil }, true); ok || strings.Contains(why, "内存不足") {
		t.Fatalf("memory probe must block retry without implying low memory: ok=%v why=%q", ok, why)
	}
	if ok, _ := CanRetryTypstWithWebView2(context.Background(), false, retryable, func() error { return errors.New("changed") }, true); ok {
		t.Fatal("failed input validation must block retry")
	}
	if ok, _ := CanRetryTypstWithWebView2(context.Background(), false, retryable, func() error { return nil }, false); ok {
		t.Fatal("unavailable WebView2 must block retry")
	}
	if ok, _ := CanRetryTypstWithWebView2(context.Background(), false, nonRetryable, func() error { return nil }, true); ok {
		t.Fatal("non-retryable error must block retry")
	}
	// 缺少输入校验回调（nil）与错误链中含 context.Canceled 均必须拒绝。
	if ok, _ := CanRetryTypstWithWebView2(context.Background(), false, retryable, nil, true); ok {
		t.Fatal("nil validateInput must block retry")
	}
	if ok, _ := CanRetryTypstWithWebView2(context.Background(), false, errors.Join(retryable, context.Canceled), func() error { return nil }, true); ok {
		t.Fatal("context.Canceled in error chain must block retry even with fresh ctx")
	}
}

func TestTypstWarningsAndEvalUnknownAndCustomFamilyMismatch(t *testing.T) {
	// typst fonts --variants 解析静态与可变粗体证据
	variants := parseTypstFontsVariants("Arial\n    ├ C:\\Windows\\Fonts\\arial.ttf\n    │   Style: Normal, Weight: 400, Stretch: 100%\n    ├ C:\\Windows\\Fonts\\arialbd.ttf\n    │   Style: Normal, Weight: 700, Stretch: 100%\nBahnschrift\n    └ C:\\Windows\\Fonts\\bahnschrift.ttf (Variable)\n        Style: Normal\n        Weight: 300-700 (Default: 400)\nSimSun\n    └ C:\\Windows\\Fonts\\simsun.ttc\n        Style: Normal, Weight: 400, Stretch: 100%\n")
	if !variants["arial"].hasNormalBold700 || !variants["bahnschrift"].hasNormalBold700 || variants["simsun"].hasNormalBold700 {
		t.Fatalf("unexpected variants parse: arial=%+v bahnschrift=%+v simsun=%+v", variants["arial"], variants["bahnschrift"], variants["simsun"])
	}

	// 导入字体 SFNT 族名与引擎识别族名不匹配时明确失败，不取第一行替代。
	if winDir := os.Getenv("WINDIR"); winDir != "" {
		if data, err := os.ReadFile(filepath.Join(winDir, "Fonts", "arial.ttf")); err == nil {
			ufDir := t.TempDir()
			if err := os.WriteFile(filepath.Join(ufDir, "UserFont-9.ttf"), data, 0o600); err == nil {
				origRun := typstRunCmdFn
				defer func() { typstRunCmdFn = origRun }()
				typstRunCmdFn = func(context.Context, string, []string, []string, string) typstCmdResult {
					return typstCmdResult{stdout: "UnrelatedFirstLineFont\n"}
				}
				_, _, _, bridgeErr := prepareTypstFontBridge(context.Background(), "typst.exe", t.TempDir(), TypstOptions{
					FontPreset:     "custom",
					CustomFontName: "UserFont-9",
					CustomFontFile: "UserFont-9.ttf",
				}, ufDir)
				var te *TypstError
				if !errors.As(bridgeErr, &te) || te.Category != "missing_primary_font" || !te.AllowManualRetry {
					t.Fatalf("custom family mismatch must fail cleanly, got %#v", bridgeErr)
				}
			}
		}
	}

	// 校验 executeWorker 收集到的报告 Warnings 与事件告警一致；eval 失败时 SmallFormulasKnown=false 且保留警告；转换失败保留已采集统计。
	origRun := typstRunCmdFn
	origPages := typstPageCount
	origBounds := typstCheckTextBounds
	origVerify := typstVerifyFn
	defer func() {
		typstRunCmdFn = origRun
		typstPageCount = origPages
		typstCheckTextBounds = origBounds
		typstVerifyFn = origVerify
	}()
	typstCheckTextBounds = func(context.Context, string) error { return nil }

	fakeBin := filepath.Join(t.TempDir(), "typst.exe")
	_ = os.WriteFile(fakeBin, []byte("stub"), 0o600)
	t.Setenv("LIT_TYPST_BIN", fakeBin)
	typstVerifyFn = func(context.Context, string) error { return nil }
	typstPageCount = func(context.Context, string) (int, error) { return 1, nil }

	workDir := t.TempDir()
	mdFile := filepath.Join(workDir, "warn.md")
	_ = os.WriteFile(mdFile, []byte("含缺字 𠀀 与行间公式：\n\n$$\nx^2 + y^2 = z^2\n$$\n"), 0o600)
	outPDF := filepath.Join(t.TempDir(), "out.pdf")

	typstRunCmdFn = func(_ context.Context, _ string, args []string, _ []string, _ string) typstCmdResult {
		if len(args) > 0 && args[0] == "fonts" {
			return typstCmdResult{stdout: "Times New Roman\nSimSun\n"}
		}
		if len(args) > 0 && args[0] == "compile" {
			// 写合法最小 PDF 头尾供 validateFinishedPDF 通过
			dst := args[len(args)-1]
			_ = os.WriteFile(dst, []byte("%PDF-1.4\n1 0 obj<<>>endobj\n%%EOF\n"), 0o600)
			return typstCmdResult{}
		}
		if len(args) > 0 && args[0] == "eval" {
			return typstCmdResult{stderr: "warning: eval failed", err: errors.New("exit 1")}
		}
		return typstCmdResult{}
	}

	var loggedWarns []string
	rep, err := executeWorker(context.Background(), workerRequest{
		Kind: "markdown", Input: mdFile, WorkDir: workDir, OutPDF: outPDF, Root: t.TempDir(),
		Options: MarkdownOptions{
			Engine: EngineTypst,
			Typst:  &TypstOptions{FontPreset: "songti"},
			OnLog: func(level, msg string) {
				if level == "warn" {
					loggedWarns = append(loggedWarns, msg)
				}
			},
		},
	}, nil)
	if err != nil {
		t.Fatalf("executeWorker unexpected err: %v", err)
	}
	if rep.Typst == nil || rep.Typst.SmallFormulasKnown {
		t.Fatalf("failed eval must mark SmallFormulasKnown=false: %+v", rep.Typst)
	}
	if len(loggedWarns) == 0 || len(rep.Warnings) != len(loggedWarns) {
		t.Fatalf("warnings mismatch: event warnings (%v) != report.Warnings (%v)", loggedWarns, rep.Warnings)
	}

	// 转换失败时仍保留已采集统计（如前置红字公式数与字体决策）。
	mdFail := filepath.Join(workDir, "partial.md")
	_ = os.WriteFile(mdFail, []byte("先有一条可判红 $\\equivq$，再有不支持宏 $\\def\\a{1}\\a$。"), 0o600)
	failRep, failErr := executeWorker(context.Background(), workerRequest{
		Kind: "markdown", Input: mdFail, WorkDir: workDir, OutPDF: filepath.Join(t.TempDir(), "fail.pdf"), Root: t.TempDir(),
		Options: MarkdownOptions{Engine: EngineTypst, Typst: &TypstOptions{FontPreset: "songti"}},
	}, nil)
	if failErr == nil {
		t.Fatal("expected conversion failure")
	}
	if failRep.FormulaErrors != 1 || failRep.FormulaErrorsKnown || failRep.Typst == nil || len(failRep.Typst.FontDecisions) == 0 {
		t.Fatalf("partial stats lost on conversion failure: rep=%+v typst=%+v", failRep, failRep.Typst)
	}
}

func TestTypstCompileFailureClearsFormulaErrorsKnown(t *testing.T) {
	// 编译失败时同样必须将 FormulaErrorsKnown 置回 false（不得残留转换阶段写入的 true），同时保留已采集统计与字体决策。
	dir := t.TempDir()
	okMD := filepath.Join(dir, "ok.md")
	if err := os.WriteFile(okMD, []byte("# Title\n\n$a + b = c$\n\n$\\equivq$\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = fakeTypstForLandscape(t, nil, typstCmdResult{})
	prevRun := typstRunCmdFn
	typstRunCmdFn = func(ctx context.Context, bin string, args []string, env []string, workDir string) typstCmdResult {
		if len(args) > 0 && args[0] == "compile" {
			return typstCmdResult{stderr: "simulated compile error", err: errors.New("exit 1")}
		}
		return prevRun(ctx, bin, args, env, workDir)
	}
	compFailRep, compFailErr := runTypstMarkdownWorker(context.Background(), workerRequest{
		Kind: "markdown", Input: okMD, WorkDir: dir, OutPDF: filepath.Join(dir, "out.pdf"), Root: dir,
		Options: MarkdownOptions{Engine: EngineTypst, Typst: &TypstOptions{FontPreset: "songti"}},
	}, nil, func(string) {}, func(string) {})
	if compFailErr == nil {
		t.Fatal("expected compile failure")
	}
	if compFailRep.FormulaErrorsKnown || compFailRep.FormulaErrors != 1 || compFailRep.Typst == nil || len(compFailRep.Typst.FontDecisions) == 0 {
		t.Fatalf("compile failure must clear FormulaErrorsKnown while keeping FormulaErrors/FontDecisions: rep=%+v typst=%+v", compFailRep, compFailRep.Typst)
	}
}

func isMissingPrimaryTypstFont(err error) bool {
	var te *TypstError
	return errors.As(err, &te) && te.Category == "missing_primary_font" && te.AllowManualRetry
}

func stageArialTypstOpts(t *testing.T, ts *int64) (MarkdownOptions, bool) {
	t.Helper()
	winDir := os.Getenv("WINDIR")
	if winDir == "" {
		return MarkdownOptions{}, false
	}
	data, err := os.ReadFile(filepath.Join(winDir, "Fonts", "arial.ttf"))
	if err != nil {
		return MarkdownOptions{}, false
	}
	ufDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(ufDir, "UserFont-1.ttf"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	return MarkdownOptions{
		Engine:       EngineTypst,
		UserFontsDir: ufDir,
		Typst: &TypstOptions{
			FontPreset:        "custom",
			CustomFontName:    "UserFont-1",
			CustomFontFile:    "UserFont-1.ttf",
			CreationTimestamp: ts,
		},
	}, true
}

func TestTypstEndToEndRealEngine(t *testing.T) {
	requireTypstTestBin(t)
	if err := checkExportMemoryFn(); err != nil {
		t.Skipf("low commit memory on test host: %v", err)
	}
	strict := os.Getenv("TYPSTCONV_STRICT_ACCEPTANCE") == "1"

	workDir := t.TempDir()
	imgRel := filepath.Join("images", "local.png")
	if err := os.MkdirAll(filepath.Join(workDir, "images"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeValidPNGFile(t, filepath.Join(workDir, imgRel))

	mdOK := filepath.Join(workDir, "ok.md")
	contentOK := fmt.Sprintf("# 自研测试标题\n\n正文包含本地图、data 图、网络图（跳过）、KaTeX 可判红公式 $\\equivq$、以及缺字测试：𠀀。\n\n![local](%s)\n\n![data](%s)\n\n![net](https://example.com/x.png)\n",
		filepath.ToSlash(imgRel), pngDataURI(t))
	if err := os.WriteFile(mdOK, []byte(contentOK), 0o600); err != nil {
		t.Fatal(err)
	}

	ts := int64(1700000000)
	songtiCheckErr := CheckTypstAvailable(context.Background(), "songti", "", "")
	hasSongti := songtiCheckErr == nil
	if !hasSongti && (strict || !isMissingPrimaryTypstFont(songtiCheckErr)) {
		t.Fatalf("real typst songti preflight failed unexpectedly: %v", songtiCheckErr)
	}
	if hasSongti {
		out1 := filepath.Join(t.TempDir(), "out1.pdf")
		rep1, err := PrintMarkdown(context.Background(), mdOK, workDir, out1, MarkdownOptions{
			Engine: EngineTypst,
			Typst:  &TypstOptions{FontPreset: "songti", CreationTimestamp: &ts},
			Render: render.Options{Title: "ok"},
		}, nil)
		if err != nil {
			t.Fatalf("real typst PrintMarkdown (songti) failed: %v", err)
		}
		if !rep1.FormulaErrorsKnown || rep1.FormulaErrors != 1 || rep1.Typst == nil || rep1.Typst.DataImages != 1 || rep1.Typst.NetworkImagesSkipped != 1 || rep1.Typst.MissingGlyphCount < 1 {
			t.Fatalf("unexpected typst report stats: %+v typst=%+v", rep1, rep1.Typst)
		}

		// 同时间戳复跑校验产物确定性
		out2 := filepath.Join(t.TempDir(), "out2.pdf")
		if _, err := PrintMarkdown(context.Background(), mdOK, workDir, out2, MarkdownOptions{
			Engine: EngineTypst,
			Typst:  &TypstOptions{FontPreset: "songti", CreationTimestamp: &ts},
			Render: render.Options{Title: "ok"},
		}, nil); err != nil {
			t.Fatalf("second deterministic run failed: %v", err)
		}
		b1, _ := os.ReadFile(out1)
		b2, _ := os.ReadFile(out2)
		if !bytes.Equal(b1, b2) {
			t.Fatalf("fixed creation-timestamp did not yield byte-identical PDFs (%d vs %d bytes)", len(b1), len(b2))
		}
	} else {
		t.Logf("skipping songti preset compile (verified missing_primary_font): %v", songtiCheckErr)
	}

	// heiti 预设测试（SimHei 在英文 Windows / CI runner 上属可选字体包，非 strict 模式按缺失跳过）
	t.Run("heiti", func(t *testing.T) {
		heitiCheckErr := CheckTypstAvailable(context.Background(), "heiti", "", "")
		if heitiCheckErr != nil {
			if !strict && isMissingPrimaryTypstFont(heitiCheckErr) {
				t.Skipf("系统缺少黑体预设主字体，跳过: %v", heitiCheckErr)
			}
			t.Fatalf("real typst heiti preflight failed unexpectedly: %v", heitiCheckErr)
		}
		outHeiti := filepath.Join(t.TempDir(), "heiti.pdf")
		if _, err := PrintMarkdown(context.Background(), mdOK, workDir, outHeiti, MarkdownOptions{
			Engine: EngineTypst,
			Typst:  &TypstOptions{FontPreset: "heiti", CreationTimestamp: &ts},
			Render: render.Options{Title: "heiti"},
		}, nil); err != nil {
			t.Fatalf("real typst PrintMarkdown (heiti) failed: %v", err)
		}
	})

	// custom 预设测试（缺 SimSun 时同时承担确定性与后续错误分类端到端用例的真实编译验证）
	customOpts, hasArial := stageArialTypstOpts(t, &ts)
	if hasArial {
		cOpts := customOpts
		cOpts.Render = render.Options{Title: "custom"}
		outCustom1 := filepath.Join(t.TempDir(), "custom.pdf")
		repC, err := PrintMarkdown(context.Background(), mdOK, workDir, outCustom1, cOpts, nil)
		if err != nil {
			t.Fatalf("real typst PrintMarkdown (custom) failed: %v", err)
		}
		if !hasSongti {
			if !repC.FormulaErrorsKnown || repC.FormulaErrors != 1 || repC.Typst == nil || repC.Typst.DataImages != 1 || repC.Typst.NetworkImagesSkipped != 1 {
				t.Fatalf("unexpected custom typst report stats: %+v typst=%+v", repC, repC.Typst)
			}
			outCustom2 := filepath.Join(t.TempDir(), "custom2.pdf")
			if _, err := PrintMarkdown(context.Background(), mdOK, workDir, outCustom2, cOpts, nil); err != nil {
				t.Fatalf("second deterministic custom run failed: %v", err)
			}
			b1, _ := os.ReadFile(outCustom1)
			b2, _ := os.ReadFile(outCustom2)
			if !bytes.Equal(b1, b2) {
				t.Fatalf("fixed creation-timestamp did not yield byte-identical custom PDFs (%d vs %d bytes)", len(b1), len(b2))
			}
		}
	}

	baseOpts := MarkdownOptions{Engine: EngineTypst}
	if !hasSongti {
		if !hasArial {
			t.Skip("系统缺少 SimSun 与 arial.ttf，跳过后续真实 Typst 错误分类端到端校验")
		}
		tCopy := *customOpts.Typst
		tCopy.CreationTimestamp = nil
		baseOpts = MarkdownOptions{
			Engine:       EngineTypst,
			UserFontsDir: customOpts.UserFontsDir,
			Typst:        &tCopy,
		}
	}

	// 受控断言端到端：极宽行间公式
	mdWide := filepath.Join(workDir, "wide.md")
	_ = os.WriteFile(mdWide, []byte("$$\n"+strings.Repeat("x + ", 140)+"y\n$$\n"), 0o600)
	_, wideErr := PrintMarkdown(context.Background(), mdWide, workDir, filepath.Join(t.TempDir(), "wide.pdf"), baseOpts, nil)
	var te *TypstError
	if !errors.As(wideErr, &te) || te.Category != "controlled_overflow" || !te.AllowManualRetry {
		t.Fatalf("wide display formula via PrintMarkdown unexpected error: %#v", wideErr)
	}

	// 不支持公式端到端
	mdDef := filepath.Join(workDir, "def.md")
	_ = os.WriteFile(mdDef, []byte("宏 $\\def\\foo{x}\\foo$。"), 0o600)
	_, defErr := PrintMarkdown(context.Background(), mdDef, workDir, filepath.Join(t.TempDir(), "def.pdf"), baseOpts, nil)
	if !errors.As(defErr, &te) || te.Category != "formula_unsupported" || !te.AllowManualRetry {
		t.Fatalf("unsupported macro via PrintMarkdown unexpected error: %#v", defErr)
	}

	// 额外覆盖：SVG 外部 URL 拒绝、损坏 data:、不支持格式 data:、缺失本地图片、零页 PDF 检测
	if _, _, badSVG := decodeDataImage(`data:image/svg+xml,<svg xmlns="http://www.w3.org/2000/svg"><image href="https://evil.invalid/a.png"/></svg>`); badSVG == nil || !badSVG.AllowManualRetry || badSVG.Category != "data_image_unsupported" {
		t.Fatalf("expected external SVG ref rejected cleanly, got %#v", badSVG)
	}
	mdCorruptData := filepath.Join(workDir, "bad_data.md")
	_ = os.WriteFile(mdCorruptData, []byte("![bad](data:image/png;base64,NOTVALID)"), 0o600)
	_, badDataErr := PrintMarkdown(context.Background(), mdCorruptData, workDir, filepath.Join(t.TempDir(), "baddata.pdf"), baseOpts, nil)
	if !errors.As(badDataErr, &te) || te.Category != "data_image_corrupt" || te.AllowManualRetry {
		t.Fatalf("corrupt data URI via PrintMarkdown should forbid manual retry, got %#v", badDataErr)
	}
	mdBadFmtData := filepath.Join(workDir, "bad_fmt.md")
	_ = os.WriteFile(mdBadFmtData, []byte("![bmp](data:image/bmp;base64,Qk0=)"), 0o600)
	_, badFmtErr := PrintMarkdown(context.Background(), mdBadFmtData, workDir, filepath.Join(t.TempDir(), "badfmt.pdf"), baseOpts, nil)
	if !errors.As(badFmtErr, &te) || te.Category != "data_image_unsupported" || !te.AllowManualRetry {
		t.Fatalf("unsupported data URI format via PrintMarkdown should allow manual retry, got %#v", badFmtErr)
	}
	mdMissingImg := filepath.Join(workDir, "miss.md")
	_ = os.WriteFile(mdMissingImg, []byte("![miss](no_such_image.png)"), 0o600)
	_, missImgErr := PrintMarkdown(context.Background(), mdMissingImg, workDir, filepath.Join(t.TempDir(), "miss.pdf"), baseOpts, nil)
	if !errors.As(missImgErr, &te) || te.Category != "missing_input" || te.AllowManualRetry {
		t.Fatalf("missing local image via PrintMarkdown should forbid manual retry, got %#v", missImgErr)
	}

	origPages := typstPageCount
	typstPageCount = func(context.Context, string) (int, error) { return 0, nil }
	zeroOut := filepath.Join(t.TempDir(), "zero.pdf")
	_, zeroErr := runTypstMarkdownWorker(context.Background(), workerRequest{
		Kind: "markdown", Input: mdOK, WorkDir: workDir, OutPDF: zeroOut, Root: t.TempDir(),
		Options: baseOpts,
	}, nil, func(string) {}, func(string) {})
	typstPageCount = origPages
	if !errors.As(zeroErr, &te) || te.Category != "compile_crash_or_bad_pdf" || !te.AllowManualRetry {
		t.Fatalf("0-page PDF must fail with retry allowed, got %#v", zeroErr)
	}
	if _, statErr := os.Stat(zeroOut); !os.IsNotExist(statErr) {
		t.Fatalf("0-page PDF should be removed, stat=%v", statErr)
	}
}

func TestTypstImageStagingIsolationAndIOClassification(t *testing.T) {
	origRun := typstRunCmdFn
	origPages := typstPageCount
	origBounds := typstCheckTextBounds
	origVerify := typstVerifyFn
	defer func() {
		typstRunCmdFn = origRun
		typstPageCount = origPages
		typstCheckTextBounds = origBounds
		typstVerifyFn = origVerify
	}()
	typstCheckTextBounds = func(context.Context, string) error { return nil }

	fakeBin := filepath.Join(t.TempDir(), "typst.exe")
	_ = os.WriteFile(fakeBin, []byte("stub"), 0o600)
	t.Setenv("LIT_TYPST_BIN", fakeBin)
	typstVerifyFn = func(context.Context, string) error { return nil }
	typstPageCount = func(context.Context, string) (int, error) { return 1, nil }

	dataURI := pngDataURI(t)
	localBytes := []byte("LOCAL-DISTINCT-PNG-MARKER")

	for _, order := range []string{"local-first", "data-first"} {
		t.Run(order, func(t *testing.T) {
			workDir := t.TempDir()
			if err := os.MkdirAll(filepath.Join(workDir, "_data_images"), 0o700); err != nil {
				t.Fatal(err)
			}
			localImg := filepath.Join(workDir, "_data_images", "img-001.png")
			if err := os.WriteFile(localImg, localBytes, 0o600); err != nil {
				t.Fatal(err)
			}
			mainTypImg := filepath.Join(workDir, "main.typ")
			if err := os.WriteFile(mainTypImg, []byte("NOT-MAIN-TYP"), 0o600); err != nil {
				t.Fatal(err)
			}

			var md string
			if order == "local-first" {
				md = "![l1](_data_images/img-001.png)\n\n![d1](" + dataURI + ")\n\n![l1dup](./_data_images/../_data_images/img-001.png)\n\n![m](main.typ)\n"
			} else {
				md = "![d1](" + dataURI + ")\n\n![l1](_data_images/img-001.png)\n\n![l1dup](./_data_images/img-001.png)\n\n![m](main.typ)\n"
			}
			mdFile := filepath.Join(workDir, "doc.md")
			_ = os.WriteFile(mdFile, []byte(md), 0o600)
			rootDir := t.TempDir()
			outPDF := filepath.Join(t.TempDir(), "out.pdf")

			var capturedMainTyp string
			var stagedLocal, stagedData []byte
			typstRunCmdFn = func(_ context.Context, _ string, args []string, _ []string, _ string) typstCmdResult {
				switch args[0] {
				case "fonts":
					return typstCmdResult{stdout: "Times New Roman\nSimSun\n"}
				case "compile":
					staging := filepath.Join(rootDir, "typst-work")
					bMain, _ := os.ReadFile(filepath.Join(staging, "main.typ"))
					capturedMainTyp = string(bMain)
					stagedLocal, _ = os.ReadFile(filepath.Join(staging, "_local_images", "img-001.png"))
					stagedData, _ = os.ReadFile(filepath.Join(staging, "_data_images", "img-001.png"))
					_ = os.WriteFile(args[len(args)-1], []byte("%PDF-1.4\n1 0 obj<<>>endobj\n%%EOF\n"), 0o600)
					return typstCmdResult{}
				}
				return typstCmdResult{}
			}
			if _, err := runTypstMarkdownWorker(context.Background(), workerRequest{
				Kind: "markdown", Input: mdFile, WorkDir: workDir, OutPDF: outPDF, Root: rootDir,
				Options: MarkdownOptions{Engine: EngineTypst, Typst: &TypstOptions{FontPreset: "songti"}},
			}, nil, func(string) {}, func(string) {}); err != nil {
				t.Fatalf("runTypstMarkdownWorker failed: %v", err)
			}
			if !bytes.Equal(stagedLocal, localBytes) {
				t.Fatalf("local image overwritten or missing: got %q", stagedLocal)
			}
			if bytes.Equal(stagedData, localBytes) || !bytes.HasPrefix(stagedData, []byte("\x89PNG")) {
				t.Fatalf("data image corrupted or overwritten: len=%d", len(stagedData))
			}
			if strings.Contains(capturedMainTyp, "NOT-MAIN-TYP") || !strings.Contains(capturedMainTyp, `"_local_images/img-002.typ"`) {
				t.Fatalf("main.typ collision or dedup failed:\n%s", capturedMainTyp)
			}
			if strings.Count(capturedMainTyp, `"_local_images/img-001.png"`) != 2 {
				t.Fatalf("expected duplicate local image to reuse _local_images/img-001.png:\n%s", capturedMainTyp)
			}
		})
	}

	// 目标暂存目录被普通文件阻塞 -> 归类 write_output（允许手动重导）
	workDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(workDir, "a.png"), localBytes, 0o600)
	stagingBlocked := t.TempDir()
	_ = os.WriteFile(filepath.Join(stagingBlocked, "_local_images"), []byte("blocker"), 0o600)
	_, wErr := resolveTypstLocalImage(workDir, stagingBlocked, "a.png", map[string]string{})
	var te *TypstError
	if !errors.As(wErr, &te) || te.Category != "write_output" || !te.AllowManualRetry {
		t.Fatalf("local image staging write failure should be write_output retryable, got %#v", wErr)
	}

	// data: 图片暂存目录被普通文件阻塞 -> 归类 write_output（允许手动重导）
	mdData := filepath.Join(workDir, "data.md")
	_ = os.WriteFile(mdData, []byte("![d]("+dataURI+")\n"), 0o600)
	rootBlocked := t.TempDir()
	_ = os.MkdirAll(filepath.Join(rootBlocked, "typst-work"), 0o700)
	_ = os.WriteFile(filepath.Join(rootBlocked, "typst-work", "_data_images"), []byte("blocker"), 0o600)
	typstRunCmdFn = func(_ context.Context, _ string, args []string, _ []string, _ string) typstCmdResult {
		if len(args) > 0 && args[0] == "fonts" {
			return typstCmdResult{stdout: "Times New Roman\nSimSun\n"}
		}
		return typstCmdResult{}
	}
	_, dwErr := runTypstMarkdownWorker(context.Background(), workerRequest{
		Kind: "markdown", Input: mdData, WorkDir: workDir, OutPDF: filepath.Join(t.TempDir(), "d.pdf"), Root: rootBlocked,
		Options: MarkdownOptions{Engine: EngineTypst, Typst: &TypstOptions{FontPreset: "songti"}},
	}, nil, func(string) {}, func(string) {})
	if !errors.As(dwErr, &te) || te.Category != "write_output" || !te.AllowManualRetry {
		t.Fatalf("data image staging write failure should be write_output retryable, got %#v", dwErr)
	}
}

func TestTypstFontListTruncationAndEvalTimeouts(t *testing.T) {
	if typstMaxFontListBytes < 2*1024*1024 || typstMaxFontListBytes <= typstMaxStdioBytes {
		t.Fatalf("unexpected typstMaxFontListBytes=%d vs typstMaxStdioBytes=%d", typstMaxFontListBytes, typstMaxStdioBytes)
	}
	for code, msg := range allowedControlledCodes {
		if strings.Contains(msg, "§") {
			t.Errorf("controlled code %s leaks internal clause marker: %q", code, msg)
		}
	}

	origRun := typstRunCmdFn
	origPages := typstPageCount
	origBounds := typstCheckTextBounds
	origVerify := typstVerifyFn
	defer func() {
		typstRunCmdFn = origRun
		typstPageCount = origPages
		typstCheckTextBounds = origBounds
		typstVerifyFn = origVerify
	}()
	typstCheckTextBounds = func(context.Context, string) error { return nil }

	// 1. 系统字体列表截断 -> 明确返回 engine_unavailable（即使已有部分内容）
	typstRunCmdFn = func(context.Context, string, []string, []string, string) typstCmdResult {
		return typstCmdResult{stdout: "Times New Roman\nSimSun\n", stdioTruncated: true}
	}
	_, _, _, truncErr := prepareTypstFontBridge(context.Background(), "typst.exe", t.TempDir(), TypstOptions{FontPreset: "songti"}, "")
	var te *TypstError
	if !errors.As(truncErr, &te) || te.Category != "engine_unavailable" || !te.AllowManualRetry {
		t.Fatalf("truncated system font list must fail with engine_unavailable, got %#v", truncErr)
	}

	// 2. 隔离导入字体列表截断 -> 同样返回 engine_unavailable
	if winDir := os.Getenv("WINDIR"); winDir != "" {
		if data, err := os.ReadFile(filepath.Join(winDir, "Fonts", "arial.ttf")); err == nil {
			ufDir := t.TempDir()
			_ = os.WriteFile(filepath.Join(ufDir, "UserFont-8.ttf"), data, 0o600)
			_, _, _, customTrunc := prepareTypstFontBridge(context.Background(), "typst.exe", t.TempDir(), TypstOptions{
				FontPreset: "custom", CustomFontName: "UserFont-8", CustomFontFile: "UserFont-8.ttf",
			}, ufDir)
			if !errors.As(customTrunc, &te) || te.Category != "engine_unavailable" || !te.AllowManualRetry {
				t.Fatalf("truncated custom font list must fail with engine_unavailable, got %#v", customTrunc)
			}
		}
	}

	// 3. verifySVGImage 拒绝 file:、协议相对 // 外链（含空白/引号/CSS 注释）及 <style> 文本外链，同时放行合法内部引用
	for _, svg := range []string{
		`<svg xmlns="http://www.w3.org/2000/svg"><image href="file:///C:/secret.png"/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><image href="//example.com/a.png"/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><rect style="fill:url(//example.com/p)"/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><rect style="fill:url( //example.com/p)"/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><rect style="fill:url( &quot;//example.com/p&quot;)"/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><rect style="fill:url( &#39;//example.com/p&#39;)"/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><rect style="fill:url(/*c*///example.com/p)"/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><style>rect{fill:url(//example.com/p)}</style><rect/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><style>rect{fill:url( &quot;//example.com/p&quot; )}</style><rect/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><style><![CDATA[rect{fill:url( //example.com/p )}]]></style><rect/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><style>rect{fill:url(<!--split-->//example.com/p)}</style><rect/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><style>@import "//example.com/a.css";</style><rect/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><style>rect{fill:url(http://example.com/p)}</style><rect/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><style>rect{fill:url(file:///C:/a.svg)}</style><rect/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><style>.a{content:"/*";background:url(https://evil.example/x)}.b{content:"*/"}</style><rect/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><style>.a{content:'a\'/*';background:url(//evil.example/x)}.b{content:'*/'}</style><rect/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><style>/* unclosed https://evil.example/x</style><rect/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><style>.a{content:"unclosed /* https://evil.example/x */</style><rect/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><rect fill="url(/*c*/ //example.com/p)"/></svg>`,
	} {
		if _, _, sErr := verifySVGImage([]byte(svg)); sErr == nil || sErr.Category != "data_image_unsupported" {
			t.Fatalf("expected SVG rejected: %s, got %#v", svg, sErr)
		}
	}
	for _, validSVG := range []string{
		`<svg xmlns="http://www.w3.org/2000/svg"><defs><linearGradient id="g1"/></defs><style>/* local */ rect { fill: url(#g1); stroke: #2e5a57; }</style><rect width="10" height="10"/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><style>/* Source: https://example.org/license */ rect { fill: red; }</style><rect width="10" height="10"/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><style>/* url(//example.org/a) &amp; it's fine */ rect { fill: blue; }</style><rect width="10" height="10"/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><rect style="/* https://example.org/spec */ fill: green;" width="10" height="10"/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><rect style="/* url(//example.org/a) */ fill: green;" width="10" height="10"/></svg>`,
	} {
		if ext, _, sErr := verifySVGImage([]byte(validSVG)); sErr != nil || ext != "svg" {
			t.Fatalf("valid SVG must pass: %s, got ext=%q err=%#v", validSVG, ext, sErr)
		}
	}

	// 4. eval 阶段：父超时 vs 父取消 vs 仅子 compileCtx 超时
	fakeBin := filepath.Join(t.TempDir(), "typst.exe")
	_ = os.WriteFile(fakeBin, []byte("stub"), 0o600)
	t.Setenv("LIT_TYPST_BIN", fakeBin)
	typstVerifyFn = func(context.Context, string) error { return nil }
	typstPageCount = func(context.Context, string) (int, error) { return 1, nil }

	workDir := t.TempDir()
	mdFile := filepath.Join(workDir, "eq.md")
	_ = os.WriteFile(mdFile, []byte("$$\nx + y = z\n$$\n"), 0o600)

	t.Run("parent-deadline-exceeded", func(t *testing.T) {
		pCtx, cancel := context.WithDeadline(context.Background(), time.Now().Add(50*time.Millisecond))
		defer cancel()
		outPDF := filepath.Join(t.TempDir(), "to.pdf")
		typstRunCmdFn = func(_ context.Context, _ string, args []string, _ []string, _ string) typstCmdResult {
			switch args[0] {
			case "fonts":
				return typstCmdResult{stdout: "Times New Roman\nSimSun\n"}
			case "compile":
				_ = os.WriteFile(args[len(args)-1], []byte("%PDF-1.4\n1 0 obj<<>>endobj\n%%EOF\n"), 0o600)
				return typstCmdResult{}
			case "eval":
				<-pCtx.Done()
				return typstCmdResult{err: pCtx.Err()}
			}
			return typstCmdResult{}
		}
		_, err := runTypstMarkdownWorker(pCtx, workerRequest{
			Kind: "markdown", Input: mdFile, WorkDir: workDir, OutPDF: outPDF, Root: t.TempDir(),
			Options: MarkdownOptions{Engine: EngineTypst, Typst: &TypstOptions{FontPreset: "songti"}},
		}, nil, func(string) {}, func(string) {})
		if !errors.As(err, &te) || te.Category != "compile_timeout" || !te.AllowManualRetry {
			t.Fatalf("parent deadline in eval must be compile_timeout retryable, got %#v", err)
		}
		if _, sErr := os.Stat(outPDF); !os.IsNotExist(sErr) {
			t.Fatalf("PDF must be removed on parent deadline, stat=%v", sErr)
		}
	})

	t.Run("parent-canceled", func(t *testing.T) {
		pCtx, cancel := context.WithCancel(context.Background())
		outPDF := filepath.Join(t.TempDir(), "can.pdf")
		typstRunCmdFn = func(_ context.Context, _ string, args []string, _ []string, _ string) typstCmdResult {
			switch args[0] {
			case "fonts":
				return typstCmdResult{stdout: "Times New Roman\nSimSun\n"}
			case "compile":
				_ = os.WriteFile(args[len(args)-1], []byte("%PDF-1.4\n1 0 obj<<>>endobj\n%%EOF\n"), 0o600)
				return typstCmdResult{}
			case "eval":
				cancel()
				return typstCmdResult{err: context.Canceled}
			}
			return typstCmdResult{}
		}
		_, err := runTypstMarkdownWorker(pCtx, workerRequest{
			Kind: "markdown", Input: mdFile, WorkDir: workDir, OutPDF: outPDF, Root: t.TempDir(),
			Options: MarkdownOptions{Engine: EngineTypst, Typst: &TypstOptions{FontPreset: "songti"}},
		}, nil, func(string) {}, func(string) {})
		if !errors.As(err, &te) || te.Category != "canceled_or_guard" || te.AllowManualRetry {
			t.Fatalf("parent cancel in eval must be canceled_or_guard non-retryable, got %#v", err)
		}
		if _, sErr := os.Stat(outPDF); !os.IsNotExist(sErr) {
			t.Fatalf("PDF must be removed on parent cancel, stat=%v", sErr)
		}
	})

	t.Run("child-compile-timeout-keeps-pdf", func(t *testing.T) {
		origTo := typstCompileTo
		typstCompileTo = 40 * time.Millisecond
		defer func() { typstCompileTo = origTo }()
		outPDF := filepath.Join(t.TempDir(), "keep.pdf")
		var warns []string
		typstRunCmdFn = func(cCtx context.Context, _ string, args []string, _ []string, _ string) typstCmdResult {
			switch args[0] {
			case "fonts":
				return typstCmdResult{stdout: "Times New Roman\nSimSun\n"}
			case "compile":
				_ = os.WriteFile(args[len(args)-1], []byte("%PDF-1.4\n1 0 obj<<>>endobj\n%%EOF\n"), 0o600)
				return typstCmdResult{}
			case "eval":
				<-cCtx.Done()
				return typstCmdResult{err: cCtx.Err()}
			}
			return typstCmdResult{}
		}
		rep, err := runTypstMarkdownWorker(context.Background(), workerRequest{
			Kind: "markdown", Input: mdFile, WorkDir: workDir, OutPDF: outPDF, Root: t.TempDir(),
			Options: MarkdownOptions{Engine: EngineTypst, Typst: &TypstOptions{FontPreset: "songti"}},
		}, nil, func(w string) { warns = append(warns, w) }, func(string) {})
		if err != nil {
			t.Fatalf("child-only timeout in optional eval must keep PDF, got err=%v", err)
		}
		if rep.Typst == nil || rep.Typst.SmallFormulasKnown || len(warns) == 0 {
			t.Fatalf("expected SmallFormulasKnown=false and warning, rep=%+v warns=%v", rep.Typst, warns)
		}
		if _, sErr := os.Stat(outPDF); sErr != nil {
			t.Fatalf("valid PDF should be preserved when only compileCtx expired: %v", sErr)
		}
	})
}

func TestTypstWorkerInputGuardsAndFontBridgeDeadline(t *testing.T) {
	origVerify := typstVerifyFn
	origRun := typstRunCmdFn
	t.Cleanup(func() {
		typstVerifyFn = origVerify
		typstRunCmdFn = origRun
	})

	tmp := t.TempDir()
	outPDF := filepath.Join(tmp, "out.pdf")

	// 1. 缺失文件 -> missing_input, AllowManualRetry=false
	rep, err := executeWorker(context.Background(), workerRequest{
		Kind: "markdown", Root: tmp, WorkDir: tmp, Input: filepath.Join(tmp, "nope.md"), OutPDF: outPDF,
		Options: MarkdownOptions{Engine: EngineTypst},
	}, nil)
	var te *TypstError
	if !errors.As(err, &te) || te.Category != "missing_input" || te.AllowManualRetry || rep.Typst == nil || rep.Typst.AllowManualRetry {
		t.Fatalf("missing input should be non-retryable missing_input, rep=%+v err=%#v", rep.Typst, err)
	}
	if ok, _ := CanRetryTypstWithWebView2(context.Background(), false, err, func() error { return nil }, true); ok {
		t.Fatalf("CanRetryTypstWithWebView2 must deny missing_input")
	}

	// 2. 目录（非普通文件）-> missing_input, AllowManualRetry=false
	subDir := filepath.Join(tmp, "dir.md")
	if mkErr := os.MkdirAll(subDir, 0o700); mkErr != nil {
		t.Fatal(mkErr)
	}
	rep, err = executeWorker(context.Background(), workerRequest{
		Kind: "markdown", Root: tmp, WorkDir: tmp, Input: subDir, OutPDF: outPDF,
		Options: MarkdownOptions{Engine: EngineTypst},
	}, nil)
	if !errors.As(err, &te) || te.Category != "missing_input" || te.AllowManualRetry || rep.Typst == nil || rep.Typst.ErrorCategory != "missing_input" {
		t.Fatalf("non-regular input should be non-retryable missing_input, rep=%+v err=%#v", rep.Typst, err)
	}

	// 3. 超过 32 MiB -> entry_rejected, AllowManualRetry=false
	bigMD := filepath.Join(tmp, "big.md")
	f, fErr := os.Create(bigMD)
	if fErr != nil {
		t.Fatal(fErr)
	}
	if tErr := f.Truncate((32 << 20) + 1); tErr != nil {
		_ = f.Close()
		t.Fatal(tErr)
	}
	_ = f.Close()
	rep, err = executeWorker(context.Background(), workerRequest{
		Kind: "markdown", Root: tmp, WorkDir: tmp, Input: bigMD, OutPDF: outPDF,
		Options: MarkdownOptions{Engine: EngineTypst},
	}, nil)
	if !errors.As(err, &te) || te.Category != "entry_rejected" || te.AllowManualRetry || rep.Typst == nil || rep.Typst.ErrorCategory != "entry_rejected" || rep.Typst.AllowManualRetry {
		t.Fatalf("oversize input should be non-retryable entry_rejected, rep=%+v err=%#v", rep.Typst, err)
	}
	if ok, _ := CanRetryTypstWithWebView2(context.Background(), false, err, func() error { return nil }, true); ok {
		t.Fatalf("CanRetryTypstWithWebView2 must deny oversize entry_rejected")
	}

	// 4. 非绝对路径与非法 Kind -> entry_rejected, AllowManualRetry=false
	if _, err = executeWorker(context.Background(), workerRequest{
		Kind: "markdown", Root: "rel", WorkDir: tmp, Input: bigMD, OutPDF: outPDF,
		Options: MarkdownOptions{Engine: EngineTypst},
	}, nil); !errors.As(err, &te) || te.Category != "entry_rejected" || te.AllowManualRetry {
		t.Fatalf("relative path should be non-retryable entry_rejected, got %#v", err)
	}
	smallMD := filepath.Join(tmp, "ok.md")
	_ = os.WriteFile(smallMD, []byte("# ok\n"), 0o600)
	if _, err = executeWorker(context.Background(), workerRequest{
		Kind: "unknown", Root: tmp, WorkDir: tmp, Input: smallMD, OutPDF: outPDF,
		Options: MarkdownOptions{Engine: EngineTypst},
	}, nil); !errors.As(err, &te) || te.Category != "entry_rejected" || te.AllowManualRetry {
		t.Fatalf("unknown kind should be non-retryable entry_rejected, got %#v", err)
	}

	// 5. CheckTypstAvailable 传 context.Background() 时字体枚举必须带有界超时
	fakeBin := filepath.Join(tmp, "typst.exe")
	_ = os.WriteFile(fakeBin, []byte("stub"), 0o600)
	t.Setenv("LIT_TYPST_BIN", fakeBin)
	typstVerifyFn = func(context.Context, string) error { return nil }
	sawDeadline := false
	typstRunCmdFn = func(cCtx context.Context, _ string, args []string, _ []string, _ string) typstCmdResult {
		if len(args) > 0 && args[0] == "fonts" {
			dl, ok := cCtx.Deadline()
			if ok && time.Until(dl) > 0 && time.Until(dl) <= typstFontTimeout+time.Second {
				sawDeadline = true
			}
			return typstCmdResult{stdout: "Times New Roman\nSimSun\n"}
		}
		return typstCmdResult{}
	}
	if err := CheckTypstAvailable(context.Background(), "songti", "", ""); err != nil {
		t.Fatalf("CheckTypstAvailable failed: %v", err)
	}
	if !sawDeadline {
		t.Fatalf("prepareTypstFontBridge must derive a bounded deadline from context.Background()")
	}
}

func TestTypstCompileTimeoutPreservesDocumentDiagnostics(t *testing.T) {
	origVerify := typstVerifyFn
	origRun := typstRunCmdFn
	origTo := typstCompileTo
	t.Cleanup(func() {
		typstVerifyFn = origVerify
		typstRunCmdFn = origRun
		typstCompileTo = origTo
	})

	tmp := t.TempDir()
	fakeBin := filepath.Join(tmp, "typst.exe")
	_ = os.WriteFile(fakeBin, []byte("stub"), 0o600)
	t.Setenv("LIT_TYPST_BIN", fakeBin)
	typstVerifyFn = func(context.Context, string) error { return nil }
	typstCompileTo = 50 * time.Millisecond

	mdFile := filepath.Join(tmp, "timeout_diag.md")
	// 覆盖：raw_html_omitted + unresolved_reference + table_degraded + missing_glyphs(𠀀) + 容器内宽表请求横页
	terms := strings.Repeat("x+", 40) + "x"
	mdBody := "# 超时诊断\n\n" +
		"文本 x<script>alert(1)</script>y 与引用 \\ref{missing_eq} 与生僻字 𠀀。\n\n" +
		"| A | B |\n| --- | --- |\n| 1 | 2 | 3 |\n\n" +
		"> | C | D |\n> | --- | --- |\n> | 1 | $$" + terms + "$$ |\n"
	if err := os.WriteFile(mdFile, []byte(mdBody), 0o600); err != nil {
		t.Fatal(err)
	}

	outPDF := filepath.Join(tmp, "out.pdf")
	ts := int64(1700000000)
	opts := MarkdownOptions{Engine: EngineTypst, Typst: &TypstOptions{FontPreset: "songti", CreationTimestamp: &ts}}
	if customOpts, ok := stageArialTypstOpts(t, &ts); ok {
		opts = customOpts
	}

	compilePass := 0
	var warns []string
	typstRunCmdFn = func(cCtx context.Context, _ string, args []string, _ []string, _ string) typstCmdResult {
		if len(args) == 0 {
			return typstCmdResult{}
		}
		switch args[0] {
		case "fonts":
			return typstCmdResult{stdout: "Arial\nTimes New Roman\nSimSun\n"}
		case "compile":
			compilePass++
			if compilePass == 1 {
				// 第 1 轮先触发容器内第 2 张宽表（索引 1）的受控横页断言，促使进入第 2 轮并记录 LandscapeUnsupported。
				inTyp := args[len(args)-2]
				srcBytes, _ := os.ReadFile(inTyp)
				lineNo := 1
				for i, ln := range strings.Split(string(srcBytes), "\n") {
					if strings.Contains(ln, `panic("LIT-TBL-NEED-LANDSCAPE:`) {
						lineNo = i + 1
						break
					}
				}
				return typstCmdResult{
					stderr: fmt.Sprintf("%s:%d:1: error: panicked with: LIT-TBL-NEED-LANDSCAPE:1\n", inTyp, lineNo),
					err:    errors.New("exit status 1"),
				}
			}
			// 第 2 轮模拟编译超时。
			<-cCtx.Done()
			return typstCmdResult{err: cCtx.Err()}
		}
		return typstCmdResult{}
	}

	rep, err := runTypstMarkdownWorker(context.Background(), workerRequest{
		Kind: "markdown", Input: mdFile, WorkDir: tmp, OutPDF: outPDF, Root: t.TempDir(),
		Options: opts,
	}, nil, func(w string) { warns = append(warns, w) }, func(string) {})
	var te *TypstError
	if !errors.As(err, &te) || te.Category != "compile_timeout" {
		t.Fatalf("expected compile_timeout, got rep=%+v err=%#v", rep, err)
	}
	hasDiag := func(code string) bool {
		for _, d := range rep.Diagnostics {
			if d.Code == code {
				return true
			}
		}
		return false
	}
	for _, code := range []string{"raw_html_omitted", "unresolved_reference", "table_degraded", "typst_landscape_container_unsupported"} {
		if !hasDiag(code) {
			t.Fatalf("compile timeout lost diagnostic %q: got=%+v", code, rep.Diagnostics)
		}
	}
	if rep.Typst != nil && rep.Typst.MissingGlyphCount > 0 && !hasDiag("missing_glyphs") {
		t.Fatalf("compile timeout lost missing_glyphs diagnostic (count=%d): got=%+v", rep.Typst.MissingGlyphCount, rep.Diagnostics)
	}
}
