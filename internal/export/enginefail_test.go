package export

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

// 与真实无头浏览器在异常退出时输出的多段日志格式同构（退出码与时间戳为脱敏样本）。
const sampleGPUDeath = "[23948:42348:1219/174205.230:ERROR:content\\browser\\gpu\\gpu_process_host.cc:1089] GPU process exited unexpectedly: exit_code=-1073741790\n" +
	"[23948:42348:1219/174205.230:WARNING:content\\browser\\gpu\\gpu_process_host.cc:1558] The GPU process has crashed 6 time(s)\n" +
	"[23948:42348:1219/174205.230:FATAL:content\\browser\\gpu\\gpu_data_manager_impl_private.cc:406] GPU process isn't usable. Goodbye.\n"

func feedBrowserOutput(t *testing.T, s string) *browserOutputBuf {
	t.Helper()
	var b browserOutputBuf
	if _, err := b.Write([]byte(s)); err != nil {
		t.Fatal(err)
	}
	return &b
}

// 三个窗口各取其位，退出码并排给出十六进制，页面 URL 只留协议和主机。
func TestBrowserCrashWindowThreeWindows(t *testing.T) {
	navigate := "[77:88:1219/174205.100:ERROR:content\\browser\\navigation.cc:9] navigate http://127.0.0.1:54321/print-0123456789abcdef/index.html failed\n"
	other := "[1:2:1219/174205.500:ERROR:content\\browser\\gpu\\gpu_process_host.cc:1089] GPU process exited unexpectedly: exit_code=-1073741819\n"
	b := feedBrowserOutput(t, navigate+sampleGPUDeath+sampleGPUDeath+other)
	w := b.CrashWindow()

	if w.FirstImportant != "[77:88:1219/174205.100:ERROR:content\\browser\\navigation.cc:9] navigate http://127.0.0.1:54321/… failed" {
		t.Fatalf("最早的重要错误不对:\n%s", w.FirstImportant)
	}
	if !strings.Contains(w.LastFatal, "FATAL:") || !strings.Contains(w.LastFatal, "GPU process isn't usable. Goodbye.") {
		t.Fatalf("最终致命错误不对: %s", w.LastFatal)
	}
	if strings.Count(w.LastFatal, "FATAL:") != 1 || !strings.HasSuffix(w.LastFatal, "Goodbye.") {
		t.Fatalf("最终致命错误应只有一行: %s", w.LastFatal)
	}
	if w.ExitCount != 3 {
		t.Fatalf("进程异常退出次数 = %d，应为 3", w.ExitCount)
	}
	want := []string{"-1073741790 (0xC0000022)", "-1073741819 (0xC0000005)"}
	if strings.Join(w.ExitCodes, "|") != strings.Join(want, "|") {
		t.Fatalf("退出码 = %v，应为 %v", w.ExitCodes, want)
	}
	if !strings.Contains(w.Tail, "Goodbye.") {
		t.Fatalf("尾部窗口应包含退出前输出: %s", w.Tail)
	}
	if strings.Contains(w.FirstImportant+w.LastFatal+w.Tail, "0123456789abcdef") {
		t.Fatal("页面 URL 里的一次性访问令牌不得进入诊断")
	}
}

// 每个窗口按 UTF-8 字节设上限：超长行按字节安全截断（不破坏多字节 UTF-8），不把整段浏览器输出塞进错误。
func TestBrowserCrashWindowBounds(t *testing.T) {
	long := "[1:2:1219/174205.500:ERROR:content\\x.cc:1] " + strings.Repeat("字", 900) + "\n"
	w := feedBrowserOutput(t, long).CrashWindow()
	if n := len(w.FirstImportant); n > browserFirstMaxBytes {
		t.Fatalf("窗口字节长度 %d 超过上限 %d", n, browserFirstMaxBytes)
	}
	if !utf8.ValidString(w.FirstImportant) {
		t.Fatalf("截断后必须保持合法 UTF-8: %q", w.FirstImportant)
	}
	if !strings.HasSuffix(w.FirstImportant, "…") {
		t.Fatalf("超长行应以省略号结尾: %q", w.FirstImportant)
	}
	if empty := (&browserOutputBuf{}).CrashWindow(); empty.ExitCount != 0 || empty.LastFatal != "" || empty.FirstImportant != "" || empty.Tail != "" {
		t.Fatalf("空输出应得到空窗口: %+v", empty)
	}
	if got := formatExitCode("0xC0000022"); got != "0xC0000022" {
		t.Fatalf("认不出的短退出码应原样返回: %s", got)
	}
	longCode := strings.Repeat("E", 200)
	if got := formatExitCode(longCode); len(got) > 64 || !strings.HasSuffix(got, "…") {
		t.Fatalf("超长非数字退出码应受 64 字节上限约束: len=%d got=%q", len(got), got)
	}
}

// 三段窗口统一按 UTF-8 字节设硬上限（512 / 512 / 768，含省略号），加上标题和分隔符后
// 严格 <= 2048 字节（2 KiB）；纯英文、纯中文、混合文本、超长错误码与 URL 均受硬边界保护。
func TestBrowserCrashWindowByteBound(t *testing.T) {
	cases := map[string]string{
		"ascii": strings.Repeat("a", 2000),
		"cjk":   strings.Repeat("字", 2000),
		"mixed": strings.Repeat("中文A1😀http://127.0.0.1:9222/secret/path?k=v ", 150),
	}
	for name, text := range cases {
		t.Run(name, func(t *testing.T) {
			raw := "[1:2:3:ERROR:x.cc:1] " + text + "\n[1:2:3:FATAL:x.cc:1] " + text + "\n" + text + "\n"
			w := feedBrowserOutput(t, raw).CrashWindow()
			if len(w.FirstImportant) > browserFirstMaxBytes {
				t.Fatalf("FirstImportant=%d B > %d", len(w.FirstImportant), browserFirstMaxBytes)
			}
			if len(w.LastFatal) > browserFatalMaxBytes {
				t.Fatalf("LastFatal=%d B > %d", len(w.LastFatal), browserFatalMaxBytes)
			}
			if len(w.Tail) > browserTailMaxBytes {
				t.Fatalf("Tail=%d B > %d", len(w.Tail), browserTailMaxBytes)
			}
			if total := len(w.FirstImportant) + len(w.LastFatal) + len(w.Tail); total > browserWindowsTotalMaxBytes {
				t.Fatalf("三段合计 %d B 超过 2 KiB 上限 %d", total, browserWindowsTotalMaxBytes)
			}
			for _, seg := range []string{w.FirstImportant, w.LastFatal, w.Tail} {
				if !utf8.ValidString(seg) {
					t.Fatalf("截断后出现非法 UTF-8: %q", seg)
				}
				if strings.Contains(seg, "secret/path") {
					t.Fatalf("必须先脱敏再截断，发现未脱敏 URL: %q", seg)
				}
			}
			msg := (&browserExitedError{cause: context.Canceled, window: w}).Error()
			if !utf8.ValidString(msg) {
				t.Fatalf("整条错误文本必须为合法 UTF-8")
			}
			if len(msg) > browserExitedErrorMaxBytes {
				t.Fatalf("整条错误文本 %d B 超过上限 %d", len(msg), browserExitedErrorMaxBytes)
			}
			// 从首个窗口标题到结尾的窗口区块自身也严格 <= 2 KiB。
			idx := strings.Index(msg, "\n浏览器输出（")
			if idx < 0 {
				t.Fatalf("缺少浏览器输出窗口块:\n%s", msg)
			}
			if winBlock := msg[idx:]; len(winBlock) > browserWindowsTotalMaxBytes {
				t.Fatalf("含标题和分隔符的窗口区块 %d B 超过 2 KiB 上限 %d", len(winBlock), browserWindowsTotalMaxBytes)
			}
		})
	}
}

// 所有浏览器输出窗口（含 Tail、非退出路径的 RedactedTail 与 cause）均统一脱敏 http(s):// 与 ws(s)://，
// 且退出码列表受数量和单码字节双重限制。
func TestBrowserCrashWindowRedactsEveryWindowAndCapsExitCodes(t *testing.T) {
	var raw strings.Builder
	raw.WriteString("[1:2:3:ERROR:a.cc:1] http://127.0.0.1:9001/secret-err/index.html?token=E1\n")
	raw.WriteString("[1:2:3:FATAL:b.cc:2] ws://127.0.0.1:9222/devtools/browser/SECRET-GUID-FATAL\n")
	for i := 1; i <= 25; i++ {
		raw.WriteString("[1:2:3:ERROR:gpu.cc:9] GPU process exited unexpectedly: exit_code=LONGERR" + strings.Repeat("X", 120) + string(rune('A'+(i%26))) + "\n")
	}
	raw.WriteString("tail line https://example.org/private/doc?a=1#frag and wss://127.0.0.1:9333/devtools/page/SECRET-TAIL\n")

	b := feedBrowserOutput(t, raw.String())
	w := b.CrashWindow()
	if len(w.ExitCodes) != browserExitCodesMax {
		t.Fatalf("去重退出码应封顶 %d 个，实得 %d", browserExitCodesMax, len(w.ExitCodes))
	}
	if w.ExitCodesTruncated != 9 {
		t.Fatalf("省略退出码计数应为 9，实得 %d", w.ExitCodesTruncated)
	}
	for _, code := range w.ExitCodes {
		if len(code) > 64 {
			t.Fatalf("单条退出码超长: len=%d %q", len(code), code)
		}
	}
	redactedTail := b.RedactedTail(browserTailMaxBytes)
	cause := errors.New(`could not dial "ws://127.0.0.1:1/devtools/browser/SECRET-CAUSE": closed`)
	msg := (&browserExitedError{cause: cause, window: w, startup: true}).Error()
	if len(msg) > browserExitedErrorMaxBytes {
		t.Fatalf("含超长退出码的整条错误 %d B 超过上限 %d", len(msg), browserExitedErrorMaxBytes)
	}
	for _, leaked := range []string{"secret-err", "SECRET-GUID-FATAL", "private/doc", "SECRET-TAIL", "SECRET-CAUSE", "token=E1"} {
		if strings.Contains(w.FirstImportant+w.LastFatal+w.Tail+redactedTail+msg, leaked) {
			t.Fatalf("所有输出路径均不得泄漏 URL/ws 路径片段 %q:\nTail=%s\nMsg=%s", leaked, redactedTail, msg)
		}
	}
	for _, kept := range []string{"https://example.org/…", "wss://127.0.0.1:9333/…", "ws://127.0.0.1:1/…", "另省略 9 个退出码"} {
		if !strings.Contains(msg, kept) {
			t.Fatalf("错误文本应保留脱敏后的主机与省略提示 %q:\n%s", kept, msg)
		}
	}
}

// 浏览器输出按 UTF-8 规范化：中文系统信息原样可读；非法字节在同进程与跨进程路径均替换为 U+FFFD。
func TestBrowserCrashWindowKeepsUTF8AndReplacesInvalidBytes(t *testing.T) {
	raw := "[1:2:1219/174205.500:ERROR:components\\edge_ess\\vbs_encoder.cc:100] LoadEnclaveImageW failed, error code 577\n" +
		"[1:2:1219/174205.501:FATAL:content\\x.cc:1] \xff\xfe 坏字节之后 end\n" +
		"[1:2:1219/174205.502:WARNING] 操作成功完成。 (0x0)\n"
	w := feedBrowserOutput(t, raw).CrashWindow()
	if !strings.Contains(w.LastFatal, "坏字节之后 end") || !strings.Contains(w.Tail, "操作成功完成。") {
		t.Fatalf("窗口里的中文应原样保留:\n%s\n%s", w.LastFatal, w.Tail)
	}
	msg := (&browserExitedError{cause: context.Canceled, window: w}).Error()
	// 同进程路径即已将无效字节替换为 U+FFFD，避免直接日志输出损坏 UTF-8。
	if !utf8.ValidString(msg) || !strings.Contains(msg, "\uFFFD") {
		t.Fatalf("同进程错误文本即应为合法 UTF-8 且含 U+FFFD:\n%q", msg)
	}
	b, err := json.Marshal(workerEvent{Type: "result", Error: msg})
	if err != nil {
		t.Fatal(err)
	}
	var back workerEvent
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if !utf8.ValidString(back.Error) || !strings.Contains(back.Error, "\uFFFD") {
		t.Fatalf("跨进程后无效字节应保持为 U+FFFD:\n%q", back.Error)
	}
	for _, want := range []string{legacyExitedFact, "坏字节之后 end", "操作成功完成。", "原始错误: context canceled"} {
		if !strings.Contains(back.Error, want) {
			t.Fatalf("跨进程后错误文本应保留 %q:\n%s", want, back.Error)
		}
	}
}

func TestBrowserExitedErrorLeadsWithFact(t *testing.T) {
	w := feedBrowserOutput(t, sampleGPUDeath).CrashWindow()
	err := error(&browserExitedError{cause: context.Canceled, window: w})
	msg := err.Error()
	fact := legacyExitedFact + "。" + engineFailureGuidance
	if !strings.HasPrefix(msg, fact) {
		t.Fatalf("错误应以已确认的事实和处置建议开头:\n%s", msg)
	}
	if !strings.Contains(msg, "原始错误: context canceled") || !strings.Contains(msg, "0xC0000022") || !strings.Contains(msg, "进程异常退出 1 次") {
		t.Fatalf("错误应带原始错误链、退出码和退出次数:\n%s", msg)
	}
	if strings.Count(msg, "浏览器输出（退出前尾部）") != 1 {
		t.Fatalf("退出前尾部只应出现一次:\n%s", msg)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatal("包装后仍应能沿错误链找到原始错误")
	}
	diag, ok := engineFailureDiagnostic(err)
	if !ok || diag.Code != "engine_failed" || diag.Severity != "blocking" || diag.Count != 1 {
		t.Fatalf("应归为阻断的引擎故障: %+v ok=%v", diag, ok)
	}
	if !strings.Contains(diag.Summary, "未生成本次 PDF") || strings.Contains(diag.Summary, "Goodbye") {
		t.Fatalf("诊断只带事实，不带浏览器输出: %s", diag.Summary)
	}
	if _, ok := engineFailureDiagnostic(errors.New("普通错误")); ok {
		t.Fatal("非引擎故障不得归为引擎故障")
	}
}

// 浏览器被外部结束时不会留下崩溃日志：错误照样以事实开头，并说明输出里没有记录，而不是只剩 context canceled。
func TestBrowserExitedErrorWithoutRecords(t *testing.T) {
	err := error(&browserExitedError{cause: context.Canceled})
	msg := err.Error()
	if !strings.HasPrefix(msg, legacyExitedFact+"。") {
		t.Fatalf("没有崩溃记录时也应以事实开头:\n%s", msg)
	}
	if !strings.Contains(msg, "没有留下进程退出记录") || !strings.Contains(msg, "原始错误: context canceled") {
		t.Fatalf("应说明没有记录并保留原始错误链:\n%s", msg)
	}
	if msg == context.Canceled.Error() {
		t.Fatal("不得只剩一句 context canceled")
	}
}

// 浏览器在调试连接建立之前就结束了：按引擎故障报告，事实写明是启动阶段；这种错误不在既有的启动类名单里，不走启动重试。
func TestBrowserStartupLostIsEngineFailureNotRetry(t *testing.T) {
	dial := errors.New(`could not dial "ws://127.0.0.1:1/devtools/browser/x": read tcp 127.0.0.1:2->127.0.0.1:1: wsarecv: An existing connection was forcibly closed by the remote host.`)
	if !isDevToolsDialFailure(dial.Error()) {
		t.Fatal("应识别出调试连接建立不起来的错误")
	}
	if isBrowserStartupMessage(dial.Error()) {
		t.Fatal("不得把这种错误算进既有的启动类重试名单")
	}
	for _, msg := range []string{"chrome failed to start:\n", "websocket url timeout reached", "打印 PDF 失败: x", "排版未能加载本地图片：a.png"} {
		if isDevToolsDialFailure(msg) {
			t.Fatalf("%q 不是调试连接失败", msg)
		}
	}
	err := error(&browserExitedError{cause: dial, startup: true})
	if !strings.HasPrefix(err.Error(), legacyStartupLostFact+"。"+engineFailureGuidance) {
		t.Fatalf("启动阶段中断应以对应的事实开头:\n%s", err.Error())
	}
	diag, ok := engineFailureDiagnostic(err)
	if !ok || diag.Code != "engine_failed" || diag.Severity != "blocking" {
		t.Fatalf("应归为阻断的引擎故障: %+v ok=%v", diag, ok)
	}
	if !errors.Is(err, dial) || isBrowserStartupMessage(err.Error()) {
		t.Fatal("应保留原始错误链，且包装后的错误也不进启动类重试")
	}
	// 浏览器上下文里还没有浏览器时，不得误报成连接已断开。
	if browserConnectionLost(context.Background()) {
		t.Fatal("没有浏览器时不应报告连接断开")
	}
}

// GPU 进程退出后恢复：1–2 次是 info，3 次及以上升级为 warning；没有退出就不出诊断。
func TestReportGPUExitsLevels(t *testing.T) {
	cases := []struct {
		n        int
		wantCode string
		wantSev  string
	}{
		{0, "", ""}, {1, "webview2_gpu_exit_recovered", "info"}, {2, "webview2_gpu_exit_recovered", "info"},
		{3, "webview2_gpu_exit_recovered", "warning"}, {7, "webview2_gpu_exit_recovered", "warning"},
	}
	for _, tc := range cases {
		var r ExportReport
		severity, line := reportGPUExits(&r, tc.n)
		if tc.wantCode == "" {
			if len(r.Diagnostics) != 0 || severity != "" || line != "" {
				t.Fatalf("n=%d 不应产生诊断或日志行: %+v severity=%q line=%q", tc.n, r.Diagnostics, severity, line)
			}
			continue
		}
		if len(r.Diagnostics) != 1 || r.Diagnostics[0].Code != tc.wantCode || r.Diagnostics[0].Severity != tc.wantSev || r.Diagnostics[0].Count != tc.n {
			t.Fatalf("n=%d 诊断不符: %+v", tc.n, r.Diagnostics)
		}
		// 日志行与诊断同级别、同文案：命令行、界面日志和卡片说的要是同一件事。
		if severity != tc.wantSev || line == "" || line != r.Diagnostics[0].Summary {
			t.Fatalf("n=%d 日志行与诊断不一致: severity=%q line=%q diag=%+v", tc.n, severity, line, r.Diagnostics[0])
		}
	}
}

func TestBuildFailureRecordMemoryProbe(t *testing.T) {
	plain := errors.New("内存状态读取返回普通错误")
	probe := fmt.Errorf("%w: %w", ErrMemoryProbe, plain)
	for _, tc := range []struct {
		name                     string
		err                      error
		in, reason, code, source string
	}{
		{"probe", probe, CancelReasonInternal, CancelReasonInternal, "memory_probe_failed", "Supervisor.MemoryStatus"},
		{"probe-mislabeled", probe, CancelReasonResourceGuard, CancelReasonInternal, "memory_probe_failed", "Supervisor.MemoryStatus"},
		{"ordinary-mislabeled", plain, CancelReasonResourceGuard, CancelReasonNone, "unknown", "unknown"},
		{"wrapped-deadline-is-not-parent-deadline", fmt.Errorf("%w: %w", ErrMemoryProbe, context.DeadlineExceeded), CancelReasonInternal, CancelReasonInternal, "memory_probe_failed", "Supervisor.MemoryStatus"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := BuildFailureRecordWithCancel(EngineWebView2, "memory-probe-test", tc.err, ExportReport{}, tc.in, false, 1, 0, false, false)
			if rec.CancelReason != tc.reason || rec.ErrorCode != tc.code || rec.ErrorSource != tc.source || rec.TimedOut || rec.UserCancelled || rec.Published || rec.StagedPDF {
				t.Fatalf("unexpected failure record: %+v", rec)
			}
			if tc.code == "memory_probe_failed" && (rec.Stage != "guard" || rec.ProcessKind != "memory_status") {
				t.Fatalf("unexpected probe classification: %+v", rec)
			}
		})
	}
}

func TestBuildFailureRecordAndLogLine(t *testing.T) {
	w := feedBrowserOutput(t, sampleGPUDeath).CrashWindow()
	cases := []struct {
		name       string
		engine     string
		taskID     string
		err        error
		report     ExportReport
		ctxErr     error
		attempt    int
		gpuExits   int
		staged     bool
		published  bool
		wantStage  string
		wantKind   string
		wantCode   string
		wantSrc    string
		wantClean  string
		wantReason string
		wantCanc   bool
		wantTO     bool
	}{
		{
			name:       "legacy-exited-not-user-cancelled",
			engine:     EngineLegacy,
			taskID:     "t-1",
			err:        &browserExitedError{cause: context.Canceled, window: w},
			attempt:    1,
			wantStage:  "print",
			wantKind:   "legacy_browser",
			wantCode:   "-1073741790 (0xC0000022)",
			wantSrc:    "Legacy.BrowserOutput",
			wantClean:  "ok",
			wantReason: CancelReasonNone,
			wantCanc:   false,
		},
		{
			name:       "legacy-exited-with-explicit-user-cancel",
			engine:     EngineLegacy,
			taskID:     "t-1b",
			err:        &browserExitedError{cause: context.Canceled, window: w},
			ctxErr:     ErrCancelUser,
			attempt:    1,
			wantStage:  "print",
			wantKind:   "legacy_browser",
			wantCode:   "-1073741790 (0xC0000022)",
			wantSrc:    "Legacy.BrowserOutput",
			wantClean:  "ok",
			wantReason: CancelReasonUser,
			wantCanc:   true,
		},
		{
			name:       "startup-error-wrapping-internal-cancel",
			engine:     EngineWebView2,
			taskID:     "t-2a",
			err:        &browserStartupError{context.Canceled},
			ctxErr:     nil,
			attempt:    2,
			wantStage:  "startup",
			wantKind:   "browser",
			wantCode:   "startup_failed",
			wantSrc:    "BrowserStartup",
			wantClean:  "ok",
			wantReason: CancelReasonNone,
			wantCanc:   false,
		},
		{
			name:       "legacy-startup-lost",
			engine:     EngineLegacy,
			taskID:     "t-2",
			err:        &browserExitedError{cause: errors.New("dial failed"), startup: true},
			attempt:    2,
			wantStage:  "startup",
			wantKind:   "legacy_browser",
			wantCode:   "devtools_dial_failed",
			wantSrc:    "Legacy.DevToolsDial",
			wantClean:  "ok",
			wantReason: CancelReasonNone,
			wantCanc:   false,
		},
		{
			name:       "typst-timeout",
			engine:     EngineTypst,
			taskID:     "t-3",
			err:        &TypstError{Category: "compile_timeout", Message: "timeout"},
			ctxErr:     context.DeadlineExceeded,
			attempt:    1,
			wantStage:  "compile",
			wantKind:   "typst",
			wantCode:   "compile_timeout",
			wantSrc:    "Typst",
			wantClean:  "ok",
			wantReason: CancelReasonTimeout,
			wantCanc:   false,
			wantTO:     true,
		},
		{
			name:       "cleanup-residual-wrapping-internal-cancel",
			engine:     EngineWebView2,
			taskID:     "t-4",
			err:        errors.Join(context.Canceled, ErrCleanup),
			attempt:    3,
			gpuExits:   2,
			wantStage:  "cleanup",
			wantKind:   "job_object",
			wantCode:   "process_residual",
			wantSrc:    "Supervisor.Cleanup",
			wantClean:  "process_residual",
			wantReason: CancelReasonNone,
			wantCanc:   false,
		},
		{
			name:       "explicit-user-cancel-with-dir-warning",
			engine:     EngineWebView2,
			taskID:     "",
			err:        context.Canceled,
			report:     ExportReport{CleanupIncomplete: true},
			ctxErr:     ErrCancelUser,
			attempt:    0,
			staged:     true,
			wantStage:  "unknown",
			wantKind:   "unknown",
			wantCode:   "context_canceled",
			wantSrc:    "Context",
			wantClean:  "dir_warning",
			wantReason: CancelReasonUser,
			wantCanc:   true,
		},
		{
			name:       "shutdown-cancel-is-not-user",
			engine:     EngineWebView2,
			taskID:     "t-5",
			err:        context.Canceled,
			ctxErr:     ErrCancelShutdown,
			attempt:    1,
			wantStage:  "unknown",
			wantKind:   "unknown",
			wantCode:   "context_canceled",
			wantSrc:    "Context",
			wantClean:  "ok",
			wantReason: CancelReasonShutdown,
			wantCanc:   false,
		},
		{
			name:       "bare-context-cancel-is-unknown-not-user",
			engine:     EngineWebView2,
			taskID:     "t-6",
			err:        context.Canceled,
			ctxErr:     context.Canceled,
			attempt:    1,
			wantStage:  "unknown",
			wantKind:   "unknown",
			wantCode:   "context_canceled",
			wantSrc:    "Context",
			wantClean:  "ok",
			wantReason: CancelReasonUnknown,
			wantCanc:   false,
		},
		{
			name:       "memory-resource-guard-sentinel",
			engine:     EngineWebView2,
			taskID:     "t-7",
			err:        fmt.Errorf("%w：可用物理内存 1.20 GiB", ErrMemoryGuard),
			attempt:    1,
			wantStage:  "guard",
			wantKind:   "memory_guard",
			wantCode:   "memory_guard",
			wantSrc:    "Supervisor.MemoryGuard",
			wantClean:  "ok",
			wantReason: CancelReasonResourceGuard,
			wantCanc:   false,
		},
		{
			name:       "ordinary-error-mentioning-resource-guard-text-stays-none",
			engine:     EngineWebView2,
			taskID:     "t-8",
			err:        errors.New("普通错误文案恰好包含资源保护字样，但并非 ErrMemoryGuard"),
			attempt:    1,
			wantStage:  "unknown",
			wantKind:   "unknown",
			wantCode:   "unknown",
			wantSrc:    "unknown",
			wantClean:  "ok",
			wantReason: CancelReasonNone,
			wantCanc:   false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := BuildFailureRecord(tc.engine, tc.taskID, tc.err, tc.report, tc.ctxErr, tc.attempt, tc.gpuExits, tc.staged, tc.published)
			if rec.Stage != tc.wantStage || rec.ProcessKind != tc.wantKind || rec.ErrorCode != tc.wantCode || rec.ErrorSource != tc.wantSrc || rec.Cleanup != tc.wantClean || rec.CancelReason != tc.wantReason {
				t.Fatalf("字段不符: got=%+v", rec)
			}
			if rec.UserCancelled != tc.wantCanc || rec.TimedOut != tc.wantTO || rec.StagedPDF != tc.staged || rec.Published != tc.published || rec.GPUExits != tc.gpuExits {
				t.Fatalf("布尔/计数字段不符: got=%+v", rec)
			}
			if rec.TaskID == "" || strings.ContainsAny(rec.TaskID, `/\ `) {
				t.Fatalf("TaskID 不合法: %q", rec.TaskID)
			}
			line := rec.LogLine()
			for _, field := range []string{
				"export_failure_summary ",
				"engine=", "task_id=", "stage=", "process_kind=",
				"error_code=", "error_source=", "cancel_reason=", "user_cancelled=", "timed_out=",
				"staged_pdf=", "published=", "cleanup=", "attempt=", "gpu_exits=",
			} {
				if !strings.Contains(line, field) {
					t.Fatalf("摘要日志缺少字段 %q: %s", field, line)
				}
			}
		})
	}
}

// 旧版工人请求（不含 task_id 及新控制位）经 DisallowUnknownFields() 反序列化必须 100% 兼容，
// 且 SuppressFailureSummaryLog 绝不序列化进 request.json。
func TestWorkerRequestLegacyJSONCompatibility(t *testing.T) {
	legacyJSON := `{"kind":"html","input":"C:\\tmp\\in.html","work_dir":"C:\\tmp","out_pdf":"C:\\tmp\\out.pdf","root":"C:\\tmp\\job","footer":true,"options":{"engine":"webview2","render":{},"user_fonts_dir":""}}`
	dec := json.NewDecoder(strings.NewReader(legacyJSON))
	dec.DisallowUnknownFields()
	var req workerRequest
	if err := dec.Decode(&req); err != nil {
		t.Fatalf("旧版 request.json 解码失败: %v", err)
	}
	if req.Options.SuppressFailureSummaryLog {
		t.Fatal("旧版请求默认不得启用 SuppressFailureSummaryLog")
	}
	req.Options.SuppressFailureSummaryLog = true
	b, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "SuppressFailureSummaryLog") || strings.Contains(string(b), "suppress") {
		t.Fatalf("SuppressFailureSummaryLog 不得序列化进 request.json: %s", string(b))
	}
	dec2 := json.NewDecoder(strings.NewReader(string(b)))
	dec2.DisallowUnknownFields()
	var roundtrip workerRequest
	if err := dec2.Decode(&roundtrip); err != nil {
		t.Fatalf("重新序列化后的 request.json 必须通过 DisallowUnknownFields(): %v", err)
	}
}
